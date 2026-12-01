package device_ctr_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/api"
	api_device "github.com/agentre-hub/agentre-server/internal/api/device"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
)

const testCookieName = "server_session"

// stubDeviceSvc 实现 device_svc.DeviceSvc，只覆盖本测试用到的端点。
type stubDeviceSvc struct {
	userDevices     []device_svc.DeviceView
	revoked         []int64
	authorizeInputs []device_svc.AuthorizeInput
	// listCalls 数设备列表被调了几次：列表每台机器都要读一遍在线态，归属判定不该走它。
	listCalls int
	// ownedCalls 记下每次归属判定问的是（哪个账号, 哪台设备）。
	ownedCalls []ownedCall
	// dbErr 顶替查库失败：两个读方法各按真实实现的出口把它交出去。
	dbErr error
	// renameCalls 记下每次改名的入参——端点必须把账号、设备、名字原样转发下去。
	renameCalls []renameCall
	// pending 非空时 Pending 返回它，否则保持 unimplemented。
	pending *device_svc.PendingInfo
	// mintCalls 记下每次代签 cli 子设备的入参——账号与调用设备必须取自令牌身份。
	mintCalls []device_svc.MintCLIChildInput
	mintErr   error
}

type ownedCall struct{ userID, deviceID int64 }

// renameCall 记下每次改名问的是（哪个账号, 哪台设备, 改成什么）。
type renameCall struct {
	userID, deviceID int64
	displayName      string
}

func (s *stubDeviceSvc) Authorize(_ context.Context, in device_svc.AuthorizeInput) (*device_svc.AuthorizeOutput, error) {
	s.authorizeInputs = append(s.authorizeInputs, in)
	return &device_svc.AuthorizeOutput{
		DeviceCode: "dc-1", UserCode: "A4F7Q2",
		VerificationURI: "https://example.test/device", Interval: 5, ExpiresIn: 600,
	}, nil
}
func (s *stubDeviceSvc) Pending(context.Context, string) (*device_svc.PendingInfo, error) {
	if s.pending != nil {
		return s.pending, nil
	}
	return nil, errors.New("unimplemented")
}
func (s *stubDeviceSvc) Approve(context.Context, string, int64) (string, error) {
	return "", errors.New("unimplemented")
}
func (s *stubDeviceSvc) Deny(context.Context, string) error { return errors.New("unimplemented") }
func (s *stubDeviceSvc) ExchangeToken(context.Context, string) (*device_svc.TokenOutput, error) {
	return nil, errors.New("unimplemented")
}
func (s *stubDeviceSvc) Refresh(context.Context, string) (*device_svc.TokenOutput, error) {
	return nil, errors.New("unimplemented")
}
func (s *stubDeviceSvc) Revoke(_ context.Context, deviceID int64) error {
	s.revoked = append(s.revoked, deviceID)
	return nil
}

// ListUserDevices 必须真的用上 callerDeviceID：这是「把自己标记出来」的唯一入口，
// 丢掉它的桩会让 controller 停止转发 device_id 也照样测绿。
//
// 与真实实现一样只列在用的设备（device_repo.ListByUser 按 status 过滤），查库失败
// 交出的是服务层包好的 DeviceListFailed。
func (s *stubDeviceSvc) ListUserDevices(ctx context.Context, _ int64, callerDeviceID int64) ([]device_svc.DeviceView, error) {
	s.listCalls++
	if s.dbErr != nil {
		return nil, i18n.NewInternalError(ctx, code.DeviceListFailed)
	}
	out := make([]device_svc.DeviceView, 0, len(s.userDevices))
	for _, v := range s.userDevices {
		if v.Status != 1 {
			continue
		}
		v.IsThisDevice = v.ID == callerDeviceID
		out = append(out, v)
	}
	return out, nil
}
func (s *stubDeviceSvc) ResolveBearer(context.Context, string) (*device_svc.Principal, error) {
	return nil, device_svc.ErrBearerInvalid
}

// OwnedDevice 按 userDevices 回答：清单里在用的那台就是本账号的；不在清单里（别的
// 账号）或已撤销，回与真实实现同一个出口 DeviceNotFound。查库失败原样交出 repo 的错。
func (s *stubDeviceSvc) OwnedDevice(ctx context.Context, userID, deviceID int64) (*device_entity.Device, error) {
	s.ownedCalls = append(s.ownedCalls, ownedCall{userID: userID, deviceID: deviceID})
	if s.dbErr != nil {
		return nil, s.dbErr
	}
	for _, v := range s.userDevices {
		if v.ID == deviceID && v.Status == 1 {
			return &device_entity.Device{
				ID: v.ID, UserID: userID, Name: v.Name, Kind: v.Kind, Platform: v.Platform,
				Version: v.Version, Fingerprint: v.Fingerprint, Status: v.Status,
			}, nil
		}
	}
	return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
}

