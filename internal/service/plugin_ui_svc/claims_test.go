package plugin_ui_svc

import (
	"encoding/json"
	"math"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

const claimsNowMs = int64(1700000000000)

var (
	tagDemo   = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "demo-chart"}
	tagOther  = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementTag, Name: "other"}
	fenceDemo = syncwire.PluginUIClaim{Placement: syncwire.PluginUIPlacementFence, Name: "demo"}
)

// uiRow 是账号里一个在 claimedAt 被选择、接管 claims 的插件；没有 claims 时它没有界面。
func uiRow(t *testing.T, syncID, name string, enabled bool, claimedAt int64, claims ...syncwire.PluginUIClaim) *sync_entity.SyncObject {
	t.Helper()
	p := syncwire.PluginPayload{
		Key: syncID, Name: name, Version: "1.0.0", Enabled: enabled, ClaimedAt: claimedAt,
		Source:    syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: hubURL + "/" + syncID + ".git"},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	}
	if len(claims) > 0 {
		p.Manifest.UI = &syncwire.PluginManifestUI{
			API: 1, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: entrySHA, Size: int64(len(entryHTML))}, Claims: claims,
		}
	}
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	return &sync_entity.SyncObject{UserID: testUserID, SyncID: syncID, Kind: sync_entity.KindPlugin, Version: 3, Payload: string(raw)}
}

func payloadOf(t *testing.T, row *sync_entity.SyncObject) syncwire.PluginPayload {
	t.Helper()
	require.NotNil(t, row)
	var p syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &p))
	return p
}

func editRow(t *testing.T, row *sync_entity.SyncObject, edit func(*syncwire.PluginPayload)) *sync_entity.SyncObject {
	t.Helper()
	p := payloadOf(t, row)
	edit(&p)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	row.Payload = string(raw)
	return row
}

// needsNewerAPI 把 row 的界面改成当前版本还不支持的接口版本。
func needsNewerAPI(t *testing.T, row *sync_entity.SyncObject) *sync_entity.SyncObject {
	return editRow(t, row, func(p *syncwire.PluginPayload) { p.Manifest.UI.API = syncwire.PluginUIAPIVersion + 1 })
}

type claimOwners = map[syncwire.PluginUIClaim]string

// owners 读 /v1/plugins/ui 的结果：每一项内容由谁显示。
func (f *bundledTestFixture) owners(svc *pluginUISvc) claimOwners {
	f.t.Helper()
	list, err := svc.ListEnabledUI(f.ctx, testUserID)
	require.NoError(f.t, err)
	out := claimOwners{}
	for _, p := range list.Plugins {
		assert.NotEmpty(f.t, p.UI.Claims, "一项都不显示的插件不列出")
		for _, claim := range p.UI.Claims {
			assert.NotContains(f.t, out, claim, "任意两个不重叠")
			out[claim] = p.SyncID
		}
	}
	return out
}

func claimsUI(claims ...syncwire.PluginUIClaim) map[string]any {
	list := make([]map[string]string, 0, len(claims))
	for _, c := range claims {
		list = append(list, map[string]string{"placement": c.Placement, "name": c.Name})
	}
	return map[string]any{"claims": list}
}

// served 把一个只有界面的插件打成压缩包放到 hub 上。
func served(t *testing.T, h *hub, version string, claims ...syncwire.PluginUIClaim) syncwire.PluginSourceRef {
	t.Helper()
	url, sha := h.serve("/demo-"+version+".tar.gz", archiveOf(t, pluginFiles("demo-chart", version, claimsUI(claims...))))
	return syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex, Archive: url, SHA256: sha}
}

func (f *bundledTestFixture) previewOK(svc *pluginUISvc, req syncwire.PluginPreviewRequest) *syncwire.PluginPreview {
	f.t.Helper()
	got, err := svc.Preview(f.ctx, testUserID, req)
	require.NoError(f.t, err)
	return got
}

