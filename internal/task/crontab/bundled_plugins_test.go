package crontab

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

type stubBundledUISvc struct {
	plugin_ui_svc.PluginUISvc
	keys      []string
	calls     []int64
	failUsers map[int64]error
}

func (s *stubBundledUISvc) EnsureBundled(_ context.Context, userID int64) error {
	s.calls = append(s.calls, userID)
	return s.failUsers[userID]
}

func (s *stubBundledUISvc) BundledKeys() []string { return s.keys }

type fakeMissingRepo struct {
	plugin_preinstall_repo.PreinstallRepo
	pages    map[int64][]int64
	keyCalls [][]string
	afterIDs []int64
	limits   []int
}

func (f *fakeMissingRepo) ListActiveUserIDsMissing(
	_ context.Context, keys []string, afterID int64, limit int,
) ([]int64, error) {
	f.keyCalls = append(f.keyCalls, append([]string(nil), keys...))
	f.afterIDs = append(f.afterIDs, afterID)
	f.limits = append(f.limits, limit)
	return f.pages[afterID], nil
}

func registerFakeMissingRepo(t *testing.T, repo *fakeMissingRepo) {
	t.Helper()
	prev := plugin_preinstall_repo.Preinstall()
	plugin_preinstall_repo.RegisterPreinstall(repo)
	t.Cleanup(func() { plugin_preinstall_repo.RegisterPreinstall(prev) })
}

func TestPreinstallBundledPlugins_PagesOldAccountsAndContinuesAfterAFailure(t *testing.T) {
	prev := plugin_ui_svc.Default()
	stub := &stubBundledUISvc{
		keys:      []string{"demo-widget", "demo-panel"},
		failUsers: map[int64]error{2: errors.New("disk full")},
	}
	plugin_ui_svc.SetDefault(stub)
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prev) })
	repo := &fakeMissingRepo{pages: map[int64][]int64{
		0: {1, 2},
		2: {3},
	}}
	registerFakeMissingRepo(t, repo)

	err := PreinstallBundledPlugins(context.Background())
	require.Error(t, err, "失败的账号要把错误带回去，但已全部尝试过")
	assert.Equal(t, []int64{1, 2, 3}, stub.calls, "分页覆盖旧账号，且一个失败不挡住后面的")
	assert.Equal(t, [][]string{{"demo-widget", "demo-panel"}, {"demo-widget", "demo-panel"}, {"demo-widget", "demo-panel"}},
		repo.keyCalls, "每次都按全部附带标识查缺记录")
	assert.Equal(t, []int64{0, 2, 3}, repo.afterIDs, "按主键向后翻页直到没有缺失")
	assert.Equal(t, []int{200, 200, 200}, repo.limits, "每批有界")
}

func TestPreinstallBundledPlugins_WhenNothingMissingDoesNothing(t *testing.T) {
	prev := plugin_ui_svc.Default()
	stub := &stubBundledUISvc{keys: []string{"demo-widget"}}
	plugin_ui_svc.SetDefault(stub)
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prev) })
	repo := &fakeMissingRepo{pages: map[int64][]int64{}}
	registerFakeMissingRepo(t, repo)

	require.NoError(t, PreinstallBundledPlugins(context.Background()))
	assert.Empty(t, stub.calls)
	assert.Equal(t, []int64{0}, repo.afterIDs)
}

func TestPreinstallBundledPlugins_WithoutServiceOrKeysIsQuiet(t *testing.T) {
	prev := plugin_ui_svc.Default()
	plugin_ui_svc.SetDefault(nil)
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prev) })
	repo := &fakeMissingRepo{pages: map[int64][]int64{0: {1}}}
	registerFakeMissingRepo(t, repo)

	require.NoError(t, PreinstallBundledPlugins(context.Background()))
	assert.Empty(t, repo.afterIDs, "没有服务就不必查库")

	repo.afterIDs = nil
	stub := &stubBundledUISvc{}
	plugin_ui_svc.SetDefault(stub)
	require.NoError(t, PreinstallBundledPlugins(context.Background()))
	assert.Empty(t, repo.afterIDs, "空标识表时不查缺失账号")
}
