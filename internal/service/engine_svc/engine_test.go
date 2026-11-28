package engine_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// registerActiveDevice 让 (userID, fingerprint) 在 device_repo 里解出一台账号内的活跃设备，
// allowSeqLock 放行写入事务开头的那次账号序列加锁（workspace_svc.WithOrgWriteTx）。
// 它只是加锁次序，不是被测行为；断言那一步真的排在行锁之前的是
// TestUpdateBackend_ThenLocksTheAccountSeqBeforeTheObjectRow 与 committedWriteTrace。
func allowSeqLock(states *mock_sync_repo.MockSyncStateRepo) {
	states.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
}

// 给后端写入路径的运行设备校验用。
func registerActiveDevice(ctrl *gomock.Controller, userID int64, fingerprint string) {
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	devices.EXPECT().FindByFingerprint(gomock.Any(), userID, fingerprint).
		Return(&device_entity.Device{UserID: userID, Fingerprint: fingerprint, Status: consts.ACTIVE}, nil)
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
	// 账号序列的加锁是每个写入事务的第一步（workspace_svc.WithOrgWriteTx），进同一份
	// 时序；次数不限（一次用户操作可以开好几个写入事务，如后端行 + 覆盖行）。
	states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).DoAndReturn(
		func(ctx context.Context, _ int64) error {
			trace.record(ctx, "LockAccountSeq")
			return nil
		}).AnyTimes()
	accountchan_svc.SetDefault(trace)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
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
// 的变更。与 workspace_svc.WithOrgWriteTx 是同一条不变量。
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

// saveBackend 与 saveCLIOverlay 两路：后端行与覆盖行各是一次完整的写，各自一个事务、
// 各自在提交后广播。
func TestCreateBackend_GivenCLIPath_ThenBackendAndOverlayEachCommitBeforeTheirBroadcast(t *testing.T) {
	ctx, trace, ctrl, objects, states := setupEngineTxTest(t)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentBackendCLI}).
		Return([]*sync_entity.SyncObject{}, nil)
	expectTracedWrite(trace, objects, states, 3, nil)
	expectTracedWrite(trace, objects, states, 4, nil)

	_, err := New().CreateBackend(ctx, BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claudecode"),
		DeviceFingerprint: stringPtr("sha256:aaaa"), CLIPath: stringPtr("/usr/local/bin/claude"),
	})

	require.NoError(t, err)
	assert.Equal(t, []string{
		"LockAccountSeq inTx=true [BEGIN]",
		"NextVersion inTx=true [BEGIN]",
		"Save inTx=true [BEGIN]",
		"Broadcast inTx=false [BEGIN COMMIT]",
		"LockAccountSeq inTx=true [BEGIN COMMIT BEGIN]",
		"NextVersion inTx=true [BEGIN COMMIT BEGIN]",
		"Save inTx=true [BEGIN COMMIT BEGIN]",
		"Broadcast inTx=false [BEGIN COMMIT BEGIN COMMIT]",
	}, trace.recorded())
}

// delete 这一路（落墓碑）。
func TestDeleteProvider_ThenAllocatesAndTombstonesInOneTransactionAndBroadcastsAfterCommit(t *testing.T) {
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: `{}`,
	}, nil)
	expectTracedWrite(trace, objects, states, 5, nil)

	require.NoError(t, New().DeleteProvider(ctx, 7, "anthropic-main"))
	assert.Equal(t, committedWriteTrace, trace.recorded())
}

// 落库失败时事务回滚，取走的号随之作废，也不广播——没有提交就没有可拉的变更。
func TestDeleteBackend_GivenSaveFails_ThenRollsBackWithoutBroadcast(t *testing.T) {
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", Payload: `{}`,
	}, nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentExecTarget}).Return(nil, nil)
	expectTracedWrite(trace, objects, states, 5, assert.AnError)

	err := New().DeleteBackend(ctx, 7, "backend-1")

	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{
		"LockAccountSeq inTx=true [BEGIN]",
		"NextVersion inTx=true [BEGIN]",
		"Save inTx=true [BEGIN]",
	}, trace.recorded())
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, trace.txLog.Events())
}

