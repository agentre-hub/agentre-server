package portforward_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/alicebob/miniredis/v2"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/crypto/bcrypt"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/portforward_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo/mock_app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo/mock_portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	sharePrefixA = "s-abcdefghijklmnopqrst"
	sharePrefixB = "s-234567abcdefghijklmn"
)

type shareSeenReq struct {
	requestURI    string
	method        string
	cookie        []string
	authorization string
	agentreHdrs   map[string][]string
	upgrade       string
}

type shareRecordingApp struct {
	mu   sync.Mutex
	reqs []shareSeenReq
	fn   func(w http.ResponseWriter, r *http.Request)
}

func (a *shareRecordingApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hdrs := map[string][]string{}
	for k, v := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-agentre-") {
			hdrs[k] = append([]string(nil), v...)
		}
	}
	a.mu.Lock()
	a.reqs = append(a.reqs, shareSeenReq{
		requestURI:    r.URL.RequestURI(),
		method:        r.Method,
		cookie:        append([]string(nil), r.Header.Values("Cookie")...),
		authorization: r.Header.Get("Authorization"),
		agentreHdrs:   hdrs,
		upgrade:       r.Header.Get("Upgrade"),
	})
	fn := a.fn
	a.mu.Unlock()
	if fn != nil {
		fn(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, "<div>program ok</div>")
}

func (a *shareRecordingApp) requests() []shareSeenReq {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]shareSeenReq(nil), a.reqs...)
}

type stubAccountGate struct{ err error }

func (g stubAccountGate) Check(context.Context, int64) error { return g.err }

type shareHarness struct {
	engine    *gin.Engine
	mini      *miniredis.Miniredis
	shares    *mock_app_share_repo.MockAppShareRepo
	devices   *mock_device_repo.MockDeviceRepo
	syncObjs  *mock_sync_repo.MockSyncObjectRepo
	forwarder *stubForwarder
	presence  *stubPresence
	app       *shareRecordingApp
	svc       *app_share_svc.Shares
	// apps 是设备最后一次上报的应用。
	apps  []syncwire.DeviceApp
	https bool
}

func newShareHarness(t *testing.T, https bool, rateLimit int64) *shareHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	mini := testutils.Redis(t)
	store := session.New(redis.Default())
	authSvc := auth_svc.New(redis.Default(), store)
	authSvc.SetSecureCookies(https)
	auth_svc.SetDefault(authSvc)
	device_svc.SetDefault(device_svc.New(device_svc.Config{}))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	t.Cleanup(func() { device_repo.RegisterDevice(nil) })

	syncObjs := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(syncObjs)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(nil) })

	facts := mock_device_facts_repo.NewMockDeviceFactsRepo(ctrl)
	device_facts_repo.RegisterDeviceFacts(facts)
	t.Cleanup(func() { device_facts_repo.RegisterDeviceFacts(nil) })

	shareRepo := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	app_share_repo.RegisterShare(shareRepo)
	t.Cleanup(func() { app_share_repo.RegisterShare(nil) })

	linkRepo := mock_portforward_link_repo.NewMockPortForwardLinkRepo(ctrl)

	publicURL := "http://console.test:8443"
	if https {
		publicURL = "https://console.test"
	}
	prevSettings := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prevSettings) })
	settings := prevSettings
	settings.PortForwardDomain = baseDomain
	runtimesettings.Set(settings)

	prevGate := user_svc.Gate()
	user_svc.SetGate(nil)
	t.Cleanup(func() { user_svc.SetGate(prevGate) })

	svc := app_share_svc.New(app_share_svc.Config{
		PublicURL:               publicURL,
		PerShareClientRateLimit: rateLimit,
		PerShareRateLimit:       rateLimit * 2,
	}, shareRepo, redis.Default())

	app := &shareRecordingApp{}
	h := &shareHarness{
		mini:      mini,
		shares:    shareRepo,
		devices:   devices,
		syncObjs:  syncObjs,
		forwarder: &stubForwarder{handler: app},
		presence:  &stubPresence{online: true},
		app:       app,
		svc:       svc,
		https:     https,
		apps: []syncwire.DeviceApp{
			{ID: "status-app", Kind: syncwire.AppKindProgram, Shareable: true},
			{ID: "cookie-app", Kind: syncwire.AppKindProgram, Shareable: true},
			{ID: "app-1", Kind: syncwire.AppKindProgram, Shareable: true},
		},
	}
	facts.EXPECT().FindByDevice(gomock.Any(), deviceID).DoAndReturn(
		func(context.Context, int64) (*device_facts_entity.DeviceFacts, error) {
			raw, err := json.Marshal(syncwire.DeviceFactsReport{Apps: h.apps})
			return &device_facts_entity.DeviceFacts{DeviceID: deviceID, Report: string(raw)}, err
		}).AnyTimes()
	deps := &api.RouterDeps{
		Cfg: &bootstrap.ServerConfig{
			PublicURL:       publicURL,
			InsecureCookies: !https,
		},
		Relay:       h.presence,
		Redis:       redis.Default(),
		Bearer:      bearertest.Resolver{},
		PortForward: h.forwarder,
		PortForwardPrefixes: portforward_svc.NewLinks(
			portforward_svc.LinkConfig{PublicURL: publicURL}, linkRepo),
		PortForwardAuth: portforward_svc.NewForwardAuth(redis.Default(), store),
		AppShares:       svc,
		PublicShares:    svc,
	}
	h.engine = newEngine(t, deps)
	return h
}

