package engine_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// registerActiveDevice 让 (userID, fingerprint) 在 device_repo 里解出一台账号内的活跃设备，
// allowSeqLock 放行写入事务开头的那次账号序列加锁（orgwrite.WithTx）。
// 它只是加锁次序，不是被测行为；断言那一步真的排在行锁之前的是
// TestUpdateBackend_ThenLocksTheAccountSeqBeforeTheObjectRow 与 committedWriteTrace。
func allowSeqLock(states *mock_sync_repo.MockSyncStateRepo) {
	states.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
}

// installAccountChan 换上账号通道替身，并把 sync_objects 直写通道（orgwrite）的广播出口
// 接到它上面：出口由 bootstrap 装（orgwrite 是更底层的包，不认识 service），service 单测
// 不跑 bootstrap。断言的仍是「提交之后广播了什么」。
func installAccountChan(t *testing.T, s accountchan_svc.AccountChanSvc) {
	t.Helper()
	accountchan_svc.SetDefault(s)
	orgwrite.SetBroadcaster(accountchan_svc.BroadcastBestEffort)
	t.Cleanup(func() {
		accountchan_svc.SetDefault(nil)
		orgwrite.SetBroadcaster(nil)
	})
}

// engineTxTrace 记下一次写操作里取号、落库与广播各自发生那一刻的事务状态：是否在事务
// 里、以及此前发生过的事务事件。它同时顶替账号级实时通道，于是广播也进同一份时序。
//
// 「取号与落库在同一个事务里」由两条合起来钉住：两步都 inTx=true，且两步看到的事件
// 序列相同（中间没有 COMMIT）。「广播在提交之后」由广播那一刻已经出现 COMMIT 钉住。
type engineTxTrace struct {
	mu    sync.Mutex
	txLog *hubtest.TxLog
	steps []string
}

func (tr *engineTxTrace) record(ctx context.Context, step string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.steps = append(tr.steps, fmt.Sprintf("%s inTx=%t %v", step, hubtest.InTransaction(ctx), tr.txLog.Events()))
}

func (tr *engineTxTrace) recorded() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.steps...)
}

func (tr *engineTxTrace) Broadcast(ctx context.Context, _ int64, _ accountchan_svc.Frame) error {
	tr.record(ctx, "Broadcast")
	return nil
}

func (tr *engineTxTrace) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("engineTxTrace: Subscribe not used by write-path tests")
}

// setupEngineTxTest 装好仓储 mock、只做事务控制的 ctx 与记时序的广播替身。
func setupEngineTxTest(t *testing.T) (
	context.Context, *engineTxTrace, *gomock.Controller,
	*mock_sync_repo.MockSyncObjectRepo, *mock_sync_repo.MockSyncStateRepo,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	ctx, txLog := hubtest.TxDatabase(t)
	trace := &engineTxTrace{txLog: txLog}
	// 账号序列的加锁是每个写入事务的第一步（orgwrite.WithTx），进同一份
	// 时序；次数不限（一次用户操作可以开好几个写入事务，如后端行 + 覆盖行）。
	states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).DoAndReturn(
		func(ctx context.Context, _ int64) error {
			trace.record(ctx, "LockAccountSeq")
			return nil
		}).AnyTimes()
	installAccountChan(t, trace)
	return ctx, trace, ctrl, objects, states
}

// expectTracedWrite 让一次写入的取号与落库都进时序；saveErr 非空时落库失败。
func expectTracedWrite(trace *engineTxTrace, objects *mock_sync_repo.MockSyncObjectRepo,
	states *mock_sync_repo.MockSyncStateRepo, version int64, saveErr error,
) {
	gomock.InOrder(
		states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
			func(ctx context.Context, _, _ int64) (int64, error) {
				trace.record(ctx, "NextVersion")
				return version, nil
			}),
		objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ *sync_entity.SyncObject) error {
				trace.record(ctx, "Save")
				return saveErr
			}),
	)
}

// 要求 3：控制台对账号级引擎对象的每一条写路径，取号与落库在同一个事务里提交，账号
// 广播在提交之后发出。
//
// 取号与落库分开时，sync_account_seqs 那一行的锁在落库之前就放掉了：并发的一次 Push
// 可以取到更大的号并先提交，在线设备把游标推过去，这一次编辑随后提交的较小版本对它们
// 永远不再投递——服务端与浏览器都以为改成功了。广播先于提交则会让设备去拉一份还看不见
// 的变更。与 orgwrite.WithTx 是同一条不变量。
var committedWriteTrace = []string{
	"LockAccountSeq inTx=true [BEGIN]",
	"NextVersion inTx=true [BEGIN]",
	"Save inTx=true [BEGIN]",
	"Broadcast inTx=false [BEGIN COMMIT]",
}

// saveProvider 这一路（新建供应商）。
func TestCreateProvider_ThenAllocatesAndSavesInOneTransactionAndBroadcastsAfterCommit(t *testing.T) {
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	expectTracedWrite(trace, objects, states, 3, nil)

	_, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
	})

	require.NoError(t, err)
	assert.Equal(t, committedWriteTrace, trace.recorded())
}