// Rename 与真实实现同一批出口：名字太长回 InvalidParameter（400），归属不成立回
// DeviceNotFound（404），成功交回生效的显示名（空串回落到设备自报名）。
func (s *stubDeviceSvc) Rename(ctx context.Context, userID, deviceID int64, displayName string) (string, error) {
	s.renameCalls = append(s.renameCalls, renameCall{userID: userID, deviceID: deviceID, displayName: displayName})
	name := strings.TrimSpace(displayName)
	if len([]rune(name)) > device_entity.MaxDisplayNameRunes {
		return "", i18n.NewError(ctx, code.InvalidParameter)
	}
	for _, v := range s.userDevices {
		if v.ID == deviceID && v.Status == 1 {
			if name != "" {
				return name, nil
			}
			return v.Name, nil
		}
	}
	return "", i18n.NewNotFoundError(ctx, code.DeviceNotFound)
}

func (s *stubDeviceSvc) MintCLIChild(_ context.Context, in device_svc.MintCLIChildInput) (*device_svc.TokenOutput, error) {
	s.mintCalls = append(s.mintCalls, in)
	if s.mintErr != nil {
		return nil, s.mintErr
	}
	return &device_svc.TokenOutput{
		AccessToken: "child-access", RefreshToken: "child-refresh",
		ExpiresIn: 3600, RefreshExpiresIn: 7776000, DeviceID: 55,
	}, nil
}

var _ device_svc.DeviceSvc = (*stubDeviceSvc)(nil)

func newDeviceTestServer(t *testing.T, stub *stubDeviceSvc) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	device_svc.SetDefault(stub)
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default(), 86400)))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		// 限流额度必须显式给：零值等于「每分钟 0 次」，/v1/oauth/device/authorize
		// 上的 AuthorizePerIPLimit 会把每一个请求都挡成 429。
		Cfg:    &bootstrap.ServerConfig{RateLimit: bootstrap.RLConfig{AuthorizePerIPPerMin: 100}},
		Bearer: bearertest.Resolver{},
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}

// newSessionCookie 返回会话 cookie 及其配套的 CSRF token —— 浏览器 session 的
// 写操作必须同时出示两者（middleware.CSRF 的既有约定）。
func newSessionCookie(t *testing.T, userID int64) (*http.Cookie, string) {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), userID)
	require.NoError(t, err)
	return &http.Cookie{Name: testCookieName, Value: sid}, sess.CSRFToken
}

// doRequest 的可选第 6 个参数是 X-CSRF-Token 头；不传即不带该头。
func doRequest(t *testing.T, method, url, cookie, bearer, body string, csrf ...string) *http.Response {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	require.NoError(t, err)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: cookie})
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if len(csrf) > 0 && csrf[0] != "" {
		req.Header.Set("X-CSRF-Token", csrf[0])
	}
	// 这些用例在模拟控制台自己发的请求：真实浏览器给同源请求带这个头，加固层
	// （middleware.originOK）据此放行。专门测跨站拒绝的用例自己覆盖这个头。
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	testutils.SetSyncVersion(req)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// deviceListBody 喂给服务层桩，所以用的是服务层的 view 类型；响应那一侧仍然按
// api 的 DTO 解码（见各用例里的 Devices 字段）——分层之后测试也分两边站。
func deviceListBody() []device_svc.DeviceView {
	return []device_svc.DeviceView{
		{ID: 1, Name: "nuc-01", Kind: device_entity.KindAgentred, Platform: "linux", Version: "0.4.0", Status: 1},
		{ID: 2, Name: "laptop", Kind: device_entity.KindDesktop, Platform: "darwin", Version: "0.3.0", Status: 1},
	}
}

