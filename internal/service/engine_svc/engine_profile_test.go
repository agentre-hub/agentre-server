package engine_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// ── 引擎配置 ───────────────────────────────────────────────────────────────
//
// 引擎配置是账号级的配置：按 sync_id 寻址、类型不可改，永远至多一份带「账号
// 默认」标记。规则逐条对齐桌面端 engine_profile_svc/engine_profile.go：新建时没填名称用
// 运行时名、账号里第一份就是账号默认；账号默认不能删；删除时直接引用它的成员与部门在同一
// 个事务里改为跟随上一级。

// profileWrites 记下一次写操作落下的每一行（按落库顺序）；广播进 engineTxTrace 的时序。
type profileWrites struct {
	saved []*sync_entity.SyncObject
}

func (w *profileWrites) byID(syncID string) *sync_entity.SyncObject {
	for i := len(w.saved) - 1; i >= 0; i-- {
		if w.saved[i].SyncID == syncID {
			return w.saved[i]
		}
	}
	return nil
}

// setupProfileWrite 装好仓储 mock 与事务时序替身：版本号从 100 起逐个发放，Save 一律接住。
func setupProfileWrite(t *testing.T) (context.Context, *engineTxTrace, *mock_sync_repo.MockSyncObjectRepo, *profileWrites) {
	t.Helper()
	ctx, trace, _, objects, states := setupEngineTxTest(t)
	version := int64(100)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(ctx context.Context, _, _ int64) (int64, error) {
			trace.record(ctx, "NextVersion")
			version++
			return version, nil
		}).AnyTimes()
	w := &profileWrites{}
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, row *sync_entity.SyncObject) error {
		trace.record(ctx, "Save")
		cp := *row
		w.saved = append(w.saved, &cp)
		return nil
	}).AnyTimes()
	return ctx, trace, objects, w
}

func liveProfile(syncID, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{ID: int64(len(syncID)), UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: syncID, Payload: payload}
}

func payloadKeys(t *testing.T, payload string) map[string]json.RawMessage {
	t.Helper()
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(payload), &doc))
	return doc
}

const ccProfilePayload = `{"type":"claudecode","name":"CC","provider_key":"anthropic-main","model_key":"m1","env_json":"","reasoning_effort":"high","config":{"sandbox":"workspace-write"},"account_default":true}`

// ── 列表与读取 ──────────────────────────────────────────────────────────────

// Given 两份配置与几名成员 When 列出 Then 每份带账号默认标记与直接引用它的成员数；墓碑与坏载荷不出现。
func TestListEngineProfiles_ThenCarriesTheAccountDefaultAndTheDirectMemberCount(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile, sync_entity.KindAgent}).
		Return([]*sync_entity.SyncObject{
			liveProfile("ep-cc", ccProfilePayload),
			liveProfile("ep-codex", `{"type":"codex","name":"Codex","config":{},"future_key":1}`),
			liveProfile("ep-bad", `{not json`),
			{Kind: syncwire.KindEngineProfile, SyncID: "ep-dead", DeletedAt: 1, Payload: `{"type":"codex","name":"dead"}`},
			{Kind: sync_entity.KindAgent, SyncID: "a1", Payload: `{"name":"A1","engine":{"engine_profile_sync_id":"ep-codex","exec_constraint":{"mode":"any"}}}`},
			{Kind: sync_entity.KindAgent, SyncID: "a2", Payload: `{"name":"A2","engine":{"engine_profile_sync_id":"ep-codex","exec_constraint":{"mode":"any"}}}`},
			{Kind: sync_entity.KindAgent, SyncID: "a3", Payload: `{"name":"A3","engine":{"exec_constraint":{"mode":"any"}}}`},
			{Kind: sync_entity.KindAgent, SyncID: "a4", Payload: `{"name":"A4"}`},
		}, nil)

	got, err := NewProfiles().ListEngineProfiles(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, EngineProfileView{
		SyncID: "ep-cc", Name: "CC", Type: "claudecode", ProviderKey: "anthropic-main", ModelKey: "m1",
		ReasoningEffort: "high", Config: json.RawMessage(`{"sandbox":"workspace-write"}`), AccountDefault: true,
	}, got[0])
	assert.Equal(t, "ep-codex", got[1].SyncID)
	assert.False(t, got[1].AccountDefault)
	assert.Equal(t, 2, got[1].AgentCount)
}

