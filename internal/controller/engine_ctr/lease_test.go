package engine_ctr_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 供应商租约端点（POST /v1/engine/leases）：agentred 用自己的设备凭据申请；哪台设备、哪个
// 账号只取自凭据。cli 设备、个人 token、浏览器会话一律拿不到 key——在路由组上就被挡下，
// 请求到不了租约服务；桌面端与 web 设备由服务层按库内设备类型拒绝。

type stubLeaseSvc struct {
	calls []engine_svc.LeaseInput
}

func (s *stubLeaseSvc) Issue(_ context.Context, in engine_svc.LeaseInput) (*syncwire.LeaseResponse, error) {
	s.calls = append(s.calls, in)
	return &syncwire.LeaseResponse{ProviderKey: in.ProviderKey, APIKey: "sk-fake-lease", BaseURL: "https://api.example.com", ExpiresAt: 1_700_001_800_000}, nil
}

func withLeases(t *testing.T, s engine_svc.LeaseSvc) {
	t.Helper()
	engine_svc.SetLeases(s)
	t.Cleanup(func() { engine_svc.SetLeases(engine_svc.NewLeaseSvc(time.Now)) })
}

func postLease(t *testing.T, url, bearer, body string, browser ...string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+syncwire.PathProviderLease, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	testutils.SetSyncVersion(req)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if len(browser) == 2 {
		req.AddCookie(&http.Cookie{Name: "server_session", Value: browser[0]})
		req.Header.Set("X-CSRF-Token", browser[1])
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

const leaseBody = `{"provider_key":"anthropic-main","purpose":"turn"}`

func TestLease_GivenADeviceCredential_ThenTheDeviceComesFromTheCredentialAndTheKeyIsReturned(t *testing.T) {
	server := newEngineServer(t, &stubEngineSvc{})
	leases := &stubLeaseSvc{}
	withLeases(t, leases)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindAgentred})

	resp := postLease(t, server.URL, token, leaseBody)

	assert.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []engine_svc.LeaseInput{{UserID: 7, DeviceID: 2, ProviderKey: "anthropic-main", Purpose: "turn"}}, leases.calls)
	var envelope struct {
		Data syncwire.LeaseResponse `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, syncwire.LeaseResponse{ProviderKey: "anthropic-main", APIKey: "sk-fake-lease", BaseURL: "https://api.example.com", ExpiresAt: 1_700_001_800_000}, envelope.Data)
}

func TestLease_GivenCLIPersonalTokenBrowserOrNoCredential_ThenNeverReachesTheLeaseService(t *testing.T) {
	server := newEngineServer(t, &stubEngineSvc{})
	leases := &stubLeaseSvc{}
	withLeases(t, leases)

	for _, kind := range []string{device_entity.KindCLI, device_svc.KindPersonalToken} {
		token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: kind})
		resp := postLease(t, server.URL, token, leaseBody)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, kind)
		assertNoKey(t, resp)
	}
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	resp := postLease(t, server.URL, "", leaseBody, sid, sess.CSRFToken)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "browser session")
	assertNoKey(t, resp)
	resp = postLease(t, server.URL, "", leaseBody)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "no credential")

	assert.Empty(t, leases.calls)
}

// 设备凭据有效、但库里这台不是 agentred（桌面端经账号同步拿 key；web 设备不跑会话）：
// 真实租约服务在读供应商之前就拒，应答里没有 key。
func TestLease_GivenADesktopOrWebDevice_ThenForbiddenWithoutAKey(t *testing.T) {
	for _, kind := range []string{device_entity.KindDesktop, device_entity.KindWeb} {
		t.Run(kind, func(t *testing.T) {
			server := newEngineServer(t, &stubEngineSvc{})
			withLeases(t, engine_svc.NewLeaseSvc(time.Now))
			devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
			device_repo.RegisterDevice(devices)
			devices.EXPECT().Find(gomock.Any(), int64(2)).Return(&device_entity.Device{ID: 2, UserID: 7, Kind: kind, Fingerprint: "fp-1", Status: consts.ACTIVE}, nil)
			token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: kind})

			resp := postLease(t, server.URL, token, leaseBody)

			assert.Equal(t, http.StatusForbidden, resp.StatusCode)
			var envelope struct {
				Code int `json:"code"`
			}
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(body, &envelope))
			assert.Equal(t, code.EngineLeaseDeviceNotAllowed, envelope.Code)
			assert.NotContains(t, string(body), "api_key")
		})
	}
}

// 用途是闭合词表，供应商必填：不成立的请求在绑定时就 400，不进租约服务。
func TestLease_GivenAnInvalidBody_ThenBadRequest(t *testing.T) {
	server := newEngineServer(t, &stubEngineSvc{})
	leases := &stubLeaseSvc{}
	withLeases(t, leases)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindAgentred})

	for _, body := range []string{`{"provider_key":"anthropic-main","purpose":"export"}`, `{"purpose":"turn"}`} {
		resp := postLease(t, server.URL, token, body)
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	}
	assert.Empty(t, leases.calls)
}

func assertNoKey(t *testing.T, resp *http.Response) {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "api_key")
}
