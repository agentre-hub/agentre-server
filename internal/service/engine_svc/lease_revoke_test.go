package engine_svc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 规格「设备被移除、供应商被删除或改了 key 时……经账号中继通知 agentred 立即丢弃已缓存的
// key」：控制台（与 agrctl，它走同一条 engine_svc 写路径）删掉供应商、改了 key 或端点时，
// 在写入**提交之后**发一条 lease_revoked，圈定这个供应商、账号下每一台设备。只改名、改模型
// 这种元数据编辑不发——agentred 手里的 key 仍然是对的。

// frameRecorder 顶替账号通道，记下每一帧与它发出那一刻的事务事件。
type frameRecorder struct {
	mu     sync.Mutex
	txLog  *hubtest.TxLog
	frames []recordedFrame
}

type recordedFrame struct {
	frame accountchan_svc.Frame
	tx    string
}

func (r *frameRecorder) Broadcast(_ context.Context, _ int64, frame accountchan_svc.Frame) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames = append(r.frames, recordedFrame{frame: frame, tx: fmt.Sprint(r.txLog.Events())})
	return nil
}

func (r *frameRecorder) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("frameRecorder: Subscribe not used")
}

func (r *frameRecorder) revocations() []recordedFrame {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recordedFrame
	for _, f := range r.frames {
		if f.frame.Type == accountchan_svc.FrameTypeLeaseRevoked {
			out = append(out, f)
		}
	}
	return out
}

func recordFrames(t *testing.T, txLog *hubtest.TxLog) *frameRecorder {
	t.Helper()
	rec := &frameRecorder{txLog: txLog}
	accountchan_svc.SetDefault(rec)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	return rec
}

func revokedProvider(providerKey, tx string) recordedFrame {
	return recordedFrame{frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, ProviderKeys: []string{providerKey}}, tx: tx}
}

func expectStoredProvider(t *testing.T, plain string) (context.Context, *frameRecorder) {
	t.Helper()
	objects, states := providerMocks(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", plain),
	}, nil)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)
	ctx, txLog := hubtest.TxDatabase(t)
	return ctx, recordFrames(t, txLog)
}

func TestUpdateProvider_GivenANewKeyOrEndpoint_ThenRevokesThatProvidersLeasesAfterCommit(t *testing.T) {
	cases := map[string]ProviderWriteInput{
		"new key":      {UserID: 7, ProviderKey: "anthropic-main", APIKey: stringPtr("sk-new-1234")},
		"new endpoint": {UserID: 7, ProviderKey: "anthropic-main", BaseURL: stringPtr("https://proxy.example.com")},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, rec := expectStoredProvider(t, storedProviderPlain)

			_, err := New().UpdateProvider(ctx, in)

			require.NoError(t, err)
			assert.Equal(t, []recordedFrame{revokedProvider("anthropic-main", "[BEGIN COMMIT]")}, rec.revocations())
		})
	}
}

func TestUpdateProvider_GivenAMetadataOnlyEdit_ThenRevokesNothing(t *testing.T) {
	cases := map[string]ProviderWriteInput{
		"rename":             {UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2")},
		"masked placeholder": {UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2"), APIKey: stringPtr("••••-old")},
		"same key again":     {UserID: 7, ProviderKey: "anthropic-main", APIKey: stringPtr("sk-old"), BaseURL: stringPtr("https://api.anthropic.com")},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, rec := expectStoredProvider(t, storedProviderPlain)

			_, err := New().UpdateProvider(ctx, in)

			require.NoError(t, err)
			assert.Empty(t, rec.revocations())
		})
	}
}

func TestDeleteProvider_ThenRevokesThatProvidersLeasesAfterCommit(t *testing.T) {
	ctx, rec := expectStoredProvider(t, storedProviderPlain)

	require.NoError(t, New().DeleteProvider(ctx, 7, "anthropic-main"))

	assert.Equal(t, []recordedFrame{revokedProvider("anthropic-main", "[BEGIN COMMIT]")}, rec.revocations())
}

// agrctl 的写入并进一个外层批次（workspace_svc.WithOrgWriteBatch）：吊销要等那一批提交之后
// 才发——提交之前发出去，agentred 立刻重新申请时拿到的还是旧 key。回滚则一条都不发。
func TestUpdateProvider_GivenAnOuterWriteBatch_ThenRevokesOnlyAfterTheBatchCommits(t *testing.T) {
	ctx, rec := expectStoredProvider(t, storedProviderPlain)

	err := workspace_svc.WithOrgWriteBatch(ctx, 7, func(ctx context.Context) error {
		_, err := New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "anthropic-main", APIKey: stringPtr("sk-new-1234")})
		return err
	})

	require.NoError(t, err)
	assert.Equal(t, []recordedFrame{revokedProvider("anthropic-main", "[BEGIN COMMIT]")}, rec.revocations())
}

func TestDeleteProvider_GivenAnOuterWriteBatchThatRollsBack_ThenRevokesNothing(t *testing.T) {
	ctx, rec := expectStoredProvider(t, storedProviderPlain)

	err := workspace_svc.WithOrgWriteBatch(ctx, 7, func(ctx context.Context) error {
		if err := New().DeleteProvider(ctx, 7, "anthropic-main"); err != nil {
			return err
		}
		return errors.New("a later step of the same agrctl write failed")
	})

	require.Error(t, err)
	assert.Empty(t, rec.revocations())
}
