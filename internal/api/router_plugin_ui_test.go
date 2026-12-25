package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type pluginUIStub struct {
	users      []int64
	req        syncwire.PluginPreviewRequest
	installReq syncwire.PluginInstallRequest
	enableReq  syncwire.PluginEnableRequest
	fileOwner  int64
	filePath   string
	fileSHA    string
	fileSize   int64
	uiList     *syncwire.PluginUIList
	err        error
}

func (s *pluginUIStub) Preview(_ context.Context, userID int64, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	s.users, s.req = append(s.users, userID), req
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.PluginPreview{Key: "demo", Name: "Demo", Version: "1.0.0"}, nil
}

func (s *pluginUIStub) Install(_ context.Context, userID int64, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error) {
	s.users, s.installReq = append(s.users, userID), req
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.PluginInstallResult{
		SyncID:  "plug-1",
		Version: 9,
		Payload: &syncwire.PluginPayload{Key: req.Key, Name: "Demo", Version: "1.0.0", Enabled: !req.Disabled},
	}, nil
}

func (s *pluginUIStub) Enable(_ context.Context, userID int64, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error) {
	s.users, s.enableReq = append(s.users, userID), req
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.PluginEnableResult{Version: 9}, nil
}

func (s *pluginUIStub) OpenFile(_ context.Context, userID int64, sha256Hex string) (*plugin_ui_svc.OpenedUIFile, error) {
	s.users = append(s.users, userID)
	if s.err != nil {
		return nil, s.err
	}
	if len(sha256Hex) != 64 || strings.ToLower(sha256Hex) != sha256Hex {
		return nil, plugin_ui_svc.ErrInvalidHash
	}
	if s.filePath == "" || (s.fileOwner != 0 && userID != s.fileOwner) || sha256Hex != s.fileSHA {
		return nil, plugin_ui_svc.ErrFileNotFound
	}
	f, err := os.Open(s.filePath)
	if err != nil {
		return nil, err
	}
	return &plugin_ui_svc.OpenedUIFile{
		File:    f,
		SHA256:  sha256Hex,
		Size:    s.fileSize,
		ModTime: time.Unix(1700000000, 0).UTC(),
	}, nil
}

func (s *pluginUIStub) ListEnabledUI(_ context.Context, userID int64) (*syncwire.PluginUIList, error) {
	s.users = append(s.users, userID)
	if s.err != nil {
		return nil, s.err
	}
	if s.uiList != nil {
		return s.uiList, nil
	}
	return &syncwire.PluginUIList{Plugins: []syncwire.EnabledPluginUI{}}, nil
}

func (s *pluginUIStub) ReclaimUnreferenced(context.Context) (*plugin_ui_svc.ReclaimStats, error) {
	return &plugin_ui_svc.ReclaimStats{}, nil
}

func (s *pluginUIStub) PurgeAccountDir(context.Context, int64) error { return nil }

func (*pluginUIStub) EnsureBundled(context.Context, int64) error { return nil }

func (*pluginUIStub) BundledKeys() []string { return nil }

const (
	pluginPreviewBody = `{"sync_id":"p1","key":"demo","source":{"type":"git","url":"https://example.com/a.git"}}`
	pluginInstallBody = `{"key":"demo","claimed_at":1700000000123,"source":{"type":"git","url":"https://example.com/a.git","commit":"0123456789abcdef0123456789abcdef01234567"}}`
)

func newPluginUIRouter(t *testing.T, stub *pluginUIStub) *gin.Engine {
	t.Helper()
	testutils.Redis(t)
	prevAuth, prevPlugin := auth_svc.Default(), plugin_ui_svc.Default()
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	plugin_ui_svc.SetDefault(stub)
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth); plugin_ui_svc.SetDefault(prevPlugin) })
	return newScopeRouter(t)
}

func browserRequest(t *testing.T, engine *gin.Engine, userID int64, method, path, body string, withCSRF bool) *httptest.ResponseRecorder {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), userID)
	require.NoError(t, err)
	var reader *strings.Reader
	if body != "" {
		reader = strings.NewReader(body)
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{Name: auth_svc.Default().CookieName(), Value: sid})
	if withCSRF {
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// previewAsBrowser 以账号 8 的浏览器会话请求预览；withCSRF 为 false 时不带令牌。
func previewAsBrowser(t *testing.T, engine *gin.Engine, body string, withCSRF bool) *httptest.ResponseRecorder {
	return browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginPreview, body, withCSRF)
}

