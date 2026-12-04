package engine_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 规格 2026-11-25「凭据 › agentred：按需租用」：agentred 用自己的设备凭据申请某个供应商的
// 租约。server 只在这些条件**同时**满足时发放：设备类型为 agentred、未被移除、属于该账号；
// 这台设备在该供应商的「谁能连到」范围内。租约 = key + 端点 + 30 分钟后的到期时刻。续租就是
// 再申请一次，条件每次重判：设备移除、供应商删除时拒绝，改了 key 时给新值。

var leaseNow = time.UnixMilli(1_700_000_000_000)

const leaseFingerprint = "sha256:agentred-a"

func leaseSvcAt(now time.Time) LeaseSvc { return NewLeaseSvc(func() time.Time { return now }) }

type leaseFixture struct {
	devices *mock_device_repo.MockDeviceRepo
	objects *mock_sync_repo.MockSyncObjectRepo
}

func newLeaseFixture(t *testing.T) *leaseFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	objects, _ := providerMocks(t)
	return &leaseFixture{devices: devices, objects: objects}
}

func (f *leaseFixture) device(d *device_entity.Device) {
	f.devices.EXPECT().Find(gomock.Any(), int64(2)).Return(d, nil)
}

func agentredDevice() *device_entity.Device {
	return &device_entity.Device{ID: 2, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: leaseFingerprint, Status: consts.ACTIVE}
}

func (f *leaseFixture) provider(t *testing.T, plain string) {
	t.Helper()
	f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedFor(t, 7, "anthropic-main", plain),
	}, nil)
}

func leaseInput() LeaseInput {
	return LeaseInput{UserID: 7, DeviceID: 2, ProviderKey: "anthropic-main", Purpose: syncwire.LeasePurposeTurn}
}

func providerPlain(apiKey, reach string) string {
	if reach == "" {
		reach = `{"mode":"any"}`
	}
	return `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"` + apiKey +
		`","enabled":true,"models":[],"reach":` + reach + `}`
}

func leaseErrorStatus(t *testing.T, err error) (int, int) {
	t.Helper()
	var httpErr *httputils.Error
	require.True(t, errors.As(err, &httpErr), "expected httputils.Error, got %T: %v", err, err)
	return httpErr.Status, httpErr.Code
}

func TestIssueLease_GivenAnAgentredInReach_ThenReturnsKeyEndpointAndThirtyMinuteExpiry(t *testing.T) {
	cases := map[string]string{
		"any device":    `{"mode":"any"}`,
		"listed device": `{"mode":"devices","devices":["sha256:other","` + leaseFingerprint + `"]}`,
	}
	for name, reach := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLeaseFixture(t)
			f.device(agentredDevice())
			f.provider(t, providerPlain("sk-lease-1", reach))

			got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

			require.NoError(t, err)
			assert.Equal(t, &syncwire.LeaseResponse{
				ProviderKey: "anthropic-main", APIKey: "sk-lease-1", BaseURL: "https://api.anthropic.com",
				ExpiresAt: leaseNow.Add(30 * time.Minute).UnixMilli(),
			}, got)
		})
	}
}

// 续租 = 再申请一次，条件逐次重判：改了 key 给新值，供应商删了就拒。
func TestIssueLease_GivenRenewal_ThenRechecksEveryTime(t *testing.T) {
	f := newLeaseFixture(t)
	f.devices.EXPECT().Find(gomock.Any(), int64(2)).Return(agentredDevice(), nil).Times(3)
	gomock.InOrder(
		f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedFor(t, 7, "anthropic-main", providerPlain("sk-old", "")),
		}, nil),
		f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedFor(t, 7, "anthropic-main", providerPlain("sk-new", "")),
		}, nil),
		f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: `{}`, DeletedAt: 1,
		}, nil),
	)
	svc := leaseSvcAt(leaseNow)

	first, err := svc.Issue(context.Background(), leaseInput())
	require.NoError(t, err)
	second, err := svc.Issue(context.Background(), leaseInput())
	require.NoError(t, err)
	_, err = svc.Issue(context.Background(), leaseInput())

	assert.Equal(t, "sk-old", first.APIKey)
	assert.Equal(t, "sk-new", second.APIKey)
	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, code.EngineProviderNotFound, c)
}