// delete 这一路（落墓碑）。提交之后除了同步版本，还有第二帧——吊销 agentred 手里这个
// 供应商的租约（lease_revoke_test.go 判它的内容），同样在提交之后。
func TestDeleteProvider_ThenAllocatesAndTombstonesInOneTransactionAndBroadcastsAfterCommit(t *testing.T) {
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: `{}`,
	}, nil)
	expectTracedWrite(trace, objects, states, 5, nil)

	require.NoError(t, New().DeleteProvider(ctx, 7, "anthropic-main"))
	assert.Equal(t, append(append([]string(nil), committedWriteTrace...), "Broadcast inTx=false [BEGIN COMMIT]"), trace.recorded())
}

func TestCreateProvider_GivenNoAPIKey_ThenRejectsTheIncompleteProvider(t *testing.T) {
	errSvc := New()
	_, err := errSvc.CreateProvider(context.Background(), ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"), BaseURL: stringPtr("https://api.anthropic.com"),
	})
	require.Error(t, err)
}

// Base URL 留空 = 走该类型的默认地址：共享表单写着「留空走默认」，桌面端的实体校验
// 也只要名称和类型、用的时候再按类型补默认。服务端只存、只转发，不该比两端更严。
func TestCreateProvider_GivenEmptyBaseURL_ThenPersistsItForTheDeviceToDefault(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr(""), APIKey: stringPtr("sk-secret"),
	})

	require.NoError(t, err)
	assert.Empty(t, got.BaseURL)
	assert.Empty(t, payloadString(t, saved.Payload, "base_url"))
}

func TestUpdateProvider_GivenBaseURLCleared_ThenSavesTheEmptyDefault(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)

	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://proxy.example.com","api_key":"sk-old"}`),
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", BaseURL: stringPtr(""),
	})

	require.NoError(t, err)
	assert.Empty(t, payloadString(t, saved.Payload, "base_url"))
}

// 留空的只有 Base URL：没有类型就不知道该走哪家的默认，仍然拒绝。
func TestCreateProvider_GivenNoType_ThenRejectsTheIncompleteProvider(t *testing.T) {
	_, err := New().CreateProvider(context.Background(), ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), BaseURL: stringPtr(""), APIKey: stringPtr("sk-secret"),
	})
	require.Error(t, err)
}

// 账号级对象不依赖任何登记设备：用户可在 browser 先配置，后续设备再拉快照。
func TestCreateProvider_GivenNoRegisteredDevice_ThenPersistsTheAccountObject(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
	})

	require.NoError(t, err)
	assert.NotEmpty(t, got.ProviderKey)
	assert.Equal(t, sync_entity.KindLLMProvider, saved.Kind)
	assert.Equal(t, orgwrite.ServerOriginFingerprint, saved.OriginFingerprint)
}

func TestUpdateProvider_GivenEmptyAPIKey_ThenPreservesStoredCredential(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)

	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old"}`),
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2"), APIKey: stringPtr(""),
	})
	require.NoError(t, err)
	assert.Equal(t, "sk-old", payloadString(t, opened(t, saved), "api_key"))
	assert.Equal(t, "Anthropic 2", got.Name)
	assert.Equal(t, "-old", got.MaskedTail)
}

// 供应商 API Key：回填的是控制台自己拼的掩码占位符（"••••"+尾四位）而不是空串时，
// 同样不该被当成新密钥落库——那正是编辑器打开时回显的取值，不是用户真正改动过的。
func TestUpdateProvider_GivenMaskedAPIKeyPlaceholder_ThenPreservesStoredCredential(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)

	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old"}`),
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2"), APIKey: stringPtr("••••-old"),
	})
	require.NoError(t, err)
	assert.Equal(t, "sk-old", payloadString(t, opened(t, saved), "api_key"))
	assert.Equal(t, "Anthropic 2", got.Name)
}

// 引擎拒绝原因要有稳定业务码：控制台据此既不把本机路径误报成普通表单错误，
// 也不让将来改文案影响调用方。
func TestUpdateProvider_GivenUnknownKey_ThenReturnsTheDedicatedProviderNotFoundCode(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "missing").Return(nil, nil)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "missing"})
	assert.Equal(t, 30900, engineErrorCode(t, err))
}

func engineErrorCode(t *testing.T, err error) int {
	t.Helper()
	var httpErr *httputils.Error
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected httputils.Error, got %T: %v", err, err)
	}
	return httpErr.Code
}

func stringPtr(v string) *string { return &v }

func payloadString(t *testing.T, payload, key string) string {
	t.Helper()
	var values map[string]any
	require.NoError(t, json.Unmarshal([]byte(payload), &values))
	got, _ := values[key].(string)
	return got
}

// ── env_json 整表读写（控制台与桌面端对齐）──────────────────────────────────
//
// 这张表下发浏览器：不下发的话，控制台看不到用户在桌面端填过的透传环境变量，也就
// 改不了。按「两个入口一份能力」整表放开。

// ── cli_path 的按设备覆盖（控制台与桌面端对齐）────────────────────────────────
//
// cli_path 不在 backend 载荷里，它是一条独立的 agent_backend_cli 同步对象，身份是
// (backend 同步标识, 机器指纹)——同一条后端在不同机器上各有一个可执行文件路径。
// 网页上建的后端要配得出路径，所以控制台写得进它：落在**这条后端绑定的那台设备**上
// （决策 5 已要求运行设备必填）。
