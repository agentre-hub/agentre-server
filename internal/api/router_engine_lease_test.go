package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const validLeaseBody = `{"provider_key":"anthropic-main","purpose":"turn"}`

// leaseStub 记下租约服务的调用；需要时让处理链 panic，用来验证 500 也带 no-store。
type leaseStub struct {
	calls []engine_svc.LeaseInput
	panic bool
}

func (s *leaseStub) Issue(_ context.Context, in engine_svc.LeaseInput) (*syncwire.LeaseResponse, error) {
	s.calls = append(s.calls, in)
	if s.panic {
		panic("lease stub panic")
	}
	return &syncwire.LeaseResponse{
		ProviderKey: in.ProviderKey,
		APIKey:      "sk-fake-lease",
		BaseURL:     "https://api.example.com",
		ExpiresAt:   1_700_001_800_000,
	}, nil
}

func newLeaseRouter(t *testing.T, quota int64, leases engine_svc.LeaseSvc) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	prev := engine_svc.Leases()
	engine_svc.SetLeases(leases)
	t.Cleanup(func() { engine_svc.SetLeases(prev) })
	setRateLimits(t, func(rl *runtimesettings.RateLimit) {
		rl.AuthorizePerIP = 100
		rl.EngineLeasePerDevice = quota
	})
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:    &bootstrap.ServerConfig{},
		Bearer: bearertest.Resolver{},
	}).Router(context.Background(), testMux.Router))
	return testMux.IRouter.(*gin.Engine)
}

func agentredToken(accountID, deviceID int64) string {
	return bearertest.Issue(device_svc.Principal{
		AccountID: accountID, DeviceID: deviceID, Kind: device_entity.KindAgentred,
	})
}

func TestEngineLease_PerDeviceLimitAllowsUpToQuotaThenRejectsWithoutAKeyOrServiceCall(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 3, stub)
	token := agentredToken(7, 2)

	for i := 0; i < 3; i++ {
		w, rec := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Positive(t, rec.reads)
	}

	w, rec := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.Equal(t, "60", w.Header().Get("Retry-After"))
	assert.Zero(t, rec.reads, "被限流的请求不该读正文")
	assert.Len(t, stub.calls, 3, "被限流的请求不该到达租约服务")
	assert.NotContains(t, w.Body.String(), "api_key")
}

func TestEngineLease_LimitIsKeyedByDeviceNotAccountOrIP(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 1, stub)

	first := agentredToken(7, 2)
	w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, first, validLeaseBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	second := agentredToken(7, 3)
	w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, second, validLeaseBody)
	assert.Equal(t, http.StatusOK, w.Code, "同一账号的另一台设备不受影响")
	assert.Len(t, stub.calls, 2)
}

func TestEngineLease_NewTokenForTheSameDeviceSharesTheLimit(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 1, stub)

	first := agentredToken(7, 2)
	w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, first, validLeaseBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	second := agentredToken(7, 2)
	w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, second, validLeaseBody)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "换一枚同一设备的令牌不该重置计数")
	assert.Len(t, stub.calls, 1)
}

func TestEngineLease_ChangingProviderOrPurposeDoesNotResetTheLimit(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 1, stub)
	token := agentredToken(7, 2)

	w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token,
		`{"provider_key":"another-provider","purpose":"test"}`)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "换供应商或用途不该重开一桶")
	assert.Len(t, stub.calls, 1)
}

func TestEngineLease_RequestsRefusedBeforeTheLimitDoNotConsumeIt(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 1, stub)

	// 无凭据 401：没有设备可归集，也不该问限流器。
	w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, "", validLeaseBody)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())

	// cli 设备 403：判定在限流之前，重复请求仍应是 403 而不是第二次 429。
	cli := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindCLI})
	for i := 0; i < 2; i++ {
		w, rec := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, cli, validLeaseBody)
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Zero(t, rec.reads)
	}

	// 同一台设备的 agentred 凭据仍有完整的一份配额。
	w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, agentredToken(7, 2), validLeaseBody)
	assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Len(t, stub.calls, 1)
}

func TestEngineLease_EveryResponseCarriesNoStore(t *testing.T) {
	t.Run("200", func(t *testing.T) {
		engine := newLeaseRouter(t, 10, &leaseStub{})
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, agentredToken(7, 2), validLeaseBody)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("400 binding failure", func(t *testing.T) {
		engine := newLeaseRouter(t, 10, &leaseStub{})
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, agentredToken(7, 2), `{"purpose":"turn"}`)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("401 unauthenticated", func(t *testing.T) {
		engine := newLeaseRouter(t, 10, &leaseStub{})
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, "", validLeaseBody)
		require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("403 cli device", func(t *testing.T) {
		engine := newLeaseRouter(t, 10, &leaseStub{})
		cli := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindCLI})
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, cli, validLeaseBody)
		require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("429 over quota", func(t *testing.T) {
		engine := newLeaseRouter(t, 1, &leaseStub{})
		token := agentredToken(7, 2)
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
		require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})

	t.Run("500 panic", func(t *testing.T) {
		engine := newLeaseRouter(t, 10, &leaseStub{panic: true})
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, agentredToken(7, 2), validLeaseBody)
		require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	})
}

func TestEngineLease_LimitResetsAfterItsWindow(t *testing.T) {
	stub := &leaseStub{}
	engine := newLeaseRouter(t, 2, stub)
	token := agentredToken(7, 2)

	for i := 0; i < 2; i++ {
		w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	w, _ := serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())

	ageLeaseLimitWindow(t)

	w, _ = serveRecording(engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody)
	assert.Equal(t, http.StatusOK, w.Code, "窗口过去后应重新放行")
	assert.Len(t, stub.calls, 3)
}

// ageLeaseLimitWindow 把租约限流器在 Redis 里的计数挪到窗口之外，等价于等过一整个
// 计数窗口；不 sleep、不改系统时钟，仍然要求真实的 PeriodLimit 从 Redis 重新判定。
func ageLeaseLimitWindow(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	rdb := redis.Default()
	keys, err := rdb.Keys(ctx, "rl:engine_lease_device:*").Result()
	require.NoError(t, err)
	require.NotEmpty(t, keys)
	for _, key := range keys {
		members, err := rdb.ZRangeWithScores(ctx, key, 0, -1).Result()
		require.NoError(t, err)
		for _, member := range members {
			require.NoError(t, rdb.ZAdd(ctx, key, goredis.Z{
				Score: member.Score - float64((time.Minute+time.Second)/time.Second), Member: member.Member,
			}).Err())
		}
	}
}

func TestEngineLease_NoStoreDoesNotLeakToTheRestOfTheSyncGroup(t *testing.T) {
	stub := &desktopWriteSync{}
	engine := newDesktopWriteRouter(t, stub)
	agentred := agentredToken(7, 9)

	w, _ := serveRecording(engine, http.MethodGet, "/v1/sync/pull?cursor=0", agentred, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, w.Header().Get("Cache-Control"), "拉取不是租约响应，头不变")

	w, _ = serveRecording(engine, http.MethodGet, "/v1/sync/avatars?content_hash="+avatarHash, agentred, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, w.Header().Get("Cache-Control"), "头像读取不是租约响应，头不变")
}
