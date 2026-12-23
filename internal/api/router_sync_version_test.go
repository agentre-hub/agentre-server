package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sync_svc"
	"github.com/agentre-hub/agentre-server/internal/service/usage_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// versionedRoute 是受同步契约版本约束的端点。desktop=true 的只接受桌面端，
// 其余用 agentred 作为放行的调用方。
type versionedRoute struct {
	name    string
	method  string
	path    string
	body    string
	desktop bool
	service string
}

var versionedRoutes = []versionedRoute{
	{"sync push", http.MethodPost, "/v1/sync/push",
		`{"items":[{"kind":"project","sync_id":"p1","payload":{"name":"a"}}]}`, true, "sync"},
	{"sync pull", http.MethodGet, "/v1/sync/pull?cursor=0", "", false, "sync"},
	{"local paths", http.MethodPost, "/v1/sync/local-paths",
		`{"items":[{"project_sync_id":"p1","path":"/tmp/p1"}]}`, true, "sync"},
	{"avatar upload", http.MethodPost, "/v1/sync/avatars",
		`{"content_hash":"` + avatarHash + `","content_type":"image/png","content":"AAA"}`, true, "sync"},
	{"avatar read", http.MethodGet, "/v1/sync/avatars?content_hash=" + avatarHash, "", false, "sync"},
	{"engine snapshot", http.MethodGet, "/v1/engine/snapshot", "", false, "engine"},
	{"engine lease", http.MethodPost, "/v1/engine/leases", validLeaseBody, false, "lease"},
	{"facts report", http.MethodPost, "/v1/devices/facts", `{"collected_at":1700000000000}`, false, "facts"},
	{"plugin tool allow", http.MethodPost, syncwire.PathDeviceSelfPluginToolAllow, `{"tool":"read_file"}`, false, "plugin_write"},
	{"plugin bind person", http.MethodPost, syncwire.PathDeviceSelfPluginPeople, `{"external_id":"u1","name":"Alice","bound_at":1000}`, false, "plugin_write"},
	{"model catalog", http.MethodGet, syncwire.PathModelCatalog, "", false, "model_catalog"},
	{"usage overview", http.MethodGet, syncwire.PathUsageOverview + "?range=7d", "", true, "usage"},
	{"usage bill", http.MethodGet, syncwire.PathUsageBill, "", true, "usage"},
}

// deviceOnlyVersionedRoutes 是与控制台共用的端点：设备要带同步版本，浏览器会话不带。
// 它们的调用方矩阵在 router_plugin_ui_test.go。
var deviceOnlyVersionedRoutes = []string{
	"POST " + syncwire.PathPluginPreview,
	"POST " + syncwire.PathPluginInstall,
	"POST " + syncwire.PathPluginEnable,
	"GET " + syncwire.PathPluginUIs,
	"GET " + syncwire.PathPluginFile,
}

type versionEngineStub struct{ snapshotCalls int }

func (s *versionEngineStub) ListProviders(context.Context, int64) ([]engine_svc.ProviderView, error) {
	return nil, nil
}
func (s *versionEngineStub) CreateProvider(context.Context, engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{}, nil
}
func (s *versionEngineStub) UpdateProvider(context.Context, engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{}, nil
}
func (s *versionEngineStub) DeleteProvider(context.Context, int64, string) error { return nil }
func (s *versionEngineStub) CreateProviderModel(context.Context, engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{}, nil
}
func (s *versionEngineStub) UpdateProviderModel(context.Context, engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{}, nil
}
func (s *versionEngineStub) DeleteProviderModel(context.Context, int64, string, string) (*engine_svc.ProviderView, error) {
	return &engine_svc.ProviderView{}, nil
}
func (s *versionEngineStub) Snapshot(context.Context, int64, string) (*syncwire.EngineSnapshot, error) {
	s.snapshotCalls++
	return &syncwire.EngineSnapshot{}, nil
}

var _ engine_svc.EngineSvc = (*versionEngineStub)(nil)

type versionFactsStub struct{ reportCalls int }

func (s *versionFactsStub) Report(context.Context, device_svc.ReportFactsInput) error {
	s.reportCalls++
	return nil
}
func (s *versionFactsStub) List(context.Context, int64) (*syncwire.DeviceFactsList, error) {
	return &syncwire.DeviceFactsList{}, nil
}
func (s *versionFactsStub) Of(context.Context, int64, int64) (*syncwire.DeviceFactsResponse, error) {
	return &syncwire.DeviceFactsResponse{}, nil
}

var _ device_svc.FactsSvc = (*versionFactsStub)(nil)

type versionPluginWriteStub struct{ calls int }