// 删后端：引用它的执行目标在同一个事务里一并落墓碑（与桌面端 backendAdapter 删后端时的
// 级联同一份清单）。Agent 本身与它的项目成员关系不动——后端只是 Agent 执行链上的一档。
//
// 少了它，浏览器或 agrctl 删掉的后端会在每一台机器上留下指向不存在后端的执行目标，
// 派发链读到的是一档永远选不中的「未知后端」。
func TestDeleteBackend_GivenExecTargetsReferencingIt_ThenTheyAreTombstonedInTheSameTransaction(t *testing.T) {
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", Payload: `{}`,
	}, nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentExecTarget}).
		Return([]*sync_entity.SyncObject{
			{ID: 11, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-1",
				Payload: `{"agent_sync_id":"agent-1","backend_sync_id":"backend-1","sort_order":0}`},
			{ID: 12, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-2",
				Payload: `{"agent_sync_id":"agent-2","backend_sync_id":"backend-1","sort_order":1}`},
			{ID: 13, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-3",
				Payload: `{"agent_sync_id":"agent-1","backend_sync_id":"backend-2","sort_order":1}`},
			{ID: 14, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-bad", Payload: `not json`},
		}, nil)
	var version int64 = 600
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	tombstoned := map[int64]int64{}
	var tombstonedInTx []bool
	objects.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, id, version, _ int64) (int64, error) {
			tombstoned[id] = version
			tombstonedInTx = append(tombstonedInTx, hubtest.InTransaction(ctx))
			return 1, nil
		}).AnyTimes()
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	require.NoError(t, New().DeleteBackend(ctx, 7, "backend-1"))
	require.NotNil(t, saved)

	assert.Positive(t, saved.DeletedAt, "后端主行落墓碑")
	ids := make([]int64, 0, len(tombstoned))
	for id, v := range tombstoned {
		ids = append(ids, id)
		assert.Less(t, v, saved.Version, "级联行的版本都早于主行 #%d", id)
	}
	assert.ElementsMatch(t, []int64{11, 12}, ids, "只有引用这个后端的执行目标跟着走")
	assert.NotContains(t, tombstonedInTx, false, "级联的每一行都落在那个事务里")
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, trace.txLog.Events())
	assert.Equal(t, []string{"LockAccountSeq inTx=true [BEGIN]", "Broadcast inTx=false [BEGIN COMMIT]"},
		trace.recorded(), "提交之后只推一次信号")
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
		Payload: `{"name":"Anthropic","type":"anthropic","base_url":"https://proxy.example.com","api_key":"sk-old"}`,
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
	assert.Equal(t, workspace_svc.ServerOriginFingerprint, saved.OriginFingerprint)
}

func TestCreateBackend_GivenNoRegisteredDevice_ThenPersistsTheAccountIdentity(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	registerActiveDevice(ctrl, 7, "fp-account")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateBackend(ctx, BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claude"), DeviceFingerprint: stringPtr("fp-account"),
	})

	require.NoError(t, err)
	assert.NotEmpty(t, got.SyncID)
	assert.Equal(t, sync_entity.KindAgentBackend, saved.Kind)
	assert.Equal(t, workspace_svc.ServerOriginFingerprint, saved.OriginFingerprint)
}

// 决策 5：运行设备必填，没有机器就没有这一套安装——服务端拒绝缺设备的写入。
func TestCreateBackend_GivenNoDeviceID_ThenRejectsTheIncompleteBackend(t *testing.T) {
	_, err := New().CreateBackend(context.Background(), BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claude"),
	})
	require.Error(t, err)
	assert.Equal(t, code.InvalidParameter, engineErrorCode(t, err))
}

// 所选设备在编辑期间被撤销/在这个账号下根本不存在：保存时如实报「该设备已不在
// 账号内」，而不是静默落一个指向撤销设备的取值——这条码要能跟「没填设备」的
// InvalidParameter 分开，好让浏览器区分「请选设备」与「该设备已不在账号内」。
func TestCreateBackend_GivenFingerprintNotInAccount_ThenReturnsTheDedicatedDeviceNotFoundCode(t *testing.T) {
	ctrl := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "sha256:unknown").Return(nil, nil)

	_, err := New().CreateBackend(context.Background(), BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claude"), DeviceFingerprint: stringPtr("sha256:unknown"),
	})
	require.Error(t, err)
	got := engineErrorCode(t, err)
	assert.Equal(t, code.EngineBackendDeviceNotFound, got)
	assert.NotEqual(t, code.InvalidParameter, got)
}