func TestGetEngineProfile_GivenALiveProfile_ThenReturnsIt(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().Find(gomock.Any(), int64(7), "ep-cc").Return(liveProfile("ep-cc", ccProfilePayload), nil)

	got, err := NewProfiles().GetEngineProfile(context.Background(), 7, "ep-cc")

	require.NoError(t, err)
	assert.Equal(t, "CC", got.Name)
	assert.True(t, got.AccountDefault)
}

// 查不到、已删、不是引擎配置：一律报专属的「引擎配置不存在」。
func TestGetEngineProfile_GivenNoSuchLiveProfile_ThenEngineProfileNotFound(t *testing.T) {
	cases := map[string]*sync_entity.SyncObject{
		"missing":          nil,
		"tombstoned":       {Kind: syncwire.KindEngineProfile, SyncID: "ep-cc", DeletedAt: 1, Payload: `{}`},
		"not a profile":    {Kind: sync_entity.KindAgent, SyncID: "ep-cc", Payload: `{"type":"codex"}`},
		"unreadable shape": {Kind: syncwire.KindEngineProfile, SyncID: "ep-cc", Payload: `[]`},
	}
	for name, row := range cases {
		t.Run(name, func(t *testing.T) {
			objects, _ := providerMocks(t)
			objects.EXPECT().Find(gomock.Any(), int64(7), "ep-cc").Return(row, nil)

			_, err := NewProfiles().GetEngineProfile(context.Background(), 7, "ep-cc")

			assert.Equal(t, code.EngineProfileNotFound, engineErrorCode(t, err))
		})
	}
}

// ── 新建 ──────────────────────────────────────────────────────────────────

// Given 账号里还没有引擎配置 When 新建一份没填名称的 Then 名称取运行时名、它就是账号默认；
// 落下的是 engine_profile、不带设备，载荷是共享契约的键集，读写同在一个事务、提交后广播。
func TestCreateEngineProfile_GivenTheFirstProfile_ThenItIsTheAccountDefaultNamedAfterTheRuntime(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile}).Return(nil, nil)

	got, err := NewProfiles().CreateEngineProfile(ctx, EngineProfileWriteInput{
		UserID: 7, Type: stringPtr("claudecode"), ReasoningEffort: stringPtr("high"),
		Config: json.RawMessage(`{"sandbox":"workspace-write"}`),
	})

	require.NoError(t, err)
	require.Len(t, w.saved, 1)
	row := w.saved[0]
	assert.Equal(t, syncwire.KindEngineProfile, row.Kind)
	assert.Empty(t, row.AgentredFingerprint, "引擎配置不属于任何设备")
	assert.Empty(t, row.ScopeSyncID)
	assert.Equal(t, got.SyncID, row.SyncID)
	assert.NotEmpty(t, row.SyncID)
	assert.JSONEq(t, `{"type":"claudecode","name":"Claude Code","provider_key":"","model_key":"","env_json":"",`+
		`"reasoning_effort":"high","config":{"sandbox":"workspace-write"},"account_default":true}`, row.Payload)
	assert.Equal(t, "Claude Code", got.Name)
	assert.True(t, got.AccountDefault)
	assert.Equal(t, committedWriteTrace, trace.recorded())
}

