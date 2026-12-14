package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// concurrentPluginStore 模拟 sync_objects 的并发落库（不加全局排他锁以刻意放行两路读，
// 让后落库者在 Save 时撞上版本条件失败返回 uk_sync_objects_identity，从而在真实路由树下
// 验证 read-modify-write 冲突重试能保留双方写入）。
type concurrentPluginStore struct {
	sync_repo.SyncObjectRepo
	mu         sync.Mutex
	rows       map[string]*sync_entity.SyncObject
	barrier    chan struct{}
	firstSaved chan struct{}
	waiting    int
}

func newConcurrentPluginStore(initial ...*sync_entity.SyncObject) *concurrentPluginStore {
	s := &concurrentPluginStore{rows: make(map[string]*sync_entity.SyncObject)}
	for _, r := range initial {
		cp := *r
		s.rows[storeKey(r.UserID, r.SyncID)] = &cp
	}
	return s
}

func storeKey(userID int64, syncID string) string {
	return syncID + "@" + string(rune('0'+userID))
}

func (s *concurrentPluginStore) FindForUpdate(_ context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
	s.mu.Lock()
	b := s.barrier
	if b != nil {
		s.waiting++
		if s.waiting == 2 {
			close(b)
			s.barrier = nil
		}
	}
	row := s.rows[storeKey(userID, syncID)]
	var out *sync_entity.SyncObject
	if row != nil {
		cp := *row
		out = &cp
	}
	s.mu.Unlock()
	if b != nil {
		<-b
	}
	return out, nil
}

func (s *concurrentPluginStore) Save(_ context.Context, obj *sync_entity.SyncObject) error {
	// 当 firstSaved 启用时，让拿到小版本号（11）的并发协程等大版本号（12）落库后再尝试，
	// 确保 100% 确定性触发 uk_sync_objects_identity 冲突与读-改-写重试，不依赖调度运气。
	s.mu.Lock()
	waitCh := s.firstSaved
	s.mu.Unlock()
	if waitCh != nil && obj.Version == 11 {
		<-waitCh
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	key := storeKey(obj.UserID, obj.SyncID)
	cur := s.rows[key]
	if cur != nil && obj.Version <= cur.Version {
		return &mysql.MySQLError{
			Number:  1062,
			Message: "Duplicate entry for key 'sync_objects.uk_sync_objects_identity'",
		}
	}
	cp := *obj
	s.rows[key] = &cp
	if s.firstSaved != nil && obj.Version == 12 {
		close(s.firstSaved)
		s.firstSaved = nil
	}
	return nil
}

func (s *concurrentPluginStore) ListByKinds(_ context.Context, userID int64, kinds []string) ([]*sync_entity.SyncObject, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[string]bool{}
	for _, k := range kinds {
		want[k] = true
	}
	var out []*sync_entity.SyncObject
	for _, r := range s.rows {
		if r.UserID == userID && !r.IsDeleted() && want[r.Kind] {
			cp := *r
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (s *concurrentPluginStore) get(userID int64, syncID string) *sync_entity.SyncObject {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rows[storeKey(userID, syncID)]
	if r == nil {
		return nil
	}
	cp := *r
	return &cp
}

type memSyncStateRepo struct {
	sync_repo.SyncStateRepo
	mu       sync.Mutex
	nextVer  int64
	sequence []int64 // 若非空则按序弹出版本号，用于刻意制造乱序冲突
}

func (m *memSyncStateRepo) LockAccountSeq(context.Context, int64) error { return nil }

func (m *memSyncStateRepo) NextVersion(_ context.Context, _ int64, count int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.sequence) > 0 {
		v := m.sequence[0]
		m.sequence = m.sequence[1:]
		if v > m.nextVer {
			m.nextVer = v
		}
		return v, nil
	}
	m.nextVer += count
	return m.nextVer, nil
}

type memDeviceRepo struct {
	device_repo.DeviceRepo
	devices map[int64]*device_entity.Device
}

func (m *memDeviceRepo) Find(_ context.Context, id int64) (*device_entity.Device, error) {
	d := m.devices[id]
	if d == nil {
		return nil, nil
	}
	cp := *d
	return &cp, nil
}

type pluginWriteRouterHarness struct {
	engine     *gin.Engine
	store      *concurrentPluginStore
	states     *memSyncStateRepo
	mu         sync.Mutex
	broadcasts []int64
}

func newPluginWriteRouterHarness(t *testing.T, initial ...*sync_entity.SyncObject) *pluginWriteRouterHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	txCtx, _ := testutils.TxDatabase(t)
	db.SetDefault(db.Ctx(txCtx))
	t.Cleanup(func() { db.SetDefault(nil) })

	store := newConcurrentPluginStore(initial...)
	states := &memSyncStateRepo{nextVer: 10}
	devRepo := &memDeviceRepo{
		devices: map[int64]*device_entity.Device{
			9:  {ID: 9, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "fp-a", Status: consts.ACTIVE},
			10: {ID: 10, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "fp-b", Status: consts.ACTIVE},
			11: {ID: 11, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-desk", Status: consts.ACTIVE},
			12: {ID: 12, UserID: 8, Kind: device_entity.KindAgentred, Fingerprint: "fp-other-acct", Status: consts.ACTIVE},
		},
	}

	prevObj := sync_repo.SyncObject()
	sync_repo.RegisterSyncObject(store)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(prevObj) })

	prevState := sync_repo.SyncState()
	sync_repo.RegisterSyncState(states)
	t.Cleanup(func() { sync_repo.RegisterSyncState(prevState) })

	prevDev := device_repo.Device()
	device_repo.RegisterDevice(devRepo)
	t.Cleanup(func() { device_repo.RegisterDevice(prevDev) })

	prevDevSvc := device_svc.Default()
	device_svc.SetDefault(scopeDevices{})
	t.Cleanup(func() { device_svc.SetDefault(prevDevSvc) })

	h := &pluginWriteRouterHarness{store: store, states: states}
	orgwrite.SetBroadcaster(func(_ context.Context, _ int64, version int64) {
		h.mu.Lock()
		h.broadcasts = append(h.broadcasts, version)
		h.mu.Unlock()
	})
	t.Cleanup(func() { orgwrite.SetBroadcaster(nil) })

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &scopedPATs{},
	}).Router(context.Background(), testMux.Router))
	h.engine = testMux.IRouter.(*gin.Engine)
	return h
}

