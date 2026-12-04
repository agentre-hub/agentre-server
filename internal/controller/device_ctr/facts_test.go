package device_ctr_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// stubFactsSvc 记下每一次调用；err 非 nil 时三个方法都返回它。
type stubFactsSvc struct {
	reports []device_svc.ReportFactsInput
	listed  []int64
	of      [][2]int64
	list    *syncwire.DeviceFactsList
	one     *syncwire.DeviceFactsResponse
	err     error
}

func (s *stubFactsSvc) Report(_ context.Context, in device_svc.ReportFactsInput) error {
	s.reports = append(s.reports, in)
	return s.err
}

func (s *stubFactsSvc) List(_ context.Context, userID int64) (*syncwire.DeviceFactsList, error) {
	s.listed = append(s.listed, userID)
	if s.err != nil {
		return nil, s.err
	}
	return s.list, nil
}

func (s *stubFactsSvc) Of(_ context.Context, userID, deviceID int64) (*syncwire.DeviceFactsResponse, error) {
	s.of = append(s.of, [2]int64{userID, deviceID})
	if s.err != nil {
		return nil, s.err
	}
	return s.one, nil
}

func newFactsTestServer(t *testing.T, stub *stubFactsSvc) string {
	t.Helper()
	server := newDeviceTestServer(t, &stubDeviceSvc{})
	device_svc.SetFacts(stub)
	t.Cleanup(func() { device_svc.SetFacts(nil) })
	return server.URL
}

func deviceBearer(kind string) string {
	return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 42, Kind: kind})
}

const factsReportBody = `{"collected_at":1700000000000,"runtimes":[{"runtime":"claudecode","found":true,"version":"2.1.3","below_minimum":false,"native_login":"loggedIn"}],"acp_engines":[],"service_engines":[],"skill_packs":[],"local_paths":[{"project_sync_id":"p-1","path":"/work/p1"}]}`

func envelopeCode(t *testing.T, resp *http.Response) int {
	t.Helper()
	var env struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	return env.Code
}

// ---- POST /v1/devices/facts ----

// Given 一台桌面端或 agentred 用自己的 access token 上报，When 收下，Then 服务层拿到的
// 账号、设备与形态全部来自凭据，情况是请求体本身；请求体里夹带的身份字段不起作用。
func TestReportFacts_GivenASessionRunningDeviceBearer_ThenTheReportIsForwardedUnderTheCredentialsIdentity(t *testing.T) {
	for _, kind := range []string{device_entity.KindDesktop, device_entity.KindAgentred} {
		t.Run(kind, func(t *testing.T) {
			stub := &stubFactsSvc{}
			url := newFactsTestServer(t, stub)
			body := strings.Replace(factsReportBody, `{"collected_at"`, `{"device_id":99,"user_id":8,"collected_at"`, 1)

			resp := doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", deviceBearer(kind), body)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, 0, envelopeCode(t, resp))

			require.Len(t, stub.reports, 1)
			got := stub.reports[0]
			assert.Equal(t, int64(7), got.UserID)
			assert.Equal(t, int64(42), got.DeviceID)
			assert.Equal(t, kind, got.Kind)
			var want syncwire.DeviceFactsReport
			require.NoError(t, json.Unmarshal([]byte(factsReportBody), &want))
			assert.Equal(t, &want, got.Report)
		})
	}
}

// 没有凭据、浏览器会话（没有设备可言）一律 401；cli 设备与个人 token 在路由组上 403，
// 先于请求体绑定——即使请求体是坏的也一样，服务层一次都没被调到。
func TestReportFacts_GivenACallerThatIsNotADeviceBearer_ThenRefusedBeforeTheService(t *testing.T) {
	stub := &stubFactsSvc{}
	url := newFactsTestServer(t, stub)

	resp := doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", "", factsReportBody)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "no credential")

	cookie, csrf := newSessionCookie(t, 7)
	resp = doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, cookie.Value, "", factsReportBody, csrf)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "browser session")

	for _, kind := range []string{device_entity.KindCLI, device_svc.KindPersonalToken} {
		resp = doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", deviceBearer(kind), `{bad`)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode, kind)
	}
	assert.Empty(t, stub.reports)
}

// 请求体超过整份上限时当场 413，不把它读进内存、更不交给服务层：声明了长度的与没声明
// 长度（分块传输）的都一样。
func TestReportFacts_GivenABodyOverTheReportLimit_ThenRequestEntityTooLarge(t *testing.T) {
	stub := &stubFactsSvc{}
	url := newFactsTestServer(t, stub)
	oversize := `{"collected_at":1,"runtimes":[{"runtime":"` + strings.Repeat("x", device_facts_entity.MaxReportBytes) + `"}]}`

	resp := doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", deviceBearer(device_entity.KindDesktop), oversize)
	assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode, "with content length")
	assert.Equal(t, code.InvalidParameter, envelopeCode(t, resp))

	req, err := http.NewRequest(http.MethodPost, url+syncwire.PathDeviceFacts, io.MultiReader(strings.NewReader(oversize)))
	require.NoError(t, err)
	require.Equal(t, int64(0), req.ContentLength, "a reader of unknown length goes out chunked")
	req.Header.Set("Authorization", "Bearer "+deviceBearer(device_entity.KindDesktop))
	req.Header.Set("Content-Type", "application/json")
	testutils.SetSyncVersion(req)
	chunked, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = chunked.Body.Close() })
	assert.Equal(t, http.StatusRequestEntityTooLarge, chunked.StatusCode, "chunked")

	assert.Empty(t, stub.reports)
}