// install 按预览结果确认安装；edit 改请求里的其余字段。
func (f *bundledTestFixture) install(
	svc *pluginUISvc, prev *syncwire.PluginPreview, edit func(*syncwire.PluginInstallRequest),
) *syncwire.PluginInstallResult {
	f.t.Helper()
	req := syncwire.PluginInstallRequest{Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files()}
	if edit != nil {
		edit(&req)
	}
	got, err := svc.Install(f.ctx, testUserID, req)
	require.NoError(f.t, err)
	assert.Equal(f.t, got.Payload.ClaimedAt, payloadOf(f.t, f.st.row(testUserID, got.SyncID)).ClaimedAt, "应答与落库一致")
	return got
}

// 新装的只接走它声明的那一项，别的插件的定义不动；停用或卸载它之后自动还回去。
func TestInstall_TakesOverOnlyItsClaimsAndGivesThemBackWhenGone(t *testing.T) {
	h := newHub(t)
	f := newBundledTestFixture(t)
	svc := f.svcWithHub(h)
	r := h.repo("flow")
	r.commit(pluginFiles("demo-flow", "1.0.0", claimsUI(fenceDemo)))
	// 时钟回拨或另一个副本的时钟较快：已有的时间比此刻还晚，新选择仍然排在它后面。
	cards := uiRow(t, "plug-a", "Chart A", true, claimsNowMs+5000, tagDemo, fenceDemo)
	f.st.putRow(cards)
	require.Equal(t, claimOwners{tagDemo: "plug-a", fenceDemo: "plug-a"}, f.owners(svc))

	prev := f.previewOK(svc, syncwire.PluginPreviewRequest{Source: gitSource(r)})
	assert.Equal(t, []syncwire.PluginTakeover{
		{SyncID: "plug-a", Name: "Chart A", Claims: []syncwire.PluginUIClaim{fenceDemo}},
	}, prev.Takeovers)

	got := f.install(svc, prev, nil)
	assert.True(t, got.Payload.Enabled)
	assert.Equal(t, claimsNowMs+5001, got.Payload.ClaimedAt)
	assert.Equal(t, claimOwners{tagDemo: "plug-a", fenceDemo: got.SyncID}, f.owners(svc))
	assert.Equal(t, cards, f.st.row(testUserID, "plug-a"), "原来的插件不停用，也不产生新版本")
	assert.Equal(t, []int64{got.Version}, f.takeBroadcasts())

	installed := f.st.row(testUserID, got.SyncID)
	f.st.putRow(editRow(t, f.st.row(testUserID, got.SyncID), func(p *syncwire.PluginPayload) { p.Enabled = false }))
	assert.Equal(t, claimOwners{tagDemo: "plug-a", fenceDemo: "plug-a"}, f.owners(svc), "停用后还回去")

	installed.DeletedAt = claimsNowMs
	f.st.putRow(installed)
	assert.Equal(t, claimOwners{tagDemo: "plug-a", fenceDemo: "plug-a"}, f.owners(svc), "卸载后还回去")
}

// claimed_at 由请求带来（登录合并）时不能晚于 server 的时间；不启用的安装不算一次选择。
func TestInstall_ClaimedAt(t *testing.T) {
	h := newHub(t)
	source := served(t, h, "1.0.0", tagDemo)
	for name, tc := range map[string]struct {
		claimedAt int64
		disabled  bool
		want      int64
		owner     string // 与 plug-a（claimsNowMs-1000）争的那一项归谁；空表示新装的
	}{
		"chosen now":                        {want: claimsNowMs},
		"carried, earlier than the other":   {claimedAt: claimsNowMs - 2000, want: claimsNowMs - 2000, owner: "plug-a"},
		"carried, later than the other":     {claimedAt: claimsNowMs - 500, want: claimsNowMs - 500},
		"carried, ahead of the server":      {claimedAt: claimsNowMs + 60_000, want: claimsNowMs},
		"disabled":                          {disabled: true, want: 0, owner: "plug-a"},
		"disabled with a choice":            {disabled: true, claimedAt: claimsNowMs - 500, want: claimsNowMs - 500, owner: "plug-a"},
		"disabled with a choice from later": {disabled: true, claimedAt: math.MaxInt64, want: claimsNowMs, owner: "plug-a"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundledTestFixture(t)
			svc := f.svcWithHub(h)
			f.st.putRow(uiRow(t, "plug-a", "Chart A", true, claimsNowMs-1000, tagDemo))
			prev := f.previewOK(svc, syncwire.PluginPreviewRequest{Key: "demo-chart", Source: source})

			got := f.install(svc, prev, func(req *syncwire.PluginInstallRequest) {
				req.SyncID, req.ClaimedAt, req.Disabled = "local-1", tc.claimedAt, tc.disabled
			})
			assert.Equal(t, tc.want, got.Payload.ClaimedAt)
			assert.Equal(t, !tc.disabled, got.Payload.Enabled)
			owner := tc.owner
			if owner == "" {
				owner = got.SyncID
			}
			assert.Equal(t, claimOwners{tagDemo: owner}, f.owners(svc))
		})
	}
}