// 查不到、不归这个账号、已移除：对调用方是同一件事（与快照同一个 404），不读供应商。
func TestIssueLease_GivenDeviceNotUsableByTheAccount_ThenDeviceNotFoundWithoutReadingTheProvider(t *testing.T) {
	cases := map[string]*device_entity.Device{
		"missing":       nil,
		"other account": {ID: 2, UserID: 8, Kind: device_entity.KindAgentred, Fingerprint: leaseFingerprint, Status: consts.ACTIVE},
		"removed":       {ID: 2, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: leaseFingerprint, Status: consts.DELETE},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			f := newLeaseFixture(t)
			f.device(d)

			got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

			assert.Nil(t, got)
			status, c := leaseErrorStatus(t, err)
			assert.Equal(t, http.StatusNotFound, status)
			assert.Equal(t, code.DeviceNotFound, c)
		})
	}
}

// 只有 agentred 租得到 key：桌面端走账号同步，web 与 cli 不跑会话——它们的凭据哪怕到了这里，
// 也在读供应商之前被拒。
func TestIssueLease_GivenANonAgentredDevice_ThenNotAllowedWithoutReadingTheProvider(t *testing.T) {
	for _, kind := range []string{device_entity.KindDesktop, device_entity.KindWeb, device_entity.KindCLI, ""} {
		t.Run(kind, func(t *testing.T) {
			f := newLeaseFixture(t)
			d := agentredDevice()
			d.Kind = kind
			f.device(d)

			got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

			assert.Nil(t, got)
			status, c := leaseErrorStatus(t, err)
			assert.Equal(t, http.StatusForbidden, status)
			assert.Equal(t, code.EngineLeaseDeviceNotAllowed, c)
		})
	}
}

// 「谁能连到」只列了别的设备：这台连不到这个供应商，不发 key。
func TestIssueLease_GivenDeviceOutsideTheProviderReach_ThenUnreachable(t *testing.T) {
	for name, reach := range map[string]string{
		"other devices only": `{"mode":"devices","devices":["sha256:other"]}`,
		"empty device list":  `{"mode":"devices","devices":[]}`,
		// 坏数据不是「任何设备」。
		"empty mode":   `{"mode":""}`,
		"unknown mode": `{"mode":"everyone","devices":["` + leaseFingerprint + `"]}`,
		"null":         `null`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newLeaseFixture(t)
			f.device(agentredDevice())
			f.provider(t, providerPlain("sk-lease-1", reach))

			got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

			assert.Nil(t, got)
			status, c := leaseErrorStatus(t, err)
			assert.Equal(t, http.StatusForbidden, status)
			assert.Equal(t, code.EngineLeaseProviderUnreachable, c)
		})
	}
}

func TestIssueLease_GivenNoLiveProvider_ThenProviderNotFound(t *testing.T) {
	f := newLeaseFixture(t)
	f.device(agentredDevice())
	f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(nil, nil)

	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, code.EngineProviderNotFound, c)
}

// 供应商已停用：开一轮不能用它（与桌面端 session_provider 同一条，桌面端直连附带租约时同样
// 跳过停用的供应商），轮次租约拒绝；测试连接与发现模型照常发——新建的供应商先测、先拉模型，
// 有了默认模型才能启用。
func TestIssueLease_GivenDisabledProvider_ThenTurnRefusedButTestAndDiscoverIssued(t *testing.T) {
	disabled := strings.Replace(providerPlain("sk-live", ""), `"enabled":true`, `"enabled":false`, 1)
	for _, purpose := range []string{syncwire.LeasePurposeTest, syncwire.LeasePurposeDiscover} {
		f := newLeaseFixture(t)
		f.device(agentredDevice())
		f.provider(t, disabled)
		in := leaseInput()
		in.Purpose = purpose
		got, err := leaseSvcAt(leaseNow).Issue(context.Background(), in)
		require.NoError(t, err, purpose)
		assert.Equal(t, "sk-live", got.APIKey, purpose)
	}

	f := newLeaseFixture(t)
	f.device(agentredDevice())
	f.provider(t, disabled)
	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, code.EngineLeaseProviderDisabled, c)
}

// 读设备出错：不把仓储错误原样交出去，记一条带身份的日志、回服务端错误，也不去读供应商。
func TestIssueLease_GivenDeviceLookupFails_ThenServerErrorWithoutReadingTheProvider(t *testing.T) {
	f := newLeaseFixture(t)
	f.devices.EXPECT().Find(gomock.Any(), int64(2)).Return(nil, errors.New("db down"))

	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, code.ServerError, c)
}

// 供应商没填 key：发一份空 key 的租约没有意义（agentred 也认它无效），如实说没有凭据。
func TestIssueLease_GivenProviderWithoutAKey_ThenNoCredential(t *testing.T) {
	f := newLeaseFixture(t)
	f.device(agentredDevice())
	f.provider(t, providerPlain("  ", ""))

	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, code.EngineLeaseNoCredential, c)
}