func (h *shareHarness) do(req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.engine.ServeHTTP(rec, req)
	return rec
}

func navRequest(host, path string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
	req.Host = host
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Accept", "text/html")
	return req
}

func TestShare_WebKind_AnonymousStrictCSPAndSessionOpenCount(t *testing.T) {
	h := newShareHarness(t, true, 120)
	share := &app_share_entity.AppShare{
		ID: 10, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "web-sync-1",
		Prefix: sharePrefixA, Status: app_share_entity.StatusOn, Title: "Calc",
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(share, nil).AnyTimes()
	h.syncObjs.EXPECT().Find(gomock.Any(), userID, "web-sync-1").Return(nil, nil).AnyTimes()
	h.shares.EXPECT().FindContent(gomock.Any(), int64(10)).Return(&app_share_entity.AppShareContent{
		ShareID: 10, UserID: userID, HTML: "<!doctype html><h1>Hello Web</h1>",
	}, nil).AnyTimes()

	// 只应在第一次顶层导航计一次数；带 seen cookie 刷新或非导航请求不重复计数。
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(10)).Return(nil).Times(1)

	host := sharePrefixA + "." + baseDomain
	rec := h.do(navRequest(host, "/"))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Hello Web")
	assert.Contains(t, rec.Body.String(), `Object.defineProperty(window,"ui"`)
	csp := rec.Header().Get("Content-Security-Policy")
	assert.Contains(t, csp, "sandbox allow-scripts allow-forms allow-popups")
	assert.NotContains(t, csp, "allow-same-origin")
	assert.NotContains(t, csp, "allow-popups-to-escape-sandbox")
	assert.Contains(t, csp, "connect-src 'none'")
	assert.Contains(t, csp, "form-action 'none'")
	assert.Contains(t, csp, "frame-ancestors 'self'")
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "no-referrer", rec.Header().Get("Referrer-Policy"))
	assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	// 不设账号或转发 cookie，只设分享计数 cookie
	var seenCookie *http.Cookie
	for _, ck := range rec.Result().Cookies() {
		assert.NotContains(t, ck.Name, "server_session")
		assert.NotContains(t, ck.Name, "agentre_fw")
		if ck.Name == session.ShareSeenCookieName(true) {
			seenCookie = ck
		}
	}
	require.NotNil(t, seenCookie)
	assert.True(t, seenCookie.HttpOnly)
	assert.True(t, seenCookie.Secure)

	// 带 seen cookie 刷新不再计数
	req2 := navRequest(host, "/")
	req2.AddCookie(seenCookie)
	rec2 := h.do(req2)
	require.Equal(t, http.StatusOK, rec2.Code)

	// 非顶层导航（fetch）也不计数
	req3 := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
	req3.Host = host
	req3.Header.Set("Sec-Fetch-Mode", "cors")
	rec3 := h.do(req3)
	require.Equal(t, http.StatusOK, rec3.Code)
}