// 标识重复在存文件之前就拒绝，不留下没人引用的文件。
func TestInstall_DuplicateKeyIsRefusedBeforeStoringFiles(t *testing.T) {
	h := newHub(t)
	f := newBundledTestFixture(t)
	svc := f.svcWithHub(h)
	prev := f.previewOK(svc, syncwire.PluginPreviewRequest{Key: "demo-chart", Source: served(t, h, "1.0.0", tagDemo)})
	f.st.putRow(uiRow(t, "demo-chart", "Installed meanwhile", true, 1, tagOther))
	_, err := svc.Install(f.ctx, testUserID, syncwire.PluginInstallRequest{
		Key: prev.Key, Source: prev.Source, Files: prev.Manifest.UI.Files(),
	})
	assert.Equal(t, code.PluginKeyExists, bizCode(err))
	assert.Empty(t, f.st.files)
	assert.NoDirExists(t, svc.accountDir(testUserID))
}

// 预览只列出装好之后真正改由它显示的：名称不分大小写；停用的、没有界面的、接口版本过高的
// 本来就没有显示任何内容。
func TestPreview_TakeoversOfANewPlugin(t *testing.T) {
	h := newHub(t)
	f := newBundledTestFixture(t)
	svc := f.svcWithHub(h)
	f.st.putRow(uiRow(t, "plug-b", "Chart B", true, 9, syncwire.PluginUIClaim{Placement: "fence", Name: "Demo"}, tagOther))
	f.st.putRow(uiRow(t, "plug-a", "Chart A", true, claimsNowMs+1, tagDemo))
	f.st.putRow(uiRow(t, "plug-shadowed", "Shadowed", true, 1, tagDemo))
	f.st.putRow(uiRow(t, "plug-off", "Off", false, claimsNowMs+9, tagDemo))
	f.st.putRow(uiRow(t, "plug-plain", "Plain", true, claimsNowMs+9))
	f.st.putRow(needsNewerAPI(t, uiRow(t, "plug-newer", "Newer", true, claimsNowMs+9, tagDemo)))

	prev := f.previewOK(svc, syncwire.PluginPreviewRequest{
		Key: "demo-chart", Source: served(t, h, "1.0.0", tagDemo, fenceDemo),
	})
	assert.Equal(t, []syncwire.PluginTakeover{
		{SyncID: "plug-a", Name: "Chart A", Claims: []syncwire.PluginUIClaim{tagDemo}},
		{SyncID: "plug-b", Name: "Chart B", Claims: []syncwire.PluginUIClaim{fenceDemo}},
	}, prev.Takeovers)

	url, sha := h.serve("/newer.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.1.0", map[string]any{"api": syncwire.PluginUIAPIVersion + 1})))
	prev = f.previewOK(svc, syncwire.PluginPreviewRequest{
		Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex, Archive: url, SHA256: sha},
	})
	assert.Empty(t, prev.Takeovers, "接口版本过高的界面不会运行，什么也接不走")
}