// 撤销留下的是一台状态非活跃的设备行，不是查不到——两种情形都必须拒同一个码。
func TestUpdateBackend_GivenRevokedDeviceFingerprint_ThenReturnsTheDedicatedDeviceNotFoundCode(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa",
		Payload:             `{"name":"Claude Code","type":"claude"}`,
	}, nil)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(devices)
	devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "sha256:aaaa").
		Return(&device_entity.Device{UserID: 7, Fingerprint: "sha256:aaaa", Status: consts.DELETE}, nil)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", DeviceFingerprint: stringPtr("sha256:aaaa"),
	})
	require.Error(t, err)
	assert.Equal(t, code.EngineBackendDeviceNotFound, engineErrorCode(t, err))
}

// 运行设备走既有列 sync_objects.agentred_fingerprint，不是 agent_backend 载荷里的一个键。
func TestCreateBackend_GivenDeviceID_ThenWritesTheFingerprintColumnNotThePayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateBackend(ctx, BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claude"), DeviceFingerprint: stringPtr("sha256:aaaa"),
	})

	require.NoError(t, err)
	assert.Equal(t, "sha256:aaaa", saved.AgentredFingerprint)
	// 指纹落在 sync_objects 的既有列上，不进 agent_backend 载荷。
	assert.NotContains(t, saved.Payload, "device_fingerprint")
	assert.Equal(t, "sha256:aaaa", got.DeviceFingerprint)
}

// 编辑既有后端换一台机器：指纹改写，其它字段不受影响。
func TestUpdateBackend_GivenNewDeviceFingerprint_ThenRewritesFingerprintWithoutLosingOtherFields(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa",
		Payload:             `{"name":"Claude Code","type":"claude"}`,
	}, nil)
	registerActiveDevice(ctrl, 7, "sha256:bbbb")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", DeviceFingerprint: stringPtr("sha256:bbbb"),
	})

	require.NoError(t, err)
	assert.Equal(t, "sha256:bbbb", saved.AgentredFingerprint)
	assert.Equal(t, "sha256:bbbb", got.DeviceFingerprint)
	assert.Equal(t, "Claude Code", got.Name)
	assert.Equal(t, "claude", got.Type)
}

// 没登记设备的行（agent_backend 不受上行的指纹非空校验约束）：读回原样是空指纹，
// 不被悄悄补一台机器。
func TestListBackends_GivenRowWithoutDevice_ThenReadsBackEmptyDeviceID(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindAgentBackend, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentExecTarget,
	}).Return([]*sync_entity.SyncObject{{
		Kind: sync_entity.KindAgentBackend, SyncID: "backend-no-device",
		Payload: `{"name":"No device","type":"claude"}`,
	}}, nil)

	got, err := New().ListBackends(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Empty(t, got[0].DeviceFingerprint)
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
		Payload: `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old"}`,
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
		Payload: `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old"}`,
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

func TestListBackends_GivenAdvancedAccountSettings_ThenReturnsThemForBrowserEdits(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindAgentBackend, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentExecTarget,
	}).Return([]*sync_entity.SyncObject{{
		Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		Payload: `{"name":"Codex","type":"codex","reasoning_effort":"high","config":{"modelRoutes":{"OPUS":{"providerKey":"openai-main","modelKey":"gpt-5"}},"sandbox":"workspace-write","approval":"on-request","defaultPermissionMode":"acceptEdits","defaultModel":"gpt-5"}}`,
	}}, nil)

	got, err := New().ListBackends(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "high", got[0].ReasoningEffort)
	assert.JSONEq(t, `{"modelRoutes":{"OPUS":{"providerKey":"openai-main","modelKey":"gpt-5"}},"sandbox":"workspace-write","approval":"on-request","defaultPermissionMode":"acceptEdits","defaultModel":"gpt-5"}`, string(got[0].Config))
}

