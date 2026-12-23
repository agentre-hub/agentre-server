package plugin_ui_svc

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_preinstall_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const bundledTestUserID = int64(7)

// makeBundledPlugin 用临时目录打一个虚构的附带插件；测试里的插件标识全是不存在的名字。
func makeBundledPlugin(t *testing.T, key, version, claim string, withDefaultConfig bool) bundled.Plugin {
	t.Helper()
	dir := t.TempDir()
	ext := map[string]any{
		"displayName": "Demo Widget",
		"icon":        "icon.svg",
		"ui": map[string]any{
			"api":     1,
			"entry":   "ui/index.html",
			"assets":  []string{"ui/lib.js"},
			"claims":  []map[string]string{{"placement": "tag", "name": claim}},
			"actions": []string{"expand"},
		},
	}
	if withDefaultConfig {
		ext["config"] = map[string]any{"theme": map[string]any{"type": "string", "default": "dark"}}
	}
	manifest, err := json.Marshal(map[string]any{
		"name": key, "version": version, "description": "draws widgets",
		"extensions": map[string]any{"com.agentrehub": ext},
	})
	require.NoError(t, err)
	files := map[string]string{
		"plugin.json":   string(manifest),
		"icon.svg":      "<svg/>",
		"ui/index.html": "<!doctype html><p>widget</p>",
		"ui/lib.js":     "lib()",
	}
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	p, err := bundled.Pack(dir, "plugins/"+key, "")
	require.NoError(t, err)
	return p
}

func bundledFileSHA(t *testing.T, p bundled.Plugin, path string) (string, int64) {
	t.Helper()
	for _, f := range p.Files {
		if f.Path == path {
			return f.SHA256, f.Size
		}
	}
	t.Fatalf("bundled plugin %s has no file %s", p.Key, path)
	return "", 0
}

// ── 内存仓储替身：同一账号的锁像真库一样让事务串行 ─────────────────────────────

type bundledFakeState struct {
	txLog *testutils.TxLog
	turn  sync.Mutex
	// granted 是已经放进事务的个数；等已有事务提交或回滚后才放行下一个。
	granted int

	mu        sync.Mutex
	readDelay time.Duration
	rows      map[string]*sync_entity.SyncObject
	records   map[string]*plugin_preinstall_entity.PluginPreinstall
	files     map[string]*plugin_ui_entity.PluginUIFile
	nextID    int64
	version   int64
}

func newBundledFakeState(t *testing.T, txLog *testutils.TxLog) *bundledFakeState {
	t.Helper()
	st := &bundledFakeState{
		txLog:   txLog,
		rows:    map[string]*sync_entity.SyncObject{},
		records: map[string]*plugin_preinstall_entity.PluginPreinstall{},
		files:   map[string]*plugin_ui_entity.PluginUIFile{},
	}
	prevObjects, prevStates := sync_repo.SyncObject(), sync_repo.SyncState()
	prevPre := plugin_preinstall_repo.Preinstall()
	prevFiles := plugin_ui_repo.File()
	sync_repo.RegisterSyncObject(&bundledFakeObjects{st: st})
	sync_repo.RegisterSyncState(&bundledFakeStates{st: st})
	plugin_preinstall_repo.RegisterPreinstall(&bundledFakePreinstalls{st: st})
	plugin_ui_repo.RegisterFile(&bundledFakeFiles{st: st})
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObjects)
		sync_repo.RegisterSyncState(prevStates)
		plugin_preinstall_repo.RegisterPreinstall(prevPre)
		plugin_ui_repo.RegisterFile(prevFiles)
	})
	return st
}

type bundledFakeObjects struct {
	sync_repo.SyncObjectRepo
	st *bundledFakeState
}