// Given 账号里已有账号默认 When 再建一份 Then 新的不带标记（载荷里没有这个键，与桌面端编码一致）。
func TestCreateEngineProfile_GivenAnAccountDefaultExists_ThenTheNewProfileIsNotTheDefault(t *testing.T) {
	ctx, _, objects, w := setupProfileWrite(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile}).
		Return([]*sync_entity.SyncObject{liveProfile("ep-cc", ccProfilePayload)}, nil)

	got, err := NewProfiles().CreateEngineProfile(ctx, EngineProfileWriteInput{
		UserID: 7, Type: stringPtr("codex"), Name: stringPtr("  My Codex  "),
	})

	require.NoError(t, err)
	require.Len(t, w.saved, 1)
	assert.NotContains(t, payloadKeys(t, w.saved[0].Payload), "account_default")
	assert.Equal(t, "My Codex", got.Name, "名称去掉首尾空白")
	assert.False(t, got.AccountDefault)
}

// Given OpenClaw 的 config 没写会话映射、网关地址带空白 When 新建 Then 存下来的是规范化
// 之后的那一份，同步到桌面端不会被拒。
func TestCreateEngineProfile_GivenOpenClawConfigNeedsNormalizing_ThenSavesTheNormalizedConfig(t *testing.T) {
	ctx, _, objects, w := setupProfileWrite(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile}).Return(nil, nil)

	_, err := NewProfiles().CreateEngineProfile(ctx, EngineProfileWriteInput{
		UserID: 7, Type: stringPtr("openclaw"),
		Config: json.RawMessage(`{"openclawGatewayUrl":" ws://127.0.0.1:18789 "}`),
	})

	require.NoError(t, err)
	require.Len(t, w.saved, 1)
	assert.JSONEq(t, `{"openclawGatewayUrl":"ws://127.0.0.1:18789","openclawSessionMode":"per-agentre-session"}`,
		string(payloadKeys(t, w.saved[0].Payload)["config"]))
}

// 不完整或越界的新建一律不落库、不取号：没有类型、builtin（浏览器没有执行落点）、config
// 不是对象、OpenClaw 网关地址不合规（与桌面端同一套规则）。
func TestCreateEngineProfile_GivenAnInvalidProfile_ThenRejectsWithoutWriting(t *testing.T) {
	cases := map[string]struct {
		in   EngineProfileWriteInput
		want int
	}{
		"no type":    {EngineProfileWriteInput{UserID: 7, Name: stringPtr("x")}, code.InvalidParameter},
		"blank type": {EngineProfileWriteInput{UserID: 7, Type: stringPtr("  ")}, code.InvalidParameter},
		"builtin":    {EngineProfileWriteInput{UserID: 7, Type: stringPtr("builtin")}, code.EngineBuiltinForbidden},
		// 不认识的运行时：存下来就会同步到每台设备，却没有一台跑得了它。
		"unknown type": {EngineProfileWriteInput{UserID: 7, Type: stringPtr("nope")}, code.InvalidParameter},
		"config array": {EngineProfileWriteInput{UserID: 7, Type: stringPtr("codex"), Config: json.RawMessage(`[]`)}, code.InvalidParameter},
		"openclaw without gateway": {EngineProfileWriteInput{UserID: 7, Type: stringPtr("openclaw"), Config: json.RawMessage(`{}`)},
			code.EngineOpenClawGatewayURLRequired},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			providerMocks(t) // 没有任何 EXPECT：读、取号、落库都不该发生。
			ctx, _ := hubtest.TxDatabase(t)

			_, err := NewProfiles().CreateEngineProfile(ctx, tc.in)

			assert.Equal(t, tc.want, engineErrorCode(t, err))
		})
	}
}

// ── 修改 ──────────────────────────────────────────────────────────────────

