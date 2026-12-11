package workspace_svc

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

// 控制台读到的成员执行信息（规格 2026-11-25「成员与部门」）：成员生效的
// 引擎配置（成员 › 部门链 › 账号默认）、是否跟随，以及派发规则（不带项目）判下来有没有一台设备能跑它。

func TestListAccountAgents_GivenMembers_ThenCarriesEffectiveEngineFollowsAndRunnable(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("p-claude", "claude_code", "", false)
	f.profile("p-codex", "codex", "", true)
	f.row(sync_entity.KindDepartment, "d-1", syncwire.DepartmentPayload{
		Name: "工程", DefaultEngineProfileSyncID: "p-codex"})
	f.agent("a-own", "d-1", "p-claude", syncwire.ExecConstraintPayload{Mode: "any"})
	f.agent("a-follow", "d-1", "", syncwire.ExecConstraintPayload{Mode: "any"})
	f.device(20, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(20, "claude_code")

	got, err := f.svc.ListAccountAgents(f.ctx, 7)
	require.NoError(t, err)
	byID := map[string]AgentView{}
	for _, a := range got {
		byID[a.SyncID] = a
	}

	own := byID["a-own"]
	assert.Equal(t, DispatchEngineView{SyncID: "p-claude", Name: "Engine p-claude", Runtime: "claude_code"}, own.Engine)
	assert.False(t, own.EngineFollows)
	assert.True(t, own.Runnable, "装着 claude_code 的在线 agentred 能跑它")
	assert.Equal(t, "工程", own.DepartmentName)

	follow := byID["a-follow"]
	assert.Equal(t, "p-codex", follow.Engine.SyncID, "成员没引用时跟随部门的成员默认引擎")
	assert.True(t, follow.EngineFollows)
	assert.False(t, follow.Runnable, "没有一台设备装着 codex")
}

func TestListAccountAgents_GivenNoEngineAnywhere_ThenNotRunnableAndEngineEmpty(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("a-1", "", "", syncwire.ExecConstraintPayload{Mode: "any"})
	f.device(20, "fp-a", device_entity.KindAgentred, true, 0)

	got, err := f.svc.ListAccountAgents(f.ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Empty(t, got[0].Engine.SyncID)
	assert.True(t, got[0].EngineFollows)
	assert.False(t, got[0].Runnable)
}

// agentred 展开的「能跑的 Agent」= 派发规则判这台设备能跑的成员；Rank 是这台设备在该成员
// 能跑的设备里的位次（1 = 默认会落到它）。
func TestDeviceDetail_GivenAgentred_ThenRunnableAgentsFollowTheDispatchRule(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("p-claude", "claude_code", "", true)
	f.profile("p-codex", "codex", "", false)
	f.agent("a-claude", "", "p-claude", syncwire.ExecConstraintPayload{Mode: "any"})
	f.agent("a-codex", "", "p-codex", syncwire.ExecConstraintPayload{Mode: "any"})
	f.device(20, "fp-a", device_entity.KindAgentred, true, 0)
	f.device(21, "fp-b", device_entity.KindAgentred, true, 0)
	f.pref("fp-b", 0)
	f.pref("fp-a", 1)
	f.runtime(20, "claude_code")
	f.runtime(21, "claude_code")
	f.mDev.EXPECT().Find(gomock.Any(), int64(20)).Return(f.devs[0], nil)

	got, err := f.svc.DeviceDetail(f.ctx, 7, 20)
	require.NoError(t, err)
	require.Len(t, got.RunnableAgents, 1, "codex 成员在这台上跑不了")
	assert.Equal(t, "a-claude", got.RunnableAgents[0].SyncID)
	assert.Equal(t, 2, got.RunnableAgents[0].Rank, "账号顺序里 fp-b 在前，这台排第二")
}

func TestOrgChart_GivenMemberAndDepartmentEngine_ThenCarriesSettingsEffectiveEngineAndDefault(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("p-claude", "claude_code", "", true)
	f.row(sync_entity.KindDepartment, "d-1", syncwire.DepartmentPayload{
		Name: "工程", DefaultEngineProfileSyncID: "p-claude"})
	f.row(sync_entity.KindAgent, "a-1", syncwire.AgentPayload{
		Name: "前端", DepartmentSyncID: "d-1",
		Engine: syncwire.AgentEnginePayload{
			ExecConstraint:     syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{"gpu"}},
			SkillGrantsRuntime: "claude_code", SkillGrantsJSON: `{"x":"on"}`,
		}})
	f.row(sync_entity.KindAgent, "a-2", syncwire.AgentPayload{
		Name: "后端", Engine: syncwire.AgentEnginePayload{ExecConstraint: syncwire.ExecConstraintPayload{Mode: "any"}}})

	got, err := f.svc.OrgChart(f.ctx, 7)
	require.NoError(t, err)
	require.Len(t, got.Departments, 1)
	assert.Equal(t, "p-claude", got.Departments[0].DefaultEngineProfileSyncID)

	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}
	a1 := byID["a-1"]
	assert.Empty(t, a1.Engine.EngineProfileSyncID)
	assert.Equal(t, "labels", a1.Engine.ExecConstraint.Mode)
	assert.Equal(t, []string{"gpu"}, a1.Engine.ExecConstraint.Labels)
	assert.Equal(t, "claude_code", a1.Engine.SkillGrantsRuntime)
	assert.Equal(t, `{"x":"on"}`, a1.Engine.SkillGrantsJSON)
	assert.Equal(t, "p-claude", a1.EffectiveEngine.SyncID)
	assert.True(t, a1.EngineFollows)

	a2 := byID["a-2"]
	assert.Equal(t, "any", a2.Engine.ExecConstraint.Mode)
	assert.Equal(t, "p-claude", a2.EffectiveEngine.SyncID, "跟随账号默认")
}

