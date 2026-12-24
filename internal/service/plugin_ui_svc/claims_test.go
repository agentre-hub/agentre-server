package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

var (
	tagDemo   = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "demo-chart"}
	fenceDemo = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementFence, Name: "demo"}
)

// uiRow 是账号里一个接管 claims 的插件；没有 claims 时它没有界面。
func uiRow(t *testing.T, syncID, name string, enabled bool, claims ...syncwire.PluginUIClaim) *sync_entity.SyncObject {
	t.Helper()
	p := syncwire.PluginPayload{
		Key: syncID, Name: name, Version: "1.0.0", Enabled: enabled,
		Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: hubURL + "/" + syncID + ".git"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	}
	if len(claims) > 0 {
		p.Manifest.UI = &syncwire.PluginManifestUI{API: 1, Claims: claims, UnsupportedPlacements: []string{"sidebar"}}
	}
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	return &sync_entity.SyncObject{UserID: testUserID, SyncID: syncID, Kind: sync_entity.KindPlugin, Version: 3, Payload: string(raw)}
}

func enabledIn(t *testing.T, obj *sync_entity.SyncObject) bool {
	t.Helper()
	var p syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(obj.Payload), &p))
	return p.Enabled
}

func (f *installFixture) listsPlugins(times int, rows ...*sync_entity.SyncObject) *gomock.Call {
	return f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindPlugin}).
		DoAndReturn(func(context.Context, int64, []string) ([]*sync_entity.SyncObject, error) {
			out := make([]*sync_entity.SyncObject, len(rows))
			for i, row := range rows {
				cp := *row
				out[i] = &cp
			}
			return out, nil
		}).Times(times)
}

func (f *installFixture) storesFiles() {
	f.files.EXPECT().FindBatch(gomock.Any(), testUserID, gomock.Any()).Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
	f.files.EXPECT().SumSizeByUser(gomock.Any(), testUserID).Return(int64(0), nil)
	f.files.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)
}

// 名称不分大小写；停用的、没有界面的、只在「不支持的位置」上重合的都不算占用。
func TestPreviewAndInstall_ReportOccupantsAndChangeNothingWithoutConsent(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "1.0.0", map[string]any{"claims": []map[string]string{
		{"placement": "tag", "name": "demo-chart"}, {"placement": "fence", "name": "demo"}, {"placement": "sidebar", "name": "x"},
	}}))
	rows := []*sync_entity.SyncObject{
		uiRow(t, "plug-b", "Chart B", true, syncwire.PluginUIClaim{Placement: "fence", Name: "Demo"}, syncwire.PluginUIClaim{Placement: "tag", Name: "other"}),
		uiRow(t, "plug-a", "Chart A", true, tagDemo),
		uiRow(t, "plug-off", "Off", false, tagDemo),
		uiRow(t, "plug-plain", "Plain", true),
		uiRow(t, "plug-cross", "Cross", true, syncwire.PluginUIClaim{Placement: "tag", Name: "demo"}, syncwire.PluginUIClaim{Placement: "sidebar", Name: "x"}),
	}
	want := []syncwire.PluginClaimConflict{
		{SyncID: "plug-a", Name: "Chart A", Claims: []syncwire.PluginUIClaim{tagDemo}},
		{SyncID: "plug-b", Name: "Chart B", Claims: []syncwire.PluginUIClaim{fenceDemo}},
	}

	f.listsPlugins(1, rows...)
	prev, err := f.svc.Preview(context.Background(), testUserID, syncwire.PluginPreviewRequest{Source: gitSource(r)})
	require.NoError(t, err)
	assert.Equal(t, want, prev.Conflicts)

	req := syncwire.PluginInstallRequest{Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files()}
	for name, consent := range map[string][]string{"none": nil, "only one of them": {"plug-a", "plug-off"}} {
		t.Run(name, func(t *testing.T) {
			// 界面文件与数据库都没有声明写入的期望：碰了就当场失败。
			f.listsPlugins(1, rows...)
			req.ReplaceSyncIDs = consent
			got, err := f.svc.Install(context.Background(), testUserID, req)
			require.NoError(t, err)
			assert.Equal(t, &syncwire.PluginInstallResult{Conflicts: want}, got)
			assert.Empty(t, f.broadcasted)
		})
	}

	t.Run("installed disabled takes no claim", func(t *testing.T) {
		f.storesFiles()
		f.listsPlugins(2, rows...)
		f.expectWriteTx(12)
		f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
		req.ReplaceSyncIDs, req.Disabled = nil, true
		got, err := f.svc.Install(context.Background(), testUserID, req)
		require.NoError(t, err)
		assert.Empty(t, got.Conflicts)
		assert.False(t, got.Payload.Enabled)
	})
}