func (h *pluginWriteRouterHarness) post(path, bearer, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	return w
}

func TestRouter_PluginWrite_WrongCredentialKindsAndSyncVersion(t *testing.T) {
	h := newPluginWriteRouterHarness(t, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-1", Version: 1,
		Payload: `{"key":"gh","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-a"}}`,
	})
	paths := []struct {
		path string
		body string
	}{
		{syncwire.DeviceSelfPluginToolAllowPath("plg-1"), `{"tool":"read_file"}`},
		{syncwire.DeviceSelfPluginPeoplePath("plg-1"), `{"external_id":"u1","name":"Alice","bound_at":1000}`},
	}

	sid, sess, err := session.New(redis.Default()).Create(context.Background(), 7, session.Client{})
	require.NoError(t, err)

	for _, tc := range paths {
		t.Run(tc.path, func(t *testing.T) {
			// 无凭据 → 401
			assert.Equal(t, http.StatusUnauthorized, h.post(tc.path, "", tc.body).Code)

			// 浏览器会话 Cookie（无 Bearer）→ 401
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
			req.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
			req.Header.Set("X-CSRF-Token", sess.CSRFToken)
			w := httptest.NewRecorder()
			h.engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusUnauthorized, w.Code)

			// 个人令牌 → 403
			assert.Equal(t, http.StatusForbidden, h.post(tc.path, patToken("read", "chat", "devices:write"), tc.body).Code)

			// CLI 设备 → 403
			cli := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI})
			assert.Equal(t, http.StatusForbidden, h.post(tc.path, cli, tc.body).Code)

			// web 设备 → 403
			web := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindWeb})
			assert.Equal(t, http.StatusForbidden, h.post(tc.path, web, tc.body).Code)

			// 缺少同步版本头 → 426
			reqNoVer := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{bad`))
			reqNoVer.Header.Set("Authorization", "Bearer "+agentredToken(7, 9))
			wNoVer := httptest.NewRecorder()
			h.engine.ServeHTTP(wNoVer, reqNoVer)
			assert.Equal(t, http.StatusUpgradeRequired, wNoVer.Code)
		})
	}
}

func TestRouter_PluginWrite_OtherAccountsPluginPinnedDeviceAndToolLengthLimits(t *testing.T) {
	h := newPluginWriteRouterHarness(t,
		&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-pinned-a", Version: 1,
			Payload: `{"key":"tg","name":"Telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-a"}}`,
		},
		&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-disabled", Version: 1,
			Payload: `{"key":"gh","name":"GitHub","enabled":false,"placement":{"mode":"session"}}`,
		},
		&sync_entity.SyncObject{
			UserID: 8, Kind: sync_entity.KindPlugin, SyncID: "plg-other-acct", Version: 1,
			Payload: `{"key":"gh","name":"Other","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-other-acct"}}`,
		},
	)

	tokA := agentredToken(7, 9)
	tokB := agentredToken(7, 10)

	// 另一账号的插件 → 404（两条端点均带非零业务码，不回插件定义）
	w := h.post(syncwire.DeviceSelfPluginToolAllowPath("plg-other-acct"), tokA, `{"tool":"read_file"}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.Equal(t, code.NotFound, env.Code)
	assert.Empty(t, env.Data)

	w = h.post(syncwire.DeviceSelfPluginPeoplePath("plg-other-acct"), tokA, `{"external_id":"u1","name":"Alice","bound_at":1000}`)
	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	env.Code = 0
	env.Data = nil
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	assert.Equal(t, code.NotFound, env.Code)
	assert.Empty(t, env.Data)

	// 已停用插件 → 404
	w = h.post(syncwire.DeviceSelfPluginToolAllowPath("plg-disabled"), tokA, `{"tool":"read_file"}`)
	assert.Equal(t, http.StatusNotFound, w.Code, w.Body.String())

	// 固定在设备 A 的插件，由设备 B 写 people → 403
	w = h.post(syncwire.DeviceSelfPluginPeoplePath("plg-pinned-a"), tokB, `{"external_id":"u1","name":"Alice","bound_at":1000}`)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())

	// 未知动态工具名在长度上限内被接受，响应不含插件定义
	unknownTool := strings.Repeat("t", 128)
	w = h.post(syncwire.DeviceSelfPluginToolAllowPath("plg-pinned-a"), tokA, `{"tool":"`+unknownTool+`"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "Telegram")
	assert.NotContains(t, w.Body.String(), "tool_modes")

	// 工具名超长（129 字节 ASCII、>128 字节多字节 UTF-8）或空串 → 400
	for _, bad := range []string{"", "   ", strings.Repeat("t", 129), strings.Repeat("工", 43)} {
		body, _ := json.Marshal(map[string]string{"tool": bad})
		w = h.post(syncwire.DeviceSelfPluginToolAllowPath("plg-pinned-a"), tokA, string(body))
		assert.Equal(t, http.StatusBadRequest, w.Code, "bad tool %q: %s", bad, w.Body.String())
	}

	// 固定在设备 A 的插件由设备 A 写 people → 200，响应不含插件定义，且后续快照能看到更新
	w = h.post(syncwire.DeviceSelfPluginPeoplePath("plg-pinned-a"), tokA, `{"external_id":"u1","name":"Alice","bound_at":1700000000000}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.NotContains(t, w.Body.String(), "Telegram")
	assert.NotContains(t, w.Body.String(), "Alice")

	snapReq := httptest.NewRequest(http.MethodGet, syncwire.PathEngineSnapshot, nil)
	snapReq.Header.Set("Authorization", "Bearer "+tokA)
	snapReq.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
	snapRec := httptest.NewRecorder()
	h.engine.ServeHTTP(snapRec, snapReq)
	require.Equal(t, http.StatusOK, snapRec.Code, snapRec.Body.String())
	var snapEnv struct {
		Code int                     `json:"code"`
		Data syncwire.EngineSnapshot `json:"data"`
	}
	require.NoError(t, json.Unmarshal(snapRec.Body.Bytes(), &snapEnv))
	var found *syncwire.SnapshotPlugin
	for i := range snapEnv.Data.Plugins {
		if snapEnv.Data.Plugins[i].SyncID == "plg-pinned-a" {
			found = &snapEnv.Data.Plugins[i]
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "allow", found.ToolModes[unknownTool])
	require.NotNil(t, found.Link)
	assert.Equal(t, []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 1700000000000}}, found.Link.People)
}