// 成员的执行设置是一个嵌套对象：浏览器每次只改其中一块（引擎卡、在哪跑、技能），
// 没提到的子键必须原样留下。
func TestUpdateOrgObject_GivenPartialAgentEngine_ThenMergedIntoTheExistingSettings(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "a-1").Return(liveOrgRow(1, sync_entity.KindAgent, "a-1",
		`{"name":"前端","engine":{"engine_profile_sync_id":"p-1","exec_constraint":{"mode":"any"},`+
			`"skill_grants_runtime":"claude_code","skill_grants_json":"{}","future_sub_key":1}}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(5), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "a-1",
		Fields: map[string]any{"engine": map[string]any{
			"exec_constraint": map[string]any{"mode": "devices", "devices": []string{"fp-a"}},
		}}})
	require.NoError(t, err)
	require.NotNil(t, saved)
	engine, ok := payloadKey(t, saved.Payload, "engine").(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "p-1", engine["engine_profile_sync_id"])
	assert.Equal(t, "claude_code", engine["skill_grants_runtime"])
	assert.EqualValues(t, 1, engine["future_sub_key"])
	assert.Equal(t, map[string]any{"mode": "devices", "devices": []any{"fp-a"}}, engine["exec_constraint"])
}

// 成员引擎卡与部门「成员默认引擎」只能引用账号里存活的引擎配置；空串 = 跟随上一级，不核对。
func TestOrgWrite_GivenEngineReferences_ThenOnlyLiveEngineProfilesAccepted(t *testing.T) {
	cases := map[string]OrgWriteInput{
		"成员引擎": {UserID: 7, Kind: sync_entity.KindAgent,
			Fields: map[string]any{"name": "x", "engine": map[string]any{"engine_profile_sync_id": "p-gone"}}},
		"部门默认": {UserID: 7, Kind: sync_entity.KindDepartment,
			Fields: map[string]any{"name": "x", "default_engine_profile_sync_id": "p-gone"}},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mObj.EXPECT().Find(gomock.Any(), int64(7), "p-gone").Return(
				&sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: "p-gone", Payload: `{}`}, nil)
			_, err := svc.CreateOrgObject(ctx, in)
			assertWriteCode(t, err, code.OrgObjectNotFound)
		})
	}

	t.Run("空串跟随上一级", func(t *testing.T) {
		ctx, mObj, _, _, svc := setupWorkspaceTest(t)
		mState := registerSyncStateMock(t)
		mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
		mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
		_, err := svc.CreateOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment,
			Fields: map[string]any{"name": "x", "default_engine_profile_sync_id": ""}})
		require.NoError(t, err)
	})
}

// 项目的默认设备只能是在这个项目上有路径的桌面端或 agentred（规格 2026-11-25「项目」）；
// 空串是取消默认。
func TestUpdateOrgObject_GivenProjectDefaultDevice_ThenItMustHoldAPathForTheProject(t *testing.T) {
	setup := func(t *testing.T) (context.Context, *mock_sync_repo.MockSyncObjectRepo, *workspaceSvc) {
		ctx, mObj, mPath, mDev, svc := setupWorkspaceTest(t)
		mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "proj-1").Return(
			liveOrgRow(1, sync_entity.KindProject, "proj-1", `{"name":"agentre"}`), nil).AnyTimes()
		mDev.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-a").Return(
			&device_entity.Device{ID: 20, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "fp-a", Status: 1}, nil).AnyTimes()
		mDev.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-cli").Return(
			&device_entity.Device{ID: 21, UserID: 7, Kind: device_entity.KindCLI, Fingerprint: "fp-cli", Status: 1}, nil).AnyTimes()
		mPath.EXPECT().ListByDevice(gomock.Any(), int64(7), gomock.Any()).Return(nil, nil).AnyTimes()
		return ctx, mObj, svc
	}
	update := func(fp string) OrgWriteInput {
		return OrgWriteInput{UserID: 7, Kind: sync_entity.KindProject, SyncID: "proj-1",
			Fields: map[string]any{"default_device_fingerprint": fp}}
	}

	t.Run("没有路径", func(t *testing.T) {
		ctx, mObj, svc := setup(t)
		mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindProjectLocation}).Return(nil, nil)
		_, err := svc.UpdateOrgObject(ctx, update("fp-a"))
		assertWriteCode(t, err, code.OrgObjectNotFound)
	})
	t.Run("cli 设备", func(t *testing.T) {
		ctx, _, svc := setup(t)
		_, err := svc.UpdateOrgObject(ctx, update("fp-cli"))
		assertWriteCode(t, err, code.OrgObjectNotFound)
	})
	t.Run("有路径的 agentred", func(t *testing.T) {
		ctx, mObj, svc := setup(t)
		mState := registerSyncStateMock(t)
		mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindProjectLocation}).Return(
			[]*sync_entity.SyncObject{{Kind: sync_entity.KindProjectLocation, SyncID: "loc-1",
				ScopeSyncID: "proj-1", AgentredFingerprint: "fp-a", Payload: `{"path":"/srv/a"}`}}, nil)
		mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
		var saved *sync_entity.SyncObject
		mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })
		_, err := svc.UpdateOrgObject(ctx, update("fp-a"))
		require.NoError(t, err)
		assert.Equal(t, "fp-a", payloadKey(t, saved.Payload, "default_device_fingerprint"))
	})
	t.Run("空串取消默认", func(t *testing.T) {
		ctx, mObj, svc := setup(t)
		mState := registerSyncStateMock(t)
		mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
		mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
		_, err := svc.UpdateOrgObject(ctx, update(""))
		require.NoError(t, err)
	})
}

// 「在哪跑」写入与桌面端 SetExecConstraint 同一套规范化：标签 / 设备去空白、去重；labels /
// devices 模式规范化后清单为空即非法，原值不动。
func TestUpdateOrgObject_GivenExecConstraint_ThenNormalizedAndEmptyListRejected(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "a-1").Return(liveOrgRow(1, sync_entity.KindAgent, "a-1",
		`{"name":"前端","engine":{"exec_constraint":{"mode":"any"}}}`), nil).AnyTimes()
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(5), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	for _, constraint := range []map[string]any{
		{"mode": "labels", "labels": []string{" ", ""}},
		{"mode": "devices", "devices": []string{}},
		{"mode": "devices"},
	} {
		_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
			UserID: 7, Kind: sync_entity.KindAgent, SyncID: "a-1",
			Fields: map[string]any{"engine": map[string]any{"exec_constraint": constraint}}})
		assertCode(t, err, code.InvalidParameter)
	}

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "a-1",
		Fields: map[string]any{"engine": map[string]any{
			"exec_constraint": map[string]any{"mode": "labels", "labels": []string{" gpu", "gpu", "a100 "}},
		}}})
	require.NoError(t, err)
	require.NotNil(t, saved)
	engine, ok := payloadKey(t, saved.Payload, "engine").(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"mode": "labels", "labels": []any{"gpu", "a100"}}, engine["exec_constraint"])
}

// 组织面读到的来源与服务端算好的「跟随」结果：控制台不再自己沿部门链计算（规格 2026-11-25
// 「派发 › 控制台和桌面端显示的生效引擎及其来源都由后端返回」）。
func TestOrgChart_GivenEngineChains_ThenCarriesSourceAndWhatFollowingWouldLandOn(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("p-default", "claudecode", "", true)
	f.profile("p-dept", "codex", "", false)
	f.profile("p-child", "codex", "", false)
	f.profile("p-own", "claudecode", "", false)
	f.row(sync_entity.KindDepartment, "d-root", syncwire.DepartmentPayload{
		Name: "Root", DefaultEngineProfileSyncID: "p-dept"})
	f.row(sync_entity.KindDepartment, "d-child", syncwire.DepartmentPayload{
		Name: "Child", ParentSyncID: "d-root", DefaultEngineProfileSyncID: "p-child"})
	f.agent("a-own", "d-child", "p-own", syncwire.ExecConstraintPayload{Mode: "any"})
	f.agent("a-follow", "d-child", "", syncwire.ExecConstraintPayload{Mode: "any"})
	f.agent("a-default", "", "", syncwire.ExecConstraintPayload{Mode: "any"})
	f.agent("a-gone", "d-child", "p-gone", syncwire.ExecConstraintPayload{Mode: "any"})

	got, err := f.svc.OrgChart(f.ctx, 7)
	require.NoError(t, err)

	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}
	own := byID["a-own"]
	assert.Equal(t, "member", own.EngineSource)
	assert.Equal(t, "p-own", own.EffectiveEngine.SyncID)
	assert.Equal(t, "p-child", own.InheritedEngine.SyncID, "跟随部门会落到所在部门的默认")

	follow := byID["a-follow"]
	assert.Equal(t, "department", follow.EngineSource)
	assert.Equal(t, "p-child", follow.EffectiveEngine.SyncID)
	assert.Equal(t, "p-child", follow.InheritedEngine.SyncID)

	def := byID["a-default"]
	assert.Equal(t, "account_default", def.EngineSource)
	assert.Equal(t, "p-default", def.InheritedEngine.SyncID)

	gone := byID["a-gone"]
	assert.Equal(t, "department", gone.EngineSource, "引用的配置已删：继续往上一级找")
	assert.Equal(t, "p-child", gone.EffectiveEngine.SyncID)

	byDept := map[string]OrgDepartmentView{}
	for _, d := range got.Departments {
		byDept[d.SyncID] = d
	}
	assert.Equal(t, "p-default", byDept["d-root"].InheritedEngine.SyncID, "顶层部门跟随账号默认")
	assert.Equal(t, "p-dept", byDept["d-child"].InheritedEngine.SyncID, "跳过自己的默认，从上级部门开始")
}

func TestOrgChart_GivenNoEngineAnywhere_ThenSourceAndInheritedEngineAreEmpty(t *testing.T) {
	f := newDispatchFixture(t)
	f.row(sync_entity.KindDepartment, "d-1", syncwire.DepartmentPayload{Name: "Root"})
	f.agent("a-1", "d-1", "", syncwire.ExecConstraintPayload{Mode: "any"})

	got, err := f.svc.OrgChart(f.ctx, 7)
	require.NoError(t, err)
	require.Len(t, got.Agents, 1)
	assert.Empty(t, got.Agents[0].EngineSource)
	assert.Equal(t, DispatchEngineView{}, got.Agents[0].InheritedEngine)
	require.Len(t, got.Departments, 1)
	assert.Equal(t, DispatchEngineView{}, got.Departments[0].InheritedEngine)
}

// 部门循环引用时「跟随上级」不会绕回来把它自己的设置当成上级的（与桌面端 department_svc
// 同一条规则）；部门自己的设置对别的部门仍然有效。
func TestOrgChart_GivenDepartmentCycle_ThenFollowingNeverLandsOnTheDepartmentsOwnEngine(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("p-default", "claudecode", "", true)
	f.profile("p-a", "codex", "", false)
	f.row(sync_entity.KindDepartment, "d-a", syncwire.DepartmentPayload{
		Name: "A", ParentSyncID: "d-b", DefaultEngineProfileSyncID: "p-a"})
	f.row(sync_entity.KindDepartment, "d-b", syncwire.DepartmentPayload{Name: "B", ParentSyncID: "d-a"})
	f.row(sync_entity.KindDepartment, "d-self", syncwire.DepartmentPayload{
		Name: "Self", ParentSyncID: "d-self", DefaultEngineProfileSyncID: "p-a"})
	f.agent("a-in-a", "d-a", "", syncwire.ExecConstraintPayload{Mode: "any"})

	got, err := f.svc.OrgChart(f.ctx, 7)
	require.NoError(t, err)
	byDept := map[string]OrgDepartmentView{}
	for _, d := range got.Departments {
		byDept[d.SyncID] = d
	}
	assert.Equal(t, "p-default", byDept["d-a"].InheritedEngine.SyncID)
	assert.Equal(t, "p-default", byDept["d-self"].InheritedEngine.SyncID)
	assert.Equal(t, "p-a", byDept["d-b"].InheritedEngine.SyncID, "上级部门的设置照常继承")
	require.Len(t, got.Agents, 1)
	assert.Equal(t, "p-a", got.Agents[0].EffectiveEngine.SyncID, "算部门的继承不影响成员的结果")
}

// 控制台已有会话的「跟随」要和新会话、agentred 的这一轮同一口径（规格 2026-12-10 决策 3）：
// 总览的成员清单带成员这一层之后实际跑的模型与力度，覆盖的固定模型失效时回落到引擎配置。
func TestListAccountAgents_GivenMemberOverride_ThenCarriesEffectiveModelAndEffort(t *testing.T) {
	f := newDispatchFixture(t)
	reachable := syncwire.LLMProviderReach{Mode: "any"}
	f.row(sync_entity.KindLLMProvider, "prov-1", syncwire.LLMProviderPayload{
		Name: "Main", Enabled: true, Reach: reachable, Models: []syncwire.LLMProviderModel{
			{ModelKey: "mk-1", Enabled: true}, {ModelKey: "mk-2", Enabled: true}, {ModelKey: "mk-off", Enabled: false},
		},
	})
	f.row(syncwire.KindEngineProfile, "ep-prov", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "标准", ProviderKey: "prov-1", ModelKey: "mk-1",
		ReasoningEffort: "medium", AccountDefault: true,
	})
	f.row(syncwire.KindEngineProfile, "ep-cli", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "本机 Claude", ReasoningEffort: "high",
	})
	member := func(id, ep string, m *syncwire.ModelOverride, effort string) {
		f.row(sync_entity.KindAgent, id, syncwire.AgentPayload{
			Name: id, Engine: syncwire.AgentEnginePayload{
				EngineProfileSyncID: ep,
				MemberOverride:      syncwire.MemberOverride{Model: m, ReasoningEffort: effort},
			},
		})
	}
	member("a-over", "ep-prov",
		&syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-1", ModelKey: "mk-2"}, "low")
	member("a-off", "ep-prov",
		&syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-1", ModelKey: "mk-off"}, "low")
	member("a-cli", "ep-cli",
		&syncwire.ModelOverride{Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus"}, "")
	member("a-plain", "ep-prov", nil, "")

	got, err := f.svc.ListAccountAgents(f.ctx, 7)
	require.NoError(t, err)
	byID := map[string]AgentView{}
	for _, a := range got {
		byID[a.SyncID] = a
	}

	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"}, byID["a-over"].EffectiveModel)
	assert.Equal(t, "low", byID["a-over"].EffectiveReasoningEffort)
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1"}, byID["a-off"].EffectiveModel,
		"覆盖的固定模型已停用：回落到引擎配置的模型")
	assert.Equal(t, "low", byID["a-off"].EffectiveReasoningEffort, "力度覆盖照用")
	assert.Equal(t, EffectiveModelView{CLIModel: "opus"}, byID["a-cli"].EffectiveModel)
	assert.Equal(t, "high", byID["a-cli"].EffectiveReasoningEffort, "没有力度覆盖：引擎配置的档位")
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1"}, byID["a-plain"].EffectiveModel)
	assert.Equal(t, "medium", byID["a-plain"].EffectiveReasoningEffort)
}