func TestShare_ProgramKind_StripsCredentialsForwardsVisitorHeaderAndWebSocket(t *testing.T) {
	h := newShareHarness(t, true, 120)
	share := &app_share_entity.AppShare{
		ID: 20, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "status-app",
		DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(share, nil).AnyTimes()
	h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
		ID: deviceID, UserID: userID, Fingerprint: fingerprint, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(20)).Return(nil).Times(1)

	host := sharePrefixA + "." + baseDomain
	req := navRequest(host, "/dashboard?tab=1")
	req.Header.Set("Authorization", "Bearer stolen")
	req.Header.Set("X-Agentre-Visitor", "0")
	req.Header.Set("X-Agentre-Fake-Admin", "true")
	req.Header.Set("Cookie", "__Host-agentre_share=tok; __Host-agentre_share_seen=old; __Host-agentre_fw=fw; __Host-server_session=sid; app_theme=dark")

	rec := h.do(req)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))

	calls, released := h.forwarder.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, acquireCall{userID: userID, fingerprint: fingerprint, mappingID: mappingID}, calls[0])
	assert.Equal(t, 1, released)

	reqs := h.app.requests()
	require.Len(t, reqs, 1)
	assert.Equal(t, "/dashboard?tab=1", reqs[0].requestURI)
	assert.Empty(t, reqs[0].authorization)
	assert.Equal(t, []string{"app_theme=dark"}, reqs[0].cookie)
	assert.Equal(t, map[string][]string{"X-Agentre-Visitor": {"1"}}, reqs[0].agentreHdrs)

	// 子资源与 WebSocket 升级均不增加 open_count，但都带 X-Agentre-Visitor: 1
	wsReq := httptest.NewRequest(http.MethodGet, "https://"+host+"/ws", nil)
	wsReq.Host = host
	wsReq.Header.Set("Connection", "Upgrade")
	wsReq.Header.Set("Upgrade", "websocket")
	wsReq.Header.Set("X-Agentre-Visitor", "false")
	recWS := h.do(wsReq)
	require.Equal(t, http.StatusOK, recWS.Code)

	reqs = h.app.requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "websocket", reqs[1].upgrade)
	assert.Equal(t, map[string][]string{"X-Agentre-Visitor": {"1"}}, reqs[1].agentreHdrs)
}

func TestShare_ProgramKind_SanitizesUpstreamSetCookieHeaders(t *testing.T) {
	h := newShareHarness(t, true, 120)
	share := &app_share_entity.AppShare{
		ID: 21, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "cookie-app",
		DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(share, nil).AnyTimes()
	h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
		ID: deviceID, UserID: userID, Fingerprint: fingerprint, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(21)).Return(nil).Times(1)

	h.app.fn = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", "app_sess=123; Path=/; Domain="+baseDomain+"; HttpOnly; SameSite=Lax")
		w.Header().Add("Set-Cookie", "theme=dark; domain=."+baseDomain+"; Secure")
		w.Header().Add("Set-Cookie", "__Host-agentre_share=evil; Path=/; Secure")
		w.Header().Add("Set-Cookie", "agentre_share=evil; Domain="+baseDomain+"; Path=/")
		w.Header().Add("Set-Cookie", "__Host-agentre_fw=evil; Path=/; Secure")
		w.Header().Add("Set-Cookie", "agentre_fw=evil; Path=/")
		w.Header().Add("Set-Cookie", "__Host-server_session=evil; Path=/; Secure")
		w.Header().Add("Set-Cookie", "server_session=evil; Domain="+baseDomain+"; Path=/")
		w.Header().Add("Set-Cookie", "__Host-agentre_share_seen=evil; Path=/; Secure")
		w.Header().Add("Set-Cookie", "agentre_share_seen=evil; Path=/")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<p>ok</p>")
	}

	host := sharePrefixA + "." + baseDomain
	rec := h.do(navRequest(host, "/"))
	require.Equal(t, http.StatusOK, rec.Code)

	byName := map[string][]*http.Cookie{}
	for _, ck := range rec.Result().Cookies() {
		byName[ck.Name] = append(byName[ck.Name], ck)
	}

	// 应用自己的 cookie 保留，但 Domain 被剥离为 host-only
	require.Len(t, byName["app_sess"], 1)
	assert.Equal(t, "123", byName["app_sess"][0].Value)
	assert.Empty(t, byName["app_sess"][0].Domain)
	assert.True(t, byName["app_sess"][0].HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, byName["app_sess"][0].SameSite)

	require.Len(t, byName["theme"], 1)
	assert.Equal(t, "dark", byName["theme"][0].Value)
	assert.Empty(t, byName["theme"][0].Domain)
	assert.True(t, byName["theme"][0].Secure)

	// 本系统的所有 cookie 名称都被上游丢弃，只保留服务端自己签发的计数 cookie（值 "1"）
	assert.Empty(t, byName["__Host-agentre_share"])
	assert.Empty(t, byName["agentre_share"])
	assert.Empty(t, byName["__Host-agentre_fw"])
	assert.Empty(t, byName["agentre_fw"])
	assert.Empty(t, byName["__Host-server_session"])
	assert.Empty(t, byName["server_session"])
	assert.Empty(t, byName["agentre_share_seen"])
	require.Len(t, byName[session.ShareSeenCookieName(true)], 1)
	assert.Equal(t, "1", byName[session.ShareSeenCookieName(true)][0].Value)
}