// Given 桌面端写的配置（含服务端不认识的键）When 只改名称与 config Then 只有这两个键变，
// 类型、账号默认标记与未知键原样保留——修改入参里根本没有类型（类型不可改）。
func TestUpdateEngineProfile_GivenATouchedSubset_ThenOnlyThoseKeysChange(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-cc").Return(liveProfile("ep-cc",
		`{"type":"claudecode","name":"CC","provider_key":"anthropic-main","model_key":"m1","env_json":"","reasoning_effort":"high","config":{"sandbox":"workspace-write"},"account_default":true,"future_key":{"a":1}}`), nil)

	got, err := NewProfiles().UpdateEngineProfile(ctx, EngineProfileWriteInput{
		UserID: 7, SyncID: "ep-cc", Name: stringPtr("Renamed"), Config: json.RawMessage(`{"defaultModel":"opus"}`),
	})

	require.NoError(t, err)
	require.Len(t, w.saved, 1)
	assert.JSONEq(t, `{"type":"claudecode","name":"Renamed","provider_key":"anthropic-main","model_key":"m1","env_json":"",`+
		`"reasoning_effort":"high","config":{"defaultModel":"opus"},"account_default":true,"future_key":{"a":1}}`, w.saved[0].Payload)
	assert.Equal(t, "claudecode", got.Type)
	assert.True(t, got.AccountDefault)
	assert.Equal(t, committedWriteTrace, trace.recorded())
}

func TestUpdateEngineProfile_GivenAnInvalidEdit_ThenRejectsWithoutWriting(t *testing.T) {
	cases := map[string]struct {
		in   EngineProfileWriteInput
		want int
	}{
		"blank name":      {EngineProfileWriteInput{UserID: 7, SyncID: "ep-cc", Name: stringPtr(" ")}, code.InvalidParameter},
		"non-object conf": {EngineProfileWriteInput{UserID: 7, SyncID: "ep-cc", Config: json.RawMessage(`null`)}, code.InvalidParameter},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, trace, objects, w := setupProfileWrite(t)
			objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-cc").Return(liveProfile("ep-cc", ccProfilePayload), nil).AnyTimes()

			_, err := NewProfiles().UpdateEngineProfile(ctx, tc.in)

			assert.Equal(t, tc.want, engineErrorCode(t, err))
			assert.Empty(t, w.saved)
			assert.NotContains(t, trace.recorded(), "Broadcast inTx=false [BEGIN COMMIT]")
		})
	}
}

func TestUpdateEngineProfile_GivenUnknownSyncID_ThenEngineProfileNotFound(t *testing.T) {
	ctx, _, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "missing").Return(nil, nil)

	_, err := NewProfiles().UpdateEngineProfile(ctx, EngineProfileWriteInput{UserID: 7, SyncID: "missing", Name: stringPtr("x")})

	assert.Equal(t, code.EngineProfileNotFound, engineErrorCode(t, err))
	assert.Empty(t, w.saved)
}

// ── 删除 ──────────────────────────────────────────────────────────────────

// Given 账号默认那一份 When 删除 Then 拒绝、什么都不写——要先把别的设为账号默认。
func TestDeleteEngineProfile_GivenTheAccountDefault_ThenRejectsWithoutWriting(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-cc").Return(liveProfile("ep-cc", ccProfilePayload), nil)

	_, err := NewProfiles().DeleteEngineProfile(ctx, 7, "ep-cc")

	assert.Equal(t, code.EngineProfileAccountDefaultUndeletable, engineErrorCode(t, err))
	assert.Empty(t, w.saved)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, trace.txLog.Events())
}