// pending 响应必须带上设备自报的主机名，确认屏据此写明「哪台机器」。
func TestPending_ReturnsName(t *testing.T) {
	stub := &stubDeviceSvc{pending: &device_svc.PendingInfo{
		DeviceKind: "agentred", Platform: "linux", Version: "0.4.0", ExpiresIn: 300, Name: "nuc-01",
	}}
	server := newDeviceTestServer(t, stub)

	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodGet, server.URL+"/v1/oauth/device/pending?user_code=A4F-7Q2", cookie.Value, "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var body struct {
		Data struct {
			Name       string `json:"name"`
			DeviceKind string `json:"device_kind"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	require.Equal(t, "nuc-01", body.Data.Name)
	require.Equal(t, "agentred", body.Data.DeviceKind)
}

// 浏览器 session 登录的 web 端必须能列出账号下的设备。
func TestListDevices_WorksForBrowserSession(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodGet, server.URL+"/v1/devices", cookie.Value, "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Devices []api_device.ListDevicesItem `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.Equal(t, 0, envelope.Code)
	require.Len(t, envelope.Data.Devices, 2)
	require.Equal(t, "nuc-01", envelope.Data.Devices[0].Name)
}

// 浏览器 session 可以撤销自己账号下的一台设备。
func TestRevoke_WorksForBrowserSession_OwnedDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		cookie.Value, "", `{"device_id":1}`, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []int64{1}, stub.revoked)
}

// 浏览器 session 不能撤销不属于自己账号的设备。
func TestRevoke_ForBrowserSession_RejectsForeignDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		cookie.Value, "", `{"device_id":99}`, csrf)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, stub.revoked)
}

// 设备管理页把 /v1/oauth/token/revoke 变成了第一个「带 cookie 就能调」的写端点。
// 浏览器 session 的写操作一律要过 CSRF（router.go 的 SessionAuth()+CSRF() 组:
// logout / approve / deny 都是如此），撤销设备不能是例外 —— 否则任意站点都能
// 用用户挂着的会话把他的设备踢下线。
func TestRevoke_ForBrowserSession_RejectsMissingCSRFToken(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		cookie.Value, "", `{"device_id":1}`)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, stub.revoked)
}

// 加固：CSRF token 之外的第二道判据。出示了合法 token，但请求是跨站发起的
// （Sec-Fetch-Site: cross-site）——这正是 CSRF token 单独防不住的那类请求：
// 一个恶意站点即便通过某种方式拿到了 token，浏览器上报的发起方仍然是它自己。
func TestRevoke_ForBrowserSession_RejectsCrossSiteOrigin(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		strings.NewReader(`{"device_id":1}`))
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: cookie.Value})
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, stub.revoked)
}