func TestIssueLease_GivenCiphertextTheConfiguredKeyCannotOpen_ThenFails(t *testing.T) {
	f := newLeaseFixture(t)
	f.device(agentredDevice())
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, providerPlain("sk-lease-1", ""))
	require.NoError(t, err)
	f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign,
	}, nil)

	got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	assert.Nil(t, got)
	assert.ErrorIs(t, err, providerkey.ErrUnopenable)
}

// 存着的 key 不是密文：不把它当 key 租出去，错误与日志里也没有它。
func TestIssueLease_GivenStoredKeyThatIsNotCiphertext_ThenFailsWithoutExposingIt(t *testing.T) {
	f := newLeaseFixture(t)
	f.device(agentredDevice())
	f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: providerPlain("sk-lease-1", ""),
	}, nil)
	logs := hubtest.Logs(t)

	got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	assert.Nil(t, got)
	require.ErrorIs(t, err, providerkey.ErrUnopenable)
	assert.NotContains(t, err.Error(), "sk-lease-1")
	assertNotLogged(t, logs, "sk-lease-1")
}

// 空 key 是「没填」，不是损坏：答的是没有凭据，而不是打不开。
func TestIssueLease_GivenAnEmptyStoredKey_ThenNoCredentialRatherThanDamaged(t *testing.T) {
	f := newLeaseFixture(t)
	f.device(agentredDevice())
	f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: providerPlain("", ""),
	}, nil)

	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())

	status, c := leaseErrorStatus(t, err)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, code.EngineLeaseNoCredential, c)
}

// 用途是闭合词表；词表外的在碰库之前就拒（绑定层同样会拒，这里不依赖它）。
func TestIssueLease_GivenUnknownPurpose_ThenInvalidParameterWithoutLookups(t *testing.T) {
	newLeaseFixture(t) // 没有任何 EXPECT：设备与供应商都不该被读。
	in := leaseInput()
	in.Purpose = "export"

	_, err := leaseSvcAt(leaseNow).Issue(context.Background(), in)

	_, c := leaseErrorStatus(t, err)
	assert.Equal(t, code.InvalidParameter, c)
}

// 一次供应商改写让哪些租约作废（控制台与同步上行共用）：删除、换 key、换端点作废每一台的；
// 「谁能连到」收窄作废失去它的那几台（由「任何设备」收窄时说不出是哪几台，作废每一台）；
// 元数据编辑与放宽什么都不作废；改成空的或不认识的模式时没有一台设备连得到，作废每一台。
func TestProviderLeaseRevocation(t *testing.T) {
	base := func() *syncwire.LLMProviderPayload {
		return &syncwire.LLMProviderPayload{Name: "A", BaseURL: "https://api.example.com", APIKey: "sk-1",
			Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-a", "fp-b"}}}
	}
	with := func(edit func(p *syncwire.LLMProviderPayload)) *syncwire.LLMProviderPayload {
		p := base()
		edit(p)
		return p
	}
	cases := []struct {
		name          string
		before, after *syncwire.LLMProviderPayload
		devices       []string
		revoke        bool
	}{
		{"deleted", base(), nil, nil, true},
		{"new key", base(), with(func(p *syncwire.LLMProviderPayload) { p.APIKey = "sk-2" }), nil, true},
		{"new endpoint", base(), with(func(p *syncwire.LLMProviderPayload) { p.BaseURL = "https://proxy" }), nil, true},
		{"rename and models", base(), with(func(p *syncwire.LLMProviderPayload) {
			p.Name, p.Enabled, p.Models = "B", true, []syncwire.LLMProviderModel{{ModelKey: "m"}}
		}), nil, false},
		{"device dropped from the list", base(), with(func(p *syncwire.LLMProviderPayload) { p.Reach.Devices = []string{"fp-b", "fp-c"} }), []string{"fp-a"}, true},
		{"list widened to any", base(), with(func(p *syncwire.LLMProviderPayload) { p.Reach = syncwire.LLMProviderReach{Mode: "any"} }), nil, false},
		{"list changed to an unknown mode", base(), with(func(p *syncwire.LLMProviderPayload) { p.Reach.Mode = "everyone" }), nil, true},
		{"any changed to an empty mode",
			with(func(p *syncwire.LLMProviderPayload) { p.Reach = syncwire.LLMProviderReach{Mode: "any"} }),
			with(func(p *syncwire.LLMProviderPayload) { p.Reach = syncwire.LLMProviderReach{} }), nil, true},
		{"unknown mode changed to a list", with(func(p *syncwire.LLMProviderPayload) { p.Reach.Mode = "everyone" }), base(), nil, true},
		{"unknown mode changed to any",
			with(func(p *syncwire.LLMProviderPayload) { p.Reach.Mode = "everyone" }),
			with(func(p *syncwire.LLMProviderPayload) { p.Reach = syncwire.LLMProviderReach{Mode: "any"} }), nil, false},
		{"any narrowed to a list", with(func(p *syncwire.LLMProviderPayload) { p.Reach = syncwire.LLMProviderReach{Mode: "any"} }), base(), nil, true},
		{"created", nil, base(), nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			devices, revoke := ProviderLeaseRevocation(tc.before, tc.after)
			assert.Equal(t, tc.revoke, revoke)
			assert.Equal(t, tc.devices, devices)
		})
	}
}