func TestRouter_PluginPreviewCallers(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	device := func(kind string) string {
		return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: kind})
	}
	version := versionStr(syncwire.ContractVersion)
	for name, tc := range map[string]struct {
		token   string
		version *string
		status  int
	}{
		"desktop":                     {device(device_entity.KindDesktop), version, http.StatusOK},
		"desktop without version":     {device(device_entity.KindDesktop), nil, http.StatusUpgradeRequired},
		"desktop of another version":  {device(device_entity.KindDesktop), versionStr(otherContractVersion), http.StatusUpgradeRequired},
		"agentred":                    {device(device_entity.KindAgentred), version, http.StatusForbidden},
		"cli":                         {device(device_entity.KindCLI), version, http.StatusForbidden},
		"personal token":              {patToken("read", "resources:write"), version, http.StatusUnauthorized},
		"no credential":               {"", version, http.StatusUnauthorized},
		"forbidden before versioning": {device(device_entity.KindAgentred), nil, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			stub.users = nil
			w, body := serveVersion(engine, http.MethodPost, syncwire.PathPluginPreview, tc.token, pluginPreviewBody, tc.version)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.Equal(t, []int64{7}, stub.users)
				return
			}
			assert.Empty(t, stub.users)
			assert.Zero(t, body.reads, "被拒的请求不读正文")
		})
	}

	stub.users = nil
	w := previewAsBrowser(t, engine, pluginPreviewBody, true)
	require.Equal(t, http.StatusOK, w.Code, "浏览器会话不带同步版本："+w.Body.String())
	assert.Equal(t, []int64{8}, stub.users)
	assert.Equal(t, syncwire.PluginPreviewRequest{
		SyncID: "p1", Key: "demo", Source: syncwire.PluginSourceRef{Type: "git", URL: "https://example.com/a.git"},
	}, stub.req)
	assert.Equal(t, http.StatusForbidden, previewAsBrowser(t, engine, pluginPreviewBody, false).Code)
	assert.Len(t, stub.users, 1)
}

func TestRouter_PluginPreviewErrors(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	envelope := func(w *httptest.ResponseRecorder) (out struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}) {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
		return out
	}

	stub.err = &plugin_ui_svc.ManifestError{Problem: syncwire.PluginManifestProblem{Path: "plugin.json", Field: "name", Detail: "x"}}
	w := previewAsBrowser(t, engine, pluginPreviewBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	got := envelope(w)
	assert.Equal(t, code.PluginManifestInvalid, got.Code)
	assert.NotEmpty(t, got.Msg)
	assert.JSONEq(t, `{"path":"plugin.json","field":"name","detail":"x"}`, string(got.Data))

	stub.err = i18n.NewError(context.Background(), code.PluginSourceRefused)
	w = previewAsBrowser(t, engine, pluginPreviewBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, code.PluginSourceRefused, envelope(w).Code)
}

func TestRouter_PluginInstallCallersAndErrors(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	device := func(kind string) string {
		return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: kind})
	}
	version := versionStr(syncwire.ContractVersion)

	for name, tc := range map[string]struct {
		token   string
		version *string
		status  int
	}{
		"desktop":                    {device(device_entity.KindDesktop), version, http.StatusOK},
		"desktop without version":    {device(device_entity.KindDesktop), nil, http.StatusUpgradeRequired},
		"desktop of another version": {device(device_entity.KindDesktop), versionStr(otherContractVersion), http.StatusUpgradeRequired},
		"agentred":                   {device(device_entity.KindAgentred), version, http.StatusForbidden},
		"cli":                        {device(device_entity.KindCLI), version, http.StatusForbidden},
		"personal token":             {patToken("read", "resources:write"), version, http.StatusUnauthorized},
		"no credential":              {"", version, http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			stub.users = nil
			w, body := serveVersion(engine, http.MethodPost, syncwire.PathPluginInstall, tc.token, pluginInstallBody, tc.version)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.Equal(t, []int64{7}, stub.users)
				return
			}
			assert.Empty(t, stub.users)
			assert.Zero(t, body.reads)
		})
	}

	stub.users = nil
	w := browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginInstall, pluginInstallBody, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []int64{8}, stub.users)
	assert.Equal(t, int64(1700000000123), stub.installReq.ClaimedAt)
	assert.Equal(t, http.StatusForbidden,
		browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginInstall, pluginInstallBody, false).Code)

	envelope := func(w *httptest.ResponseRecorder) (out struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}) {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out), w.Body.String())
		return out
	}

	stub.err = &plugin_ui_svc.ManifestError{Problem: syncwire.PluginManifestProblem{Path: "plugin.json", Field: "ui.entry", Detail: "missing"}}
	w = browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginInstall, pluginInstallBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, code.PluginManifestInvalid, envelope(w).Code)
	assert.JSONEq(t, `{"path":"plugin.json","field":"ui.entry","detail":"missing"}`, string(envelope(w).Data))

	stub.err = i18n.NewError(context.Background(), code.PluginPreviewStale)
	w = browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginInstall, pluginInstallBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, code.PluginPreviewStale, envelope(w).Code)

	stub.err = i18n.NewError(context.Background(), code.PluginStorageFull)
	w = browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginInstall, pluginInstallBody, true)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, code.PluginStorageFull, envelope(w).Code)
}