// 接口版本高于当前支持的插件，界面不会运行：它既不该挤掉别人，也不该占着内容不让别人接管。
func TestClaimOccupants_UnsupportedInterfaceTakesNothing(t *testing.T) {
	newer := func(row *sync_entity.SyncObject) *sync_entity.SyncObject {
		var p syncwire.PluginPayload
		require.NoError(t, json.Unmarshal([]byte(row.Payload), &p))
		p.Manifest.UI.API = syncwire.PluginUIAPIVersion + 1
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		row.Payload = string(raw)
		return row
	}
	supported := &syncwire.PluginManifestUI{API: syncwire.PluginUIAPIVersion, Claims: []syncwire.PluginUIClaim{tagDemo}}
	unsupported := &syncwire.PluginManifestUI{API: syncwire.PluginUIAPIVersion + 1, Claims: []syncwire.PluginUIClaim{tagDemo}}
	current := uiRow(t, "plug-a", "Chart A", true, tagDemo)

	assert.Len(t, claimOccupants([]*sync_entity.SyncObject{current}, "plug-1", supported), 1)
	assert.Empty(t, claimOccupants([]*sync_entity.SyncObject{current}, "plug-1", unsupported))
	assert.Empty(t, claimOccupants([]*sync_entity.SyncObject{newer(uiRow(t, "plug-b", "Chart B", true, tagDemo))}, "plug-1", supported))
}

// 旧的先停用、新的后写入，各占一个版本号，同一个事务里完成；广播最高的那个。
func TestInstall_ReplacesConsentedOccupantsInOneTransaction(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "1.0.0", nil))
	prev, err := f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
	require.NoError(t, err)

	f.storesFiles()
	f.listsPlugins(2, uiRow(t, "plug-a", "Chart A", true, tagDemo), uiRow(t, "plug-b", "Chart B", true, fenceDemo))
	f.sqlMock.ExpectBegin()
	f.sqlMock.ExpectCommit()
	f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
	next := int64(20)
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Times(2).
		DoAndReturn(func(context.Context, int64, int64) (int64, error) { next++; return next, nil })
	var saved []*sync_entity.SyncObject
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Times(2).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		saved = append(saved, obj)
		return nil
	})

	got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
		Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files(),
		ReplaceSyncIDs: []string{"plug-a", "plug-b"},
	})
	require.NoError(t, err)
	assert.Empty(t, got.Conflicts)
	require.Len(t, saved, 2, "同意过但没有占用的不动")
	assert.Equal(t, "plug-a", saved[0].SyncID)
	assert.Equal(t, int64(21), saved[0].Version)
	assert.False(t, enabledIn(t, saved[0]))
	assert.Equal(t, got.SyncID, saved[1].SyncID)
	assert.Equal(t, int64(22), got.Version)
	assert.True(t, enabledIn(t, saved[1]))
	assert.Equal(t, []int64{22}, f.broadcasted)
}

// 更新多接管一项时同样要核对，自己原来占着的不算；停用着的插件更新后仍然停用，不核对。
func TestPreviewAndInstall_UpdateChecksNewClaimsOnlyWhenEnabled(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "2.0.0", map[string]any{"claims": []map[string]string{
		{"placement": "tag", "name": "demo-chart"}, {"placement": "fence", "name": "demo"},
	}}))
	other := uiRow(t, "plug-b", "Chart B", true, fenceDemo)
	want := []syncwire.PluginClaimConflict{{SyncID: "plug-b", Name: "Chart B", Claims: []syncwire.PluginUIClaim{fenceDemo}}}
	for name, enabled := range map[string]bool{"enabled": true, "disabled": false} {
		t.Run(name, func(t *testing.T) {
			self := uiRow(t, "demo-chart", "Demo", enabled, tagDemo)
			f.objects.EXPECT().Find(gomock.Any(), testUserID, "demo-chart").Return(self, nil).Times(2)
			if !enabled {
				prev, err := f.preview(syncwire.PluginPreviewRequest{SyncID: "demo-chart", Source: gitSource(r)})
				require.NoError(t, err)
				assert.Empty(t, prev.Conflicts)
				f.storesFiles()
				f.listsPlugins(1, self, other)
				f.expectWriteTx(12)
				f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "demo-chart").Return(self, nil)
				f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
				got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
					SyncID: "demo-chart", Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files(),
				})
				require.NoError(t, err)
				assert.Empty(t, got.Conflicts)
				return
			}
			f.listsPlugins(2, self, other)
			prev, err := f.svc.Preview(context.Background(), testUserID, syncwire.PluginPreviewRequest{SyncID: "demo-chart", Source: gitSource(r)})
			require.NoError(t, err)
			assert.Equal(t, want, prev.Conflicts)
			got, err := f.svc.Install(context.Background(), testUserID, syncwire.PluginInstallRequest{
				SyncID: "demo-chart", Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files(),
			})
			require.NoError(t, err)
			assert.Equal(t, &syncwire.PluginInstallResult{Conflicts: want}, got)
		})
	}
}