// 租约与派发对同一份供应商数据得出一致结论：派发因供应商拒绝时租约也拒绝，原因码对得上。
func TestIssueLeaseAndDispatch_ThenAgreeOnProviderAvailability(t *testing.T) {
	engine := dispatch.EngineProfile{
		SyncID: "eng-1", Name: "Engine", Runtime: "claudecode",
		ModelSource: dispatch.ModelProvider, ProviderKeys: []string{"anthropic-main"},
	}
	device := dispatch.Device{
		Fingerprint: leaseFingerprint, Kind: dispatch.KindAgentred, Online: true,
		Runtimes: map[string]dispatch.RuntimeFact{"claudecode": {Found: true, Version: "2.0.0"}},
	}
	disabled := strings.Replace(providerPlain("sk-lease-1", ""), `"enabled":true`, `"enabled":false`, 1)
	disabledUnreachable := strings.Replace(disabled, `"reach":{"mode":"any"}`,
		`"reach":{"mode":"devices","devices":["sha256:other"]}`, 1)

	cases := []struct {
		name     string
		provider string // 空 = 这一行不存在
		want     dispatch.ReasonCode
		wantCode int
	}{
		{"usable", providerPlain("sk-lease-1", `{"mode":"any"}`), dispatch.ReasonNone, 0},
		{"missing", "", dispatch.ReasonProviderNotFound, code.EngineProviderNotFound},
		{"disabled", disabled, dispatch.ReasonProviderDisabled, code.EngineLeaseProviderDisabled},
		{"other devices only", providerPlain("sk-lease-1", `{"mode":"devices","devices":["sha256:other"]}`),
			dispatch.ReasonProviderUnreachable, code.EngineLeaseProviderUnreachable},
		{"empty mode", providerPlain("sk-lease-1", `{"mode":""}`),
			dispatch.ReasonProviderUnreachable, code.EngineLeaseProviderUnreachable},
		{"unknown mode", providerPlain("sk-lease-1", `{"mode":"everyone","devices":["`+leaseFingerprint+`"]}`),
			dispatch.ReasonProviderUnreachable, code.EngineLeaseProviderUnreachable},
		{"disabled and unreachable", disabledUnreachable,
			dispatch.ReasonProviderDisabled, code.EngineLeaseProviderDisabled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			providers := map[string]dispatch.Provider{}
			if tc.provider != "" {
				var p syncwire.LLMProviderPayload
				require.NoError(t, json.Unmarshal([]byte(tc.provider), &p))
				providers["anthropic-main"] = dispatch.Provider{
					Found: true, Name: p.Name, Enabled: p.Enabled, Reach: p.Reach,
				}
			}
			plan := dispatch.Evaluate(dispatch.Input{
				Devices: []dispatch.Device{device}, Engine: engine, Providers: providers,
				Purpose: syncwire.LeasePurposeTurn,
			})
			require.Len(t, plan.Devices, 1)
			assert.Equal(t, tc.want, plan.Devices[0].Reason.Code)

			f := newLeaseFixture(t)
			f.device(agentredDevice())
			if tc.provider == "" {
				f.objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(nil, nil)
			} else {
				f.provider(t, tc.provider)
			}
			got, err := leaseSvcAt(leaseNow).Issue(context.Background(), leaseInput())
			if tc.want == dispatch.ReasonNone {
				require.NoError(t, err)
				assert.Equal(t, "sk-lease-1", got.APIKey)
				return
			}
			assert.Nil(t, got)
			_, c := leaseErrorStatus(t, err)
			assert.Equal(t, tc.wantCode, c, "租约拒绝的原因与派发一致")
		})
	}
}