func TestSnapshot_GivenBackends_ThenCarriesOnlyCallersFullNestedConfig(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindLLMProvider, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentBackend,
	}).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: `{"name":"Anthropic","api_key":"sk-secret"}`},
		{Kind: sync_entity.KindAgentBackendCLI, ScopeSyncID: "backend-1", AgentredFingerprint: "fp-1", Payload: `{"cli_path":"/usr/local/bin/claude"}`},
		{Kind: sync_entity.KindAgentBackendCLI, ScopeSyncID: "backend-1", AgentredFingerprint: "fp-2", Payload: `{"cli_path":"/opt/claude"}`},
		// 调用方这台机器上的 acp 后端：整份 config 必须原样到达，包括任意 argv 与
		// hermes 字段——snapshot 是按 sync_id 寻址的唯一 config 通路。
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-acp", AgentredFingerprint: "fp-1",
			Payload: `{"type":"acp","name":"ACP","config":{"modelRoutes":{"OPUS":{"providerKey":"p","modelKey":"m"}},"sandbox":"workspace-write","acpCommand":"/opt/acp/agent","acpArgs":["serve","--stdio"],"hermesUrl":"https://hermes.example.com"}}`},
		// 另一台机器的后端：绝不出现在这台设备的快照里（最小权限）。
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-other", AgentredFingerprint: "fp-2",
			Payload: `{"type":"acp","config":{"acpCommand":"/opt/other"}}`},
		// 没写运行设备（存量 / 未配对）与坏载荷：不泄也不 panic。
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-unassigned",
			Payload: `{"type":"codex","config":{"acpCommand":"/opt/unassigned"}}`},
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-malformed", AgentredFingerprint: "fp-1", Payload: `{not json`},
		// 墓碑行（已删后端）即使仓储把 deleted_at 过滤掉了，这里也不得把它的 config
		// 发出去。
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-deleted", AgentredFingerprint: "fp-1", DeletedAt: 1700000000000,
			Payload: `{"type":"acp","config":{"acpCommand":"/opt/deleted"}}`},
	}, nil)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")
	require.NoError(t, err)
	require.Len(t, got.Providers, 1)
	assert.Equal(t, "sk-secret", got.Providers[0].APIKey)
	require.Len(t, got.CLIOverlays, 1)
	assert.Equal(t, "/usr/local/bin/claude", got.CLIOverlays[0].CLIPath)

	require.Len(t, got.Backends, 1)
	assert.Equal(t, "b-acp", got.Backends[0].BackendSyncID)
	assert.Equal(t, "/opt/acp/agent", got.Backends[0].Config.ACPCommand)
	assert.Equal(t, []string{"serve", "--stdio"}, got.Backends[0].Config.ACPArgs)
	assert.Equal(t, "workspace-write", got.Backends[0].Config.Sandbox)
	assert.Equal(t, `{"OPUS":{"providerKey":"p","modelKey":"m"}}`, string(got.Backends[0].Config.ModelRoutes))
	assert.Equal(t, "https://hermes.example.com", got.Backends[0].Config.HermesURL)
}

// Given 这台机器上的一个后端绑了供应商与固定模型 When 取快照 Then 条目带上这两个键：控制台 /
// agrctl 派发只带 {type, sync_id}，agentred 只能从快照知道「跟随后端配置」要跑哪家、哪个模型。
// 没绑的后端两键缺席（= CLI 自身登录态），HTTP 契约样本因此不变。
func TestSnapshot_GivenABackendBoundToAFixedModel_ThenCarriesItsProviderAndModelKeys(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindLLMProvider, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentBackend,
	}).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-cc", AgentredFingerprint: "fp-1",
			Payload: `{"type":"claudecode","name":"cc-verify","provider_key":"relay-anthropic","model_key":"2660e973","config":{}}`},
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-login", AgentredFingerprint: "fp-1",
			Payload: `{"type":"claudecode","name":"login","config":{}}`},
	}, nil)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")
	require.NoError(t, err)
	require.Len(t, got.Backends, 2)
	assert.Equal(t, "relay-anthropic", got.Backends[0].ProviderKey)
	assert.Equal(t, "2660e973", got.Backends[0].ModelKey)

	wire, err := json.Marshal(got.Backends[1])
	require.NoError(t, err)
	assert.JSONEq(t, `{"backend_sync_id":"b-login","config":{}}`, string(wire))
}