// 设备 JWT 调用方仍然只能撤销自己（既有行为不变）。
func TestRevoke_DeviceJWT_StillSelfOnly(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 1, Kind: device_entity.KindAgentred})

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		"", token, `{"device_id":1}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, []int64{1}, stub.revoked)

	stub.revoked = nil
	resp = doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		"", token, `{"device_id":2}`)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	require.Empty(t, stub.revoked)
}

// 设备 JWT 仍然能列出设备，并把自己标记出来。
func TestListDevices_DeviceJWT_StillWorks(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindDesktop})

	resp := doRequest(t, http.MethodGet, server.URL+"/v1/devices", "", token, "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var envelope struct {
		Data struct {
			Devices []api_device.ListDevicesItem `json:"devices"`
		} `json:"data"`
	}
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Len(t, envelope.Data.Devices, 2)
	// 调用方的 DID=2 —— 只有第二行是「本设备」，controller 必须把 device_id 转发下去。
	assert.False(t, envelope.Data.Devices[0].IsThisDevice)
	assert.True(t, envelope.Data.Devices[1].IsThisDevice)
}

// 吊销列表端点已删除：撤销改由 server 逐请求按库里的设备状态判定，没有要分发给 daemon
// 的 jti 了。带着有效的设备令牌请求它，得到的必须是「没有这条路由」，而不是任何一份列表。
func TestRevocationsEndpointIsGone(t *testing.T) {
	server := newDeviceTestServer(t, &stubDeviceSvc{})
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindAgentred})

	resp := doRequest(t, http.MethodGet, server.URL+"/v1/devices/revocations", "", token, "")

	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// TestAuthorize_PassesEveryInputField 锁住「请求体的每一格都真的接到了 service」。
//
// 整体比较而不是逐字段挑：AuthorizeInput 将来多出一个字段时，这里会直接失败并把
// 多出来的值摆出来，而不是默默放过一个没接上的入参。
func TestAuthorize_PassesEveryInputField(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)

	body := `{"device_kind":"desktop","fingerprint":"fp-desktop-client","platform":"darwin/arm64",` +
		`"version":"v0.4.1","name":"studio"}`
	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/device/authorize", "", "", body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var envelope struct {
		Data api_device.DeviceAuthorizeResponse `json:"data"`
	}
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &envelope))
	assert.Equal(t, "dc-1", envelope.Data.DeviceCode)

	require.Len(t, stub.authorizeInputs, 1)
	assert.Equal(t, device_svc.AuthorizeInput{
		DeviceKind:  "desktop",
		Fingerprint: "fp-desktop-client",
		Platform:    "darwin/arm64",
		Version:     "v0.4.1",
		Name:        "studio",
	}, stub.authorizeInputs[0])
}

// 设备自报的显示名（通常是主机名）必须一路传到 service：设备流没有别的途径拿到
// 它，缺了这一段，设备列表里每台机器都只能叫指纹缩写。
func TestAuthorize_PassesReportedName(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)

	body := `{"device_kind":"agentred","fingerprint":"fp-named-client","platform":"linux/amd64",` +
		`"version":"v0.5.0","name":"coding"}`
	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/device/authorize", "", "", body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.authorizeInputs, 1)
	assert.Equal(t, "coding", stub.authorizeInputs[0].Name)
}

// 取不到主机名的客户端不带 name（agentred 在 hostname 失败时就是这样），授权照常
// 成立：名字回退到指纹缩写，由 service 决定。
func TestAuthorize_NameIsOptional(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)

	body := `{"device_kind":"agentred","fingerprint":"fp-unnamed-client","platform":"linux/amd64","version":"v0.5.0"}`
	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/device/authorize", "", "", body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.authorizeInputs, 1)
	assert.Empty(t, stub.authorizeInputs[0].Name)
}

// nightly 构建会在语义版本后附带提交与构建元数据，长度可能超过 32 个字符。
// version 只是展示信息，且存储列可容纳 64 个字符，授权入口不能提前拒绝它。
func TestAuthorize_AcceptsLongNightlyVersion(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)
	version := "v0.4.1-nightly.20260814+abcdef1234567890"

	body := `{"device_kind":"agentred","fingerprint":"fp-nightly-client","platform":"linux/amd64",` +
		`"version":"` + version + `"}`
	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/device/authorize", "", "", body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.authorizeInputs, 1)
	assert.Equal(t, version, stub.authorizeInputs[0].Version)
}

// ── 控制台的一键升级（规格 2026-09-03「控制台呈现与 latest 来源」）─────────────

// stubUpgrader 顶替 mirror_svc 那一侧：控制器这一层只证明「点名的是哪台机器、
// force 有没有原样过去、daemon 说了什么就原样回什么」。
type stubUpgrader struct {
	calls  []stubUpgradeCall
	result mirror_svc.UpgradeResult
	err    error
}

type stubUpgradeCall struct {
	userID      int64
	fingerprint string
	force       bool
}

func (s *stubUpgrader) UpgradeMachine(
	_ context.Context, userID int64, fingerprint string, force bool,
) (mirror_svc.UpgradeResult, error) {
	s.calls = append(s.calls, stubUpgradeCall{userID: userID, fingerprint: fingerprint, force: force})
	return s.result, s.err
}

func newUpgradeTestServer(
	t *testing.T, stub *stubDeviceSvc, upgrader *stubUpgrader,
) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	device_svc.SetDefault(stub)
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default(), 86400)))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Cfg:             &bootstrap.ServerConfig{RateLimit: bootstrap.RLConfig{AuthorizePerIPPerMin: 100}},
		Bearer:          bearertest.Resolver{},
		MachineUpgrader: upgrader,
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}

func upgradeDeviceList() []device_svc.DeviceView {
	return []device_svc.DeviceView{
		{
			ID: 1, Name: "nuc-01", Kind: device_entity.KindAgentred, Platform: "linux",
			Version: "0.5.2", Fingerprint: "fp-nuc-01", Status: 1,
		},
		{
			ID: 2, Name: "laptop", Kind: device_entity.KindDesktop, Platform: "darwin",
			Version: "0.6.0", Fingerprint: "fp-laptop", Status: 1,
		},
	}
}

func decodeUpgrade(t *testing.T, resp *http.Response) api_device.DeviceUpgradeResponse {
	t.Helper()
	var envelope struct {
		Code int                              `json:"code"`
		Data api_device.DeviceUpgradeResponse `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.Equal(t, 0, envelope.Code)
	return envelope.Data
}

// Given 控制台点了一台自己账号下的 agentred 的「升级 agentred」；
// Then 调用点名的是那台机器的指纹、不带 force，daemon 的受理结果原样交回浏览器。
func TestDeviceUpgrade_ForwardsToTheNamedMachine(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{result: mirror_svc.UpgradeResult{Accepted: true, TargetVersion: "0.6.0"}}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	body := decodeUpgrade(t, resp)
	assert.True(t, body.Accepted)
	assert.Equal(t, "0.6.0", body.TargetVersion)
	require.Len(t, upgrader.calls, 1)
	assert.Equal(t, stubUpgradeCall{userID: 7, fingerprint: "fp-nuc-01", force: false}, upgrader.calls[0])
}