// Given 两名成员与一个部门直接引用这份配置 When 删除 Then 它们在同一个事务里改为跟随上一级
// （成员的执行设置其余部分原样保留，部门的成员默认引擎写成空串），配置落墓碑且拿到这次操作
// 最高的版本号，提交之后只广播一次；返回受影响的成员与部门，供删除确认列出。
func TestDeleteEngineProfile_GivenReferences_ThenTheyFollowUpwardInTheSameTransaction(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-codex").Return(
		liveProfile("ep-codex", `{"type":"codex","name":"Codex","config":{}}`), nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgent, sync_entity.KindDepartment}).
		Return([]*sync_entity.SyncObject{
			{ID: 11, Kind: sync_entity.KindAgent, SyncID: "a1",
				Payload: `{"name":"Alice","engine":{"engine_profile_sync_id":"ep-codex","exec_constraint":{"mode":"devices","devices":["fp-1"]},"skill_grants_runtime":"codex","skill_grants_json":"[]"}}`},
			{ID: 12, Kind: sync_entity.KindAgent, SyncID: "a2", Payload: `{"name":"Bob","engine":{"engine_profile_sync_id":"ep-other","exec_constraint":{"mode":"any"}}}`},
			{ID: 13, Kind: sync_entity.KindAgent, SyncID: "a3", Payload: `{"name":"Carol","engine":{"engine_profile_sync_id":"ep-codex","exec_constraint":{"mode":"any"}}}`},
			{ID: 14, Kind: sync_entity.KindAgent, SyncID: "a-bad", Payload: `not json`},
			{ID: 21, Kind: sync_entity.KindDepartment, SyncID: "d1", Payload: `{"name":"R&D","default_engine_profile_sync_id":"ep-codex","sort_order":0}`},
			{ID: 22, Kind: sync_entity.KindDepartment, SyncID: "d2", Payload: `{"name":"Ops","default_engine_profile_sync_id":"ep-other"}`},
			{ID: 23, Kind: sync_entity.KindDepartment, SyncID: "d3", Payload: `{"name":"Sales"}`},
		}, nil)

	refs, err := NewProfiles().DeleteEngineProfile(ctx, 7, "ep-codex")

	require.NoError(t, err)
	assert.Equal(t, &EngineProfileReferences{
		Agents:      []EngineProfileRef{{SyncID: "a1", Name: "Alice"}, {SyncID: "a3", Name: "Carol"}},
		Departments: []EngineProfileRef{{SyncID: "d1", Name: "R&D"}},
	}, refs)
	require.Len(t, w.saved, 4, "两名成员、一个部门、配置本身")
	assert.JSONEq(t, `{"name":"Alice","engine":{"exec_constraint":{"mode":"devices","devices":["fp-1"]},"skill_grants_runtime":"codex","skill_grants_json":"[]"}}`,
		w.byID("a1").Payload)
	assert.JSONEq(t, `{"name":"Carol","engine":{"exec_constraint":{"mode":"any"}}}`, w.byID("a3").Payload)
	assert.JSONEq(t, `{"name":"R&D","default_engine_profile_sync_id":"","sort_order":0}`, w.byID("d1").Payload)
	profile := w.byID("ep-codex")
	require.NotNil(t, profile)
	assert.True(t, profile.IsDeleted())
	for _, row := range w.saved {
		assert.LessOrEqual(t, row.Version, profile.Version, "配置墓碑拿到最高的版本号 (%s)", row.SyncID)
	}
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, trace.txLog.Events())
	steps := trace.recorded()
	assert.Equal(t, "Broadcast inTx=false [BEGIN COMMIT]", steps[len(steps)-1], "提交之后广播")
	broadcasts := 0
	for _, s := range steps {
		if s == "Broadcast inTx=false [BEGIN COMMIT]" {
			broadcasts++
		}
	}
	assert.Equal(t, 1, broadcasts, "一次操作只推一次信号")
}

func TestDeleteEngineProfile_GivenUnknownSyncID_ThenEngineProfileNotFound(t *testing.T) {
	ctx, _, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "missing").Return(nil, nil)

	_, err := NewProfiles().DeleteEngineProfile(ctx, 7, "missing")

	assert.Equal(t, code.EngineProfileNotFound, engineErrorCode(t, err))
	assert.Empty(t, w.saved)
}