func (s *versionPluginWriteStub) AllowTool(context.Context, device_svc.PluginToolAllowInput) error {
	s.calls++
	return nil
}

func (s *versionPluginWriteStub) BindPerson(context.Context, device_svc.PluginBindPersonInput) error {
	s.calls++
	return nil
}

var _ device_svc.PluginWriteSvc = (*versionPluginWriteStub)(nil)

type versionHarness struct {
	engine      *gin.Engine
	sync        *desktopWriteSync
	engineSvc   *versionEngineStub
	facts       *versionFactsStub
	lease       *leaseStub
	pluginWrite *versionPluginWriteStub
	models      *versionModelCatalogStub
	usage       *versionUsageStub
}

type versionModelCatalogStub struct {
	model_catalog_svc.ModelCatalogSvc
	revisions []string
}

func (s *versionModelCatalogStub) Read(_ context.Context, revision string) (*syncwire.ModelCatalog, error) {
	s.revisions = append(s.revisions, revision)
	return &syncwire.ModelCatalog{Revision: "r1", Unchanged: true}, nil
}

// newVersionHarness 复用 scope 路由的装配（真路由树 + 真鉴权 + 假设备），只把
// 四条被版本约束的 service 换成能记调用的替身。
func newVersionHarness(t *testing.T, leaseQuota int64) *versionHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	h := &versionHarness{
		sync: &desktopWriteSync{}, engineSvc: &versionEngineStub{}, facts: &versionFactsStub{},
		lease: &leaseStub{}, pluginWrite: &versionPluginWriteStub{},
		models: &versionModelCatalogStub{},
		usage:  &versionUsageStub{},
	}
	prevUsage := usage_svc.Usage()
	usage_svc.SetDefault(h.usage)
	t.Cleanup(func() { usage_svc.SetDefault(prevUsage) })
	prevModels := model_catalog_svc.ModelCatalog()
	model_catalog_svc.SetDefault(h.models)
	t.Cleanup(func() { model_catalog_svc.SetDefault(prevModels) })
	prevSync := sync_svc.Default()
	sync_svc.SetDefault(h.sync)
	t.Cleanup(func() { sync_svc.SetDefault(prevSync) })
	prevEngine := engine_svc.Default()
	engine_svc.SetDefault(h.engineSvc)
	t.Cleanup(func() { engine_svc.SetDefault(prevEngine) })
	prevFacts := device_svc.Facts()
	device_svc.SetFacts(h.facts)
	t.Cleanup(func() { device_svc.SetFacts(prevFacts) })
	prevPluginWrite := device_svc.PluginWrites()
	device_svc.SetPluginWrites(h.pluginWrite)
	t.Cleanup(func() { device_svc.SetPluginWrites(prevPluginWrite) })
	prevLease := engine_svc.Leases()
	engine_svc.SetLeases(h.lease)
	t.Cleanup(func() { engine_svc.SetLeases(prevLease) })
	prevDevice := device_svc.Default()
	device_svc.SetDefault(scopeDevices{})
	t.Cleanup(func() { device_svc.SetDefault(prevDevice) })

	setRateLimits(t, func(rl *runtimesettings.RateLimit) {
		rl.AuthorizePerIP = 100
		rl.EngineLeasePerDevice = leaseQuota
	})
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:             &bootstrap.ServerConfig{},
		Bearer:          bearertest.Resolver{},
		PersonalTokens:  &scopedPATs{},
		MachineUpgrader: scopeUpgrader{},
	}).Router(context.Background(), testMux.Router))
	h.engine = testMux.IRouter.(*gin.Engine)
	return h
}

func (h *versionHarness) calls(service string) int {
	switch service {
	case "sync":
		return len(h.sync.calls)
	case "engine":
		return h.engineSvc.snapshotCalls
	case "lease":
		return len(h.lease.calls)
	case "facts":
		return h.facts.reportCalls
	case "plugin_write":
		return h.pluginWrite.calls
	case "model_catalog":
		return len(h.models.revisions)
	case "usage":
		return len(h.usage.asked)
	}
	return 0
}

func (h *versionHarness) token(rt versionedRoute) string {
	if rt.desktop {
		return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop})
	}
	return agentredToken(7, 9)
}

