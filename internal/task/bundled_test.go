package task

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type taskBundledStub struct {
	plugin_ui_svc.PluginUISvc
	keys []string
}

func (s *taskBundledStub) EnsureBundled(context.Context, int64) error { return nil }
func (s *taskBundledStub) BundledKeys() []string                      { return s.keys }

type taskMissingRepo struct {
	plugin_preinstall_repo.PreinstallRepo
	called chan struct{}
}

func (r *taskMissingRepo) ListActiveUserIDsMissing(
	context.Context, []string, int64, int,
) ([]int64, error) {
	select {
	case <-r.called:
	default:
		close(r.called)
	}
	return nil, nil
}

// 启动后很短时间就补做一轮预装，而不是等到下一个整分钟；这一轮同样先抢周期锁。
func TestTask_RunsBundledPreinstallShortlyAfterStart(t *testing.T) {
	mini := testutils.Redis(t)
	prevDelay := bundledPreinstallStartupDelay
	bundledPreinstallStartupDelay = time.Millisecond
	t.Cleanup(func() { bundledPreinstallStartupDelay = prevDelay })

	prevSvc := plugin_ui_svc.Default()
	plugin_ui_svc.SetDefault(&taskBundledStub{keys: []string{"demo-widget"}})
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prevSvc) })

	prevRepo := plugin_preinstall_repo.Preinstall()
	repo := &taskMissingRepo{called: make(chan struct{})}
	plugin_preinstall_repo.RegisterPreinstall(repo)
	t.Cleanup(func() { plugin_preinstall_repo.RegisterPreinstall(prevRepo) })

	newSpecCrontab(t, nil)
	require.NoError(t, Task(context.Background(), nil))

	select {
	case <-repo.called:
	case <-time.After(2 * time.Second):
		t.Fatal("启动后没有很快跑一轮附带插件预装")
	}
	require.Eventually(t, func() bool { return mini.Exists("task:cron:" + bundledPreinstallCronKey) },
		time.Second, 5*time.Millisecond, "启动那轮也走周期锁")
}