func TestRouter_PluginEnableCallersAndErrors(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)
	device := func(kind string) string {
		return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: kind})
	}
	const body = `{"sync_id":"p1"}`
	version := versionStr(syncwire.ContractVersion)
	for name, tc := range map[string]struct {
		token   string
		version *string
		status  int
	}{
		"desktop":                 {device(device_entity.KindDesktop), version, http.StatusOK},
		"desktop without version": {device(device_entity.KindDesktop), nil, http.StatusUpgradeRequired},
		"agentred":                {device(device_entity.KindAgentred), version, http.StatusForbidden},
		"personal token":          {patToken("read", "resources:write"), version, http.StatusUnauthorized},
		"no credential":           {"", version, http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			stub.users = nil
			w, _ := serveVersion(engine, http.MethodPost, syncwire.PathPluginEnable, tc.token, body, tc.version)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.Equal(t, []int64{7}, stub.users)
				return
			}
			assert.Empty(t, stub.users)
		})
	}

	stub.users = nil
	w := browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginEnable, body, true)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, []int64{8}, stub.users)
	assert.Equal(t, syncwire.PluginEnableRequest{SyncID: "p1"}, stub.enableReq)
	assert.Contains(t, w.Body.String(), `"data":{"version":9}`)
	assert.Equal(t, http.StatusForbidden,
		browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginEnable, body, false).Code)
	assert.Equal(t, http.StatusBadRequest,
		browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginEnable, `{}`, true).Code)
	assert.Len(t, stub.users, 1)

	stub.err = i18n.NewNotFoundError(context.Background(), code.OrgObjectNotFound)
	w = browserRequest(t, engine, 8, http.MethodPost, syncwire.PathPluginEnable, body, true)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestRouter_PluginUIListCallersAndEnvelope(t *testing.T) {
	stub := &pluginUIStub{
		uiList: &syncwire.PluginUIList{
			Plugins: []syncwire.EnabledPluginUI{{
				SyncID: "plug-1", Key: "demo", Name: "Demo", Version: "1.0.0",
				UI: syncwire.PluginManifestUI{
					API:    1,
					Entry:  syncwire.PluginUIFile{Path: "ui/index.html", SHA256: strings.Repeat("a", 64), Size: 12},
					Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: "demo-tag"}},
				},
			}},
		},
	}
	engine := newPluginUIRouter(t, stub)
	desktop := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})
	agentred := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 5, Kind: device_entity.KindAgentred})

	w, _ := serveVersion(engine, http.MethodGet, syncwire.PathPluginUIs, desktop, "", versionStr(syncwire.ContractVersion))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"demo-tag"`)

	w, _ = serveVersion(engine, http.MethodGet, syncwire.PathPluginUIs, desktop, "", nil)
	assert.Equal(t, http.StatusUpgradeRequired, w.Code)

	w, _ = serveVersion(engine, http.MethodGet, syncwire.PathPluginUIs, agentred, "", versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusForbidden, w.Code)

	w, _ = serveVersion(engine, http.MethodGet, syncwire.PathPluginUIs, "", "", versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	w = browserRequest(t, engine, 8, http.MethodGet, syncwire.PathPluginUIs, "", false)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"demo-tag"`)
}

