package plugin_ui_svc

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	entryHTML = "<!doctype html><p>chart</p>"
	entrySHA  = "5a793444d5b8bdd6949bc677c802223745ae207d741287c86ee56504a871b514"
)

// pluginFiles 是一个只有界面的插件；ui 覆盖或追加界面声明里的字段。
func pluginFiles(name, version string, ui map[string]any) map[string]string {
	section := map[string]any{
		"api": 1, "entry": "ui/index.html", "assets": []string{"ui/lib.js"},
		"claims":  []map[string]string{{"placement": "tag", "name": "demo-chart"}},
		"actions": []string{"expand"},
	}
	maps.Copy(section, ui)
	manifest, err := json.Marshal(map[string]any{
		"name": name, "version": version, "description": "draws charts",
		"extensions": map[string]any{"com.agentrehub": map[string]any{
			"displayName": "Demo Chart", "icon": "icon.svg", "ui": section,
		}},
	})
	if err != nil {
		panic(err)
	}
	return map[string]string{
		"plugin.json": string(manifest), "icon.svg": "<svg/>",
		"ui/index.html": entryHTML, "ui/lib.js": "lib()",
	}
}

func gitSource(r *repo) syncwire.PluginSourceRef {
	return syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: r.url}
}

func TestPreview_GitSourceIsPinnedToTheResolvedCommit(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("demo")
	commit := r.commit(pluginFiles("demo-chart", "1.2.0", map[string]any{
		"claims": []map[string]string{
			{"placement": "tag", "name": "demo-chart"},
			{"placement": "fence", "name": "Demo"},
			{"placement": "sidebar", "name": "x"},
		},
		"actions": []string{"message", "expand"}, "domains": []string{"tiles.example.org"},
	}))

	got, err := f.preview(syncwire.PluginPreviewRequest{Source: gitSource(r)})
	require.NoError(t, err)

	assert.Equal(t, "demo-chart", got.Key)
	assert.Equal(t, "Demo Chart", got.Name)
	assert.Equal(t, "1.2.0", got.Version)
	assert.Equal(t, "draws charts", got.Description)
	assert.True(t, strings.HasPrefix(got.Icon, "data:image/svg+xml;base64,"), got.Icon)
	assert.Equal(t, syncwire.PluginSourceRef{Type: "git", URL: r.url, Commit: commit}, got.Source)
	assert.Empty(t, got.Changes, "新安装没有差异")

	ui := got.Manifest.UI
	require.NotNil(t, ui)
	assert.Equal(t, syncwire.PluginUIFile{Path: "ui/index.html", SHA256: entrySHA, Size: int64(len(entryHTML))}, ui.Entry)
	assert.Len(t, ui.Files(), 2)
	assert.Equal(t, []syncwire.PluginUIClaim{{Placement: "fence", Name: "demo"}, {Placement: "tag", Name: "demo-chart"}}, ui.Claims)
	assert.Equal(t, []string{"expand", "message"}, ui.Actions)
	assert.Equal(t, []string{"https://tiles.example.org"}, ui.Domains)
	assert.Equal(t, []string{"sidebar"}, ui.UnsupportedPlacements)

	for _, addr := range h.dialed {
		assert.Equal(t, publicIP+":443", addr, "git 的连接也只拨核对过的地址")
	}
}

func TestPreview_GitSourceHonoursRefPathAndCommit(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("mono")
	files := under("plugins/chart", pluginFiles("demo-chart", "1.0.0", nil))
	// 仓库自己的打包规则不影响取到的内容。
	files[".gitattributes"] = "plugins/chart/ui export-ignore\nplugin.json export-subst\n"
	first := r.commit(files)
	r.git("tag", "-a", "v1", "-m", "v1")
	r.git("push", "-q", "origin", "v1")
	r.commit(under("plugins/chart", pluginFiles("demo-chart", "2.0.0", nil)))

	source := gitSource(r)
	source.Path = "plugins/chart/"
	source.Ref = "v1"
	got, err := f.preview(syncwire.PluginPreviewRequest{Source: source})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", got.Version)
	assert.Equal(t, syncwire.PluginSourceRef{Type: "git", URL: r.url, Ref: "v1", Commit: first, Path: "plugins/chart"}, got.Source)

	source.Ref, source.Commit = "main", strings.ToUpper(first)
	got, err = f.preview(syncwire.PluginPreviewRequest{Source: source})
	require.NoError(t, err)
	assert.Equal(t, "1.0.0", got.Version, "给出提交时取那个版本，不取分支最新")
	assert.Equal(t, first, got.Source.Commit)
}