func TestShare_UnifiedUnavailablePageAcrossAllInvalidReasons(t *testing.T) {
	host := sharePrefixA + "." + baseDomain
	var bodies []string

	runCase := func(name string, setup func(*shareHarness)) {
		t.Run(name, func(t *testing.T) {
			h := newShareHarness(t, true, 120)
			setup(h)
			rec := h.do(navRequest(host, "/"))
			assert.Equal(t, http.StatusNotFound, rec.Code)
			assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))
			assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			assert.Empty(t, rec.Result().Cookies(), "失效页不能种任何 cookie")
			assert.NotContains(t, rec.Body.String(), "console.test")
			bodies = append(bodies, rec.Body.String())
		})
	}

	runCase("unknown", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(nil, nil)
	})
	runCase("closed", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Prefix: sharePrefixA, Status: app_share_entity.StatusOff,
		}, nil)
	})
	runCase("expired", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
			ExpiresAt: time.Now().Add(-time.Minute).UnixMilli(),
		}, nil)
	})
	runCase("blocked account", func(h *shareHarness) {
		user_svc.SetGate(stubAccountGate{err: errors.New("banned")})
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		}, nil)
	})
	runCase("removed device", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "app-1",
			DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		}, nil)
		h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
			ID: deviceID, UserID: userID, Fingerprint: fingerprint, Status: consts.DELETE,
		}, nil)
	})
	runCase("deleted web app", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "web-del", Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		}, nil)
		h.syncObjs.EXPECT().Find(gomock.Any(), userID, "web-del").Return(&sync_entity.SyncObject{
			UserID: userID, SyncID: "web-del", DeletedAt: time.Now().UnixMilli(),
		}, nil)
	})
	runCase("program app disallows sharing", func(h *shareHarness) {
		h.apps = []syncwire.DeviceApp{{ID: "app-1", Name: "机密应用", Kind: syncwire.AppKindProgram}}
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "app-1", Title: "机密应用",
			DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		}, nil)
		h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
			ID: deviceID, UserID: userID, Fingerprint: fingerprint, Status: consts.ACTIVE,
		}, nil)
	})
	runCase("web app disallows sharing", func(h *shareHarness) {
		h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
			ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "web-1", Title: "机密应用",
			Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		}, nil)
		h.syncObjs.EXPECT().Find(gomock.Any(), userID, "web-1").Return(&sync_entity.SyncObject{
			UserID: userID, SyncID: "web-1", Kind: sync_entity.KindWebApp,
			Payload: `{"name":"机密应用","html":"<p>","shareable":false}`,
		}, nil)
	})

	require.Len(t, bodies, 8)
	for i := 1; i < len(bodies); i++ {
		assert.Equal(t, bodies[0], bodies[i], "所有失效原因必须返回完全一致的页面")
	}
}

// 应用不再允许分享：已有的链接当场打不开，也开不出新的；改回来之后同一条链接照常可用。
func TestShare_GivenTheAppStopsAllowingSharing_ThenLinksCloseAndNoneCanBeOpened(t *testing.T) {
	h := newShareHarness(t, true, 120)
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(&app_share_entity.AppShare{
		ID: 21, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "app-1",
		DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
	}, nil).AnyTimes()
	h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
		ID: deviceID, UserID: userID, Fingerprint: fingerprint, Status: consts.ACTIVE,
	}, nil).AnyTimes()
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(21)).Return(nil).AnyTimes()
	visit := func() int { return h.do(navRequest(sharePrefixA+"."+baseDomain, "/")).Code }

	require.Equal(t, http.StatusOK, visit())
	h.apps[2].Shareable = false
	require.Equal(t, http.StatusNotFound, visit())

	body, err := json.Marshal(map[string]any{
		"kind": "program", "ref": "app-1", "device_fingerprint": fingerprint, "mapping_id": mappingID,
	})
	require.NoError(t, err)
	request := httptest.NewRequest(http.MethodPost, "https://console.test/v1/app-shares", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearertest.Issue(device_svc.Principal{
		AccountID: userID, DeviceID: deviceID, Kind: device_entity.KindDesktop, PeerFingerprint: fingerprint,
	}))
	refused := h.do(request)
	assert.Equal(t, http.StatusBadRequest, refused.Code)
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	require.NoError(t, json.Unmarshal(refused.Body.Bytes(), &envelope))
	assert.Equal(t, code.AppShareNotAllowed, envelope.Code)
	assert.Equal(t, "这个应用不允许分享", envelope.Msg)

	h.apps[2].Shareable = true
	assert.Equal(t, http.StatusOK, visit())
}