func (o *bundledFakeObjects) Find(_ context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
	if d := o.st.readDelay; d > 0 {
		time.Sleep(d)
	}
	o.st.mu.Lock()
	defer o.st.mu.Unlock()
	row := o.st.rows[o.st.rowKey(userID, syncID)]
	if row == nil {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (o *bundledFakeObjects) FindForUpdate(ctx context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
	return o.Find(ctx, userID, syncID)
}

func (o *bundledFakeObjects) ListByKinds(_ context.Context, userID int64, kinds []string) ([]*sync_entity.SyncObject, error) {
	if d := o.st.readDelay; d > 0 {
		time.Sleep(d)
	}
	o.st.mu.Lock()
	defer o.st.mu.Unlock()
	var out []*sync_entity.SyncObject
	for _, row := range o.st.rows {
		if row.UserID != userID || row.DeletedAt > 0 {
			continue
		}
		for _, kind := range kinds {
			if row.Kind == kind {
				cp := *row
				out = append(out, &cp)
				break
			}
		}
	}
	return out, nil
}

func (o *bundledFakeObjects) Save(_ context.Context, obj *sync_entity.SyncObject) error {
	o.st.mu.Lock()
	defer o.st.mu.Unlock()
	cp := *obj
	o.st.rows[o.st.rowKey(obj.UserID, obj.SyncID)] = &cp
	return nil
}

type bundledFakeStates struct {
	sync_repo.SyncStateRepo
	st *bundledFakeState
}

func (s *bundledFakeStates) LockAccountSeq(_ context.Context, _ int64) error {
	s.st.turn.Lock()
	defer s.st.turn.Unlock()
	for {
		s.st.mu.Lock()
		granted := s.st.granted
		s.st.mu.Unlock()
		ended := 0
		for _, event := range s.st.txLog.Events() {
			if event != testutils.TxBegin {
				ended++
			}
		}
		if ended >= granted {
			s.st.mu.Lock()
			s.st.granted++
			s.st.mu.Unlock()
			return nil
		}
		time.Sleep(time.Millisecond)
	}
}

func (s *bundledFakeStates) NextVersion(_ context.Context, _ int64, n int64) (int64, error) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	s.st.version += n
	return s.st.version, nil
}

type bundledFakePreinstalls struct {
	plugin_preinstall_repo.PreinstallRepo
	st *bundledFakeState
}

func (p *bundledFakePreinstalls) Find(_ context.Context, userID int64, pluginKey string) (*plugin_preinstall_entity.PluginPreinstall, error) {
	p.st.mu.Lock()
	defer p.st.mu.Unlock()
	row := p.st.records[p.st.recordKey(userID, pluginKey)]
	if row == nil {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (p *bundledFakePreinstalls) Create(_ context.Context, row *plugin_preinstall_entity.PluginPreinstall) error {
	p.st.mu.Lock()
	defer p.st.mu.Unlock()
	key := p.st.recordKey(row.UserID, row.PluginKey)
	if _, ok := p.st.records[key]; ok {
		return nil
	}
	cp := *row
	p.st.nextID++
	cp.ID = p.st.nextID
	p.st.records[key] = &cp
	return nil
}

type bundledFakeFiles struct {
	plugin_ui_repo.FileRepo
	st *bundledFakeState
}

func (f *bundledFakeFiles) Find(_ context.Context, userID int64, sha string) (*plugin_ui_entity.PluginUIFile, error) {
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	row := f.st.files[f.st.fileKey(userID, sha)]
	if row == nil {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (f *bundledFakeFiles) FindBatch(_ context.Context, userID int64, shas []string) (map[string]*plugin_ui_entity.PluginUIFile, error) {
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	out := map[string]*plugin_ui_entity.PluginUIFile{}
	for _, sha := range shas {
		if row := f.st.files[f.st.fileKey(userID, sha)]; row != nil {
			cp := *row
			out[sha] = &cp
		}
	}
	return out, nil
}

func (f *bundledFakeFiles) Create(_ context.Context, row *plugin_ui_entity.PluginUIFile) error {
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	key := f.st.fileKey(row.UserID, row.SHA256)
	if _, ok := f.st.files[key]; ok {
		return nil
	}
	cp := *row
	f.st.nextID++
	cp.ID = f.st.nextID
	f.st.files[key] = &cp
	return nil
}

func (f *bundledFakeFiles) TouchReferenced(_ context.Context, userID int64, sha string, nowMs int64) error {
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	if row := f.st.files[f.st.fileKey(userID, sha)]; row != nil {
		row.LastReferencedAt = nowMs
	}
	return nil
}

func (f *bundledFakeFiles) SumSizeByUser(_ context.Context, userID int64) (int64, error) {
	f.st.mu.Lock()
	defer f.st.mu.Unlock()
	var total int64
	for _, row := range f.st.files {
		if row.UserID == userID {
			total += row.Size
		}
	}
	return total, nil
}

func (s *bundledFakeState) rowKey(userID int64, syncID string) string {
	return strconv.FormatInt(userID, 10) + ":" + syncID
}

func (s *bundledFakeState) recordKey(userID int64, pluginKey string) string {
	return strconv.FormatInt(userID, 10) + ":" + pluginKey
}

func (s *bundledFakeState) fileKey(userID int64, sha string) string {
	return strconv.FormatInt(userID, 10) + ":" + sha
}

func (s *bundledFakeState) row(userID int64, syncID string) *sync_entity.SyncObject {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.rows[s.rowKey(userID, syncID)]
	if row == nil {
		return nil
	}
	cp := *row
	return &cp
}

func (s *bundledFakeState) putRow(row *sync_entity.SyncObject) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *row
	s.rows[s.rowKey(row.UserID, row.SyncID)] = &cp
}

func (s *bundledFakeState) deleteRow(userID int64, syncID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rows, s.rowKey(userID, syncID))
}

func (s *bundledFakeState) rowCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.rows)
}

func (s *bundledFakeState) recordCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.records)
}