// Given 那台 agentred 跑着协议不同的发行版、握手被它拒了；Then 答 409 + 专用错误码（不是
// 无日志的 500），并记一条 Warn：用户要做的是去那台机器上自己升级。
func TestDeviceUpgrade_GivenProtocolMismatch_ThenConflictWithDedicatedCodeAndWarnLog(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{err: fmt.Errorf("dial: %w", mirror_svc.ErrProtocolVersionMismatch)}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)
	logs := testutils.Logs(t)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	var body struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, code.DeviceIncompatibleRelease, body.Code)

	entries := logs.FilterMessage("device_ctr.Upgrade: device runs an incompatible release").All()
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.WarnLevel, entries[0].Level)
	assert.EqualValues(t, 7, entries[0].ContextMap()["userId"])
	assert.EqualValues(t, 1, entries[0].ContextMap()["deviceId"])
}

// Given 升级调用出了没预料到的错误；Then 仍是 500，但这次落一条 Error 日志。
func TestDeviceUpgrade_GivenUnexpectedFailure_ThenInternalErrorIsLogged(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{err: errors.New("boom")}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)
	logs := testutils.Logs(t)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)
	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)

	entries := logs.FilterMessage("device_ctr.Upgrade: upgrade failed").All()
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.ErrorLevel, entries[0].Level)
	assert.Contains(t, entries[0].ContextMap()["error"], "boom")
}

// Given 那台机器上还有对话在跑；Then 拒绝原因与 daemon 那句人话逐字回到浏览器
// ——界面照抄它，不另编一套措辞（决策 22）。
func TestDeviceUpgrade_RelaysTheDaemonRefusalVerbatim(t *testing.T) {
	const daemonWording = "this machine has 2 running conversation(s); upgrading would interrupt them"
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{result: mirror_svc.UpgradeResult{
		RejectReason: mirror_svc.UpgradeRejectActiveTurns, Message: daemonWording, ActiveTurns: 2,
	}}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	body := decodeUpgrade(t, resp)
	assert.False(t, body.Accepted)
	assert.Equal(t, "active_turns", body.RejectReason)
	assert.Equal(t, daemonWording, body.Message)
	assert.Equal(t, int32(2), body.ActiveTurns)
}

// Given 用户在二次确认里点了「仍然升级」；Then force 原样过到 service 那一侧
// ——它是请求里的显式位，控制器不得自己补上，也不得吞掉。
func TestDeviceUpgrade_PassesForceThrough(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{result: mirror_svc.UpgradeResult{Accepted: true}}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1,"force":true}`, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, upgrader.calls, 1)
	assert.True(t, upgrader.calls[0].force)
}

// 不属于本账号的设备升不了：升级借的是那台机器上的已鉴权连接，越过归属判定等于
// 拿别人的连接跑一次重启。
func TestDeviceUpgrade_RejectsForeignDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":99}`, csrf)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Empty(t, upgrader.calls)
}

// 桌面端不是 agentred：这条端点只升 agentred，别的种类一次调用都不发。
func TestDeviceUpgrade_RejectsNonAgentredDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":2}`, csrf)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Empty(t, upgrader.calls)
}