// 更新不改变选择时间：新版本多出的一项若由更晚选择的插件显示，就仍归它。
func TestUpdate_KeepsClaimedAt(t *testing.T) {
	h := newHub(t)
	source := served(t, h, "2.0.0", tagDemo, fenceDemo)
	for name, tc := range map[string]struct {
		selfAt    int64
		enabled   bool
		takeovers []syncwire.PluginTakeover
		owners    claimOwners
	}{
		"chosen earlier": {1000, true, nil, claimOwners{tagDemo: "plug-1", fenceDemo: "plug-b"}},
		"chosen later": {3000, true,
			[]syncwire.PluginTakeover{{SyncID: "plug-b", Name: "Chart B", Claims: []syncwire.PluginUIClaim{fenceDemo}}},
			claimOwners{tagDemo: "plug-1", fenceDemo: "plug-1"}},
		"disabled": {3000, false, nil, claimOwners{fenceDemo: "plug-b"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundledTestFixture(t)
			svc := f.svcWithHub(h)
			self := uiRow(t, "plug-1", "Demo", tc.enabled, tc.selfAt, tagDemo)
			f.st.putRow(editRow(t, self, func(p *syncwire.PluginPayload) { p.Key = "demo-chart" }))
			f.st.putRow(uiRow(t, "plug-b", "Chart B", true, 2000, fenceDemo))

			prev := f.previewOK(svc, syncwire.PluginPreviewRequest{SyncID: "plug-1", Key: "demo-chart", Source: source})
			assert.Equal(t, tc.takeovers, prev.Takeovers)
			got := f.install(svc, prev, func(req *syncwire.PluginInstallRequest) {
				req.SyncID, req.ClaimedAt = "plug-1", claimsNowMs
			})
			assert.Equal(t, "2.0.0", got.Payload.Version)
			assert.Equal(t, tc.selfAt, got.Payload.ClaimedAt)
			assert.Equal(t, tc.enabled, got.Payload.Enabled)
			assert.Equal(t, tc.owners, f.owners(svc))
		})
	}
}

func TestEnable_ChoosesThePluginForItsClaims(t *testing.T) {
	for name, tc := range map[string]struct {
		self    *sync_entity.SyncObject
		otherAt int64
		want    int64 // 写入的 claimed_at；0 表示什么都不写
	}{
		"turned on":                        {uiRow(t, "plug-1", "Demo", false, 5, tagDemo), 10, claimsNowMs},
		"turned on, nothing else holds it": {uiRow(t, "plug-1", "Demo", false, 5, tagOther), 10, claimsNowMs},
		"clock behind the other choice":    {uiRow(t, "plug-1", "Demo", false, 5, tagDemo), claimsNowMs + 7, claimsNowMs + 8},
		"clock behind its own last choice": {uiRow(t, "plug-1", "Demo", false, claimsNowMs+7, tagDemo), 10, claimsNowMs + 8},
		"already on, one claim shown by the other": {
			uiRow(t, "plug-1", "Demo", true, 5, tagOther, tagDemo), 10, claimsNowMs},
		"already on, shows everything": {uiRow(t, "plug-1", "Demo", true, 11, tagDemo), 10, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundledTestFixture(t)
			svc := f.svc(nil)
			other := uiRow(t, "plug-a", "Chart A", true, tc.otherAt, tagDemo, fenceDemo)
			f.st.putRow(tc.self)
			f.st.putRow(other)
			f.st.version = 20

			got, err := svc.Enable(f.ctx, testUserID, syncwire.PluginEnableRequest{SyncID: "plug-1"})
			require.NoError(t, err)
			after := f.st.row(testUserID, "plug-1")
			assert.Equal(t, other, f.st.row(testUserID, "plug-a"), "别的插件不动")
			if tc.want == 0 {
				assert.Equal(t, &syncwire.PluginEnableResult{Version: 3}, got)
				assert.Equal(t, tc.self, after)
				assert.Empty(t, f.takeBroadcasts())
				return
			}
			assert.Equal(t, &syncwire.PluginEnableResult{Version: 21}, got)
			want := payloadOf(t, tc.self)
			want.Enabled, want.ClaimedAt = true, tc.want
			assert.Equal(t, want, payloadOf(t, after))
			assert.Equal(t, []int64{21}, f.takeBroadcasts())
			owners := f.owners(svc)
			for _, claim := range want.Manifest.UI.Claims {
				assert.Equal(t, "plug-1", owners[claim], claim.Name)
			}
			assert.Equal(t, "plug-a", owners[fenceDemo], "没有声明的那一项仍归原来的")
		})
	}
}

