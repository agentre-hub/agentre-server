package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

func testArchive(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	archive := filepath.Join(t.TempDir(), "plugin.tar.gz")
	out, err := exec.Command("tar", "-czf", archive, "-C", dir, ".").CombinedOutput()
	require.NoError(t, err, string(out))
	return archive
}

// 来源站经插件服务自己的取回路径（地址核对、代理、证书）读得到；别的主机与没有这份配置的
// 服务都到不了它，所以用例既不碰外网，也没有放宽正式 server 的地址核对。
func TestPluginSource_IsReachableOnlyThroughItsOwnConfig(t *testing.T) {
	src, err := newPluginSource(testArchive(t, map[string]string{"index.json": `{"plugins":[]}`}), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(src.srv.Close)

	fetcher, ok := plugin_ui_svc.New(src.config(t.TempDir())).(plugin_ui_svc.IndexFetcher)
	require.True(t, ok)
	raw, commit, err := fetcher.FetchMarketIndex(context.Background(), src.url, "", 0)
	require.NoError(t, err)
	assert.JSONEq(t, `{"plugins":[]}`, string(raw))
	assert.Len(t, commit, 40)

	_, _, err = fetcher.FetchMarketIndex(context.Background(), "https://github.com/agentre-hub/extensions", "", 0)
	require.ErrorIs(t, err, plugin_ui_svc.ErrIndexUnavailable)

	formal, ok := plugin_ui_svc.New(plugin_ui_svc.Config{DataDir: t.TempDir()}).(plugin_ui_svc.IndexFetcher)
	require.True(t, ok)
	_, _, err = formal.FetchMarketIndex(context.Background(), src.srv.URL+"/plugin.git", "", 0)
	require.ErrorIs(t, err, safefetch.ErrAddressBlocked)
}