func serveVersion(engine *gin.Engine, method, path, token, body string, version *string) (*httptest.ResponseRecorder, *recordingBody) {
	rec := newRecordingBody(body)
	req := httptest.NewRequest(method, path, rec)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if version != nil {
		req.Header.Set(syncwire.HeaderContractVersion, *version)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w, rec
}

func versionStr(s string) *string { return &s }

// otherContractVersion 是「另一端的另一个版本」：由当前契约版本推导，升版本时永远不会与它
// 相等。写死一个字面量只会在下一次升版本时让这条用例莫名其妙地变绿（它曾经是 0.2.0）。
const otherContractVersion = syncwire.ContractVersion + "-other"

func TestRouter_SyncVersionIsRequiredOnTheContractEndpoints(t *testing.T) {
	variants := []struct {
		name   string
		header *string
		ok     bool
	}{
		{"missing", nil, false},
		{"empty", versionStr(""), false},
		{"different", versionStr(otherContractVersion), false},
		{"prefix v", versionStr("v" + syncwire.ContractVersion), false},
		{"trailing space", versionStr(syncwire.ContractVersion + " "), false},
		{"matching", versionStr(syncwire.ContractVersion), true},
	}
	for _, rt := range versionedRoutes {
		for _, v := range variants {
			t.Run(rt.name+"/"+v.name, func(t *testing.T) {
				h := newVersionHarness(t, 100)
				w, rec := serveVersion(h.engine, rt.method, concretePath(rt.path), h.token(rt), rt.body, v.header)

				if v.ok {
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					assert.Equal(t, 1, h.calls(rt.service), "版本一致时照常交给 service")
					return
				}

				require.Equal(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
				var envelope struct {
					Code int                       `json:"code"`
					Msg  string                    `json:"msg"`
					Data *syncwire.VersionMismatch `json:"data"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), w.Body.String())
				assert.Equal(t, syncwire.CodeVersionMismatch, envelope.Code)
				assert.Equal(t, code.SyncVersionMismatch, envelope.Code)
				assert.NotEmpty(t, envelope.Msg)
				require.NotNil(t, envelope.Data, "data 必须是对象")
				assert.Equal(t, syncwire.ContractVersion, envelope.Data.ServerVersion)
				wantClient := ""
				if v.header != nil {
					wantClient = *v.header
				}
				assert.Equal(t, wantClient, envelope.Data.ClientVersion)
				assert.Zero(t, rec.reads, "版本拒绝不读请求体")
				assert.Zero(t, h.calls(rt.service), "版本拒绝不到 service")
			})
		}
	}
}

func TestRouter_AuthAndPermissionRefusalsComeBeforeTheVersionCheck(t *testing.T) {
	callers := []struct {
		name  string
		token func(rt versionedRoute) string
	}{
		{"no token", func(versionedRoute) string { return "" }},
		{"invalid token", func(versionedRoute) string { return "garbage" }},
		{"cli device", func(versionedRoute) string {
			return bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI})
		}},
		{"personal token", func(versionedRoute) string {
			return patToken("read", "chat", "approve", "resources:write", "devices:write")
		}},
	}
	for _, rt := range versionedRoutes {
		for _, c := range callers {
			t.Run(rt.name+"/"+c.name, func(t *testing.T) {
				h := newVersionHarness(t, 100)
				token := c.token(rt)
				missing, _ := serveVersion(h.engine, rt.method, rt.path, token, rt.body, nil)
				matching, _ := serveVersion(h.engine, rt.method, rt.path, token, rt.body, versionStr(syncwire.ContractVersion))
				assert.Equal(t, missing.Code, matching.Code, missing.Body.String())
				assert.Equal(t, missing.Body.String(), matching.Body.String())
				assert.NotEqual(t, http.StatusUpgradeRequired, missing.Code)
			})
		}
	}

	// 只给桌面端的还多一层：别的设备在版本检查之前就该 403。
	for _, rt := range versionedRoutes {
		if !rt.desktop {
			continue
		}
		t.Run(rt.name+"/non-desktop device", func(t *testing.T) {
			h := newVersionHarness(t, 100)
			token := agentredToken(7, 9)
			missing, _ := serveVersion(h.engine, rt.method, rt.path, token, rt.body, nil)
			matching, _ := serveVersion(h.engine, rt.method, rt.path, token, rt.body, versionStr(syncwire.ContractVersion))
			assert.Equal(t, http.StatusForbidden, missing.Code, missing.Body.String())
			assert.Equal(t, missing.Code, matching.Code)
			assert.Equal(t, missing.Body.String(), matching.Body.String())
		})
	}
}

func TestRouter_LeaseVersionRefusalsCarryNoStoreAndUseNoQuota(t *testing.T) {
	h := newVersionHarness(t, 2)
	token := agentredToken(7, 9)

	for i := 0; i < 5; i++ {
		w, rec := serveVersion(h.engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody, nil)
		require.Equal(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
		assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		assert.Zero(t, rec.reads)
	}
	assert.Zero(t, len(h.lease.calls), "版本拒绝不发租约")

	for i := 0; i < 2; i++ {
		w, _ := serveVersion(h.engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody, versionStr(syncwire.ContractVersion))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	w, _ := serveVersion(h.engine, http.MethodPost, syncwire.PathProviderLease, token, validLeaseBody, versionStr(syncwire.ContractVersion))
	assert.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	assert.Len(t, h.lease.calls, 2)
}

func TestRouter_AnOversizedFactsReportWithABadVersionGets426Not413AndIsNotRead(t *testing.T) {
	oversized := strings.Repeat("a", device_facts_entity.MaxReportBytes+1)

	t.Run("missing version", func(t *testing.T) {
		h := newVersionHarness(t, 100)
		w, rec := serveVersion(h.engine, http.MethodPost, syncwire.PathDeviceFacts, agentredToken(7, 9), oversized, nil)
		require.Equal(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
		assert.Zero(t, rec.reads, "版本拒绝不读正文")
		assert.Zero(t, h.facts.reportCalls)
	})

	t.Run("matching version", func(t *testing.T) {
		h := newVersionHarness(t, 100)
		w, rec := serveVersion(h.engine, http.MethodPost, syncwire.PathDeviceFacts, agentredToken(7, 9), oversized, versionStr(syncwire.ContractVersion))
		require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, w.Body.String())
		assert.Positive(t, rec.reads)
		assert.Zero(t, h.facts.reportCalls)
	})
}

func TestRouter_EndpointsOutsideTheContractNeverAnswer426(t *testing.T) {
	t.Run("GET /v1/devices/facts", func(t *testing.T) {
		h := newVersionHarness(t, 100)
		w, _ := serveVersion(h.engine, http.MethodGet, syncwire.PathDeviceFactsList, agentredToken(7, 9), "", nil)
		assert.NotEqual(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
	})
	t.Run("GET /v1/devices", func(t *testing.T) {
		h := newVersionHarness(t, 100)
		w, _ := serveVersion(h.engine, http.MethodGet, "/v1/devices", agentredToken(7, 9), "", nil)
		assert.NotEqual(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
	})
	t.Run("POST /v1/ctl/resources", func(t *testing.T) {
		engine := newScopeRouterWithCtl(t, &recordingCtl{})
		w, _ := serveVersion(engine, http.MethodPost, "/v1/ctl/resources", patToken("read", "resources:write"), `{}`, nil)
		assert.NotEqual(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
	})
	t.Run("browser session GET /v1/personal-tokens", func(t *testing.T) {
		engine := newPersonalTokenRouter(t, &fakePersonalTokens{})
		sid, _, err := auth_svc.Default().StartSession(context.Background(), 7)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, "/v1/personal-tokens", nil)
		req.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.NotEqual(t, http.StatusUpgradeRequired, w.Code, w.Body.String())
	})
}

// 逐条走真路由树：不带版本时答 426 的**恰好**是契约里的那几条。新增同步端点忘了装检查、
// 或者给别的端点误装了检查，都会在这里红。桌面端与 agentred 两种身份都试，因为有几条
// 只放行桌面端。只认浏览器会话的端点在这里停在 401，由各自的用例守着（它们不带版本，
// 见 testutils.SetSyncVersion）。
func TestRouter_ExactlyTheContractEndpointsRequireTheSyncVersion(t *testing.T) {
	h := newVersionHarness(t, 1000)
	tokens := []string{
		bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop}),
		agentredToken(7, 9),
	}
	required := map[string]struct{}{}
	for _, route := range h.engine.Routes() {
		for _, token := range tokens {
			if versionlessStatus(h.engine, route.Method, concretePath(route.Path), token) == http.StatusUpgradeRequired {
				required[route.Method+" "+route.Path] = struct{}{}
			}
		}
	}
	assert.ElementsMatch(t, slices.Concat(testutils.SyncVersionRoutes, deviceOnlyVersionedRoutes), slices.Collect(maps.Keys(required)))

	var covered []string
	for _, rt := range versionedRoutes {
		path, _, _ := strings.Cut(rt.path, "?")
		covered = append(covered, rt.method+" "+path)
	}
	assert.ElementsMatch(t, testutils.SyncVersionRoutes, covered, "上面的用例表要覆盖每一条")
}

// versionlessStatus 发一条不带版本的请求。越过闸门后因为依赖没装配而 panic 的记成 0：
// 这里只判闸门。
func versionlessStatus(engine *gin.Engine, method, path, token string) (status int) {
	defer func() {
		if recover() != nil {
			status = 0
		}
	}()
	w, _ := serveVersion(engine, method, path, token, `{}`, nil)
	return w.Code
}

// concretePath 把 gin 路由里的参数段换成可请求的字面量。
func concretePath(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, ":") || strings.HasPrefix(p, "*") {
			parts[i] = "1"
		}
	}
	return strings.Join(parts, "/")
}