func TestShare_ProgramOfflineAndFailureRendererHideDeviceInfo(t *testing.T) {
	h := newShareHarness(t, true, 120)
	share := &app_share_entity.AppShare{
		ID: 21, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "app-1",
		DeviceFingerprint: fingerprint, MappingID: mappingID, Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(share, nil).AnyTimes()
	h.devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).Return(&device_entity.Device{
		ID: deviceID, UserID: userID, Fingerprint: fingerprint, Name: "secret-macbook", Status: consts.ACTIVE,
	}, nil).AnyTimes()

	host := sharePrefixA + "." + baseDomain

	// 1. 设备离线（中文与英文 Accept-Language）
	h.presence.online = false
	recZH := h.do(navRequest(host, "/"))
	assert.Equal(t, http.StatusServiceUnavailable, recZH.Code)
	assert.Contains(t, recZH.Body.String(), "这个应用现在打不开，稍后再试")
	assert.NotContains(t, recZH.Body.String(), "secret-macbook")
	assert.NotContains(t, recZH.Body.String(), fingerprint)
	assert.NotContains(t, recZH.Body.String(), "console.test")
	assert.Equal(t, "noindex", recZH.Header().Get("X-Robots-Tag"))

	reqEN := navRequest(host, "/")
	reqEN.Header.Set("Accept-Language", "en-US,en;q=0.9")
	recEN := h.do(reqEN)
	assert.Equal(t, http.StatusServiceUnavailable, recEN.Code)
	assert.Contains(t, recEN.Body.String(), "unavailable")
	assert.NotContains(t, recEN.Body.String(), "这个应用现在打不开")

	// 2. 设备在线但程序未运行（共享代理触发 NewFailureRenderer）
	h.presence.online = true
	renderer := portforward_ctr.NewFailureRenderer("https://console.test")
	h.app.fn = func(w http.ResponseWriter, r *http.Request) {
		renderer(w, r, portforwardhost.Failure{
			Kind:   portforwardhost.FailureNoListener,
			Status: http.StatusBadGateway,
			Target: "http://127.0.0.1:9999",
		})
	}
	recDown := h.do(navRequest(host, "/"))
	assert.Equal(t, http.StatusServiceUnavailable, recDown.Code)
	assert.Contains(t, recDown.Body.String(), "这个应用现在打不开，稍后再试")
	assert.NotContains(t, recDown.Body.String(), "127.0.0.1:9999")
	assert.NotContains(t, recDown.Body.String(), "console.test")
	assert.Empty(t, recDown.Result().Cookies(), "目标未运行时不种计数 cookie")
}

func TestShare_ReservedCallbackDoesNotRunPortForwardLogin(t *testing.T) {
	h := newShareHarness(t, true, 120)
	host := sharePrefixA + "." + baseDomain
	rec := h.do(navRequest(host, "/__agentre/callback?code=abc&return=/"))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, rec.Result().Cookies())
	assert.Equal(t, "noindex", rec.Header().Get("X-Robots-Tag"))
}