// 那台机器此刻联系不上：如实报「离线」（409），不折成一次「被拒绝的升级」——
// 用户该做的事不一样（等它回来 vs. 换命令行）。
func TestDeviceUpgrade_ReportsOfflineMachine(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{err: mirror_svc.ErrMachineOffline}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

// 浏览器 session 的写操作一律要过 CSRF：这条端点会重启用户的机器，不能是例外。
func TestDeviceUpgrade_RejectsMissingCSRFToken(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: upgradeDeviceList()}
	upgrader := &stubUpgrader{}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`)
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Empty(t, upgrader.calls)
}

// ── 撤销 / 升级的归属判定（要求 11，决策 10）────────────────────────────────
//
// 判定一台设备归不归调用方，只需要按 id 取那一行；设备列表每台机器都要读一遍在线态，
// 拿它来找一台设备是白读。非本账号、已撤销的设备仍回与从前逐字节相同的 403。

// forbiddenBody 是归属判定失败时的响应体（code.Forbidden，默认语言），逐字节钉住。
const forbiddenBody = `{"code":30005,"msg":"无权访问"}`

// ownershipDeviceList 在升级用例那份清单之外，再放一台本账号已撤销的 agentred。
func ownershipDeviceList() []device_svc.DeviceView {
	return append(upgradeDeviceList(), device_svc.DeviceView{
		ID: 3, Name: "old-nuc", Kind: device_entity.KindAgentred, Platform: "linux",
		Version: "0.5.0", Fingerprint: "fp-old-nuc", Status: 0,
	})
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(raw)
}

func decodeErrorCode(t *testing.T, resp *http.Response) int {
	t.Helper()
	var envelope struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	return envelope.Code
}

// Given 浏览器会话撤销自己账号下的一台设备；Then 撤销成功，归属按（账号, 设备 id）判定一次，
// 设备列表一次也不读。
func TestRevoke_ForBrowserSession_ChecksOwnershipWithoutListingDevices(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: ownershipDeviceList()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		cookie.Value, "", `{"device_id":1}`, csrf)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, []int64{1}, stub.revoked)
	assert.Zero(t, stub.listCalls, "revoke must not read the device list")
	assert.Equal(t, []ownedCall{{userID: 7, deviceID: 1}}, stub.ownedCalls)
}

// Given 目标是别的账号的设备，或本账号已撤销的设备；Then 403，响应体与从前逐字节相同，
// 什么都不撤。
func TestRevoke_ForBrowserSession_ForeignOrRevokedDeviceIsForbiddenAsBefore(t *testing.T) {
	for name, deviceID := range map[string]string{"foreign": "99", "revoked": "3"} {
		t.Run(name, func(t *testing.T) {
			stub := &stubDeviceSvc{userDevices: ownershipDeviceList()}
			server := newDeviceTestServer(t, stub)
			cookie, csrf := newSessionCookie(t, 7)

			resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
				cookie.Value, "", `{"device_id":`+deviceID+`}`, csrf)

			require.Equal(t, http.StatusForbidden, resp.StatusCode)
			assert.Equal(t, forbiddenBody, readBody(t, resp))
			assert.Empty(t, stub.revoked)
		})
	}
}

// Given 判定归属时查库失败；Then 与从前一样回 500 + DeviceListFailed，什么都不撤。
func TestRevoke_ForBrowserSession_OwnershipLookupFailureAnswersAsBefore(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: ownershipDeviceList(), dbErr: errors.New("db down")}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/oauth/token/revoke",
		cookie.Value, "", `{"device_id":1}`, csrf)

	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	assert.Equal(t, code.DeviceListFailed, decodeErrorCode(t, resp))
	assert.Empty(t, stub.revoked)
}

// Given 控制台升级自己账号下的一台 agentred；Then 调用送到那台机器的指纹，归属按
// （账号, 设备 id）判定一次，设备列表一次也不读。
func TestDeviceUpgrade_ChecksOwnershipWithoutListingDevices(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: ownershipDeviceList()}
	upgrader := &stubUpgrader{result: mirror_svc.UpgradeResult{Accepted: true}}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, upgrader.calls, 1)
	assert.Equal(t, stubUpgradeCall{userID: 7, fingerprint: "fp-nuc-01"}, upgrader.calls[0])
	assert.Zero(t, stub.listCalls, "upgrade must not read the device list")
	assert.Equal(t, []ownedCall{{userID: 7, deviceID: 1}}, stub.ownedCalls)
}

// Given 目标是别的账号的设备、本账号已撤销的设备，或者不是 agentred；Then 403，响应体与
// 从前逐字节相同，一次升级调用都不发。
func TestDeviceUpgrade_ForeignRevokedOrNonAgentredDeviceIsForbiddenAsBefore(t *testing.T) {
	for name, deviceID := range map[string]string{"foreign": "99", "revoked": "3", "desktop": "2"} {
		t.Run(name, func(t *testing.T) {
			stub := &stubDeviceSvc{userDevices: ownershipDeviceList()}
			upgrader := &stubUpgrader{}
			server := newUpgradeTestServer(t, stub, upgrader)
			cookie, csrf := newSessionCookie(t, 7)

			resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
				cookie.Value, "", `{"device_id":`+deviceID+`}`, csrf)

			require.Equal(t, http.StatusForbidden, resp.StatusCode)
			assert.Equal(t, forbiddenBody, readBody(t, resp))
			assert.Empty(t, upgrader.calls)
		})
	}
}

// Given 判定归属时查库失败；Then 与从前一样回 500 + DeviceListFailed，一次升级调用都不发。
func TestDeviceUpgrade_OwnershipLookupFailureAnswersAsBefore(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: ownershipDeviceList(), dbErr: errors.New("db down")}
	upgrader := &stubUpgrader{}
	server := newUpgradeTestServer(t, stub, upgrader)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPost, server.URL+"/v1/devices/upgrade",
		cookie.Value, "", `{"device_id":1}`, csrf)

	require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	assert.Equal(t, code.DeviceListFailed, decodeErrorCode(t, resp))
	assert.Empty(t, upgrader.calls)
}

// renameBody 解出改名端点的应答：生效的显示名。
func renameBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.Equal(t, 0, envelope.Code)
	return envelope.Data.DisplayName
}

// 账号级备注名：浏览器会话可以给自己账号下的设备改名。
//
// 同一台 Mac 上的三个 checkout 在设备页上是三行同名设备，除了「darwin/arm64 · dev ·
// N 分钟前」没有任何可区分信息；要撤销其中一台时用户根本不知道该点哪一个。改名必须
// 落在服务端，桌面端那份只写本地表的重命名控制台和别的桌面端都看不见。
func TestRename_WorksForBrowserSession_OwnedDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1",
		cookie.Value, "", `{"display_name":"办公室那台"}`, csrf)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "办公室那台", renameBody(t, resp))
	assert.Equal(t, []renameCall{{userID: 7, deviceID: 1, displayName: "办公室那台"}}, stub.renameCalls,
		"账号、设备、名字三样都必须原样转发给服务层")
}

// 清空备注名：生效的显示名回落到设备自报名。
func TestRename_ClearingFallsBackToTheReportedName(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1",
		cookie.Value, "", `{"display_name":""}`, csrf)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "nuc-01", renameBody(t, resp), "清空不是拒绝，而是回落到设备自报名")
}

// 不属于本账号的设备改不了。
func TestRename_ForBrowserSession_RejectsForeignDevice(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/99",
		cookie.Value, "", `{"display_name":"别人的"}`, csrf)

	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Equal(t, code.DeviceNotFound, decodeErrorCode(t, resp))
}

// 改名是写操作：浏览器会话这一分支必须过 CSRF，否则任意站点都能借用户挂着的会话
// 把他账号里的设备名改成任意字符串。
func TestRename_ForBrowserSession_RejectsMissingCSRFToken(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1",
		cookie.Value, "", `{"display_name":"办公室那台"}`)

	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Empty(t, stub.renameCalls, "没过 CSRF 就一个字都不该写")
}

// 没有凭据一律进不来。
func TestRename_RejectsAnonymousCaller(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1", "", "", `{"display_name":"x"}`)

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, stub.renameCalls)
}

// 超长的名字回 400 InvalidParameter（判定在服务层，controller 原样交出去）。
func TestRename_RejectsAnOverlongName(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)
	long := strings.Repeat("名", device_entity.MaxDisplayNameRunes+1)

	body, err := json.Marshal(map[string]string{"display_name": long})
	require.NoError(t, err)
	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1", cookie.Value, "", string(body), csrf)

	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Equal(t, code.InvalidParameter, decodeErrorCode(t, resp))
}

// 设备 JWT 也能改名，而且能改本账号下**别的**设备：桌面端的设备清单就是账号清单，
// 「给那台 agentred 起个名」是它要做的事。这与撤销不同——撤销的是凭据，设备 JWT
// 只许撤自己；备注名只是个标签，范围与它读得到的清单一致。
func TestRename_DeviceJWT_CanRenameAnotherDeviceInItsOwnAccount(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindDesktop})

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1", "", token, `{"display_name":"机房那台"}`)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "机房那台", renameBody(t, resp))
	assert.Equal(t, []renameCall{{userID: 7, deviceID: 1, displayName: "机房那台"}}, stub.renameCalls)
}

// 设备列表必须把账号级备注名带出去，控制台与桌面端才都看得见——这就是「账号级」的
// 全部意思。自报名同时保留：改名界面拿它当占位符，清空之后也回落到它。
func TestListDevices_CarriesTheAccountLevelDisplayName(t *testing.T) {
	devices := deviceListBody()
	devices[0].DisplayName = "办公室那台"
	stub := &stubDeviceSvc{userDevices: devices}
	server := newDeviceTestServer(t, stub)
	cookie, _ := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodGet, server.URL+"/v1/devices", cookie.Value, "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var envelope struct {
		Data struct {
			Devices []struct {
				Name        string `json:"name"`
				DisplayName string `json:"display_name"`
			} `json:"devices"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.Len(t, envelope.Data.Devices, 2)
	assert.Equal(t, "办公室那台", envelope.Data.Devices[0].DisplayName)
	assert.Equal(t, "nuc-01", envelope.Data.Devices[0].Name, "自报名不被备注名顶掉")
	assert.Equal(t, "", envelope.Data.Devices[1].DisplayName, "没设过就是空串，消费端据此回落到 name")
}