func TestPreview_ArchiveSource(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	// 打包时外面多套一层目录也认。
	url, sha := h.serve("/demo.tar.gz", archiveOf(t, under("demo-1.2.0", pluginFiles("demo-chart", "1.2.0", nil))))
	source := syncwire.PluginSourceRef{
		Type: "index", URL: hubURL + "/index.json", Archive: url, SHA256: strings.ToUpper(sha), SourceSyncID: "src-1",
	}

	got, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: source})
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", got.Version)
	assert.Equal(t, entrySHA, got.Manifest.UI.Entry.SHA256)
	source.SHA256 = sha
	assert.Equal(t, source, got.Source)

	source.SHA256 = strings.Repeat("0", 64)
	_, err = f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: source})
	assert.Equal(t, code.PluginChecksumMismatch, bizCode(err))
}

func TestPreview_IndexSourceResolvesTheEntry(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)

	t.Run("https index to archive", func(t *testing.T) {
		archive, sha := h.serve("/demo.tar.gz", archiveOf(t, pluginFiles("demo-chart", "1.2.0", nil)))
		index, _ := h.serve("/index.json", []byte(`{"plugins":[{"id":"other","path":"x"},{"id":"demo-chart","archive":"`+archive+`","sha256":"`+sha+`"}]}`))
		got, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", URL: index}})
		require.NoError(t, err)
		assert.Equal(t, syncwire.PluginSourceRef{Type: "index", URL: index, Archive: archive, SHA256: sha}, got.Source)

		_, err = f.preview(syncwire.PluginPreviewRequest{Key: "missing", Source: syncwire.PluginSourceRef{Type: "index", URL: index}})
		assert.Equal(t, code.PluginSourceUnavailable, bizCode(err))
	})
	t.Run("git index to a directory of the same commit", func(t *testing.T) {
		r := h.repo("market")
		files := under("chart", pluginFiles("demo-chart", "1.3.0", nil))
		files["index.json"] = `{"plugins":[{"id":"demo-chart","path":"chart"}]}`
		commit := r.commit(files)
		got, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", URL: r.url}})
		require.NoError(t, err)
		assert.Equal(t, "1.3.0", got.Version)
		assert.Equal(t, syncwire.PluginSourceRef{Type: "git", URL: r.url, Commit: commit, Path: "chart"}, got.Source,
			"钉成同一个提交里的目录，确认时不再依赖索引")
	})
}

func TestPreview_PluginWithoutUI(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	url, sha := h.serve("/plain.tar.gz", archiveOf(t, map[string]string{"plugin.json": `{"name":"plain","version":"0.1.0"}`}))
	got, err := f.preview(syncwire.PluginPreviewRequest{Key: "plain", Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha}})
	require.NoError(t, err)
	assert.Nil(t, got.Manifest.UI)
	assert.Equal(t, "plain", got.Name)
}