func (s *bundledFakeState) hasRecord(userID int64, pluginKey string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.records[s.recordKey(userID, pluginKey)]
	return ok
}

// bundledTestFixture 把仓储替身、广播记录与服务装在一起。
type bundledTestFixture struct {
	t   *testing.T
	ctx context.Context
	st  *bundledFakeState
	dir string
	cfg Config

	mu          sync.Mutex
	broadcasted []int64
}

func newBundledTestFixture(t *testing.T, plugins ...bundled.Plugin) *bundledTestFixture {
	t.Helper()
	testutils.Redis(t)
	ctx, txLog := testutils.TxDatabase(t)
	st := newBundledFakeState(t, txLog)
	f := &bundledTestFixture{
		t:   t,
		ctx: ctx,
		st:  st,
		dir: t.TempDir(),
		cfg: Config{
			Bundled: plugins,
			Now:     func() int64 { return int64(1700000000000) },
		},
	}
	orgwrite.SetBroadcaster(func(_ context.Context, userID int64, version int64) {
		if userID == bundledTestUserID {
			f.mu.Lock()
			f.broadcasted = append(f.broadcasted, version)
			f.mu.Unlock()
		}
	})
	t.Cleanup(func() { orgwrite.SetBroadcaster(nil) })
	return f
}

func (f *bundledTestFixture) svc(mutate func(*Config)) *pluginUISvc {
	f.t.Helper()
	cfg := f.cfg
	cfg.DataDir = f.dir
	if mutate != nil {
		mutate(&cfg)
	}
	return newService(cfg)
}

func (f *bundledTestFixture) takeBroadcasts() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]int64(nil), f.broadcasted...)
	f.broadcasted = nil
	return out
}