func TestEnable_ConflictThenReplace(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	self := uiRow(t, "plug-1", "Demo", false, tagDemo)
	occupant := uiRow(t, "plug-a", "Chart A", true, tagDemo)

	f.sqlMock.ExpectBegin()
	f.sqlMock.ExpectCommit()
	f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "plug-1").Return(self, nil)
	f.listsPlugins(1, self, occupant)
	got, err := f.svc.Enable(context.Background(), testUserID, syncwire.PluginEnableRequest{SyncID: "plug-1"})
	require.NoError(t, err)
	assert.Equal(t, &syncwire.PluginEnableResult{Conflicts: []syncwire.PluginClaimConflict{
		{SyncID: "plug-a", Name: "Chart A", Claims: []syncwire.PluginUIClaim{tagDemo}},
	}}, got)
	assert.Empty(t, f.broadcasted)

	f.sqlMock.ExpectBegin()
	f.sqlMock.ExpectCommit()
	f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "plug-1").Return(self, nil)
	f.listsPlugins(1, self, occupant)
	next := int64(30)
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Times(2).
		DoAndReturn(func(context.Context, int64, int64) (int64, error) { next++; return next, nil })
	states := map[string]bool{}
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Times(2).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		states[obj.SyncID] = enabledIn(t, obj)
		return nil
	})
	got, err = f.svc.Enable(context.Background(), testUserID, syncwire.PluginEnableRequest{
		SyncID: "plug-1", ReplaceSyncIDs: []string{"plug-a"},
	})
	require.NoError(t, err)
	assert.Equal(t, &syncwire.PluginEnableResult{Version: 32}, got)
	assert.Equal(t, map[string]bool{"plug-a": false, "plug-1": true}, states)
	assert.Equal(t, []int64{32}, f.broadcasted)
}

func TestEnable_AlreadyEnabledWritesNothingAndRefusesOtherObjects(t *testing.T) {
	h := newHub(t)
	f := newInstallFixture(t, h)
	deleted := uiRow(t, "plug-1", "Demo", false, tagDemo)
	deleted.DeletedAt = 1
	project := uiRow(t, "plug-1", "Demo", false, tagDemo)
	project.Kind = sync_entity.KindProject
	for name, tc := range map[string]struct {
		row    *sync_entity.SyncObject
		code   int
		status int
	}{
		"already enabled": {row: uiRow(t, "plug-1", "Demo", true, tagDemo)},
		"missing":         {nil, code.OrgObjectNotFound, http.StatusNotFound},
		"other kind":      {project, code.OrgObjectNotFound, http.StatusNotFound},
		"deleted":         {deleted, code.OrgObjectDeleted, http.StatusConflict},
		"without a UI":    {uiRow(t, "plug-1", "Demo", false), code.InvalidParameter, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			f.sqlMock.ExpectBegin()
			f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
			f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, "plug-1").Return(tc.row, nil)
			if tc.code == 0 {
				f.sqlMock.ExpectCommit()
			} else {
				f.sqlMock.ExpectRollback()
			}
			got, err := f.svc.Enable(context.Background(), testUserID, syncwire.PluginEnableRequest{SyncID: "plug-1"})
			assert.Empty(t, f.broadcasted)
			if tc.code == 0 {
				require.NoError(t, err)
				assert.Equal(t, &syncwire.PluginEnableResult{Version: 3}, got)
				return
			}
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, tc.code, httpErr.Code)
			assert.Equal(t, tc.status, httpErr.Status)
		})
	}
}