func TestPreview_UpdateListsAddedCapabilities(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	r := h.repo("demo")
	r.commit(pluginFiles("demo-chart", "2.0.0", map[string]any{
		"claims":  []map[string]string{{"placement": "tag", "name": "demo-chart"}, {"placement": "fence", "name": "demo"}},
		"actions": []string{"expand", "message"}, "domains": []string{"tiles.example.org"},
	}))
	payload, err := json.Marshal(syncwire.PluginPayload{Key: "demo-chart", Manifest: syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
		API: 1, Claims: []syncwire.PluginUIClaim{{Placement: "tag", Name: "demo-chart"}}, Actions: []string{"expand"},
	}}})
	require.NoError(t, err)
	row := &sync_entity.SyncObject{UserID: testUserID, SyncID: "plug-1", Kind: sync_entity.KindPlugin, Payload: string(payload)}
	req := syncwire.PluginPreviewRequest{SyncID: "plug-1", Source: gitSource(r)}

	f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-1").Return(row, nil)
	got, err := f.preview(req)
	require.NoError(t, err)
	assert.Equal(t, []syncwire.PluginChange{
		{Kind: syncwire.PluginChangeClaimAdded, Target: "fence:demo"},
		{Kind: syncwire.PluginChangeActionAdded, Target: "message"},
		{Kind: syncwire.PluginChangeUIDomainAdded, Target: "https://tiles.example.org"},
	}, got.Changes)

	// 来源里换成了别的插件：不能借更新替换掉原来的。
	row.Payload = `{"key":"another"}`
	f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-1").Return(row, nil)
	_, err = f.preview(req)
	assert.Equal(t, code.PluginManifestInvalid, bizCode(err))
}

func TestPreview_UpdateOfAPluginTheAccountDoesNotHave(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	for name, row := range map[string]*sync_entity.SyncObject{
		"missing":    nil,
		"other kind": {Kind: sync_entity.KindProject, Payload: `{}`},
		"deleted":    {Kind: sync_entity.KindPlugin, Payload: `{}`, DeletedAt: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f.objects.EXPECT().Find(gomock.Any(), testUserID, "plug-1").Return(row, nil)
			_, err := f.preview(syncwire.PluginPreviewRequest{SyncID: "plug-1", Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/a.git"}})
			assert.Equal(t, code.OrgObjectNotFound, bizCode(err))
			var e *httputils.Error
			require.ErrorAs(t, err, &e)
			assert.Equal(t, http.StatusNotFound, e.Status)
		})
	}
	requests, _, _ := h.stats()
	assert.Zero(t, requests, "没有这个插件就不去取来源")
}

func TestPreview_ReportsWhichPartOfTheManifestIsWrong(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	noEntry := pluginFiles("demo-chart", "1.0.0", nil)
	delete(noEntry, "ui/index.html")
	escape := func(hdr tar.Header) []byte {
		files := pluginFiles("demo-chart", "1.0.0", nil)
		headers := []tar.Header{{Name: "plugin.json", Typeflag: tar.TypeReg}, hdr}
		return tarGz(t, headers, files["plugin.json"])
	}
	cases := map[string]struct {
		body []byte
		want syncwire.PluginManifestProblem
	}{
		"missing entry": {archiveOf(t, noEntry), syncwire.PluginManifestProblem{
			Path: "plugin.json", Field: "extensions.com.agentrehub.ui.entry", Detail: "invalid field value: file does not exist: ui/index.html"}},
		"no manifest": {archiveOf(t, map[string]string{"readme": "x"}), syncwire.PluginManifestProblem{
			Path: "plugin.json", Detail: "file does not exist"}},
		"standard element": {archiveOf(t, pluginFiles("demo-chart", "1.0.0", map[string]any{
			"claims": []map[string]string{{"placement": "tag", "name": "table"}}})), syncwire.PluginManifestProblem{
			Path: "plugin.json", Field: "extensions.com.agentrehub.ui.claims[0].name", Detail: "invalid field value: table is a standard HTML element"}},
		"another plugin": {archiveOf(t, pluginFiles("other-chart", "1.0.0", nil)), syncwire.PluginManifestProblem{
			Path: "plugin.json", Field: "name", Detail: "other-chart"}},
		"not an archive": {[]byte("nope"), syncwire.PluginManifestProblem{Detail: "invalid archive"}},
		"path outside":   {escape(tar.Header{Name: "../evil", Typeflag: tar.TypeReg}), syncwire.PluginManifestProblem{Path: "../evil", Detail: "unsafe archive entry"}},
		"absolute path":  {escape(tar.Header{Name: "/etc/evil", Typeflag: tar.TypeReg}), syncwire.PluginManifestProblem{Path: "/etc/evil", Detail: "unsafe archive entry"}},
		"hard link":      {escape(tar.Header{Name: "evil", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}), syncwire.PluginManifestProblem{Path: "evil", Detail: "unsafe archive entry"}},
		"symlink outside": {escape(tar.Header{Name: "evil", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), syncwire.PluginManifestProblem{
			Path: "evil", Detail: "symlink resolves outside root directory"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			url, sha := h.serve("/bad.tar.gz", tc.body)
			_, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha}})
			var manifest *ManifestError
			require.ErrorAs(t, err, &manifest)
			assert.Equal(t, tc.want, manifest.Problem)
			assert.NotContains(t, manifest.Error(), "evil", "错误文字会进日志，不带清单内容")
		})
	}
}