func TestEnsureBundled_FreshAccountGetsEnabledPluginWithReadableFilesAndListing(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", true)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	callCtx := f.ctx

	require.NoError(t, svc.EnsureBundled(callCtx, bundledTestUserID))

	row := f.st.row(bundledTestUserID, p.SyncID())
	require.NotNil(t, row, "应创建预装插件行")
	assert.True(t, f.st.hasRecord(bundledTestUserID, p.Key), "应写入预装记录")
	assert.Equal(t, sync_entity.KindPlugin, row.Kind)
	assert.Equal(t, int64(1), row.Version)
	assert.Equal(t, orgwrite.ServerOriginFingerprint, row.OriginFingerprint)
	assert.Equal(t, int64(1700000000000), row.Createtime)
	assert.NoError(t, syncwire.GuardPayload(sync_entity.KindPlugin, []byte(row.Payload)), "生成的载荷必须通过守卫")

	var payload syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &payload))
	assert.Equal(t, p.Key, payload.Key)
	assert.Equal(t, "1.0.0", payload.Version)
	assert.True(t, payload.Enabled)
	assert.True(t, payload.AutoGrant)
	assert.Equal(t, syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}, payload.Placement)
	assert.Equal(t, p.Source(), payload.Source)
	assert.Empty(t, payload.Source.Commit, "未发布的附带版本只有内容哈希")
	assert.Equal(t, p.ContentHash, payload.Source.SHA256)
	assert.Equal(t, map[string]string{"theme": "dark"}, payload.Config)
	require.NotNil(t, payload.Manifest.UI)
	assert.Equal(t, []syncwire.PluginUIClaim{{Placement: "tag", Name: "demo-box"}}, payload.Manifest.UI.Claims)
	assert.Equal(t, []int64{1}, f.takeBroadcasts())

	entrySHA, _ := bundledFileSHA(t, p, "ui/index.html")
	opened, err := svc.OpenFile(callCtx, bundledTestUserID, entrySHA)
	require.NoError(t, err)
	body := make([]byte, opened.Size)
	_, err = opened.File.Read(body)
	require.NoError(t, err)
	require.NoError(t, opened.File.Close())
	assert.Equal(t, "<!doctype html><p>widget</p>", string(body))

	list, err := svc.ListEnabledUI(callCtx, bundledTestUserID)
	require.NoError(t, err)
	require.Len(t, list.Plugins, 1)
	assert.Equal(t, p.SyncID(), list.Plugins[0].SyncID)
	assert.Equal(t, p.Key, list.Plugins[0].Key)
	assert.Equal(t, payload.Manifest.UI.Claims, list.Plugins[0].UI.Claims)

	entries, err := os.ReadDir(svc.tempDir())
	if err == nil {
		assert.Empty(t, entries, "解压与落盘的临时文件都要清理")
	}
}

func TestEnsureBundled_SecondCallCreatesNothingAndDoesNotUnpack(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	ctx := f.ctx

	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
	before := f.st.row(bundledTestUserID, p.SyncID())
	f.takeBroadcasts()
	require.NoError(t, os.RemoveAll(svc.tempDir()))

	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))

	after := f.st.row(bundledTestUserID, p.SyncID())
	require.NotNil(t, after)
	assert.Equal(t, before.Payload, after.Payload)
	assert.Equal(t, before.Version, after.Version)
	assert.Empty(t, f.takeBroadcasts())
	assert.Equal(t, 1, f.st.rowCount())
	assert.True(t, f.st.hasRecord(bundledTestUserID, p.Key))
	_, statErr := os.Stat(svc.tempDir())
	assert.True(t, errors.Is(statErr, os.ErrNotExist), "没有要创建的就不解开归档、不建临时目录")
}