func TestShare_PasswordGateLockoutTrustedProxyAndVersionInvalidation(t *testing.T) {
	h := newShareHarness(t, true, 120)
	prev := runtimesettings.Current()
	next := prev
	next.TrustedProxies = []string{"10.0.0.0/8"}
	runtimesettings.Set(next)
	t.Cleanup(func() { runtimesettings.Set(prev) })

	pwHash, err := bcrypt.GenerateFromPassword([]byte("letmein"), bcrypt.MinCost)
	require.NoError(t, err)
	share := &app_share_entity.AppShare{
		ID: 30, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "web-pw",
		Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
		PasswordHash: string(pwHash), PasswordVersion: 1,
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).DoAndReturn(func(_ context.Context, _ string) (*app_share_entity.AppShare, error) {
		cp := *share
		return &cp, nil
	}).AnyTimes()
	h.syncObjs.EXPECT().Find(gomock.Any(), userID, "web-pw").Return(nil, nil).AnyTimes()
	h.shares.EXPECT().FindContent(gomock.Any(), int64(30)).Return(&app_share_entity.AppShareContent{
		ShareID: 30, UserID: userID, HTML: "<h1>Secret App</h1>",
	}, nil).AnyTimes()
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(30)).Return(nil).AnyTimes()

	host := sharePrefixA + "." + baseDomain

	// 未输密码访问顶层导航 → 返回密码表单页
	rec := h.do(navRequest(host, "/"))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Body.String(), "/__agentre/share-auth")
	assert.NotContains(t, rec.Body.String(), "Secret App")

	submit := func(remoteAddr, xff, pw string) *httptest.ResponseRecorder {
		form := url.Values{"password": {pw}, "return": {"/"}}.Encode()
		req := httptest.NewRequest(http.MethodPost, "https://"+host+"/__agentre/share-auth", strings.NewReader(form))
		req.Host = host
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return h.do(req)
	}

	// 经可信代理 10.0.0.1 代理的客户端 203.0.113.5 连续输错 5 次 → 第 5 次进入 10 分钟暂停
	for i := 0; i < 4; i++ {
		r := submit("10.0.0.1:1234", "203.0.113.5", "wrongpw")
		assert.Equal(t, http.StatusUnauthorized, r.Code)
	}
	r5 := submit("10.0.0.1:1234", "203.0.113.5", "wrongpw")
	assert.Equal(t, http.StatusTooManyRequests, r5.Code)
	assert.NotEmpty(t, r5.Header().Get("Retry-After"))

	// 另一真实客户端 IP（经同一代理）不受影响，输入正确密码成功签发 host-only cookie
	rOK := submit("10.0.0.1:1234", "203.0.113.6", "letmein")
	assert.Equal(t, http.StatusSeeOther, rOK.Code)
	assert.Equal(t, "/", rOK.Header().Get("Location"))
	var authCookie *http.Cookie
	for _, ck := range rOK.Result().Cookies() {
		if ck.Name == session.ShareCookieName(true) {
			authCookie = ck
		}
	}
	require.NotNil(t, authCookie)
	assert.True(t, authCookie.HttpOnly)
	assert.True(t, authCookie.Secure)
	assert.Empty(t, authCookie.Domain)
	assert.Equal(t, http.SameSiteLaxMode, authCookie.SameSite)

	// 带凭据访问成功
	reqAuthed := navRequest(host, "/")
	reqAuthed.AddCookie(authCookie)
	recAuthed := h.do(reqAuthed)
	assert.Equal(t, http.StatusOK, recAuthed.Code)
	assert.Contains(t, recAuthed.Body.String(), "Secret App")

	// 修改密码（password_version 递增）后旧 cookie 立即失效
	share.PasswordVersion = 2
	reqAfterChange := navRequest(host, "/")
	reqAfterChange.AddCookie(authCookie)
	recAfterChange := h.do(reqAfterChange)
	assert.Equal(t, http.StatusUnauthorized, recAfterChange.Code)
	assert.NotContains(t, recAfterChange.Body.String(), "Secret App")
}