// 请求体里**没有** display_name 不是「清空」：一个漏了字段、或者 body 整个丢了的请求，
// 不该把用户设的备注名悄悄抹掉。清空必须显式写成 "display_name": ""。
func TestRename_RejectsARequestThatOmitsTheField(t *testing.T) {
	stub := &stubDeviceSvc{userDevices: deviceListBody()}
	server := newDeviceTestServer(t, stub)
	cookie, csrf := newSessionCookie(t, 7)

	resp := doRequest(t, http.MethodPatch, server.URL+"/v1/devices/1", cookie.Value, "", `{}`, csrf)

	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, stub.renameCalls, "字段都没给，一个字都不该写")
}

// ---- 桌面代签 cli 子设备：POST /v1/devices/cli-children ----

const cliChildrenURL = "/v1/devices/cli-children"

func TestMintCLIChild_DesktopBearerGetsATokenPairShapedLikeTheDeviceFlow(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 10, Kind: device_entity.KindDesktop})

	resp := doRequest(t, http.MethodPost, server.URL+cliChildrenURL, "", token,
		`{"fingerprint":"sha256:child-fingerprint","name":"agrctl on mac"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var envelope struct {
		Data api_device.CLIChildDeviceResponse `json:"data"`
	}
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &envelope))
	assert.Equal(t, api_device.CLIChildDeviceResponse{
		AccessToken: "child-access", TokenType: "Bearer", ExpiresIn: 3600,
		RefreshToken: "child-refresh", RefreshExpiresIn: 7776000, DeviceID: 55,
	}, envelope.Data)
	// 账号与调用设备取自令牌解析出的身份，不接受参数里的身份。
	require.Equal(t, []device_svc.MintCLIChildInput{
		{UserID: 7, CallerDeviceID: 10, Fingerprint: "sha256:child-fingerprint", Name: "agrctl on mac"},
	}, stub.mintCalls)
}

func TestMintCLIChild_EverythingButADesktopDeviceBearerIsRefusedBeforeTheService(t *testing.T) {
	cases := map[string]device_svc.Principal{
		"cli device":     {AccountID: 7, DeviceID: 10, Kind: device_entity.KindCLI},
		"personal token": {AccountID: 7, Kind: device_svc.KindPersonalToken, Scopes: []string{"read", "chat", "devices:write"}},
	}
	for name, principal := range cases {
		t.Run(name, func(t *testing.T) {
			stub := &stubDeviceSvc{}
			server := newDeviceTestServer(t, stub)

			resp := doRequest(t, http.MethodPost, server.URL+cliChildrenURL, "", bearertest.Issue(principal),
				`{"fingerprint":"sha256:child-fingerprint","name":"x"}`)

			require.Equal(t, http.StatusForbidden, resp.StatusCode)
			require.Empty(t, stub.mintCalls)
		})
	}
}

func TestMintCLIChild_NoCredentialIsUnauthorizedNotMissing(t *testing.T) {
	server := newDeviceTestServer(t, &stubDeviceSvc{})

	resp := doRequest(t, http.MethodPost, server.URL+cliChildrenURL, "", "",
		`{"fingerprint":"sha256:child-fingerprint","name":"x"}`)

	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

func TestMintCLIChild_ServiceRefusalKeepsItsStatus(t *testing.T) {
	stub := &stubDeviceSvc{mintErr: i18n.NewForbiddenError(context.Background(), code.Forbidden)}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 10, Kind: device_entity.KindAgentred})

	resp := doRequest(t, http.MethodPost, server.URL+cliChildrenURL, "", token,
		`{"fingerprint":"sha256:child-fingerprint","name":"x"}`)

	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestMintCLIChild_RejectsAMissingOrShortFingerprint(t *testing.T) {
	stub := &stubDeviceSvc{}
	server := newDeviceTestServer(t, stub)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 10, Kind: device_entity.KindDesktop})

	for _, body := range []string{`{"name":"x"}`, `{"fingerprint":"short","name":"x"}`} {
		resp := doRequest(t, http.MethodPost, server.URL+cliChildrenURL, "", token, body)
		require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	}
	require.Empty(t, stub.mintCalls)
}