func TestEnsureBundled_DisabledAndUninstalledNeverComeBackEvenAfterTombstonePurge(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	ctx := f.ctx
	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
	f.takeBroadcasts()

	t.Run("disabled stays disabled", func(t *testing.T) {
		row := f.st.row(bundledTestUserID, p.SyncID())
		var payload syncwire.PluginPayload
		require.NoError(t, json.Unmarshal([]byte(row.Payload), &payload))
		payload.Enabled = false
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		row.Payload = string(raw)
		f.st.putRow(row)

		require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
		after := f.st.row(bundledTestUserID, p.SyncID())
		assert.Equal(t, row.Payload, after.Payload)
		assert.Equal(t, row.Version, after.Version)
		assert.Empty(t, f.takeBroadcasts())
	})

	t.Run("uninstalled tombstone is not revived", func(t *testing.T) {
		row := f.st.row(bundledTestUserID, p.SyncID())
		row.DeletedAt = 1700000001000
		f.st.putRow(row)

		require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
		after := f.st.row(bundledTestUserID, p.SyncID())
		require.NotNil(t, after)
		assert.Equal(t, int64(1700000001000), after.DeletedAt)
		assert.Equal(t, row.Version, after.Version)
		assert.Empty(t, f.takeBroadcasts())
	})

	t.Run("tombstone purged is still not reinstalled", func(t *testing.T) {
		f.st.deleteRow(bundledTestUserID, p.SyncID())

		require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
		assert.Nil(t, f.st.row(bundledTestUserID, p.SyncID()))
		assert.True(t, f.st.hasRecord(bundledTestUserID, p.Key))
		assert.Empty(t, f.takeBroadcasts())
	})
}

func TestEnsureBundled_ExistingLivePluginWithSameKeyIsLeftAlone(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	ctx := f.ctx

	other := &sync_entity.SyncObject{
		UserID: bundledTestUserID, Kind: sync_entity.KindPlugin, SyncID: "custom-1",
		Version: 5, Payload: `{"key":"demo-widget","name":"Custom","enabled":true}`, DeletedAt: 0,
	}
	f.st.putRow(other)

	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))

	assert.Nil(t, f.st.row(bundledTestUserID, p.SyncID()), "标识相同时不加入预装的那一份")
	kept := f.st.row(bundledTestUserID, "custom-1")
	require.NotNil(t, kept)
	assert.Equal(t, other.Payload, kept.Payload)
	assert.Equal(t, other.Version, kept.Version)
	assert.True(t, f.st.hasRecord(bundledTestUserID, p.Key))
	assert.Empty(t, f.takeBroadcasts())
	_, statErr := os.Stat(svc.tempDir())
	assert.True(t, errors.Is(statErr, os.ErrNotExist), "只写记录时不需解包")
}

func TestEnsureBundled_ContentAlreadyClaimedCreatesDisabledRowAndLeavesOccupant(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	ctx := f.ctx

	occupant := &sync_entity.SyncObject{
		UserID: bundledTestUserID, Kind: sync_entity.KindPlugin, SyncID: "other-1", Version: 3,
		Payload: `{"key":"other-plugin","name":"Other","enabled":true,"manifest":{"ui":{"api":1,"claims":[{"placement":"tag","name":"demo-box"}]}}}`,
	}
	f.st.putRow(occupant)

	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))

	row := f.st.row(bundledTestUserID, p.SyncID())
	require.NotNil(t, row)
	var payload syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &payload))
	assert.False(t, payload.Enabled, "占用者已启用时，预装的这份以停用状态加入")
	assert.True(t, payload.AutoGrant)

	kept := f.st.row(bundledTestUserID, "other-1")
	require.NotNil(t, kept)
	assert.Equal(t, occupant.Payload, kept.Payload)
	assert.Equal(t, occupant.Version, kept.Version)
	assert.Equal(t, []int64{1}, f.takeBroadcasts())
}

func TestEnsureBundled_ConcurrentCallsProduceOneRowAndOneRecord(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	f.st.readDelay = 20 * time.Millisecond
	ctx := f.ctx
	replicaA := f.svc(nil)
	replicaB := f.svc(nil)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, svc := range []*pluginUISvc{replicaA, replicaB} {
		wg.Add(1)
		go func(svc *pluginUISvc) {
			defer wg.Done()
			errs <- svc.EnsureBundled(ctx, bundledTestUserID)
		}(svc)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "并发时落败的一方不应报错")
	}
	assert.Equal(t, 1, f.st.rowCount(), "只产生一行插件")
	assert.Equal(t, 1, f.st.recordCount(), "只产生一条预装记录")
	assert.Len(t, f.takeBroadcasts(), 1, "只有真正写入的那一方广播一次")
}