// Given 这台机器上的一个后端配了思考力度与透传环境变量 When 取快照 Then 条目带上这两个键：
// 控制台 / agrctl 派发只带 {type, sync_id}，没有会话级覆盖时这一轮要按后端自己的力度与环境跑，
// agentred 只能从快照知道它们。
func TestSnapshot_GivenABackendWithEffortAndEnv_ThenCarriesThem(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindLLMProvider, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentBackend,
	}).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-cc", AgentredFingerprint: "fp-1",
			Payload: `{"type":"claudecode","name":"cc","reasoning_effort":"high","env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\"}","config":{}}`},
	}, nil)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")
	require.NoError(t, err)
	require.Len(t, got.Backends, 1)
	wire, err := json.Marshal(got.Backends[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"backend_sync_id":"b-cc","reasoning_effort":"high",`+
		`"env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\"}","config":{}}`, string(wire))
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

func TestUpdateBackend_GivenUnknownID_ThenReturnsTheDedicatedBackendNotFoundCode(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "missing").Return(nil, nil)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateBackend(ctx, BackendWriteInput{UserID: 7, SyncID: "missing"})
	assert.Equal(t, 30901, engineErrorCode(t, err))
}

func TestCreateBackend_GivenBuiltinType_ThenReturnsTheDedicatedBuiltinForbiddenCode(t *testing.T) {
	_, err := New().CreateBackend(context.Background(), BackendWriteInput{
		UserID: 7, Name: stringPtr("Builtin"), Type: stringPtr("builtin"),
	})
	assert.Equal(t, 30903, engineErrorCode(t, err))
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

// 读侧：存量后端里填过的表原样读回，控制台据此渲染编辑器。
func TestListBackends_GivenEnvJSON_ThenReturnsTheTableForBrowserEdits(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindAgentBackend, sync_entity.KindAgentBackendCLI, sync_entity.KindAgentExecTarget,
	}).Return([]*sync_entity.SyncObject{{
		Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		Payload: `{"name":"CC","type":"claudecode","env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\"}"}`,
	}}, nil)

	got, err := New().ListBackends(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.JSONEq(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`, got[0].EnvJSON)
}

// 写侧：给了就是整表覆写，和桌面端同一套语义——编辑器把读到的表读进 entries，
// 保存时把 entries 序列化回来。删掉一个键，保存后它就该没了。
func TestUpdateBackend_GivenEnvJSON_ThenReplacesTheWholeTable(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa",
		Payload:             `{"name":"CC","type":"claudecode","env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\",\"STALE\":\"1\"}"}`,
	}, nil)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", DeviceFingerprint: stringPtr("sha256:aaaa"),
		EnvJSON: stringPtr(`{"HTTPS_PROXY":"http://127.0.0.1:7890","IS_SANDBOX":"1"}`),
	})

	require.NoError(t, err)
	assert.JSONEq(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890","IS_SANDBOX":"1"}`, payloadString(t, saved.Payload, "env_json"))
	assert.JSONEq(t, `{"HTTPS_PROXY":"http://127.0.0.1:7890","IS_SANDBOX":"1"}`, got.EnvJSON)
}

// **整表覆写的代价全在这一条上。** 不带这个字段的 PATCH（比如只换执行设备）不能把
// 存着的表顺手抹掉——`applyBackend` 逐字段判 nil 就是为了这个，这里把它钉住。
func TestUpdateBackend_GivenNoEnvJSON_ThenKeepsTheStoredTable(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa",
		Payload:             `{"name":"CC","type":"claudecode","env_json":"{\"MY_TOKEN\":\"s3cret\"}"}`,
	}, nil)
	registerActiveDevice(ctrl, 7, "sha256:bbbb")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", DeviceFingerprint: stringPtr("sha256:bbbb"),
	})

	require.NoError(t, err)
	assert.JSONEq(t, `{"MY_TOKEN":"s3cret"}`, payloadString(t, saved.Payload, "env_json"))
}

// ── cli_path 的按设备覆盖（控制台与桌面端对齐）────────────────────────────────
//
// cli_path 不在 backend 载荷里，它是一条独立的 agent_backend_cli 同步对象，身份是
// (backend 同步标识, 机器指纹)——同一条后端在不同机器上各有一个可执行文件路径。
// 网页上建的后端要配得出路径，所以控制台写得进它：落在**这条后端绑定的那台设备**上
// （决策 5 已要求运行设备必填）。

