package git_repo_svc

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo/mock_attachment_repo"
)

// useGitQuota 临时改进程内的仓库配额，用例结束后放回。
func useGitQuota(t *testing.T, bytes int64) {
	t.Helper()
	prev := runtimesettings.Current()
	vals := prev
	vals.GitQuotaBytes = bytes
	runtimesettings.Set(vals)
	t.Cleanup(func() { runtimesettings.Set(prev) })
}

// Given 配额被降到低于已用；Then 剩余配额是 0，账单与磁盘文件都不动：只有新的推送
// 会被拒绝（拒绝发生在 smart HTTP 推送路径上，这里只验配额计算本身）。
func TestRemainingQuota_WhenUsedExceedsQuota_ThenZeroAndKeepsEverything(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()
	useGitQuota(t, 1024)

	repoDir := filepath.Join(d.dataDir, "7", "12.git")
	require.NoError(t, os.MkdirAll(repoDir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600))

	d.gitRepos.EXPECT().SumSizeByUser(ctx, int64(7)).Return(int64(4096), nil)

	remaining, quota, err := d.svc.RemainingQuota(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(0), remaining, "已用超过配额时剩余是 0，不是负数")
	assert.Equal(t, int64(1024), quota)

	_, err = os.Stat(filepath.Join(repoDir, "HEAD"))
	assert.NoError(t, err, "降低配额不删除任何仓库文件")
}

// Given 已用低于配额；Then 剩余是两者之差。
func TestRemainingQuota_WhenUsedIsUnderQuota_ThenReportsTheDifference(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()
	useGitQuota(t, 1024)

	d.gitRepos.EXPECT().SumSizeByUser(ctx, int64(7)).Return(int64(400), nil)

	remaining, quota, err := d.svc.RemainingQuota(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(624), remaining)
	assert.Equal(t, int64(1024), quota)
}

// Given 账号同时有托管仓库与附件；Then QuotaUsage 与 RemainingQuota 把两者合计为同一个配额数。
func TestQuotaUsage_IncludesGitAndAttachments(t *testing.T) {
	d := newTestSvc(t)
	ctx := context.Background()
	useGitQuota(t, 1000)

	ctrl := gomock.NewController(t)
	attRepo := mock_attachment_repo.NewMockAttachmentRepo(ctrl)
	prevAtt := attachment_repo.Attachment()
	attachment_repo.RegisterAttachment(attRepo)
	t.Cleanup(func() { attachment_repo.RegisterAttachment(prevAtt) })

	d.gitRepos.EXPECT().SumSizeByUser(ctx, int64(7)).Return(int64(400), nil).Times(2)
	attRepo.EXPECT().SumSizeByAccount(ctx, int64(7)).Return(int64(350), nil).Times(2)

	used, limit, err := d.svc.QuotaUsage(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(750), used)
	assert.Equal(t, int64(1000), limit)

	rem, quota, err := d.svc.RemainingQuota(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(250), rem)
	assert.Equal(t, int64(1000), quota)
}