// accountStore 是一份内存里的账号：LockAccountSeq 像数据库的行锁一样持到事务结束。
type accountStore struct {
	sync_repo.SyncObjectRepo
	sync_repo.SyncStateRepo
	txLog   *testutils.TxLog
	turn    sync.Mutex
	granted int

	mu      sync.Mutex
	rows    map[string]*sync_entity.SyncObject
	version int64
}

func (a *accountStore) LockAccountSeq(context.Context, int64) error {
	a.turn.Lock()
	defer a.turn.Unlock()
	for {
		ended := 0
		for _, event := range a.txLog.Events() {
			if event != testutils.TxBegin {
				ended++
			}
		}
		if ended >= a.granted {
			a.granted++
			return nil
		}
		time.Sleep(time.Millisecond)
	}
}

func (a *accountStore) NextVersion(_ context.Context, _, n int64) (int64, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.version += n
	return a.version, nil
}

func (a *accountStore) FindForUpdate(_ context.Context, _ int64, syncID string) (*sync_entity.SyncObject, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	row := *a.rows[syncID]
	return &row, nil
}

func (a *accountStore) ListByKinds(context.Context, int64, []string) ([]*sync_entity.SyncObject, error) {
	a.mu.Lock()
	out := make([]*sync_entity.SyncObject, 0, len(a.rows))
	for _, row := range a.rows {
		cp := *row
		out = append(out, &cp)
	}
	a.mu.Unlock()
	// 读与写之间留出空当：没有锁时另一个副本一定会读到同一份旧状态。
	time.Sleep(50 * time.Millisecond)
	return out, nil
}

func (a *accountStore) Save(_ context.Context, obj *sync_entity.SyncObject) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := *obj
	a.rows[obj.SyncID] = &cp
	return nil
}

func TestEnable_TwoReplicasCannotBothTakeTheSameClaim(t *testing.T) {
	ctx, txLog := testutils.TxDatabase(t)
	store := &accountStore{txLog: txLog, version: 10, rows: map[string]*sync_entity.SyncObject{
		"plug-1": uiRow(t, "plug-1", "One", false, tagDemo),
		"plug-2": uiRow(t, "plug-2", "Two", false, tagDemo),
	}}
	prevObjects, prevStates := sync_repo.SyncObject(), sync_repo.SyncState()
	sync_repo.RegisterSyncObject(store)
	sync_repo.RegisterSyncState(store)
	orgwrite.SetBroadcaster(func(context.Context, int64, int64) {})
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(prevObjects)
		sync_repo.RegisterSyncState(prevStates)
		orgwrite.SetBroadcaster(nil)
	})

	results := map[string]*syncwire.PluginEnableResult{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, syncID := range []string{"plug-1", "plug-2"} {
		replica := newService(Config{DataDir: t.TempDir()})
		wg.Go(func() {
			got, err := replica.Enable(ctx, testUserID, syncwire.PluginEnableRequest{SyncID: syncID})
			mu.Lock()
			defer mu.Unlock()
			assert.NoError(t, err)
			results[syncID] = got
		})
	}
	wg.Wait()

	winner, loser := "plug-1", "plug-2"
	if len(results[winner].Conflicts) > 0 {
		winner, loser = loser, winner
	}
	assert.Equal(t, int64(11), results[winner].Version)
	require.Len(t, results[loser].Conflicts, 1)
	assert.Equal(t, winner, results[loser].Conflicts[0].SyncID)
	assert.True(t, enabledIn(t, store.rows[winner]))
	assert.False(t, enabledIn(t, store.rows[loser]))
}

// 索引条目里的压缩包地址与直接给出的来源同一套核对：不接受账号信息，也不触网。
func TestPreview_IndexEntryArchiveIsCheckedLikeADirectSource(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	_, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.0.0", nil)))
	index := []byte(`{"plugins":[{"id":"demo-chart","archive":"https://user:pass@example.com/demo.tar.gz","sha256":"` + sha + `"}]}`)
	indexURL, _ := h.serve("/index.json", index)
	r := h.repo("market")
	r.commit(map[string]string{"index.json": string(index)})
	for name, url := range map[string]string{"https index": indexURL, "git index": r.url} {
		t.Run(name, func(t *testing.T) {
			_, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", URL: url}})
			assert.Equal(t, code.PluginSourceRefused, bizCode(err))
		})
	}
}