func TestShare_PerShareRateLimitReturns429WithRetryAfter(t *testing.T) {
	h := newShareHarness(t, true, 2) // 每访客 2/分，每分享总上限 4/分
	prev := runtimesettings.Current()
	next := prev
	next.TrustedProxies = []string{"10.0.0.0/8"}
	runtimesettings.Set(next)
	t.Cleanup(func() { runtimesettings.Set(prev) })

	share := &app_share_entity.AppShare{
		ID: 40, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "web-rl",
		Prefix: sharePrefixA, Status: app_share_entity.StatusOn,
	}
	h.shares.EXPECT().FindByPrefix(gomock.Any(), sharePrefixA).Return(share, nil).AnyTimes()
	h.syncObjs.EXPECT().Find(gomock.Any(), userID, "web-rl").Return(nil, nil).AnyTimes()
	h.shares.EXPECT().FindContent(gomock.Any(), int64(40)).Return(&app_share_entity.AppShareContent{
		ShareID: 40, UserID: userID, HTML: "<h1>ok</h1>",
	}, nil).AnyTimes()
	h.shares.EXPECT().IncrementOpenCount(gomock.Any(), int64(40)).Return(nil).AnyTimes()

	host := sharePrefixA + "." + baseDomain
	visitFrom := func(xff string) *httptest.ResponseRecorder {
		req := navRequest(host, "/")
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", xff)
		return h.do(req)
	}

	// 访客 A 用完自己的 2 次配额后被 429
	assert.Equal(t, http.StatusOK, visitFrom("203.0.113.10").Code)
	assert.Equal(t, http.StatusOK, visitFrom("203.0.113.10").Code)
	recA3 := visitFrom("203.0.113.10")
	assert.Equal(t, http.StatusTooManyRequests, recA3.Code)
	assert.Equal(t, "60", recA3.Header().Get("Retry-After"))

	// 访客 B 在同一分享上仍能正常打开，直到触达每分享总上限（4 次）
	assert.Equal(t, http.StatusOK, visitFrom("203.0.113.11").Code)
	assert.Equal(t, http.StatusOK, visitFrom("203.0.113.11").Code)
	recC1 := visitFrom("203.0.113.12")
	assert.Equal(t, http.StatusTooManyRequests, recC1.Code)
	assert.Equal(t, "60", recC1.Header().Get("Retry-After"))
}

func TestShare_ManagementAPI_AcceptsConsoleSessionAndDesktopBearer(t *testing.T) {
	h := newShareHarness(t, false, 120)
	const webDigest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	h.shares.EXPECT().ListByUser(gomock.Any(), userID).Return([]*app_share_entity.AppShare{
		{ID: 1, UserID: userID, Kind: app_share_entity.KindWeb, Ref: "w1", Prefix: sharePrefixA, Status: app_share_entity.StatusOn, ContentSHA256: webDigest},
		{ID: 2, UserID: userID, Kind: app_share_entity.KindProgram, Ref: "p1", DeviceFingerprint: fingerprint, MappingID: 1, Prefix: sharePrefixB, Status: app_share_entity.StatusOn},
	}, nil).Times(2)

	// 1. 无鉴权被拒
	recUnauth := h.do(httptest.NewRequest(http.MethodGet, "http://console.test:8443/v1/app-shares", nil))
	assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

	// 2. 桌面端设备 Bearer 访问成功，且每个分享对象均带 content_sha256（web 非空、program 为空串）
	desktopTok := bearertest.Issue(device_svc.Principal{
		AccountID: userID, DeviceID: deviceID, Kind: device_entity.KindDesktop, PeerFingerprint: fingerprint,
	})
	reqDesk := httptest.NewRequest(http.MethodGet, "http://console.test:8443/v1/app-shares", nil)
	reqDesk.Header.Set("Authorization", "Bearer "+desktopTok)
	recDesk := h.do(reqDesk)
	require.Equal(t, http.StatusOK, recDesk.Code)
	var listEnv struct {
		Code int `json:"code"`
		Data struct {
			Shares []map[string]any `json:"shares"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recDesk.Body.Bytes(), &listEnv))
	require.Len(t, listEnv.Data.Shares, 2)
	assert.Equal(t, webDigest, listEnv.Data.Shares[0]["content_sha256"])
	val, present := listEnv.Data.Shares[1]["content_sha256"]
	assert.True(t, present, "程序应用也应显式返回空 content_sha256 字段")
	assert.Equal(t, "", val)

	// 3. 控制台浏览器会话读成功，写操作缺 CSRF 被拒
	sid, sess, err := session.New(redis.Default()).Create(context.Background(), userID, session.Client{})
	require.NoError(t, err)
	reqSess := httptest.NewRequest(http.MethodGet, "http://console.test:8443/v1/app-shares", nil)
	reqSess.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
	recSess := h.do(reqSess)
	assert.Equal(t, http.StatusOK, recSess.Code)

	body, _ := json.Marshal(map[string]any{"kind": "web", "ref": "r1", "html": "<h1>hi</h1>"})
	reqNoCSRF := httptest.NewRequest(http.MethodPost, "http://console.test:8443/v1/app-shares", bytes.NewReader(body))
	reqNoCSRF.Header.Set("Content-Type", "application/json")
	reqNoCSRF.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
	recNoCSRF := h.do(reqNoCSRF)
	assert.Equal(t, http.StatusForbidden, recNoCSRF.Code)
	_ = sess
}