// 安装与文件回收靠账号锁互斥地改同一批界面文件；预装绕过它，刚写好的文件会被对方删掉。
func TestEnsureBundled_WaitsForTheAccountLockAndRetriesLater(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(nil)
	svc.limits.bundledLockWait = 50 * time.Millisecond

	unlock, err := lockAccount(f.ctx, bundledTestUserID, time.Minute)
	require.NoError(t, err)
	require.Error(t, svc.EnsureBundled(f.ctx, bundledTestUserID))
	assert.Zero(t, f.st.rowCount())
	assert.Zero(t, f.st.recordCount(), "没拿到锁不算预装过")

	unlock()
	require.NoError(t, svc.EnsureBundled(f.ctx, bundledTestUserID))
	assert.Equal(t, 1, f.st.rowCount())
	assert.Equal(t, 1, f.st.recordCount())
	again, err := lockAccount(f.ctx, bundledTestUserID, time.Minute)
	require.NoError(t, err, "用完要放开锁")
	again()
}

func TestEnsureBundled_StorageFailureLeavesNeitherRowNorRecord(t *testing.T) {
	t.Run("quota exceeded", func(t *testing.T) {
		p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
		f := newBundledTestFixture(t, p)
		svc := f.svc(func(c *Config) { c.MaxAccountBytes = 1 })

		err := svc.EnsureBundled(f.ctx, bundledTestUserID)
		require.Error(t, err)
		assert.Zero(t, f.st.rowCount())
		assert.Zero(t, f.st.recordCount())
		assert.Empty(t, f.takeBroadcasts())
		assert.NoDirExists(t, svc.accountDir(bundledTestUserID))
		require.ErrorIs(t, err, errStorageFull)
		assert.ErrorContains(t, err, p.Key, "调用方按它记日志，要说得出是哪个插件")
	})

	t.Run("disk error", func(t *testing.T) {
		p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
		f := newBundledTestFixture(t, p)
		blocked := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, os.WriteFile(blocked, []byte("x"), 0o600))
		f.dir = blocked
		svc := f.svc(nil)

		err := svc.EnsureBundled(f.ctx, bundledTestUserID)
		require.Error(t, err)
		assert.Zero(t, f.st.rowCount())
		assert.Zero(t, f.st.recordCount())
		assert.Empty(t, f.takeBroadcasts())
	})
}

func TestEnsureBundled_NeverTouchesTheNetworkOrGit(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(func(c *Config) {
		c.LookupIP = func(context.Context, string) ([]net.IPAddr, error) {
			t.Error("EnsureBundled 不应解析来源域名")
			return nil, errors.New("network forbidden")
		}
		c.Dial = func(context.Context, string, string) (net.Conn, error) {
			t.Error("EnsureBundled 不应建立网络连接")
			return nil, errors.New("network forbidden")
		}
	})
	t.Setenv("PATH", t.TempDir())

	require.NoError(t, svc.EnsureBundled(f.ctx, bundledTestUserID))
	assert.Equal(t, 1, f.st.rowCount())
	assert.True(t, f.st.hasRecord(bundledTestUserID, p.Key))
}