func TestRouter_PluginFileDownloadSafeHeadersAndAccountIsolation(t *testing.T) {
	htmlBody := "<!doctype html><script>alert(document.cookie)</script>"
	sum := sha256.Sum256([]byte(htmlBody))
	sha := hex.EncodeToString(sum[:])
	filePath := filepath.Join(t.TempDir(), sha)
	require.NoError(t, os.WriteFile(filePath, []byte(htmlBody), 0o600))

	stub := &pluginUIStub{
		fileOwner: 7,
		filePath:  filePath,
		fileSHA:   sha,
		fileSize:  int64(len(htmlBody)),
	}
	engine := newPluginUIRouter(t, stub)
	path := syncwire.PluginFilePath(sha)

	checkSafeHeaders := func(t *testing.T, w *httptest.ResponseRecorder) {
		t.Helper()
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, htmlBody, w.Body.String())
		assert.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
		assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
		assert.Equal(t, `attachment; filename="`+sha+`"`, w.Header().Get("Content-Disposition"))
		assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))
		assert.Equal(t, "private, max-age=31536000, immutable", w.Header().Get("Cache-Control"))
	}

	// 拥有者（桌面端）可取，响应头防控制台源下执行。
	desktopOwner := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})
	w, _ := serveVersion(engine, http.MethodGet, path, desktopOwner, "", versionStr(syncwire.ContractVersion))
	checkSafeHeaders(t, w)

	// 拥有者（浏览器会话）可取，响应头同样安全。
	w = browserRequest(t, engine, 7, http.MethodGet, path, "", false)
	checkSafeHeaders(t, w)

	// 其它账号拿不到（404）。
	desktopOther := bearertest.Issue(device_svc.Principal{AccountID: 8, DeviceID: 9, Kind: device_entity.KindDesktop})
	w, _ = serveVersion(engine, http.MethodGet, path, desktopOther, "", versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusNotFound, w.Code)
	w = browserRequest(t, engine, 8, http.MethodGet, path, "", false)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 未登录 401，非桌面设备 403，缺版本头 426，非法哈希 400。
	w, _ = serveVersion(engine, http.MethodGet, path, "", "", versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	agentred := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 5, Kind: device_entity.KindAgentred})
	w, _ = serveVersion(engine, http.MethodGet, path, agentred, "", versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusForbidden, w.Code)
	w, _ = serveVersion(engine, http.MethodGet, path, desktopOwner, "", nil)
	assert.Equal(t, http.StatusUpgradeRequired, w.Code)
	w = browserRequest(t, engine, 7, http.MethodGet, syncwire.PluginFilePath("not-a-sha256"), "", false)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRouter_BannedAccountCannotReadPluginUIOrFiles(t *testing.T) {
	stub := &pluginUIStub{}
	engine := newPluginUIRouter(t, stub)

	ctrl := gomock.NewController(t)
	users := mock_user_repo.NewMockUserRepo(ctrl)
	prevUsers := user_repo.User()
	user_repo.RegisterUser(users)
	t.Cleanup(func() { user_repo.RegisterUser(prevUsers) })

	prevGate := user_svc.Gate()
	user_svc.SetGate(user_svc.NewGate(redis.Default(), time.Minute))
	t.Cleanup(func() { user_svc.SetGate(prevGate) })

	users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).Return(&user_entity.User{ID: 7, Status: consts.BAN}, nil).AnyTimes()

	sha := strings.Repeat("a", 64)
	desktop := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})

	for _, path := range []string{syncwire.PathPluginUIs, syncwire.PluginFilePath(sha)} {
		w, _ := serveVersion(engine, http.MethodGet, path, desktop, "", versionStr(syncwire.ContractVersion))
		assert.Equal(t, http.StatusUnauthorized, w.Code, "被封禁账号的设备令牌不能访问 "+path)
		assert.Contains(t, w.Body.String(), `"code":30101`)

		w = browserRequest(t, engine, 7, http.MethodGet, path, "", false)
		assert.Equal(t, http.StatusUnauthorized, w.Code, "被封禁账号的浏览器会话不能访问 "+path)
		assert.Contains(t, w.Body.String(), `"code":30101`)
	}
	assert.Empty(t, stub.users, "被封禁账号的请求在鉴权层即被拦下，不得进入服务")
}
