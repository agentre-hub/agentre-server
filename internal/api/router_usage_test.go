package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/usage_svc"
)

// versionUsageStub 按契约样例作答，记下替哪个账号、带什么参数问的。
type versionUsageStub struct{ asked []usageRead }

type usageRead struct {
	what   string
	userID int64
	param  string
}

func (s *versionUsageStub) Overview(_ context.Context, userID int64, usageRange string) (*syncwire.UsageOverviewAnswer, error) {
	s.asked = append(s.asked, usageRead{"overview", userID, usageRange})
	out := new(syncwire.UsageOverviewAnswer)
	return out, json.Unmarshal([]byte(syncwiretest.UsageOverview), out)
}

func (s *versionUsageStub) Bill(_ context.Context, userID int64, month string) (*syncwire.UsageBillAnswer, error) {
	s.asked = append(s.asked, usageRead{"bill", userID, month})
	out := new(syncwire.UsageBillAnswer)
	return out, json.Unmarshal([]byte(syncwiretest.UsageBill), out)
}

// 两条端点、各自带的参数，以及它们共用的样例。
var usageReads = map[string]struct {
	path, sample string
	want         usageRead
}{
	"overview": {syncwire.PathUsageOverview + "?range=30d", syncwiretest.UsageOverview, usageRead{"overview", 7, "30d"}},
	"bill":     {syncwire.PathUsageBill + "?month=2026-12", syncwiretest.UsageBill, usageRead{"bill", 7, "2026-12"}},
}

// 谁能读用量与账单（规格 2026-12-22-token-usage「读取」）：控制台会话与账号的桌面端可以，
// agentred、cli 设备与个人令牌 403。账号只取自凭据，参数里塞别的账号没有用。
func TestRouter_UsageReaders(t *testing.T) {
	for name, read := range usageReads {
		t.Run(name, func(t *testing.T) {
			h := newVersionHarness(t, 100)
			prev := auth_svc.Default()
			auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
			t.Cleanup(func() { auth_svc.SetDefault(prev) })
			for caller, tc := range map[string]struct {
				token  string
				status int
			}{
				"desktop":        {bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop}), http.StatusOK},
				"agentred":       {agentredToken(7, 9), http.StatusForbidden},
				"cli device":     {bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI}), http.StatusForbidden},
				"personal token": {patToken("read", "chat", "resources:write"), http.StatusForbidden},
				"no credentials": {"", http.StatusUnauthorized},
			} {
				t.Run(caller, func(t *testing.T) {
					h.usage.asked = nil
					w, _ := serveVersion(h.engine, http.MethodGet, read.path+"&user_id=8&account_id=8", tc.token, "", versionStr(syncwire.ContractVersion))
					assert.Equal(t, tc.status, w.Code, w.Body.String())
					if tc.status == http.StatusOK {
						assert.Equal(t, []usageRead{read.want}, h.usage.asked)
						assertUsageData(t, read.sample, w.Body.Bytes())
					} else {
						assert.Empty(t, h.usage.asked)
					}
				})
			}

			// 浏览器没有同步契约版本，不该被要求带。
			t.Run("browser session", func(t *testing.T) {
				h.usage.asked = nil
				sid, _, err := auth_svc.Default().StartSession(context.Background(), 7)
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodGet, read.path, nil)
				req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
				w := httptest.NewRecorder()
				h.engine.ServeHTTP(w, req)
				require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.Equal(t, []usageRead{read.want}, h.usage.asked)
				assertUsageData(t, read.sample, w.Body.Bytes())
			})
		})
	}
}

// assertUsageData 比对信封里的 data 与两端共用的样例：除了样例自己的排版，逐字节相同。
func assertUsageData(t *testing.T, sample string, body []byte) {
	t.Helper()
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	var want bytes.Buffer
	require.NoError(t, json.Compact(&want, []byte(sample)))
	assert.Equal(t, want.String(), string(envelope.Data))
}

// 参数缺席或认不出答 400 与业务码；用真实服务，参数校验在读库之前。
func TestRouter_UsageRefusesBadParameters(t *testing.T) {
	h := newVersionHarness(t, 100)
	usage_svc.SetDefault(usage_svc.New())
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})
	for _, path := range []string{
		syncwire.PathUsageOverview, syncwire.PathUsageOverview + "?range=90d",
		syncwire.PathUsageBill + "?month=2026-13", syncwire.PathUsageBill + "?month=9999-01",
	} {
		w, _ := serveVersion(h.engine, http.MethodGet, path, token, "", versionStr(syncwire.ContractVersion))

		assert.Equal(t, http.StatusBadRequest, w.Code, path)
		var envelope struct {
			Code int `json:"code"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
		assert.Equal(t, code.InvalidParameter, envelope.Code, path)
	}
}