func TestEnsureBundled_BundledRowWithUnpublishedSourceAndPreviewUpdateUsesNormalSourceError(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	svc := f.svc(func(c *Config) {
		c.LookupIP = func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		c.Dial = func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("source unavailable")
		}
	})
	ctx := f.ctx
	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))

	row := f.st.row(bundledTestUserID, p.SyncID())
	require.NotNil(t, row)
	var payload syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &payload))
	assert.Empty(t, payload.Source.Commit)
	assert.Equal(t, p.ContentHash, payload.Source.SHA256)
	assert.NoError(t, syncwire.GuardPayload(sync_entity.KindPlugin, []byte(row.Payload)))

	list, err := svc.ListEnabledUI(ctx, bundledTestUserID)
	require.NoError(t, err)
	require.Len(t, list.Plugins, 1)

	_, err = svc.Preview(ctx, bundledTestUserID, syncwire.PluginPreviewRequest{
		SyncID: p.SyncID(), Source: payload.Source,
	})
	require.Error(t, err)
	assert.Equal(t, code.PluginSourceUnavailable, bizCode(err), "官方来源还没发布时给正常的来源错误")
}

func TestInstall_BundledSyncIDAfterUninstallIsDeletedBeforeNetworkAndMarketStillWorks(t *testing.T) {
	p := makeBundledPlugin(t, "demo-widget", "1.0.0", "demo-box", false)
	f := newBundledTestFixture(t, p)
	var dialed bool
	svc := f.svc(func(c *Config) {
		c.LookupIP = func(context.Context, string) ([]net.IPAddr, error) {
			dialed = true
			return nil, errors.New("network forbidden")
		}
		c.Dial = func(context.Context, string, string) (net.Conn, error) {
			dialed = true
			return nil, errors.New("network forbidden")
		}
	})
	ctx := f.ctx
	require.NoError(t, svc.EnsureBundled(ctx, bundledTestUserID))
	f.takeBroadcasts()

	// 卸载并清掉删除记录，只留下预装记录。
	f.st.deleteRow(bundledTestUserID, p.SyncID())

	_, err := svc.Install(ctx, bundledTestUserID, syncwire.PluginInstallRequest{
		SyncID: p.SyncID(), Key: p.Key,
		Source: syncwire.PluginSourceRef{
			Type: syncwire.PluginSourceIndex, Archive: "https://example.com/demo.tar.gz",
			SHA256: strings.Repeat("a", 64),
		},
	})
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.OrgObjectDeleted, httpErr.Code)
	assert.Equal(t, 409, httpErr.Status)
	assert.False(t, dialed, "在触网之前就应拒绝")

	// 从市场装同一个插件但不在请求里带同步标识：照常拿到自己的标识。
	// 用一个在本机 hub 上提供归档的来源，避免真实网络。
	h := newHub(t)
	marketFiles := pluginFiles("demo-widget", "1.0.0", nil)
	url, sha := h.serve("/market-demo.tar.gz", archiveOf(t, marketFiles))
	marketSvc := f.svcWithHub(h)
	preview, err := marketSvc.Preview(ctx, bundledTestUserID, syncwire.PluginPreviewRequest{
		Key:    "demo-widget",
		Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex, Archive: url, SHA256: sha},
	})
	require.NoError(t, err)
	got, err := marketSvc.Install(ctx, bundledTestUserID, syncwire.PluginInstallRequest{
		Key: preview.Key, Source: preview.Source, Files: preview.Manifest.UI.Files(),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, got.SyncID)
	assert.NotEqual(t, p.SyncID(), got.SyncID)
	assert.Nil(t, f.st.row(bundledTestUserID, p.SyncID()))
	assert.NotNil(t, f.st.row(bundledTestUserID, got.SyncID), "市场装回来的是另一份，标识不与预装相同")
}

// svcWithHub 造一个接到测试 hub 的服务（测试用的来源站有自己的证书）。
func (f *bundledTestFixture) svcWithHub(h *hub) *pluginUISvc {
	f.t.Helper()
	cfg := f.cfg
	cfg.DataDir = f.dir
	cfg.LookupIP = h.lookup
	cfg.Dial = h.dial
	roots := x509.NewCertPool()
	roots.AddCert(h.srv.Certificate())
	cfg.RootCAs = roots
	cfg.SSLCAInfo = h.caFile
	return newService(cfg)
}