// 归档先放一个指向外面的链接、再往里写：写入不能跟着链接出去。
func TestPreview_ArchiveCannotWriteThroughASymlink(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	outside := t.TempDir()
	url, sha := h.serve("/bad.tar.gz", tarGz(t, []tar.Header{
		{Name: "out", Typeflag: tar.TypeSymlink, Linkname: outside},
		{Name: "out/evil", Typeflag: tar.TypeReg},
	}, "", "x"))
	_, err := f.preview(syncwire.PluginPreviewRequest{Key: "demo-chart", Source: syncwire.PluginSourceRef{Type: "index", Archive: url, SHA256: sha}})
	assert.Equal(t, code.PluginManifestInvalid, bizCode(err))
	assert.NoFileExists(t, outside+"/evil")
}

func TestPreview_RejectsMalformedRequests(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	cases := map[string]syncwire.PluginPreviewRequest{
		"directory":           {Source: syncwire.PluginSourceRef{Type: "directory", Path: "/etc"}},
		"no type":             {Source: syncwire.PluginSourceRef{URL: hubURL + "/a.git"}},
		"index without key":   {Source: syncwire.PluginSourceRef{Type: "index", URL: hubURL + "/index.json"}},
		"archive without sha": {Key: "a", Source: syncwire.PluginSourceRef{Type: "index", Archive: hubURL + "/a.tar.gz"}},
		"option as ref":       {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/a.git", Ref: "--upload-pack=x"}},
		"refspec as ref":      {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/a.git", Ref: "a:b"}},
		"bad commit":          {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/a.git", Commit: "HEAD"}},
		"path outside":        {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/a.git", Path: "../x"}},
		"long url":            {Source: syncwire.PluginSourceRef{Type: "git", URL: hubURL + "/" + strings.Repeat("a", 4096)}},
	}
	for name, req := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := f.preview(req)
			assert.Equal(t, code.InvalidParameter, bizCode(err))
		})
	}
	requests, _, _ := h.stats()
	assert.Zero(t, requests)
}

func TestPreview_LogsNeitherQueriesNorManifestContents(t *testing.T) {
	h := newHub(t)
	f := newFixture(t, h)
	logs := testutils.Logs(t)
	files := pluginFiles("demo-chart", "1.0.0", map[string]any{"actions": []string{"secret-action"}})
	_, sha := h.serve("/bad.tar.gz", archiveOf(t, files))
	sources := []syncwire.PluginSourceRef{
		{Type: "index", Archive: hubURL + "/bad.tar.gz?token=secret-query", SHA256: sha},
		{Type: "index", Archive: hubURL + "/missing.tar.gz?token=secret-query", SHA256: sha},
		{Type: "git", URL: hubURL + "/missing.git?token=secret-query"},
	}
	for _, source := range sources {
		_, err := f.svc.Preview(context.Background(), testUserID, syncwire.PluginPreviewRequest{Key: "demo-chart", Source: source})
		require.Error(t, err)
	}
	require.Len(t, logs.All(), len(sources), "每次失败留一行")
	for _, entry := range logs.All() {
		line := fmt.Sprint(entry.Message, entry.ContextMap())
		assert.NotContains(t, line, "secret-")
		assert.Contains(t, line, "example.com")
	}
}