func TestRouter_PluginWrite_TwoConcurrentAllowCallsBothSurvive(t *testing.T) {
	h := newPluginWriteRouterHarness(t, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-race", Version: 1,
		Payload: `{"key":"gh","name":"GitHub","enabled":true,"description":"keep me","placement":{"mode":"session"},"tool_modes":{"existing":"ask"}}`,
	})
	// 放行两路同时读到 v1，并让其中一路拿到较小版本号撞上 uk_sync_objects_identity 触发重试。
	h.store.barrier = make(chan struct{})
	h.store.firstSaved = make(chan struct{})
	h.states.sequence = []int64{12, 11, 13}

	tok := agentredToken(7, 9)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	tools := []string{"tool_alpha", "tool_beta"}
	for i, tool := range tools {
		wg.Add(1)
		go func(idx int, name string) {
			defer wg.Done()
			w := h.post(syncwire.DeviceSelfPluginToolAllowPath("plg-race"), tok, `{"tool":"`+name+`"}`)
			codes[idx] = w.Code
		}(i, tool)
	}
	wg.Wait()

	assert.Equal(t, []int{http.StatusOK, http.StatusOK}, codes)
	row := h.store.get(7, "plg-race")
	require.NotNil(t, row)
	var p syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &p))
	assert.Equal(t, "keep me", p.Description)
	assert.Equal(t, map[string]string{
		"existing":   "ask",
		"tool_alpha": "allow",
		"tool_beta":  "allow",
	}, p.ToolModes)
	assert.GreaterOrEqual(t, len(h.broadcasts), 2, "两次生效的写入均广播 sync_version 以刷新 agentred 快照")
}