// 删除确认先问「谁直接引用它」：只读，与删除时改写的是同一份名单。
func TestEngineProfileReferences_ThenListsTheDirectlyReferencingMembersAndDepartments(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().Find(gomock.Any(), int64(7), "ep-codex").Return(liveProfile("ep-codex", `{"type":"codex","name":"Codex"}`), nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindAgent, sync_entity.KindDepartment}).
		Return([]*sync_entity.SyncObject{
			{Kind: sync_entity.KindAgent, SyncID: "a1", Payload: `{"name":"Alice","engine":{"engine_profile_sync_id":"ep-codex"}}`},
			{Kind: sync_entity.KindDepartment, SyncID: "d1", Payload: `{"name":"R&D","default_engine_profile_sync_id":"ep-codex"}`},
		}, nil)

	refs, err := NewProfiles().EngineProfileReferences(context.Background(), 7, "ep-codex")

	require.NoError(t, err)
	assert.Equal(t, []EngineProfileRef{{SyncID: "a1", Name: "Alice"}}, refs.Agents)
	assert.Equal(t, []EngineProfileRef{{SyncID: "d1", Name: "R&D"}}, refs.Departments)
}

func TestEngineProfileReferences_GivenUnknownSyncID_ThenEngineProfileNotFound(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().Find(gomock.Any(), int64(7), "missing").Return(nil, nil)

	_, err := NewProfiles().EngineProfileReferences(context.Background(), 7, "missing")

	assert.Equal(t, code.EngineProfileNotFound, engineErrorCode(t, err))
}

// ── 账号默认 ──────────────────────────────────────────────────────────────

// Given ep-cc 是账号默认 When 把 ep-codex 设为默认 Then 标记从 ep-cc 挪到 ep-codex：两行都在
// 同一个事务里改写（ep-cc 的载荷去掉这个键），其余键原样，提交后广播一次。
func TestSetAccountDefault_ThenMovesTheMarkFromThePreviousDefault(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-codex").Return(
		liveProfile("ep-codex", `{"type":"codex","name":"Codex","config":{},"future_key":1}`), nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile}).
		Return([]*sync_entity.SyncObject{
			liveProfile("ep-cc", ccProfilePayload),
			liveProfile("ep-codex", `{"type":"codex","name":"Codex","config":{},"future_key":1}`),
		}, nil)

	got, err := NewProfiles().SetAccountDefaultEngineProfile(ctx, 7, "ep-codex")

	require.NoError(t, err)
	assert.True(t, got.AccountDefault)
	require.Len(t, w.saved, 2)
	assert.JSONEq(t, `{"type":"codex","name":"Codex","config":{},"future_key":1,"account_default":true}`, w.byID("ep-codex").Payload)
	assert.NotContains(t, payloadKeys(t, w.byID("ep-cc").Payload), "account_default")
	assert.Equal(t, "CC", payloadString(t, w.byID("ep-cc").Payload, "name"))
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, trace.txLog.Events())
	steps := trace.recorded()
	assert.Equal(t, "Broadcast inTx=false [BEGIN COMMIT]", steps[len(steps)-1])
}

// 已经是账号默认：什么都不写、不广播（多写一版会让每台设备白拉一次）。
func TestSetAccountDefault_GivenItAlreadyIsTheDefault_ThenWritesNothing(t *testing.T) {
	ctx, trace, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "ep-cc").Return(liveProfile("ep-cc", ccProfilePayload), nil)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindEngineProfile}).
		Return([]*sync_entity.SyncObject{liveProfile("ep-cc", ccProfilePayload)}, nil)

	got, err := NewProfiles().SetAccountDefaultEngineProfile(ctx, 7, "ep-cc")

	require.NoError(t, err)
	assert.True(t, got.AccountDefault)
	assert.Empty(t, w.saved)
	assert.NotContains(t, trace.recorded(), "Broadcast inTx=false [BEGIN COMMIT]")
}

func TestSetAccountDefault_GivenUnknownSyncID_ThenEngineProfileNotFound(t *testing.T) {
	ctx, _, objects, w := setupProfileWrite(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "missing").Return(nil, nil)

	_, err := NewProfiles().SetAccountDefaultEngineProfile(ctx, 7, "missing")

	assert.Equal(t, code.EngineProfileNotFound, engineErrorCode(t, err))
	assert.Empty(t, w.saved)
}
