package agent_session_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
)

// waitingQuery 是按机器分组数「等你处理」用的判据：与 CountAttention 的前一个数同一条。
var waitingQuery = agent_session_repo.SummaryQuery{
	UserID: 7, Attention: agent_session_repo.AttentionNeedsAttention,
}

// presenceStub 记下服务层问在线态的次数与指纹；测试结束后恢复默认实现。
type presenceStub struct {
	calls        int
	fingerprints []string
}

func stubPresence(
	t *testing.T, online map[string]bool, err error,
) *presenceStub {
	t.Helper()
	prev := presenceProbe
	stub := &presenceStub{}
	presenceProbe = func(_ context.Context, _ int64, fps []string) ([]bool, error) {
		stub.calls++
		stub.fingerprints = append([]string(nil), fps...)
		out := make([]bool, len(fps))
		for i, fp := range fps {
			out[i] = online[fp]
		}
		return out, err
	}
	t.Cleanup(func() { presenceProbe = prev })
	return stub
}

// 等待中的对话所在机器全部离线：needs_attention 原样保留，在线数只数在线的。
func TestAttentionCounts_AllWaitingMachinesOfflineMeansNoneOnline(t *testing.T) {
	ctx, mSummary, _, _, svc := setupMirrorReadTest(t)

	mSummary.EXPECT().CountAttention(ctx, agent_session_repo.SummaryQuery{UserID: 7}).
		Return(agent_session_repo.AttentionCounts{NeedsAttention: 2, Unread: 1}, nil)
	mSummary.EXPECT().CountSummariesByMachine(ctx, waitingQuery).
		Return(map[string]int64{"fp-a": 2}, nil)
	stub := stubPresence(t, map[string]bool{"fp-a": false}, nil)

	got, err := svc.AttentionCounts(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, int64(2), got.NeedsAttention)
	assert.Zero(t, got.NeedsAttentionOnline)
	assert.Equal(t, int64(1), got.Unread)
	assert.Equal(t, 1, stub.calls)
}

// 有几台的在线态读不出来不挡端点：读不出来的按离线算，读得出来的照数。
func TestAttentionCounts_UnreadablePresenceCountsAsOfflineForThatMachineOnly(t *testing.T) {
	ctx, mSummary, _, _, svc := setupMirrorReadTest(t)

	mSummary.EXPECT().CountAttention(ctx, agent_session_repo.SummaryQuery{UserID: 7}).
		Return(agent_session_repo.AttentionCounts{NeedsAttention: 3}, nil)
	mSummary.EXPECT().CountSummariesByMachine(ctx, waitingQuery).
		Return(map[string]int64{"fp-a": 1, "fp-b": 2}, nil)
	stub := stubPresence(t, map[string]bool{"fp-a": true}, errors.New("redis: one command failed"))

	got, err := svc.AttentionCounts(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, int64(3), got.NeedsAttention)
	assert.Equal(t, int64(1), got.NeedsAttentionOnline)
	assert.Equal(t, 1, stub.calls)
}

// 没有保存行的对话没有承载机器指纹：它不算在线，也不必拿空指纹去问中继。
func TestAttentionCounts_MissingMachineFingerprintIsNeverOnline(t *testing.T) {
	ctx, mSummary, _, _, svc := setupMirrorReadTest(t)

	mSummary.EXPECT().CountAttention(ctx, agent_session_repo.SummaryQuery{UserID: 7}).
		Return(agent_session_repo.AttentionCounts{NeedsAttention: 2}, nil)
	mSummary.EXPECT().CountSummariesByMachine(ctx, waitingQuery).
		Return(map[string]int64{"": 1, "fp-a": 1}, nil)
	stub := stubPresence(t, map[string]bool{"fp-a": true}, nil)

	got, err := svc.AttentionCounts(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, int64(1), got.NeedsAttentionOnline)
	assert.Equal(t, []string{"fp-a"}, stub.fingerprints)
}