// 恰好在上限以内的请求体照常放行，交给服务层判内容。
func TestReportFacts_GivenABodyWithinTheLimit_ThenItReachesTheService(t *testing.T) {
	stub := &stubFactsSvc{}
	url := newFactsTestServer(t, stub)
	padding := strings.Repeat(" ", device_facts_entity.MaxReportBytes-len(factsReportBody))

	resp := doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", deviceBearer(device_entity.KindDesktop), factsReportBody+padding)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Len(t, stub.reports, 1)
}

// 服务层的拒绝（形状不合契约）原样透出，状态码与业务码都不改口。
func TestReportFacts_GivenTheServiceRejects_ThenItsErrorIsTheAnswer(t *testing.T) {
	stub := &stubFactsSvc{err: i18n.NewError(context.Background(), code.InvalidParameter)}
	url := newFactsTestServer(t, stub)

	resp := doRequest(t, http.MethodPost, url+syncwire.PathDeviceFacts, "", deviceBearer(device_entity.KindDesktop), factsReportBody)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, code.InvalidParameter, envelopeCode(t, resp))
}

// ---- GET /v1/devices/facts ----

func factsList() *syncwire.DeviceFactsList {
	return &syncwire.DeviceFactsList{Devices: []syncwire.DeviceFactsEntry{
		{
			DeviceID: 42, Fingerprint: "fp-desk", Name: "mac", Kind: device_entity.KindDesktop,
			DeviceFactsResponse: syncwire.DeviceFactsResponse{
				Reported: true, ReportedAt: 1700000001000,
				Report: &syncwire.DeviceFactsReport{CollectedAt: 1700000000000},
			},
		},
		{DeviceID: 43, Fingerprint: "fp-daemon", Name: "nuc", Kind: device_entity.KindAgentred},
	}}
}

// 桌面端（设备 access token）与控制台（浏览器会话）读的是同一份清单，账号取自凭据。
func TestListFacts_GivenADesktopBearerOrABrowserSession_ThenTheAccountsListIsReturned(t *testing.T) {
	stub := &stubFactsSvc{list: factsList()}
	url := newFactsTestServer(t, stub)

	resp := doRequest(t, http.MethodGet, url+syncwire.PathDeviceFactsList, "", deviceBearer(device_entity.KindDesktop), "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var env struct {
		Code int                      `json:"code"`
		Data syncwire.DeviceFactsList `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	assert.Equal(t, 0, env.Code)
	assert.Equal(t, *factsList(), env.Data)

	cookie, _ := newSessionCookie(t, 7)
	resp = doRequest(t, http.MethodGet, url+syncwire.PathDeviceFactsList, cookie.Value, "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	assert.Equal(t, []int64{7, 7}, stub.listed)
}

func TestListFacts_GivenNoCredential_ThenUnauthorized(t *testing.T) {
	stub := &stubFactsSvc{list: factsList()}
	url := newFactsTestServer(t, stub)

	resp := doRequest(t, http.MethodGet, url+syncwire.PathDeviceFactsList, "", "", "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, stub.listed)
}

// ---- GET /v1/devices/:id/facts ----

func TestFactsOf_GivenADesktopBearer_ThenThatDevicesLastReportIsReturned(t *testing.T) {
	stub := &stubFactsSvc{one: &syncwire.DeviceFactsResponse{Reported: true, ReportedAt: 5, Report: &syncwire.DeviceFactsReport{CollectedAt: 4}}}
	url := newFactsTestServer(t, stub)

	resp := doRequest(t, http.MethodGet, url+syncwire.PathDeviceFactsOf(43), "", deviceBearer(device_entity.KindDesktop), "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var env struct {
		Data syncwire.DeviceFactsResponse `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&env))
	assert.Equal(t, *stub.one, env.Data)
	assert.Equal(t, [][2]int64{{7, 43}}, stub.of)
}

// 不归调用方的设备由服务层判 404，这里原样透出。
func TestFactsOf_GivenTheServiceAnswersNotFound_ThenNotFound(t *testing.T) {
	stub := &stubFactsSvc{err: i18n.NewNotFoundError(context.Background(), code.DeviceNotFound)}
	url := newFactsTestServer(t, stub)

	cookie, _ := newSessionCookie(t, 7)
	resp := doRequest(t, http.MethodGet, url+syncwire.PathDeviceFactsOf(43), cookie.Value, "", "")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Equal(t, code.DeviceNotFound, envelopeCode(t, resp))
}
