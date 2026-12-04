package sync_svc

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

// 规格 2026-11-25「凭据 › agentred：按需租用」：桌面端经账号同步推上来的供应商改写，与控制台
// 同一条判据（engine_svc.ProviderLeaseRevocation）决定哪些已发给 agentred 的租约作废，吊销在
// 这一批**提交之后**发出：删除、换 key、换端点作废这个供应商在每一台上的租约；「谁能连到」
// 去掉的设备只作废那几台的；改名、改模型这类元数据编辑什么都不发。比较的是解开的明文——
// 每次加密换 nonce，密文永远不同。

type frameLog struct {
	mu     sync.Mutex
	frames []accountchan_svc.Frame
}

func (l *frameLog) Broadcast(_ context.Context, _ int64, frame accountchan_svc.Frame) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.frames = append(l.frames, frame)
	return nil
}

func (l *frameLog) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("frameLog: Subscribe not used")
}

func (l *frameLog) revocations() []accountchan_svc.Frame {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []accountchan_svc.Frame
	for _, f := range l.frames {
		if f.Type == accountchan_svc.FrameTypeLeaseRevoked {
			out = append(out, f)
		}
	}
	return out
}

func recordSyncFrames(t *testing.T) *frameLog {
	t.Helper()
	log := &frameLog{}
	accountchan_svc.SetDefault(log)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	return log
}

// pushOverStoredProvider 推一条覆盖库里那份 keyedProvider（基版本对得上）的 llm_provider。
func pushOverStoredProvider(t *testing.T, item PushItem) (*frameLog, *PushOutput) {
	t.Helper()
	ctx, m, svc := setupSyncTest(t)
	keys := useProviderKeys(t, serverKey)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 9, UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Version: 7, Payload: sealedProvider(t, keys),
	})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)
	m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
	frames := recordSyncFrames(t)
	item.BaseVersion = 7

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{item}})

	require.NoError(t, err)
	return frames, out
}

func revokedProv(devices ...string) accountchan_svc.Frame {
	return accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: devices, ProviderKeys: []string{"prov-1"}}
}

func TestPush_GivenAProviderWithANewKeyOrEndpoint_ThenRevokesItsLeasesOnEveryDevice(t *testing.T) {
	for name, payload := range map[string]string{
		"new key":      `{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-rotated","default_model_key":"m","enabled":true,"models":[],"reach":{"mode":"devices","devices":["fp-a"]}}`,
		"new endpoint": `{"name":"x","type":"anthropic","base_url":"https://b","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[],"reach":{"mode":"devices","devices":["fp-a"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			frames, out := pushOverStoredProvider(t, providerPush(payload))

			assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
			assert.Equal(t, []accountchan_svc.Frame{revokedProv()}, frames.revocations())
		})
	}
}

func TestPush_GivenAProviderTombstone_ThenRevokesItsLeasesOnEveryDevice(t *testing.T) {
	item := providerPush("") // 墓碑不带正文
	item.DeletedAt = testNow - 1000

	frames, _ := pushOverStoredProvider(t, item)

	assert.Equal(t, []accountchan_svc.Frame{revokedProv()}, frames.revocations())
}

func TestPush_GivenAProviderReachThatDropsADevice_ThenRevokesOnlyThatDevice(t *testing.T) {
	frames, _ := pushOverStoredProvider(t, providerPush(
		`{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[],"reach":{"mode":"devices","devices":["fp-b"]}}`))

	assert.Equal(t, []accountchan_svc.Frame{revokedProv("fp-a")}, frames.revocations())
}

// 同一份 key 重新推上来（桌面端改名、开关模型）：密文换了 nonce，明文没变——不吊销。
func TestPush_GivenAMetadataOnlyProviderEdit_ThenRevokesNothing(t *testing.T) {
	frames, out := pushOverStoredProvider(t, providerPush(
		`{"name":"renamed","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":false,"models":[{"model_key":"m","model_id":"x","name":"X","enabled":true}],"reach":{"mode":"devices","devices":["fp-a"]}}`))

	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	assert.Empty(t, frames.revocations())
}

// 新建的供应商还没有发出过任何租约。
func TestPush_GivenANewProvider_ThenRevokesNothing(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	useProviderKeys(t, serverKey)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(3), nil)
	m.object.EXPECT().CreateBatch(gomock.Any(), gomock.Any()).Return(nil)
	frames := recordSyncFrames(t)

	_, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{providerPush(keyedProvider)}})

	require.NoError(t, err)
	assert.Empty(t, frames.revocations())
}

// 写入失败（事务回滚）：什么都没改，也就什么都不吊销。
func TestPush_GivenTheWriteFails_ThenRevokesNothing(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	keys := useProviderKeys(t, serverKey)
	onlineDevice(m)
	m.sql.ExpectBegin()
	m.sql.ExpectRollback()
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 9, UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Version: 7, Payload: sealedProvider(t, keys),
	})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)
	m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(errors.New("db down"))
	frames := recordSyncFrames(t)
	item := providerPush(`{"name":"x","type":"anthropic","api_key":"sk-rotated","reach":{"mode":"any"}}`)
	item.BaseVersion = 7

	_, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{item}})

	require.Error(t, err)
	assert.Empty(t, frames.revocations())
}