func TestEnable_RefusesOtherObjects(t *testing.T) {
	deleted := uiRow(t, "plug-1", "Demo", false, 0, tagDemo)
	deleted.DeletedAt = 1
	project := uiRow(t, "plug-1", "Demo", false, 0, tagDemo)
	project.Kind = sync_entity.KindProject
	for name, tc := range map[string]struct {
		row    *sync_entity.SyncObject
		code   int
		status int
	}{
		"missing":      {nil, code.OrgObjectNotFound, http.StatusNotFound},
		"other kind":   {project, code.OrgObjectNotFound, http.StatusNotFound},
		"deleted":      {deleted, code.OrgObjectDeleted, http.StatusConflict},
		"without a UI": {uiRow(t, "plug-1", "Demo", false, 0), code.InvalidParameter, http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			f := newBundledTestFixture(t)
			if tc.row != nil {
				f.st.putRow(tc.row)
			}
			_, err := f.svc(nil).Enable(f.ctx, testUserID, syncwire.PluginEnableRequest{SyncID: "plug-1"})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, tc.code, httpErr.Code)
			assert.Equal(t, tc.status, httpErr.Status)
			assert.Equal(t, tc.row, f.st.row(testUserID, "plug-1"))
			assert.Empty(t, f.takeBroadcasts())
		})
	}
}

// 两个副本同一毫秒各启用一个：都启用，后写入的那个时间更晚，由它显示。
func TestEnable_TwoReplicasEndUpWithTheLaterWriteShown(t *testing.T) {
	f := newBundledTestFixture(t)
	// 读与写之间留出空当：没有锁时另一个副本一定会读到同一份旧状态。
	f.st.readDelay = 30 * time.Millisecond
	f.st.putRow(uiRow(t, "plug-1", "One", false, 0, tagDemo))
	f.st.putRow(uiRow(t, "plug-2", "Two", false, 0, tagDemo))

	var wg sync.WaitGroup
	for _, syncID := range []string{"plug-1", "plug-2"} {
		replica := f.svc(nil)
		wg.Go(func() {
			_, err := replica.Enable(f.ctx, testUserID, syncwire.PluginEnableRequest{SyncID: syncID})
			assert.NoError(t, err)
		})
	}
	wg.Wait()

	first, last := f.st.row(testUserID, "plug-1"), f.st.row(testUserID, "plug-2")
	if first.Version > last.Version {
		first, last = last, first
	}
	assert.True(t, payloadOf(t, first).Enabled)
	assert.True(t, payloadOf(t, last).Enabled)
	assert.Equal(t, claimsNowMs, payloadOf(t, first).ClaimedAt)
	assert.Equal(t, claimsNowMs+1, payloadOf(t, last).ClaimedAt)
	assert.Equal(t, claimOwners{tagDemo: last.SyncID}, f.owners(f.svc(nil)))
}

// 什么都不显示的插件不在列表里，但它的文件照样取得到：文件看插件在不在账号里。
func TestListEnabledUI_LeavesOutPluginsShowingNothingButTheirFilesStay(t *testing.T) {
	h := newHub(t)
	f := newBundledTestFixture(t)
	svc := f.svcWithHub(h)
	shadowed := f.install(svc, f.previewOK(svc, syncwire.PluginPreviewRequest{
		Key: "demo-chart", Source: served(t, h, "1.0.0", tagDemo),
	}), nil)

	f.st.putRow(uiRow(t, "plug-late", "Late", true, claimsNowMs+1, tagDemo))
	f.st.putRow(needsNewerAPI(t, uiRow(t, "plug-newer", "Newer", true, claimsNowMs+2, tagDemo, tagOther)))
	assert.Equal(t, claimOwners{tagDemo: "plug-late"}, f.owners(svc))

	for _, file := range shadowed.Payload.Manifest.UI.Files() {
		opened, err := svc.OpenFile(f.ctx, testUserID, file.SHA256)
		require.NoError(t, err, file.Path)
		require.NoError(t, opened.File.Close())
	}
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