// 新建：后端行之外再落一条覆盖行，身份是 (backend, 绑定设备)。
func TestCreateBackend_GivenCLIPath_ThenWritesThePerDeviceOverlay(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	// 覆盖行要先看这台机器上有没有既存的一条
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentBackendCLI}).
		Return([]*sync_entity.SyncObject{}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil).Times(2)
	var saved []*sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = append(saved, row)
		return nil
	}).Times(2)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().CreateBackend(ctx, BackendWriteInput{
		UserID: 7, Name: stringPtr("Claude Code"), Type: stringPtr("claudecode"),
		DeviceFingerprint: stringPtr("sha256:aaaa"), CLIPath: stringPtr("/usr/local/bin/claude"),
	})

	require.NoError(t, err)
	require.Len(t, saved, 2)
	backendRow := saved[0]
	overlay := saved[1]
	assert.Equal(t, sync_entity.KindAgentBackend, backendRow.Kind)
	// 路径不进 backend 载荷——它不是后端配置的一部分，而是那台机器上的东西
	assert.NotContains(t, backendRow.Payload, "cli_path")
	assert.Equal(t, sync_entity.KindAgentBackendCLI, overlay.Kind)
	assert.Equal(t, backendRow.SyncID, overlay.ScopeSyncID)
	assert.Equal(t, "sha256:aaaa", overlay.AgentredFingerprint)
	assert.JSONEq(t, `{"cli_path":"/usr/local/bin/claude"}`, overlay.Payload)
}

// 编辑：改的是绑定设备上那一条，**别的机器上的覆盖一个字不动**。
// 这是整件事最容易写错的地方：cli_path 按机器分身，拿 backend 同步标识当唯一键
// 就会把用户在另一台机器上填的路径覆盖掉。
func TestUpdateBackend_GivenCLIPath_ThenRewritesOnlyTheBoundDeviceOverlay(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa",
		Payload:             `{"name":"CC","type":"claudecode"}`,
	}, nil)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentBackendCLI}).
		Return([]*sync_entity.SyncObject{
			{ID: 9, UserID: 7, Kind: sync_entity.KindAgentBackendCLI, SyncID: "overlay-a",
				ScopeSyncID: "backend-1", AgentredFingerprint: "sha256:aaaa", Payload: `{"cli_path":"/old/claude"}`},
			{ID: 10, UserID: 7, Kind: sync_entity.KindAgentBackendCLI, SyncID: "overlay-b",
				ScopeSyncID: "backend-1", AgentredFingerprint: "sha256:bbbb", Payload: `{"cli_path":"/other/machine/claude"}`},
		}, nil)
	// 只加锁重读绑定设备上那一条；另一台机器上的覆盖行连读都不读
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "overlay-a").Return(&sync_entity.SyncObject{
		ID: 9, UserID: 7, Kind: sync_entity.KindAgentBackendCLI, SyncID: "overlay-a",
		ScopeSyncID: "backend-1", AgentredFingerprint: "sha256:aaaa", Payload: `{"cli_path":"/old/claude"}`,
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil).Times(2)
	var saved []*sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = append(saved, row)
		return nil
	}).Times(2)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", DeviceFingerprint: stringPtr("sha256:aaaa"),
		CLIPath: stringPtr("/opt/homebrew/bin/claude"),
	})

	require.NoError(t, err)
	require.Len(t, saved, 2)
	overlay := saved[1]
	assert.Equal(t, "overlay-a", overlay.SyncID, "改的必须是绑定设备上那一条既存覆盖")
	assert.JSONEq(t, `{"cli_path":"/opt/homebrew/bin/claude"}`, overlay.Payload)
}

// 不带 cli_path 的写（改名、换模型）不碰覆盖行——一次都不该多存。
func TestUpdateBackend_GivenNoCLIPath_ThenLeavesTheOverlayAlone(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "backend-1").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindAgentBackend, SyncID: "backend-1",
		AgentredFingerprint: "sha256:aaaa", Payload: `{"name":"CC","type":"claudecode"}`,
	}, nil)
	registerActiveDevice(ctrl, 7, "sha256:aaaa")
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(1)

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateBackend(ctx, BackendWriteInput{
		UserID: 7, SyncID: "backend-1", Name: stringPtr("CC 2"), DeviceFingerprint: stringPtr("sha256:aaaa"),
	})

	require.NoError(t, err)
}

// 读侧：路径随覆盖清单下发，控制台开编辑器时按 (backend, 绑定设备) 取回它。
func TestListCLIOverlays_ThenReturnsThePathForBrowserEdits(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgentBackendCLI}).
		Return([]*sync_entity.SyncObject{{
			Kind: sync_entity.KindAgentBackendCLI, ScopeSyncID: "backend-1",
			AgentredFingerprint: "sha256:aaaa", Payload: `{"cli_path":"/usr/local/bin/claude"}`,
		}}, nil)

	got, err := New().ListCLIOverlays(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "/usr/local/bin/claude", got[0].CLIPath)
}
