package workspace_svc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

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
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// accountChanCall 是 stubAccountChan 记下的一次广播。
//
// 帧的种类也记：同一条通道上跑着两类帧（带版本号的 sync_version 与不带版本号的
// 信号），只比对账号与版本号的断言分不出「发出去的是哪一种」——把 mirror_changed
// 错发成 sync_version 会让桌面端白跑一次同步对象的 Pull，而版本号那一格恰好也是 0。
type accountChanCall struct {
	accountID int64
	frameType string
	version   int64
}

// stubAccountChan 是账号级实时通道在服务层测试里的替身（SetDefault 换掉真实的
// Redis 实现），只记调用、可选地模拟广播失败——web 组织面的写路径测试据此断言
// 「广播失败只记录、不回滚已经落库的写入」。
type stubAccountChan struct {
	mu    sync.Mutex
	err   error
	calls []accountChanCall
}

func (s *stubAccountChan) Broadcast(_ context.Context, accountID int64, frame accountchan_svc.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, accountChanCall{
		accountID: accountID, frameType: frame.Type, version: frame.Version,
	})
	return s.err
}

func (s *stubAccountChan) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("stubAccountChan: Subscribe not used by write-path tests")
}

func (s *stubAccountChan) recordedCalls() []accountChanCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]accountChanCall(nil), s.calls...)
}

// registerAccountChanStub 换上替身并保证测试结束后恢复成未装配状态（Default() 的
// 安全占位），不让一个测试的广播替身漏到下一个测试里。
func registerAccountChanStub(t *testing.T) *stubAccountChan {
	t.Helper()
	stub := &stubAccountChan{}
	accountchan_svc.SetDefault(stub)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	return stub
}

// fakeOnlineChecker 让测试按指纹摆布在线态，不用起真的 relay_svc / redis。
type fakeOnlineChecker struct {
	online map[string]bool
}

func (f fakeOnlineChecker) IsDaemonOnline(_ context.Context, _ int64, fingerprint string) (bool, error) {
	return f.online[fingerprint], nil
}

func setupWorkspaceTest(t *testing.T) (
	context.Context, *mock_sync_repo.MockSyncObjectRepo, *mock_sync_repo.MockSyncLocalPathRepo,
	*mock_device_repo.MockDeviceRepo, *workspaceSvc,
) {
	t.Helper()
	ctx, _, mObj, mPath, mDev, svc := setupWorkspaceTxTest(t)
	return ctx, mObj, mPath, mDev, svc
}

// setupWorkspaceTxTest 与 setupWorkspaceTest 只差一件东西：它还交回事务事件记录。
//
// 写路径把「取版本号 + 落库」钉在同一个事务里（WithOrgWriteTx），ctx 因此必须真的带着一个
// 开得起事务的连接；hubtest.TxDatabase 提供的正是它——只认 BEGIN/COMMIT/ROLLBACK，
// 任何一条真的 SQL 都会当场失败（这一层的数据访问一律走 mockgen 注入的仓储）。
// 只有断言事务边界本身的用例需要那份记录，其余的走 setupWorkspaceTest。
func setupWorkspaceTxTest(t *testing.T) (
	context.Context, *hubtest.TxLog, *mock_sync_repo.MockSyncObjectRepo,
	*mock_sync_repo.MockSyncLocalPathRepo, *mock_device_repo.MockDeviceRepo, *workspaceSvc,
) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	mPath := mock_sync_repo.NewMockSyncLocalPathRepo(ctrl)
	mDev := mock_device_repo.NewMockDeviceRepo(ctrl)
	sync_repo.RegisterSyncObject(mObj)
	sync_repo.RegisterSyncLocalPath(mPath)
	device_repo.RegisterDevice(mDev)
	t.Cleanup(func() { SetOnlineChecker(nil) })
	// 写入事务开头要锁账号序列（WithOrgWriteTx 的加锁次序），所以每个用例都得有一份
	// 自己的序列仓储替身：不装的话拿到的是上一个用例留下、控制器早已收尾的陈旧 mock。
	// 需要断言取号的用例另外调 registerSyncStateMock 换一份带期望的。
	mState := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncState(mState)
	mState.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	t.Cleanup(func() { sync_repo.RegisterSyncState(nil) })
	ctx, txLog := hubtest.TxDatabase(t)
	return ctx, txLog, mObj, mPath, mDev, New()
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// 一个 Agent、三档执行目标：没写运行设备的后端（派发跳过，如实标「未指定设备」）→
// 离线的 agentred → 在线的 agentred。要求顺序原样保留、离线档标不可用、第三档被选为
// 「当前生效」。
func TestListAccountAgents_GivenOrderedTargets_ThenFirstAvailableWithADeviceIsCurrent(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
	SetOnlineChecker(fakeOnlineChecker{online: map[string]bool{"fp-online": true, "fp-offline": false}})

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgent, SyncID: "agent-1",
			Payload: mustJSON(t, map[string]any{"name": "前端 Agent", "avatar_color": "#3B6896", "department_sync_id": "dept-1"})},
		{Kind: sync_entity.KindDepartment, SyncID: "dept-1", Payload: mustJSON(t, map[string]any{"name": "工程"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-local", AgentredFingerprint: "",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "cli_path": "/usr/local/bin/claude"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-offline", AgentredFingerprint: "fp-offline",
			Payload: mustJSON(t, map[string]any{"type": "claude_code"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-online", AgentredFingerprint: "fp-online",
			Payload: mustJSON(t, map[string]any{"type": "codex", "env_json": `{"SECRET":"x"}`})},
		{Kind: sync_entity.KindAgentExecTarget, SyncID: "t1",
			Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "backend-local", "sort_order": 0})},
		{Kind: sync_entity.KindAgentExecTarget, SyncID: "t2",
			Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "backend-offline", "sort_order": 1})},
		{Kind: sync_entity.KindAgentExecTarget, SyncID: "t3",
			Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "backend-online", "sort_order": 2})},
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return([]*device_entity.Device{
		{ID: 20, UserID: 7, Name: "书房小主机", Kind: device_entity.KindAgentred, Fingerprint: "fp-offline", Status: 1},
		{ID: 21, UserID: 7, Name: "公司 Mac mini", Kind: device_entity.KindAgentred, Fingerprint: "fp-online", Status: 1},
	}, nil)

	got, err := svc.ListAccountAgents(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	agent := got[0]
	assert.Equal(t, "前端 Agent", agent.Name)
	assert.Equal(t, "工程", agent.DepartmentName)
	require.Len(t, agent.ExecTargets, 3)

	assert.True(t, agent.ExecTargets[0].DeviceUnspecified)
	assert.Equal(t, AvailabilityNoDevice, agent.ExecTargets[0].Availability)
	assert.False(t, agent.ExecTargets[0].Current)

	assert.Equal(t, "书房小主机", agent.ExecTargets[1].DeviceName)
	assert.Equal(t, AvailabilityOffline, agent.ExecTargets[1].Availability)
	assert.False(t, agent.ExecTargets[1].Current)

	assert.Equal(t, "公司 Mac mini", agent.ExecTargets[2].DeviceName)
	assert.Equal(t, AvailabilityAvailable, agent.ExecTargets[2].Availability)
	assert.True(t, agent.ExecTargets[2].Current)
	assert.True(t, agent.HasAvailableTarget)
}

// 全部档都不可用（未配对/离线/未指定设备）时，Agent 级别的 has_available_target
// 落 false——前端据此渲染「没有可用的执行机器」。
func TestListAccountAgents_GivenAllTargetsUnavailable_ThenHasAvailableTargetFalse(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: mustJSON(t, map[string]any{"name": "测试 Agent"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", AgentredFingerprint: "fp-unknown",
			Payload: mustJSON(t, map[string]any{"type": "claude_code"})},
		{Kind: sync_entity.KindAgentExecTarget, SyncID: "t1",
			Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "backend-1", "sort_order": 0})},
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.ListAccountAgents(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.False(t, got[0].HasAvailableTarget)
	require.Len(t, got[0].ExecTargets, 1)
	assert.Equal(t, AvailabilityUnpaired, got[0].ExecTargets[0].Availability)
}

// R19 守卫：即便存储的 backend 载荷里混着 cli_path / env_json，视图对象序列化后
// 也绝不能带出这两个键或它们的值——因为 AgentView 一开始就没有能装下它们的字段。
func TestListAccountAgents_NeverCarriesCLIPathOrEnvJSON(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: mustJSON(t, map[string]any{"name": "运维 Agent"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", AgentredFingerprint: "",
			Payload: mustJSON(t, map[string]any{
				"type": "claude_code", "cli_path": "/Users/alice/.local/bin/claude", "env_json": `{"OPENAI_API_KEY":"sk-super-secret"}`,
			})},
		{Kind: sync_entity.KindAgentExecTarget, SyncID: "t1",
			Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "backend-1", "sort_order": 0})},
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.ListAccountAgents(ctx, 7)
	require.NoError(t, err)
	out := mustJSON(t, got)
	assert.NotContains(t, out, "/Users/alice")
	assert.NotContains(t, out, "sk-super-secret")
	assert.NotContains(t, out, "cli_path")
	assert.NotContains(t, out, "env_json")
}

// 「从项目里挑一个 Agent」要的两样在 AgentView 上：Agent 自己的图标，以及它**直接
// 加入**了哪些项目。成员关系存在同步组的 project_agent 里（桌面端 adapter_project 的
// syncwire.ProjectAgentPayload），这一档 kind 必须拉——不拉它，浏览器就答不出
// 「这个项目里有哪些 Agent」，只能退回按机器列。
//
// 继承（子项目看得见父项目的成员）**不在这一层算**：项目树已经整份发给浏览器了
// （/v1/workspace/projects 带 parent_sync_id），在服务端再算一遍等于把同一条规则
// 实现两次。这里只如实回「直接成员」。
func TestListAccountAgents_GivenProjectMembership_ThenCarriesAvatarIconAndDirectProjects(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	var askedKinds []string
	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, kinds []string) ([]*sync_entity.SyncObject, error) {
			askedKinds = kinds
			return []*sync_entity.SyncObject{
				{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: mustJSON(t, map[string]any{
					"name": "后端 Agent", "avatar_color": "agent-1", "avatar_icon": "server-cog"})},
				{Kind: sync_entity.KindAgent, SyncID: "agent-2", Payload: mustJSON(t, map[string]any{
					"name": "文档 Agent", "avatar_color": "agent-11"})},
				// 排序反着给：出参必须按 sync_id 稳定排序，不跟同步组的返回顺序走。
				{Kind: sync_entity.KindProjectAgent, SyncID: "pa-2", Payload: mustJSON(t, map[string]any{
					"project_sync_id": "proj-b", "agent_sync_id": "agent-1", "joined_at": 2})},
				{Kind: sync_entity.KindProjectAgent, SyncID: "pa-1", Payload: mustJSON(t, map[string]any{
					"project_sync_id": "proj-a", "agent_sync_id": "agent-1", "joined_at": 1})},
				// 已删除的成员关系不算数：退出项目之后它不该还留在清单里。
				{Kind: sync_entity.KindProjectAgent, SyncID: "pa-3", DeletedAt: 1700000000,
					Payload: mustJSON(t, map[string]any{
						"project_sync_id": "proj-c", "agent_sync_id": "agent-1", "joined_at": 3})},
			}, nil
		})
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.ListAccountAgents(ctx, 7)
	require.NoError(t, err)
	assert.Contains(t, askedKinds, sync_entity.KindProjectAgent,
		"不拉 project_agent 这一档，成员关系就永远是空的")
	require.Len(t, got, 2)

	byID := map[string]AgentView{}
	for _, a := range got {
		byID[a.SyncID] = a
	}
	assert.Equal(t, "server-cog", byID["agent-1"].AvatarIcon)
	assert.Equal(t, []string{"proj-a", "proj-b"}, byID["agent-1"].ProjectSyncIDs,
		"按 sync_id 排序，且删掉的那条不在内")
	assert.Empty(t, byID["agent-2"].ProjectSyncIDs, "没加入任何项目就如实留空，不补占位")
	assert.Empty(t, byID["agent-2"].AvatarIcon, "没选过图标就留空，不编一个默认值")
}

// agentred 展开：只列它自己在目标链里出现的 Agent（带档位），且项目清单只包含
// 已配置的那些——未配置的项目不出现，符合「只显示是否配置」的呈现约定。
//
// 「已配置」的来源是同步组里 kind=project_location、指纹等于这台机器的那些行
// （决策 13、决策 7）。上报组 device_local_paths 只有桌面端会写（R16），agentred
// 从不上报，照那张表取出来的清单永远是空的——因此这里连问都不问它。
func TestDeviceDetail_GivenAgentred_ThenListsRunnableAgentsWithRankAndConfiguredProjectsOnly(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mDev.EXPECT().Find(ctx, int64(20)).Return(
		&device_entity.Device{ID: 20, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "fp-a", Status: 1}, nil)
	var askedKinds []string
	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, kinds []string) ([]*sync_entity.SyncObject, error) {
			askedKinds = kinds
			return []*sync_entity.SyncObject{
				{Kind: sync_entity.KindProject, SyncID: "proj-1", Payload: mustJSON(t, map[string]any{"name": "agentre-server"})},
				{Kind: sync_entity.KindProject, SyncID: "proj-2", Payload: mustJSON(t, map[string]any{"name": "agentre-hub"})},
				// 这台机器上配了路径的项目。
				{Kind: sync_entity.KindProjectLocation, SyncID: "loc-1", ScopeSyncID: "proj-1",
					AgentredFingerprint: "fp-a", Payload: mustJSON(t, map[string]any{"path": "/srv/data/agentre-server"})},
				// 另一台 agentred 上的路径记录：不属于这台机器，不算「已配置」。
				{Kind: sync_entity.KindProjectLocation, SyncID: "loc-2", ScopeSyncID: "proj-2",
					AgentredFingerprint: "fp-b", Payload: mustJSON(t, map[string]any{"path": "/srv/other/agentre-hub"})},
				{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: mustJSON(t, map[string]any{"name": "前端 Agent"})},
				{Kind: sync_entity.KindAgent, SyncID: "agent-2", Payload: mustJSON(t, map[string]any{"name": "后端 Agent"})},
				{Kind: sync_entity.KindAgentBackend, SyncID: "b-other", AgentredFingerprint: "fp-b",
					Payload: mustJSON(t, map[string]any{"type": "claude_code"})},
				{Kind: sync_entity.KindAgentBackend, SyncID: "b-mine", AgentredFingerprint: "fp-a",
					Payload: mustJSON(t, map[string]any{"type": "claude_code"})},
				{Kind: sync_entity.KindAgentExecTarget, SyncID: "t1",
					Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "b-other", "sort_order": 0})},
				{Kind: sync_entity.KindAgentExecTarget, SyncID: "t2",
					Payload: mustJSON(t, map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "b-mine", "sort_order": 1})},
			}, nil
		})

	got, err := svc.DeviceDetail(ctx, 7, 20)
	require.NoError(t, err)
	assert.Equal(t, device_entity.KindAgentred, got.Kind)
	assert.Contains(t, askedKinds, sync_entity.KindProjectLocation)

	require.Len(t, got.RunnableAgents, 1)
	assert.Equal(t, "前端 Agent", got.RunnableAgents[0].Name)
	assert.Equal(t, 2, got.RunnableAgents[0].Rank)

	require.Len(t, got.Projects, 1)
	assert.Equal(t, "agentre-server", got.Projects[0].Name)
	assert.True(t, got.Projects[0].Configured)

	// R19 守卫：路径记录的正文过了这一层，但视图里只剩项目名与「已配置」这个布尔。
	out := mustJSON(t, got)
	assert.NotContains(t, out, "/srv/data")
	assert.NotContains(t, out, "path")
}

// 桌面端展开：不列 Agent（Agent 不按桌面端归属），项目清单列全部账号级项目，
// 各自标已配置/未配置——两种状态都要出现,且不出现路径正文。
func TestDeviceDetail_GivenDesktop_ThenListsAllProjectsConfiguredOrNotAndNoAgents(t *testing.T) {
	ctx, mObj, mPath, mDev, svc := setupWorkspaceTest(t)

	mDev.EXPECT().Find(ctx, int64(30)).Return(
		&device_entity.Device{ID: 30, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-d", Status: 1}, nil)
	mPath.EXPECT().ListByDevice(ctx, int64(7), int64(30)).Return([]*sync_entity.DeviceLocalPath{
		{UserID: 7, DeviceID: 30, ProjectSyncID: "proj-1", Path: "/Users/wyz/agentre-server"},
	}, nil)
	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindProject, SyncID: "proj-1", Payload: mustJSON(t, map[string]any{"name": "agentre-server"})},
		{Kind: sync_entity.KindProject, SyncID: "proj-2", Payload: mustJSON(t, map[string]any{"name": "agentre-hub"})},
	}, nil)

	got, err := svc.DeviceDetail(ctx, 7, 30)
	require.NoError(t, err)
	assert.Empty(t, got.RunnableAgents)
	require.Len(t, got.Projects, 2)

	byName := map[string]bool{}
	for _, p := range got.Projects {
		byName[p.Name] = p.Configured
	}
	assert.True(t, byName["agentre-server"])
	assert.False(t, byName["agentre-hub"])

	out := mustJSON(t, got)
	assert.NotContains(t, out, "/Users/wyz")
}

// 撤销/不属于自己账号的设备一律当不存在处理，不泄露「这个 ID 存在于别人账号下」。
func TestDeviceDetail_GivenForeignOrMissingDevice_ThenNotFound(t *testing.T) {
	ctx, _, _, mDev, svc := setupWorkspaceTest(t)
	mDev.EXPECT().Find(ctx, int64(99)).Return(
		&device_entity.Device{ID: 99, UserID: 8, Kind: device_entity.KindDesktop, Status: 1}, nil)

	_, err := svc.DeviceDetail(ctx, 7, 99)
	assert.Error(t, err)
}

// ── 「改在哪跑」：按指定档重算 Chosen ─────────────────────────────────────────

// ── R15 派发计划：从 web 给「某 Agent + 某项目」派活，落到哪台 agentred ────────

// ── 每端自己的派发顺序：按调用方浏览器的排列重排执行目标链 ──────────────────

func registerSyncStateMock(t *testing.T) *mock_sync_repo.MockSyncStateRepo {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	m := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncState(m)
	// 写入事务开头的那次账号序列加锁（workspace_svc.WithOrgWriteTx 的加锁次序）：
	// 它只是次序，不是这些用例被测的行为，一律放行。
	m.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	t.Cleanup(func() { sync_repo.RegisterSyncState(nil) })
	return m
}

func payloadKey(t *testing.T, payload, key string) any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(payload), &m))
	return m[key]
}

// ── 会话的项目归属（web 统一会话索引，规格 2026-08-17 决策 4）─────────────────

// 归属判定的正例与两条边界：cwd 与**这台机器上**某个项目的路径相等才算命中；
// 同一条路径挂在别的机器上不算；配不上任何项目的会话不产出条目（由调用方归入
// 「未归项目」）。R19 守卫：回给浏览器的东西里一条路径都没有——判定是在这一层
// 用路径做的，路径本身到此为止。
// 项目轴要把项目递归成树，因此除了名字还要父标识、颜色与排序——这几个键同步载荷
// 本来就带（agentre 侧 adapter_project.go），这一侧要把它们都解出来，不能只解 name。
func TestAccountProjects_GivenNestedProjects_ThenCarriesParentColorAndOrder(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), []string{
		sync_entity.KindProject, sync_entity.KindProjectAgent, sync_entity.KindProjectLocation,
	}).Return(
		[]*sync_entity.SyncObject{
			{Kind: sync_entity.KindProject, SyncID: "proj-parent", Payload: mustJSON(t, map[string]any{
				"name": "后端", "color": "#3B82F6", "sort_order": 0})},
			{Kind: sync_entity.KindProject, SyncID: "proj-child", Payload: mustJSON(t, map[string]any{
				"name": "agentre-server", "color": "#10B981",
				"parent_sync_id": "proj-parent", "sort_order": 2})},
		}, nil)
	// 「未配置」的判据要问账号里有哪些 agentred（决策 9）。
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.AccountProjects(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 2)

	byID := map[string]ProjectNodeView{}
	for _, p := range got {
		byID[p.SyncID] = p
	}
	assert.Equal(t, "后端", byID["proj-parent"].Name)
	assert.Equal(t, "#3B82F6", byID["proj-parent"].Color)
	assert.Empty(t, byID["proj-parent"].ParentSyncID)
	assert.Equal(t, "agentre-server", byID["proj-child"].Name)
	assert.Equal(t, "proj-parent", byID["proj-child"].ParentSyncID)
	assert.Equal(t, 2, byID["proj-child"].SortOrder)
}

// 项目图标要和桌面端画的是同一个：同步载荷里的 icon 原样带出来，供 web 的项目轴
// 画「项目色底 + 项目自己的图标」而不是通用文件夹。从没选过图标的项目如实留空，
// 不补一个假默认值——前端落到名字首字母那条兜底认的是「空」。
func TestAccountProjects_GivenIconInPayload_ThenCarriesIconAndEmptyWhenAbsent(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), []string{
		sync_entity.KindProject, sync_entity.KindProjectAgent, sync_entity.KindProjectLocation,
	}).Return(
		[]*sync_entity.SyncObject{
			{Kind: sync_entity.KindProject, SyncID: "proj-with-icon", Payload: mustJSON(t, map[string]any{
				"name": "后端", "icon": "🚀", "color": "#3B82F6"})},
			{Kind: sync_entity.KindProject, SyncID: "proj-no-icon", Payload: mustJSON(t, map[string]any{
				"name": "前端", "color": "#10B981"})},
		}, nil)
	// 「未配置」的判据要问账号里有哪些 agentred（决策 9）。
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.AccountProjects(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 2)

	byID := map[string]ProjectNodeView{}
	for _, p := range got {
		byID[p.SyncID] = p
	}
	assert.Equal(t, "🚀", byID["proj-with-icon"].Icon)
	assert.Empty(t, byID["proj-no-icon"].Icon)
}

// ── 浏览器直写组织面（规格 2026-08-18「server 端的组织管理面」）─────────────────

// assertWriteCode 断言一次被拒的写入带的是这个业务码：写通道的每一种拒绝都要能被
// 浏览器分辨（「不能建后端」与「这行不是你的」在界面上是两种完全不同的交代）。
func assertWriteCode(t *testing.T, err error, want int) {
	t.Helper()
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, want, he.Code)
}

// liveOrgRow 造一行存活的同步对象，载荷由调用方原样给出。
func liveOrgRow(id int64, kind, syncID, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID: id, UserID: 7, Kind: kind, SyncID: syncID, Payload: payload,
		Version: 10, OriginFingerprint: "fp-5", Createtime: 1, Updatetime: 1,
	}
}

// 建：三类对象各自由 server 分配同步标识与版本号，落在调用方账号下，来源记空串
// （决策 21：0 = 服务端直写，不是任何一台设备推上来的）。
func TestCreateOrgObject_GivenWritableKinds_ThenServerAllocatesIDVersionAndRecordsItselfAsSource(t *testing.T) {
	cases := []struct {
		name   string
		kind   string
		fields map[string]any
	}{
		{"部门", sync_entity.KindDepartment, map[string]any{"name": "工程"}},
		{"Agent", sync_entity.KindAgent, map[string]any{"name": "前端 Agent", "prompt_json": `{"text":"你是"}`}},
		{"执行目标", sync_entity.KindAgentExecTarget, map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "b-1", "sort_order": 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mState := registerSyncStateMock(t)
			if tc.kind == sync_entity.KindAgentExecTarget {
				// 执行目标只能引用**已有**后端，因此这一档的 backend 要先核对存在。
				mObj.EXPECT().Find(ctx, int64(7), "b-1").Return(
					liveOrgRow(9, sync_entity.KindAgentBackend, "b-1", `{"type":"claude_code"}`), nil)
			}
			mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(101), nil)
			var saved *sync_entity.SyncObject
			mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

			got, err := svc.CreateOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: tc.kind, Fields: tc.fields})
			require.NoError(t, err)
			require.NotNil(t, saved)

			assert.Equal(t, int64(7), saved.UserID, "写入范围只由鉴权上下文里的账号圈定")
			assert.Equal(t, tc.kind, saved.Kind)
			assert.NotEmpty(t, saved.SyncID, "新行的同步标识由 server 分配")
			assert.Equal(t, saved.SyncID, got.SyncID)
			assert.Equal(t, int64(101), saved.Version, "版本号来自账号级单调序列")
			assert.Equal(t, int64(101), got.Version)
			assert.Empty(t, saved.OriginFingerprint, "服务端直写的来源标识是空串")
			assert.Zero(t, saved.DeletedAt)
			assert.Positive(t, saved.SyncUpdatedAt)
			for k, v := range tc.fields {
				assert.EqualValues(t, v, payloadKey(t, saved.Payload, k))
			}
		})
	}
}

// 两次新建拿到的是两个不同的同步标识——同一个标识会让第二次直接覆盖第一次。
func TestCreateOrgObject_GivenTwoCalls_ThenSyncIDsDiffer(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(101), nil).Times(2)
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	first, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, Fields: map[string]any{"name": "工程"}})
	require.NoError(t, err)
	second, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, Fields: map[string]any{"name": "设计"}})
	require.NoError(t, err)
	assert.NotEqual(t, first.SyncID, second.SyncID)
}

// 改部门：**载荷里没被这次请求提到的键必须原样活下来**。
//
// sync_objects 是整行 last-write-wins（前置规格决策 4 把字段级合并列为非目标），
// 把载荷解进一个 Go 结构体再 marshal 回去，结构体没声明的键会被静默抹掉——这正是
// 已删的执行目标重排写路径踩过一次的那个坑。因此每一条新写
// 路径各来一份守卫，且都刻意在载荷里放一个**任何 Go 结构体都没声明**的键。
func TestUpdateOrgObject_GivenDepartmentRename_ThenUntouchedKeysSurvive(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(liveOrgRow(1, sync_entity.KindDepartment, "dept-1",
		`{"name":"工程","description":"原简介","icon":"🏢","accent_color":"#3B6896",`+
			`"lead_agent_sync_id":"agent-1","sort_order":3,"future_key_from_a_newer_desktop":"保留我"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(102), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	got, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		Fields: map[string]any{"name": "平台工程"}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.Equal(t, "平台工程", payloadKey(t, saved.Payload, "name"))
	assert.Equal(t, "原简介", payloadKey(t, saved.Payload, "description"))
	assert.Equal(t, "🏢", payloadKey(t, saved.Payload, "icon"))
	assert.Equal(t, "#3B6896", payloadKey(t, saved.Payload, "accent_color"))
	assert.Equal(t, "agent-1", payloadKey(t, saved.Payload, "lead_agent_sync_id"))
	assert.EqualValues(t, 3, payloadKey(t, saved.Payload, "sort_order"))
	assert.Equal(t, "保留我", payloadKey(t, saved.Payload, "future_key_from_a_newer_desktop"))

	assert.Equal(t, int64(102), saved.Version)
	assert.Equal(t, int64(102), got.Version)
	assert.Equal(t, "dept-1", got.SyncID)
	assert.Empty(t, saved.OriginFingerprint, "改也是服务端直写")
	assert.Zero(t, saved.DeletedAt)
}

// 改 Agent 的名字不抹掉系统提示词与工具授权（规格点名的两个键），也不抹掉一个
// 任何 Go 结构体都没声明的键。
func TestUpdateOrgObject_GivenAgentRename_ThenPromptToolsAndUndeclaredKeysSurvive(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(liveOrgRow(2, sync_entity.KindAgent, "agent-1",
		`{"name":"前端 Agent","prompt_json":"{\"text\":\"你是前端\"}","tools_json":"[\"read\",\"write\"]",`+
			`"avatar_hash":"sha256:abc","pinned":true,"future_key_from_a_newer_desktop":"保留我"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(103), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"name": "全栈 Agent"}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.Equal(t, "全栈 Agent", payloadKey(t, saved.Payload, "name"))
	assert.Equal(t, `{"text":"你是前端"}`, payloadKey(t, saved.Payload, "prompt_json"))
	assert.Equal(t, `["read","write"]`, payloadKey(t, saved.Payload, "tools_json"))
	assert.Equal(t, "sha256:abc", payloadKey(t, saved.Payload, "avatar_hash"))
	assert.Equal(t, true, payloadKey(t, saved.Payload, "pinned"))
	assert.Equal(t, "保留我", payloadKey(t, saved.Payload, "future_key_from_a_newer_desktop"))
	assert.Empty(t, saved.OriginFingerprint)
}

// 改执行目标的技能授权不抹掉 sort_order（另一条写路径正在写的键）与未声明的键。
func TestUpdateOrgObject_GivenExecTargetSkills_ThenSortOrderAndUndeclaredKeysSurvive(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "t-1").Return(liveOrgRow(3, sync_entity.KindAgentExecTarget, "t-1",
		`{"agent_sync_id":"agent-1","backend_sync_id":"b-1","sort_order":2,"skills_json":"[]",`+
			`"future_key_from_a_newer_desktop":"保留我"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(104), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgentExecTarget, SyncID: "t-1",
		Fields: map[string]any{"skills_json": `["org"]`}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.Equal(t, `["org"]`, payloadKey(t, saved.Payload, "skills_json"))
	assert.EqualValues(t, 2, payloadKey(t, saved.Payload, "sort_order"))
	assert.Equal(t, "agent-1", payloadKey(t, saved.Payload, "agent_sync_id"))
	assert.Equal(t, "b-1", payloadKey(t, saved.Payload, "backend_sync_id"))
	assert.Equal(t, "保留我", payloadKey(t, saved.Payload, "future_key_from_a_newer_desktop"))
	assert.Empty(t, saved.OriginFingerprint)
}

// 删：落墓碑而不是物理删除，墓碑本身也吃一个新版本号（删除要能被下行游标带走），
// 来源同样记 0。
func TestDeleteOrgObject_GivenWritableKinds_ThenTombstonedWithNewVersionAndServerSource(t *testing.T) {
	for _, kind := range []string{
		sync_entity.KindDepartment, sync_entity.KindAgent, sync_entity.KindAgentExecTarget,
	} {
		t.Run(kind, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mState := registerSyncStateMock(t)

			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "row-1").Return(
				liveOrgRow(4, kind, "row-1", `{"name":"要删掉的"}`), nil)
			switch kind {
			case sync_entity.KindAgent:
				// 删 Agent 要查它名下的执行目标、项目成员关系与记忆（级联见专门的用例）。
				mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), agentCascadeKinds).Return(nil, nil)
			case sync_entity.KindDepartment:
				mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindMemory}).Return(nil, nil)
			}
			mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(105), nil)
			var saved *sync_entity.SyncObject
			mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

			got, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: kind, SyncID: "row-1"})
			require.NoError(t, err)
			require.NotNil(t, saved)

			assert.Positive(t, saved.DeletedAt, "删除落墓碑，不是物理删除")
			assert.Equal(t, int64(105), saved.Version)
			assert.Equal(t, int64(105), got.Version)
			assert.Empty(t, saved.OriginFingerprint)
			assert.Equal(t, `{"name":"要删掉的"}`, saved.Payload, "墓碑保留正文，与设备离开账号那条路径一致")
		})
	}
}

// web 组织面是「谁发信号」三处之一——server 直写之后要把账号级实时通道推进到这一版，
// 建 / 改 / 删各自都得触发，另一台桌面端才不必等 30 秒轮询就看到浏览器这边的改动。
func TestCreateOrgObject_ThenBroadcastsAccountVersion(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	stub := registerAccountChanStub(t)

	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(201), nil)
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, Fields: map[string]any{"name": "工程"}})
	require.NoError(t, err)

	assert.Equal(t, []accountChanCall{{accountID: 7, frameType: accountchan_svc.FrameTypeSyncVersion, version: 201}}, stub.recordedCalls())
}

func TestUpdateOrgObject_ThenBroadcastsAccountVersion(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	stub := registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(202), nil)
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		Fields: map[string]any{"name": "平台工程"}})
	require.NoError(t, err)

	assert.Equal(t, []accountChanCall{{accountID: 7, frameType: accountchan_svc.FrameTypeSyncVersion, version: 202}}, stub.recordedCalls())
}

func TestDeleteOrgObject_ThenBroadcastsAccountVersion(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	stub := registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindMemory}).Return(nil, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(203), nil)
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1"})
	require.NoError(t, err)

	assert.Equal(t, []accountChanCall{{accountID: 7, frameType: accountchan_svc.FrameTypeSyncVersion, version: 203}}, stub.recordedCalls())
}

// 建在校验阶段就被拒时不该碰仓储，自然也不该广播——这条既有的拒绝路径本就不烧
// 版本号，写一条断言钉住「没有一次广播」，防止日后有人把广播调用挪到检查之前。
func TestOrgWrite_GivenRejectedBeforeWriting_ThenNoBroadcast(t *testing.T) {
	ctx, _, _, _, svc := setupWorkspaceTest(t)
	stub := registerAccountChanStub(t)

	_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgentBackend, Fields: map[string]any{"name": "x"}})
	require.Error(t, err)

	assert.Empty(t, stub.recordedCalls())
}

// 广播失败只记录、不回滚已经落库的写入——写入的权威性在数据库，不在通道
// （规格「失败处理」）。web 组织面的写入必须照常成功返回。
func TestUpdateOrgObject_GivenBroadcastFails_ThenWriteStillSucceeds(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	stub := registerAccountChanStub(t)
	stub.err = errors.New("redis unreachable")

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(204), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	got, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		Fields: map[string]any{"name": "平台工程"}})

	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, int64(204), got.Version, "写入照常落库，不因广播失败回滚")
}

// 后端在 web 上只读：agent_backend 带着 cli_path 与 env_json（本机可执行文件路径
// 与透传环境变量），浏览器无从知道那台机器上的可执行文件在哪，建出来的档必然不可用。
// 建 / 改 / 删三个动作都必须在碰仓储之前就拒掉（mock 是严格的：任何一次仓储调用
// 都会让这条测试红）。
//
// 项目一族自 2026-08-20 那一轮起**在**这条通道里（它们的载荷全是「指向」，没有一件
// 是机器上的东西），因此不在这份清单里；它们自己的判据在 project_write_test.go 与
// project_location_test.go。剩下的只有 backend 与「压根不是同步组的类型」两种。
func TestOrgWrite_GivenNonWritableKind_ThenRefusedBeforeTouchingTheRepo(t *testing.T) {
	for _, kind := range []string{sync_entity.KindAgentBackend, ""} {
		t.Run("kind="+kind, func(t *testing.T) {
			ctx, _, _, _, svc := setupWorkspaceTest(t)
			in := OrgWriteInput{UserID: 7, Kind: kind, SyncID: "x-1",
				Fields: map[string]any{"name": "x", "cli_path": "/usr/local/bin/claude"}}

			_, err := svc.CreateOrgObject(ctx, in)
			assertWriteCode(t, err, code.OrgKindNotWritable)
			_, err = svc.UpdateOrgObject(ctx, in)
			assertWriteCode(t, err, code.OrgKindNotWritable)
			_, err = svc.DeleteOrgObject(ctx, in)
			assertWriteCode(t, err, code.OrgKindNotWritable)
		})
	}
}

// 跨账号写不进去：行按（账号, 同步标识）取，账号来自鉴权上下文而不是请求体，
// 别的账号的那一行在这里取不到，于是一步都走不到写入。
func TestOrgWrite_GivenObjectOfAnotherAccount_ThenNotFoundAndNothingWritten(t *testing.T) {
	for _, op := range []string{"update", "delete"} {
		t.Run(op, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			// 严格 mock：没有 NextVersion / Save 的期望，写一次就红。
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-of-account-8").Return(nil, nil)

			in := OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment,
				SyncID: "dept-of-account-8", Fields: map[string]any{"name": "偷改"}}
			var err error
			if op == "update" {
				_, err = svc.UpdateOrgObject(ctx, in)
			} else {
				_, err = svc.DeleteOrgObject(ctx, in)
			}
			assertWriteCode(t, err, code.OrgObjectNotFound)
		})
	}
}

// 同步标识存在但类型对不上（拿部门的标识走 Agent 端点）同样按「找不到」拒，
// 不告诉调用方那个标识其实是什么——写通道不该成为一个探测器。
func TestUpdateOrgObject_GivenKindMismatch_ThenNotFound(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "dept-1",
		Fields: map[string]any{"name": "改成 Agent"}})
	assertWriteCode(t, err, code.OrgObjectNotFound)
}

// 墓碑不复活（R6）：已经被删掉的行，改与删都明确拒绝，且都不再吃版本号。
func TestOrgWrite_GivenTombstonedObject_ThenRefusedAsDeleted(t *testing.T) {
	for _, op := range []string{"update", "delete"} {
		t.Run(op, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			row := liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`)
			row.DeletedAt = 1700000000000
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(row, nil)

			in := OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
				Fields: map[string]any{"name": "复活"}}
			var err error
			if op == "update" {
				_, err = svc.UpdateOrgObject(ctx, in)
			} else {
				_, err = svc.DeleteOrgObject(ctx, in)
			}
			assertWriteCode(t, err, code.OrgObjectDeleted)
		})
	}
}

// 新建缺必填字段时当场拒：没有名字的部门 / Agent 在桌面端落不了地（实体自己的
// Check 拦下），落成一行同步对象只会让它在每一端都卡着。
func TestCreateOrgObject_GivenMissingRequiredField_ThenRejectedBeforeWriting(t *testing.T) {
	cases := map[string]OrgWriteInput{
		"部门没名字":      {UserID: 7, Kind: sync_entity.KindDepartment, Fields: map[string]any{"icon": "🏢"}},
		"Agent 名字为空": {UserID: 7, Kind: sync_entity.KindAgent, Fields: map[string]any{"name": "  "}},
		"执行目标没有 agent": {UserID: 7, Kind: sync_entity.KindAgentExecTarget,
			Fields: map[string]any{"backend_sync_id": "b-1"}},
		"执行目标没有 backend": {UserID: 7, Kind: sync_entity.KindAgentExecTarget,
			Fields: map[string]any{"agent_sync_id": "agent-1"}},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, _, _, _, svc := setupWorkspaceTest(t)
			_, err := svc.CreateOrgObject(ctx, in)
			assertWriteCode(t, err, code.InvalidParameter)
		})
	}
}

// 执行目标只能引用**已有**后端：引用一个账号里没有的（别人的、或已落墓碑的）
// backend 时拒绝，不落下一档永远不可用的执行目标。
func TestCreateOrgObject_GivenExecTargetReferencingUnknownBackend_ThenRejected(t *testing.T) {
	tombstoned := liveOrgRow(9, sync_entity.KindAgentBackend, "b-gone", `{"type":"claude_code"}`)
	tombstoned.DeletedAt = 1700000000000
	cases := map[string]*sync_entity.SyncObject{
		"账号里没有这一行":  nil,
		"已落墓碑":      tombstoned,
		"标识指向的不是后端": liveOrgRow(9, sync_entity.KindAgent, "b-gone", `{"name":"其实是个 Agent"}`),
	}
	for name, found := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mObj.EXPECT().Find(ctx, int64(7), "b-gone").Return(found, nil)

			_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgentExecTarget,
				Fields: map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "b-gone"}})
			assertWriteCode(t, err, code.OrgBackendNotFound)
		})
	}
}

// ── 浏览器读组织面（规格 2026-08-18「server 端的组织管理面」）─────────────────
//
// 写通道在上面，读侧在这里：浏览器仅凭会话就要读到索引与详情要画的全部材料。
// 索引要部门（含空部门与父子关系）与 Agent 行，详情要 Agent 的完整组织字段、
// 每档执行目标（含技能）以及「配一档时能挑哪些后端」。

// orgRow 造一行存活的组织类同步对象。
func orgRow(t *testing.T, kind, syncID string, payload map[string]any) *sync_entity.SyncObject {
	t.Helper()
	return &sync_entity.SyncObject{Kind: kind, SyncID: syncID, Payload: mustJSON(t, payload)}
}

// 空部门照常摆组头（规格「索引」决策 13）：一个部门有没有 Agent 与它在不在索引里
// 无关——按「有 Agent 的部门」反推组头，空部门就会从界面上整个消失，用户也就再也
// 拖不进去东西。父子关系同样必须读得到：组头按 parent 递归缩进。
func TestOrgChart_GivenEmptyAndNestedDepartments_ThenAllOfThemAreReadableWithHierarchy(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindDepartment, "dept-eng", map[string]any{
			"name": "工程", "description": "写代码的", "icon": "code", "accent_color": "#3B6896",
			"lead_agent_sync_id": "agent-1", "sort_order": 1,
		}),
		orgRow(t, sync_entity.KindDepartment, "dept-fe", map[string]any{
			"name": "前端", "parent_sync_id": "dept-eng", "sort_order": 2,
		}),
		orgRow(t, sync_entity.KindDepartment, "dept-empty", map[string]any{
			"name": "还没人的部门", "sort_order": 0,
		}),
		orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{
			"name": "老王", "department_sync_id": "dept-eng",
		}),
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)

	ids := make([]string, 0, len(got.Departments))
	for _, d := range got.Departments {
		ids = append(ids, d.SyncID)
	}
	assert.Equal(t, []string{"dept-empty", "dept-eng", "dept-fe"}, ids,
		"一个 Agent 都没有的部门也要在，且按 sort_order 排")

	eng := got.Departments[1]
	assert.Equal(t, "工程", eng.Name)
	assert.Equal(t, "写代码的", eng.Description)
	assert.Equal(t, "code", eng.Icon)
	assert.Equal(t, "#3B6896", eng.AccentColor)
	assert.Equal(t, "agent-1", eng.LeadAgentSyncID, "组头上的 Lead")
	assert.Empty(t, eng.ParentSyncID)
	assert.Equal(t, "dept-eng", got.Departments[2].ParentSyncID, "子部门缩在父部门里")
}

// 详情的字段集合与桌面端一致（规格「详情」：没有新增也没有删除）——身份栏的名称 /
// 简介 / 头像 / 配色 / 归属，行为栏的系统提示词与工具授权，一个都不能少，
// 否则 server 那一面画不出同形的详情。归属二选一的两个键都要如实带出：
// 界面靠它们把下拉停在正确的那一组上。
func TestOrgChart_GivenAgent_ThenCarriesEveryFieldTheDetailEdits(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{
			"name": "前端 Agent", "description": "管样式的", "avatar_color": "#3B6896",
			"avatar_icon": "sparkles", "system_badge": "", "department_sync_id": "dept-1",
			"sort_order": 3, "prompt_json": `{"text":"你是一个前端"}`,
			"tools_json": `{"granted":["org"]}`,
		}),
		orgRow(t, sync_entity.KindAgent, "agent-sub", map[string]any{
			"name": "下属 Agent", "parent_agent_sync_id": "agent-1", "sort_order": 1,
		}),
		orgRow(t, sync_entity.KindAgent, "agent-system", map[string]any{
			"name": "系统 Agent", "system_badge": "default", "sort_order": 2,
		}),
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got.Agents, 3)

	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}
	lead := byID["agent-1"]
	assert.Equal(t, "前端 Agent", lead.Name)
	assert.Equal(t, "管样式的", lead.Description)
	assert.Equal(t, "#3B6896", lead.AvatarColor)
	assert.Equal(t, "sparkles", lead.AvatarIcon)
	assert.Equal(t, "dept-1", lead.DepartmentSyncID)
	assert.Empty(t, lead.ParentAgentSyncID)
	assert.Equal(t, 3, lead.SortOrder)
	assert.Equal(t, `{"text":"你是一个前端"}`, lead.PromptJSON, "行为栏的系统提示词")
	assert.Equal(t, `{"granted":["org"]}`, lead.ToolsJSON, "行为栏的工具授权")

	assert.Equal(t, "agent-1", byID["agent-sub"].ParentAgentSyncID, "行内的「↳ 主管」")
	assert.Empty(t, byID["agent-sub"].DepartmentSyncID, "归属二选一：挂上级时部门为空")
	assert.Equal(t, "default", byID["agent-system"].SystemBadge, "系统 Agent 单独置顶一行")
}

// 执行目标一档一行：行上要有机器、后端与状态摘要，技能折在行内（规格「详情」）。
// 每档还要带自己的同步标识——改技能授权与删掉这一档都按它定位，缺了它详情就只
// 读得出来、改不动。
func TestOrgChart_GivenExecTargets_ThenEachTierCarriesBackendStatusAndSkills(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
	SetOnlineChecker(fakeOnlineChecker{online: map[string]bool{"fp-online": true}})

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{"name": "前端 Agent"}),
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-offline", AgentredFingerprint: "fp-offline",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "书房的 Claude"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-online", AgentredFingerprint: "fp-online",
			Payload: mustJSON(t, map[string]any{"type": "codex", "name": "公司的 Codex"})},
		orgRow(t, sync_entity.KindAgentExecTarget, "target-2", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-online", "sort_order": 2,
			"skills_json": `{"granted":["web-search"]}`,
		}),
		orgRow(t, sync_entity.KindAgentExecTarget, "target-1", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-offline", "sort_order": 1,
		}),
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return([]*device_entity.Device{
		{ID: 20, UserID: 7, Name: "书房小主机", Kind: device_entity.KindAgentred, Fingerprint: "fp-offline", Status: 1},
		{ID: 21, UserID: 7, Name: "公司 Mac mini", Kind: device_entity.KindAgentred, Fingerprint: "fp-online", Status: 1},
	}, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got.Agents, 1)
	targets := got.Agents[0].ExecTargets
	require.Len(t, targets, 2)

	assert.Equal(t, "target-1", targets[0].SyncID, "按 sort_order，且带自己的同步标识")
	assert.Equal(t, 1, targets[0].Rank)
	assert.Equal(t, "backend-offline", targets[0].BackendSyncID)
	assert.Equal(t, "书房的 Claude", targets[0].BackendName)
	assert.Equal(t, "claude_code", targets[0].BackendType)
	assert.Equal(t, "书房小主机", targets[0].DeviceName)
	assert.Equal(t, int64(20), targets[0].DeviceID)
	assert.Equal(t, AvailabilityOffline, targets[0].Availability, "不可用的档留在列表里并给出原因")
	assert.False(t, targets[0].Current)
	assert.Empty(t, targets[0].SkillsJSON)

	assert.Equal(t, "target-2", targets[1].SyncID)
	assert.Equal(t, AvailabilityAvailable, targets[1].Availability)
	assert.True(t, targets[1].Current, "当前生效的一档在视觉上与其余区分")
	assert.Equal(t, `{"granted":["web-search"]}`, targets[1].SkillsJSON, "技能折在行内")
}

// 配一档执行目标时浏览器要挑一个后端：能挑的就是账号里**已有**的那些
// （规格「后端是机器的，浏览器只能引用，不能创建或编辑」）。每一项要说清楚它在哪台
// 机器上、此刻能不能用——否则用户挑完才发现那台机器根本不在了。
func TestSelectableBackends_GivenBackendsAcrossMachines_ThenEachCarriesMachineAndStatus(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
	SetOnlineChecker(fakeOnlineChecker{online: map[string]bool{"fp-online": true}})

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-online", AgentredFingerprint: "fp-online",
			Payload: mustJSON(t, map[string]any{"type": "codex", "name": "公司的 Codex"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-offline", AgentredFingerprint: "fp-offline",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "书房的 Claude"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-gone", AgentredFingerprint: "fp-unknown",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "已经离开账号的那台"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-local", AgentredFingerprint: "",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "没写运行设备的那个"})},
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return([]*device_entity.Device{
		{ID: 20, UserID: 7, Name: "书房小主机", Kind: device_entity.KindAgentred, Fingerprint: "fp-offline", Status: 1},
		{ID: 21, UserID: 7, Name: "公司 Mac mini", Kind: device_entity.KindAgentred, Fingerprint: "fp-online", Status: 1},
	}, nil)

	got, err := svc.SelectableBackends(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 4, "不可用的档也留在清单里，隐藏了用户不知道为什么轮不到它")

	byID := map[string]OrgBackendView{}
	for _, b := range got {
		byID[b.SyncID] = b
	}
	assert.Equal(t, "公司的 Codex", byID["backend-online"].Name)
	assert.Equal(t, "codex", byID["backend-online"].BackendType)
	assert.Equal(t, int64(21), byID["backend-online"].DeviceID)
	assert.Equal(t, "公司 Mac mini", byID["backend-online"].DeviceName)
	assert.Equal(t, AvailabilityAvailable, byID["backend-online"].Availability)

	assert.Equal(t, AvailabilityOffline, byID["backend-offline"].Availability)
	assert.Equal(t, "书房小主机", byID["backend-offline"].DeviceName)
	assert.Equal(t, AvailabilityUnpaired, byID["backend-gone"].Availability)
	assert.Empty(t, byID["backend-gone"].DeviceName)
	assert.True(t, byID["backend-local"].DeviceUnspecified)
	assert.Equal(t, AvailabilityNoDevice, byID["backend-local"].Availability)
}

// 判据这一侧的守卫（规格 2026-08-21「同步与身份」）：一个后端在哪台机器上、此刻
// 能不能用，全部由它那一列 agentred_fingerprint 决定——在账号里且活跃且在线为可用，
// 在账号里但不在线为离线，指纹在账号下找不到设备为「已撤销」（unpaired），
// **空指纹为「未指定设备」**（AvailabilityNoDevice）。
//
// 这里断言的是**线上取值本身**而不是常量：浏览器按这几个字符串分支，改掉任何一个
// 都是改契约，得让它在这里红一次。
func TestSelectableBackends_GivenFingerprintVerdicts_ThenEmptyFingerprintIsNoDeviceNotSkippedForWeb(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
	SetOnlineChecker(fakeOnlineChecker{online: map[string]bool{"fp-online": true}})

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-online", AgentredFingerprint: "fp-online",
			Payload: mustJSON(t, map[string]any{"type": "codex", "name": "在线那台"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-offline", AgentredFingerprint: "fp-offline",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "离线那台"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-revoked", AgentredFingerprint: "fp-revoked",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "撤销掉的那台"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "b-nodevice", AgentredFingerprint: "",
			Payload: mustJSON(t, map[string]any{"type": "claude_code", "name": "没写设备的存量"})},
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return([]*device_entity.Device{
		{ID: 20, UserID: 7, Name: "书房小主机", Kind: device_entity.KindAgentred, Fingerprint: "fp-offline", Status: 1},
		{ID: 21, UserID: 7, Name: "公司 Mac mini", Kind: device_entity.KindAgentred, Fingerprint: "fp-online", Status: 1},
	}, nil)

	got, err := svc.SelectableBackends(ctx, 7)
	require.NoError(t, err)
	byID := map[string]OrgBackendView{}
	for _, b := range got {
		byID[b.SyncID] = b
	}
	require.Len(t, byID, 4)

	assert.Equal(t, "available", byID["b-online"].Availability)
	assert.Equal(t, "offline", byID["b-offline"].Availability)
	assert.Equal(t, "unpaired", byID["b-revoked"].Availability,
		"指纹在账号下找不到设备 = 已撤销，与执行目标那一侧同一条判据")
	assert.Empty(t, byID["b-revoked"].DeviceName, "不知道是哪台机器，不编一个")

	assert.Equal(t, "no_device", byID["b-nodevice"].Availability,
		"空指纹是「未指定设备」，不是「跳过桌面端本机档」")
	assert.NotEqual(t, "skipped_for_web", byID["b-nodevice"].Availability)
	assert.Empty(t, byID["b-nodevice"].DeviceName)
	assert.Zero(t, byID["b-nodevice"].DeviceID)
}

// R19 守卫（值这一侧）：即便后端载荷里就摆着 cli_path 与 env_json，组织面读侧
// 序列化后也绝不能带出这两个键或它们的值——因为这几个视图类型一开始就没有能装下
// 它们的字段。挑后端的那个清单是本轮最吃紧的一处：它是**专门**用来呈现后端的。
func TestOrgReads_NeverCarryCLIPathOrEnvJSON(t *testing.T) {
	backendRows := func() []*sync_entity.SyncObject {
		return []*sync_entity.SyncObject{
			orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{"name": "运维 Agent"}),
			{Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", AgentredFingerprint: "",
				Payload: mustJSON(t, map[string]any{
					"type": "claude_code", "name": "本机 Claude",
					"cli_path": "/Users/alice/.local/bin/claude",
					"env_json": `{"OPENAI_API_KEY":"sk-super-secret"}`,
				})},
			orgRow(t, sync_entity.KindAgentExecTarget, "target-1", map[string]any{
				"agent_sync_id": "agent-1", "backend_sync_id": "backend-1", "sort_order": 0,
			}),
		}
	}

	t.Run("OrgChart", func(t *testing.T) {
		ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
		mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return(backendRows(), nil)
		mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

		got, err := svc.OrgChart(ctx, 7)
		require.NoError(t, err)
		assertNoMachineLocalSecret(t, mustJSON(t, got))
	})

	t.Run("SelectableBackends", func(t *testing.T) {
		ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
		mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return(backendRows(), nil)
		mDev.EXPECT().ListByUser(ctx, int64(7)).Return(nil, nil)

		got, err := svc.SelectableBackends(ctx, 7)
		require.NoError(t, err)
		assertNoMachineLocalSecret(t, mustJSON(t, got))
	})
}

func assertNoMachineLocalSecret(t *testing.T, out string) {
	t.Helper()
	assert.NotContains(t, out, "/Users/alice")
	assert.NotContains(t, out, "sk-super-secret")
	assert.NotContains(t, out, "cli_path")
	assert.NotContains(t, out, "env_json")
}

// R19 守卫（类型这一侧，规格点名的那条「本轮新增的每一个发往浏览器的视图都要沿用
// 同一种守法」）：守的不是「这一次没填」，而是**类型上根本没有能装下它的字段**。
// 上面那条值守卫只看这一次的取值，给视图加一个 CLIPath 字段而这次恰好为空，它照样
// 绿；这一条不会——它逐字段扫类型本身。
//
// 两个方向都测（docs/testing.md「Guard tests」）：真实视图必须一条都不命中，而一个
// 故意违规的探针必须**被抓到**——只测前者的话，一个什么都发现不了的探测器同样绿。
func TestOrgViews_HaveNoFieldThatCouldHoldAMachineLocalSecret(t *testing.T) {
	for _, view := range []any{
		OrgChartView{}, OrgDepartmentView{}, OrgAgentView{}, OrgExecTargetView{}, OrgBackendView{},
	} {
		typ := reflect.TypeOf(view)
		t.Run(typ.Name(), func(t *testing.T) {
			assert.Empty(t, machineLocalFields(typ),
				"%s 上出现了能装下机器本地路径 / 环境变量的字段：R19 的守法是结构性的", typ.Name())
		})
	}

	// 反向：探针类型必须被抓到，否则上面那一片绿只说明扫描器坏了。
	type violatingProbe struct {
		Name    string
		CLIPath string
		EnvJSON string
	}
	assert.ElementsMatch(t, []string{"CLIPath", "EnvJSON"},
		machineLocalFields(reflect.TypeOf(violatingProbe{})),
		"扫描器自己必须能抓到违规字段")
}

// machineLocalFields 深走一个视图类型，回所有「名字就说明它装的是机器上的东西」的
// 字段。禁词只有这三个：R19 的红线是**本机可执行文件路径与透传环境变量**
// （规格「后端是机器的」），不是「凡是敏感的都不许」。
func machineLocalFields(typ reflect.Type) []string {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if typ.Kind() != reflect.Struct {
		return nil
	}
	var out []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		lower := strings.ToLower(field.Name)
		for _, forbidden := range []string{"path", "cli", "env"} {
			if strings.Contains(lower, forbidden) {
				out = append(out, field.Name)
				break
			}
		}
		out = append(out, machineLocalFields(field.Type)...)
	}
	return out
}

// 读的范围同样只由鉴权上下文里的账号圈定（与 aee3a85 的九条写路径同一条判据）：
// 仓储按账号取行，别的账号的组织架构在这里读不到——一行都读不到，而不是「读到了
// 再过滤」。断言两件事：问仓储时带的是**调用方**的账号，以及回来的确实是空。
func TestOrgReads_GivenAnotherAccount_ThenNothingIsReadable(t *testing.T) {
	const owner, stranger = int64(7), int64(8)
	rowsOf := func(userID int64, _ []string) []*sync_entity.SyncObject {
		if userID != owner {
			return nil
		}
		return []*sync_entity.SyncObject{
			orgRow(t, sync_entity.KindDepartment, "dept-1", map[string]any{"name": "工程"}),
			orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{"name": "老王"}),
			{Kind: sync_entity.KindAgentBackend, SyncID: "backend-1", AgentredFingerprint: "fp-1",
				Payload: mustJSON(t, map[string]any{"type": "codex", "name": "公司的 Codex"})},
		}
	}

	t.Run("OrgChart", func(t *testing.T) {
		ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
		var asked []int64
		mObj.EXPECT().ListByKinds(ctx, gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, userID int64, kinds []string) ([]*sync_entity.SyncObject, error) {
				asked = append(asked, userID)
				return rowsOf(userID, kinds), nil
			})
		mDev.EXPECT().ListByUser(ctx, stranger).Return(nil, nil)

		got, err := svc.OrgChart(ctx, stranger)
		require.NoError(t, err)
		assert.Equal(t, []int64{stranger}, asked, "问仓储时带的必须是调用方的账号")
		assert.Empty(t, got.Departments)
		assert.Empty(t, got.Agents)
	})

	t.Run("SelectableBackends", func(t *testing.T) {
		ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
		var asked []int64
		mObj.EXPECT().ListByKinds(ctx, gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, userID int64, kinds []string) ([]*sync_entity.SyncObject, error) {
				asked = append(asked, userID)
				return rowsOf(userID, kinds), nil
			})
		mDev.EXPECT().ListByUser(ctx, stranger).Return(nil, nil)

		got, err := svc.SelectableBackends(ctx, stranger)
		require.NoError(t, err)
		assert.Equal(t, []int64{stranger}, asked)
		assert.Empty(t, got)
	})
}

// ── 系统 Agent 在 web 写通道上的不可变性（复核补） ────────────────────────────
//
// 桌面端把「系统 Agent 不能删、不能挪」判在服务端（agent_svc.Delete / Move 的
// AgentSystemImmutable），web 这条写通道此前只有一个禁用按钮拦着。禁用按钮不是
// 判据：`curl` 一下就绕过去了，而落下去的那一条墓碑会经下行游标到达每一台桌面端，
// 在那里走 adapter.remove → agent_repo.Delete —— 那条路**不过** IsSystem() 那道闸。
// 后果是账号里的 CEO 助手在所有设备上一起消失，且再也建不回来（system_badge 只由
// 迁移 seed 写入，两端的建 Agent 都不接受它），此后凡是要用它兜底的地方
// （FindSystem：删根部门时给孤儿 Agent 找上级）都永久报 AgentParentNotFound。

func TestDeleteOrgObject_GivenSystemAgent_ThenRefusedBeforeWriting(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-system").Return(
		liveOrgRow(4, sync_entity.KindAgent, "agent-system",
			`{"name":"CEO 助手","system_badge":"DEFAULT"}`), nil)
	// NextVersion / Save 一次都不该发生：拒绝要在烧掉版本号之前。

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-system"})
	assertWriteCode(t, err, code.OrgSystemAgentImmutable)
}

// 挪也不行：实体层只认「系统 Agent 既不属于部门也没有上级」这一种形状
// （agent_entity.Agent.Check 的 AgentSystemImmutable），给它写上归属就是在往每一台
// 桌面端推一行它自己校验不过的数据。改名、改简介、改提示词照常放行——桌面端也只拦
// 删与挪这两件事，两端的判据要一样宽。
func TestUpdateOrgObject_GivenSystemAgentPlacement_ThenRefusedButRenameStillWorks(t *testing.T) {
	systemAgent := func() *sync_entity.SyncObject {
		return liveOrgRow(4, sync_entity.KindAgent, "agent-system",
			`{"name":"CEO 助手","system_badge":"DEFAULT"}`)
	}

	for name, fields := range map[string]map[string]any{
		"挪进部门":  {"department_sync_id": "dept-1"},
		"挂到上级下": {"parent_agent_sync_id": "agent-2"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-system").Return(systemAgent(), nil)

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-system", Fields: fields})
			assertWriteCode(t, err, code.OrgSystemAgentImmutable)
		})
	}

	t.Run("显式清空归属照常放行", func(t *testing.T) {
		ctx, mObj, _, _, svc := setupWorkspaceTest(t)
		mState := registerSyncStateMock(t)
		mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-system").Return(systemAgent(), nil)
		mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(120), nil)
		mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

		_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
			UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-system",
			Fields: map[string]any{"department_sync_id": "", "parent_agent_sync_id": ""}})
		require.NoError(t, err)
	})

	t.Run("改名照常放行", func(t *testing.T) {
		ctx, mObj, _, _, svc := setupWorkspaceTest(t)
		mState := registerSyncStateMock(t)
		mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-system").Return(systemAgent(), nil)
		mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(121), nil)
		var saved *sync_entity.SyncObject
		mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

		_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
			UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-system",
			Fields: map[string]any{"name": "总助"}})
		require.NoError(t, err)
		require.NotNil(t, saved)
		assert.Contains(t, saved.Payload, `"name":"总助"`)
		assert.Contains(t, saved.Payload, `"system_badge":"DEFAULT"`, "徽标本身不该被这次改动碰到")
	})
}

// 普通 Agent 不受这道闸影响。
func TestDeleteOrgObject_GivenOrdinaryAgent_ThenStillTombstoned(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(
		liveOrgRow(4, sync_entity.KindAgent, "agent-1", `{"name":"张三","system_badge":""}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), agentCascadeKinds).Return(nil, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(130), nil)
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1"})
	require.NoError(t, err)
}

// agentCascadeKinds 是删 Agent 时要一并查的两类子行：它的执行目标与它的项目成员关系。
var agentCascadeKinds = []string{sync_entity.KindAgentExecTarget, sync_entity.KindProjectAgent, sync_entity.KindMemory}

// 删 Agent：它的执行目标与项目成员关系在同一个事务里一并落墓碑（与桌面端
// agentAdapter 删 Agent 时的级联同一份清单）。别的 Agent 的行一条都不动。
//
// 少了它，浏览器或 agrctl 删掉的 Agent 会在每一台机器上留下一批指向不存在 Agent 的
// 执行目标与成员关系：派发链读到它们、项目成员列表里冒出一个没有名字的成员。
func TestDeleteOrgObject_GivenAgentWithExecTargetsAndMemberships_ThenTheyAreTombstonedInTheSameTransaction(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	chanStub := registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(
		liveOrgRow(1, sync_entity.KindAgent, "agent-1", `{"name":"张三"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), agentCascadeKinds).Return([]*sync_entity.SyncObject{
		{ID: 11, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-1", Payload: mustJSON(t, map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "b-1", "sort_order": 0})},
		{ID: 12, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-2", Payload: mustJSON(t, map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "b-2", "sort_order": 1})},
		{ID: 13, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-3", Payload: mustJSON(t, map[string]any{
			"agent_sync_id": "agent-2", "backend_sync_id": "b-1", "sort_order": 0})},
		{ID: 21, Kind: sync_entity.KindProjectAgent, SyncID: "pa-1", Payload: mustJSON(t, map[string]any{
			"project_sync_id": "proj-1", "agent_sync_id": "agent-1"})},
		{ID: 22, Kind: sync_entity.KindProjectAgent, SyncID: "pa-2", Payload: mustJSON(t, map[string]any{
			"project_sync_id": "proj-1", "agent_sync_id": "agent-2"})},
		{ID: 23, Kind: sync_entity.KindProjectAgent, SyncID: "pa-bad", Payload: `not json`},
	}, nil)

	var version int64 = 500
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	tombstoned := map[int64]int64{}
	var tombstonedInTx []bool
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, id, version, _ int64) (int64, error) {
			tombstoned[id] = version
			tombstonedInTx = append(tombstonedInTx, hubtest.InTransaction(ctx))
			return 1, nil
		}).AnyTimes()
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	got, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1"})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.Positive(t, saved.DeletedAt, "主行落墓碑")
	assert.ElementsMatch(t, []int64{11, 12, 21}, keysOfInt64(tombstoned),
		"只有这个 Agent 的执行目标与成员关系跟着走；别的 Agent 的、载荷读不懂的都不动")
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events(), "级联与主行是一次删除")
	assert.NotContains(t, tombstonedInTx, false, "级联的每一行都落在那个事务里")
	for id, v := range tombstoned {
		assert.Less(t, v, got.Version, "级联行的版本都早于主行 #%d", id)
	}
	calls := chanStub.recordedCalls()
	require.Len(t, calls, 1, "一次删除只推一次信号")
	assert.Equal(t, got.Version, calls[0].version)
}

// 级联中途失败：整次删除回滚，主行不落墓碑、不广播。
func TestDeleteOrgObject_GivenAgentCascadeFails_ThenRolledBackWithoutTouchingTheAgent(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	chanStub := registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(
		liveOrgRow(1, sync_entity.KindAgent, "agent-1", `{"name":"张三"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), agentCascadeKinds).Return([]*sync_entity.SyncObject{
		{ID: 11, Kind: sync_entity.KindAgentExecTarget, SyncID: "et-1", Payload: mustJSON(t, map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "b-1"})},
	}, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(510), nil)
	mObj.EXPECT().Tombstone(gomock.Any(), int64(11), int64(510), gomock.Any()).Return(int64(0), assert.AnError)
	// Save 一次都不该发生。

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1"})
	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
	assert.Empty(t, chanStub.recordedCalls())
}

func keysOfInt64[V any](m map[int64]V) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// ── 新建执行目标落在链尾（复核补） ────────────────────────────────────────────
//
// 请求没提 sort_order 时，此前落下去的载荷里根本没有这个键，读侧解出来就是 0 ——
// 与链头（sort_order 是 0 基下标）打平。打平之后谁在前由 ListByKinds
// 的返回顺序决定，而那条查询没有 ORDER BY：同一份数据两次读取可以给出不同的
// 「当前生效」档，也就可能把用户排在第一位的那台机器挤掉。
func TestCreateOrgObject_GivenExecTargetWithoutSortOrder_ThenItLandsAtTheTailOfTheChain(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().Find(ctx, int64(7), "b-new").Return(
		liveOrgRow(9, sync_entity.KindAgentBackend, "b-new", `{"type":"claude_code"}`), nil)
	mObj.EXPECT().ListByKinds(ctx, int64(7), []string{sync_entity.KindAgentExecTarget}).Return(
		[]*sync_entity.SyncObject{
			liveOrgRow(1, sync_entity.KindAgentExecTarget, "t-1",
				`{"agent_sync_id":"agent-1","backend_sync_id":"b-1","sort_order":0}`),
			liveOrgRow(2, sync_entity.KindAgentExecTarget, "t-2",
				`{"agent_sync_id":"agent-1","backend_sync_id":"b-2","sort_order":1}`),
			// 别的 Agent 的链不参与这次计数。
			liveOrgRow(3, sync_entity.KindAgentExecTarget, "t-3",
				`{"agent_sync_id":"agent-9","backend_sync_id":"b-3","sort_order":7}`),
		}, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(140), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgentExecTarget,
		Fields: map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "b-new"}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &got))
	assert.InDelta(t, float64(2), got["sort_order"], 0, "接在 agent-1 那条链的末尾，不与链头打平")
}

// 链上一档都没有时从 0 开始，且不为此多问一次仓储以外的东西。
func TestCreateOrgObject_GivenFirstExecTargetOfAnAgent_ThenSortOrderZero(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().Find(ctx, int64(7), "b-new").Return(
		liveOrgRow(9, sync_entity.KindAgentBackend, "b-new", `{"type":"claude_code"}`), nil)
	mObj.EXPECT().ListByKinds(ctx, int64(7), []string{sync_entity.KindAgentExecTarget}).Return(nil, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(141), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgentExecTarget,
		Fields: map[string]any{"agent_sync_id": "agent-1", "backend_sync_id": "b-new"}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &got))
	assert.InDelta(t, float64(0), got["sort_order"], 0)
}

// 请求显式给了 sort_order 就照给的写：0 是一个**有意的**值（插到队首），
// 「没提到」与「显式传 0」在这条写通道上必须可分辨。
func TestCreateOrgObject_GivenExplicitSortOrder_ThenItIsHonoured(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().Find(ctx, int64(7), "b-new").Return(
		liveOrgRow(9, sync_entity.KindAgentBackend, "b-new", `{"type":"claude_code"}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(142), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgentExecTarget,
		Fields: map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "b-new", "sort_order": 0}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &got))
	assert.InDelta(t, float64(0), got["sort_order"], 0)
}

// 每一档还要带上它所在那台机器的 agentred 指纹：浏览器的中继是点对点的
// （`/v1/relay/client?daemon_fingerprint=…`），没有指纹就拨不到那台机器，也就
// 问不出「这一档的后端上到底装了哪些技能包」。设备标识（device_id）在中继上
// 指不到任何东西——中继认的是指纹。
//
// 没写运行设备的档与指向不存在后端的档不带指纹：前者没指到任何一台机器，后者根本
// 不知道是哪台机器。两种都留空而不是编一个。
func TestOrgChart_GivenExecTargets_ThenEachTierCarriesTheMachineFingerprintToDial(t *testing.T) {
	ctx, mObj, _, mDev, svc := setupWorkspaceTest(t)
	SetOnlineChecker(fakeOnlineChecker{online: map[string]bool{"fp-online": true}})

	mObj.EXPECT().ListByKinds(ctx, int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindAgent, "agent-1", map[string]any{"name": "前端 Agent"}),
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-local", AgentredFingerprint: "",
			Payload: mustJSON(t, map[string]any{"type": "claudecode", "name": "没写运行设备的那个"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-offline", AgentredFingerprint: "fp-offline",
			Payload: mustJSON(t, map[string]any{"type": "claudecode", "name": "书房的 Claude"})},
		{Kind: sync_entity.KindAgentBackend, SyncID: "backend-online", AgentredFingerprint: "fp-online",
			Payload: mustJSON(t, map[string]any{"type": "codex", "name": "公司的 Codex"})},
		orgRow(t, sync_entity.KindAgentExecTarget, "t-local", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-local", "sort_order": 1}),
		orgRow(t, sync_entity.KindAgentExecTarget, "t-offline", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-offline", "sort_order": 2}),
		orgRow(t, sync_entity.KindAgentExecTarget, "t-online", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-online", "sort_order": 3}),
		orgRow(t, sync_entity.KindAgentExecTarget, "t-gone", map[string]any{
			"agent_sync_id": "agent-1", "backend_sync_id": "backend-deleted", "sort_order": 4}),
	}, nil)
	mDev.EXPECT().ListByUser(ctx, int64(7)).Return([]*device_entity.Device{
		{ID: 20, UserID: 7, Name: "书房小主机", Kind: device_entity.KindAgentred, Fingerprint: "fp-offline", Status: 1},
		{ID: 21, UserID: 7, Name: "公司 Mac mini", Kind: device_entity.KindAgentred, Fingerprint: "fp-online", Status: 1},
	}, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got.Agents, 1)
	byID := map[string]OrgExecTargetView{}
	for _, tg := range got.Agents[0].ExecTargets {
		byID[tg.SyncID] = tg
	}
	require.Len(t, byID, 4)

	assert.Equal(t, "fp-online", byID["t-online"].DeviceFingerprint, "在线的档：拨得到，带指纹")
	assert.Equal(t, "fp-offline", byID["t-offline"].DeviceFingerprint,
		"离线只是此刻拨不通，指纹仍是这台机器的身份——不因为离线就抹掉")
	assert.Empty(t, byID["t-local"].DeviceFingerprint, "没写运行设备的档指不到任何一台机器")
	assert.True(t, byID["t-local"].DeviceUnspecified,
		"后端行还在、只是没写设备：与「后端已不在」区分开，档上如实标「未指定设备」")
	assert.Equal(t, AvailabilityNoDevice, byID["t-local"].Availability)
	assert.Empty(t, byID["t-gone"].DeviceFingerprint, "后端已不在：不知道是哪台机器，不编一个")
}

// web 组织面的每一次写也要把「取版本号 + 落库」钉在同一个事务里。
//
// 与设备上行同一个道理（sync_svc.Push）：sync_account_seqs 上那一行的排他锁持到提交，
// 取号在事务里，「谁先取到号」才等于「谁先提交」。取在事务外则两件事各自成序——两个
// 副本各写一行，先取到号的那个后提交，设备拉到较大的那个版本号就把游标推过去了，
// 较小的那一行对它永远不会再被投递，而浏览器与设备都收到了成功。
func TestOrgWrite_ThenVersionIsAllocatedInsideTheWriteTransaction(t *testing.T) {
	cases := []struct {
		name  string
		write func(*testing.T, context.Context, *mock_sync_repo.MockSyncObjectRepo, *workspaceSvc) error
	}{
		{"新建", func(_ *testing.T, ctx context.Context, _ *mock_sync_repo.MockSyncObjectRepo, svc *workspaceSvc) error {
			_, err := svc.CreateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindDepartment, Fields: map[string]any{"name": "工程"}})
			return err
		}},
		{"修改", func(_ *testing.T, ctx context.Context, mObj *mock_sync_repo.MockSyncObjectRepo, svc *workspaceSvc) error {
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
				liveOrgRow(4, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)
			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
				Fields: map[string]any{"name": "平台"}})
			return err
		}},
		{"删除", func(_ *testing.T, ctx context.Context, mObj *mock_sync_repo.MockSyncObjectRepo, svc *workspaceSvc) error {
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
				liveOrgRow(4, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil)
			mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindMemory}).Return(nil, nil)
			_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1"})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
			mState := registerSyncStateMock(t)
			registerAccountChanStub(t)

			var allocatedInTx, savedInTx bool
			mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
				func(ctx context.Context, _, _ int64) (int64, error) {
					allocatedInTx = hubtest.InTransaction(ctx)
					return 101, nil
				})
			mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ *sync_entity.SyncObject) error {
					savedInTx = hubtest.InTransaction(ctx)
					return nil
				})

			require.NoError(t, tc.write(t, ctx, mObj, svc))

			assert.True(t, allocatedInTx, "版本号取在事务外，取号顺序就不再是提交顺序")
			assert.True(t, savedInTx, "落库要与取号同在一个事务里，行锁才盖得住这次写入")
			assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
		})
	}
}

// web 改一行时，「读 → 合并 → 写」必须落在同一个事务里、并且读要带行锁（问题 7）。
//
// 读在事务外时，设备在读与写之间推上来的那一版会被整行覆盖：合并是在旧副本上做的，
// 而 WriteOrgRow 取到的新版本号更大，Save 的版本条件照样成立。替身因此给两份行：
// 不加锁的 Find（如果还有人调）交回旧副本，加锁读交回设备刚推上来的那一版——合并
// 只能建在后者之上，且加锁读必须发生在事务里。
func TestUpdateOrgObject_GivenDevicePushBeforeTheWrite_ThenMergeBuildsOnTheLockedRow(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	stub := registerAccountChanStub(t)

	stale := liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程","description":"旧简介"}`)
	fresh := liveOrgRow(1, sync_entity.KindDepartment, "dept-1",
		`{"name":"工程","description":"设备刚改的简介","future_key_from_a_newer_desktop":"保留我"}`)
	fresh.Version = 11
	mObj.EXPECT().Find(gomock.Any(), int64(7), "dept-1").Return(stale, nil).AnyTimes()
	var lockedInTx bool
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").DoAndReturn(
		func(ctx context.Context, _ int64, _ string) (*sync_entity.SyncObject, error) {
			lockedInTx = hubtest.InTransaction(ctx)
			return fresh, nil
		})
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(120), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	got, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		Fields: map[string]any{"name": "平台工程"}})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.True(t, lockedInTx, "加锁读要落在写入的事务里，锁才持到提交")
	assert.Equal(t, "平台工程", payloadKey(t, saved.Payload, "name"))
	assert.Equal(t, "设备刚改的简介", payloadKey(t, saved.Payload, "description"),
		"设备在读与写之间推上来的改动不能被旧副本覆盖")
	assert.Equal(t, "保留我", payloadKey(t, saved.Payload, "future_key_from_a_newer_desktop"))
	assert.Equal(t, int64(120), got.Version)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	assert.Equal(t, []accountChanCall{{accountID: 7, frameType: accountchan_svc.FrameTypeSyncVersion, version: 120}},
		stub.recordedCalls(), "广播留在提交之后")
}

// 删同理：墓碑建在加锁读到的那一行上（正文原样留着的是最新正文）。
func TestDeleteOrgObject_GivenDevicePushBeforeTheWrite_ThenTombstoneBuildsOnTheLockedRow(t *testing.T) {
	ctx, _, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	registerAccountChanStub(t)

	stale := liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"旧名"}`)
	fresh := liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"设备刚改的名"}`)
	mObj.EXPECT().Find(gomock.Any(), int64(7), "dept-1").Return(stale, nil).AnyTimes()
	var lockedInTx bool
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").DoAndReturn(
		func(ctx context.Context, _ int64, _ string) (*sync_entity.SyncObject, error) {
			lockedInTx = hubtest.InTransaction(ctx)
			return fresh, nil
		})
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindMemory}).Return(nil, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(121), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1"})
	require.NoError(t, err)
	require.NotNil(t, saved)

	assert.True(t, lockedInTx)
	assert.Positive(t, saved.DeletedAt)
	assert.Equal(t, `{"name":"设备刚改的名"}`, saved.Payload)
}

// 加锁读才是裁决：锁等到的那一刻行已被设备删掉（或压根没有）时，照常拒绝、一个版本
// 号都不烧、事务回滚、不广播。
func TestOrgWrite_GivenRowGoneOrTombstonedUnderTheLock_ThenRefusedAndRolledBack(t *testing.T) {
	tombstoned := liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`)
	tombstoned.DeletedAt = 1700000000000
	cases := []struct {
		name string
		row  *sync_entity.SyncObject
		want int
	}{
		{"已是墓碑", tombstoned, code.OrgObjectDeleted},
		{"不存在", nil, code.OrgObjectNotFound},
	}
	for _, tc := range cases {
		for _, op := range []string{"update", "delete"} {
			t.Run(tc.name+"/"+op, func(t *testing.T) {
				ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
				stub := registerAccountChanStub(t)
				mObj.EXPECT().Find(gomock.Any(), int64(7), "dept-1").Return(
					liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"工程"}`), nil).AnyTimes()
				// 严格 mock：没有 NextVersion / Save 的期望，写一次就红。
				mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(tc.row, nil)

				in := OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
					Fields: map[string]any{"name": "改"}}
				var err error
				if op == "update" {
					_, err = svc.UpdateOrgObject(ctx, in)
				} else {
					_, err = svc.DeleteOrgObject(ctx, in)
				}
				assertWriteCode(t, err, tc.want)
				assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
				assert.Empty(t, stub.recordedCalls())
			})
		}
	}
}

// 合并失败（加锁读到的载荷解不开）时整体回滚：不烧版本号、不落库、不广播。
func TestUpdateOrgObject_GivenLockedPayloadUnmergeable_ThenRolledBackWithoutWriting(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	stub := registerAccountChanStub(t)
	// 严格 mock：没有 NextVersion / Save 的期望，写一次就红。
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{not json`), nil)

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		Fields: map[string]any{"name": "平台工程"}})

	require.Error(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
	assert.Empty(t, stub.recordedCalls())
}

// ── 删归属方时名下记忆一并落墓碑 ──────────────────────────────────────────────
//
// 记忆以 owner_kind + owner_sync_id 指向 agent / 部门 / 项目。控制台删掉归属方而记忆
// 留着，其它设备就会拉到归属悬空的记忆。

func memoryRow(t *testing.T, id int64, syncID, ownerKind, ownerSyncID string) *sync_entity.SyncObject {
	t.Helper()
	p := map[string]any{"owner_kind": ownerKind, "summary": "s"}
	if ownerSyncID != "" {
		p["owner_sync_id"] = ownerSyncID
	}
	return &sync_entity.SyncObject{ID: id, Kind: sync_entity.KindMemory, SyncID: syncID, Payload: mustJSON(t, p)}
}

func TestDeleteOrgObject_GivenAgentWithMemories_ThenOnlyItsOwnMemoriesAreTombstonedInTheSameTransaction(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(
		liveOrgRow(1, sync_entity.KindAgent, "agent-1", `{"name":"张三"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), agentCascadeKinds).Return([]*sync_entity.SyncObject{
		memoryRow(t, 31, "m-1", "agent", "agent-1"),
		memoryRow(t, 32, "m-2", "agent", "agent-2"),
		memoryRow(t, 33, "m-3", "project", "agent-1"), // 同标识但归属种类不同：不动
		memoryRow(t, 34, "m-4", "global", ""),
		{ID: 35, Kind: sync_entity.KindMemory, SyncID: "m-bad", Payload: `not json`},
	}, nil)
	var version int64 = 600
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	tombstoned := map[int64]int64{}
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, id, v, _ int64) (int64, error) {
			assert.True(t, hubtest.InTransaction(ctx))
			tombstoned[id] = v
			return 1, nil
		}).AnyTimes()
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	got, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1"})
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.ElementsMatch(t, []int64{31}, keysOfInt64(tombstoned))
	assert.Less(t, tombstoned[31], got.Version)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
}

func TestDeleteOrgObject_GivenDepartmentWithMemories_ThenOnlyItsOwnMemoriesAreTombstoned(t *testing.T) {
	ctx, txLog, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "dept-1").Return(
		liveOrgRow(1, sync_entity.KindDepartment, "dept-1", `{"name":"研发"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindMemory}).Return([]*sync_entity.SyncObject{
		memoryRow(t, 41, "m-1", "department", "dept-1"),
		memoryRow(t, 42, "m-2", "department", "dept-2"),
		memoryRow(t, 43, "m-3", "agent", "dept-1"),
	}, nil)
	var version int64 = 700
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	tombstoned := map[int64]int64{}
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, v, _ int64) (int64, error) { tombstoned[id] = v; return 1, nil }).AnyTimes()
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindDepartment, SyncID: "dept-1"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{41}, keysOfInt64(tombstoned))
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
}

func TestDeleteOrgObject_GivenProjectSubtreeWithMemories_ThenMemoriesOfEveryProjectInTheSubtreeAreTombstoned(t *testing.T) {
	ctx, _, mObj, _, _, svc := setupWorkspaceTxTest(t)
	mState := registerSyncStateMock(t)
	registerAccountChanStub(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "proj-a").Return(
		liveOrgRow(1, sync_entity.KindProject, "proj-a", `{"name":"A"}`), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{
		sync_entity.KindProject, sync_entity.KindProjectAgent, sync_entity.KindProjectLocation, sync_entity.KindMemory,
	}).Return([]*sync_entity.SyncObject{
		{ID: 1, Kind: sync_entity.KindProject, SyncID: "proj-a", Payload: mustJSON(t, map[string]any{"name": "A"})},
		{ID: 2, Kind: sync_entity.KindProject, SyncID: "proj-b", Payload: mustJSON(t, map[string]any{
			"name": "B", "parent_sync_id": "proj-a"})},
		{ID: 3, Kind: sync_entity.KindProject, SyncID: "proj-z", Payload: mustJSON(t, map[string]any{"name": "Z"})},
		memoryRow(t, 51, "m-1", "project", "proj-a"),
		memoryRow(t, 52, "m-2", "project", "proj-b"),
		memoryRow(t, 53, "m-3", "project", "proj-z"),
		memoryRow(t, 54, "m-4", "agent", "proj-a"),
	}, nil)
	var version int64 = 800
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(
		func(context.Context, int64, int64) (int64, error) { version++; return version, nil }).AnyTimes()
	tombstoned := map[int64]int64{}
	mObj.EXPECT().Tombstone(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id, v, _ int64) (int64, error) { tombstoned[id] = v; return 1, nil }).AnyTimes()
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)

	_, err := svc.DeleteOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindProject, SyncID: "proj-a"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{2, 51, 52}, keysOfInt64(tombstoned))
}

// 桌面端推上来的 agent 载荷带 memory_enabled:false 时，控制台改名不能把它丢掉或改回开。
func TestUpdateOrgObject_GivenAgentWithMemoryDisabled_ThenRenameKeepsMemoryEnabledFalse(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(
		liveOrgRow(4, sync_entity.KindAgent, "agent-1", `{"name":"张三","memory_enabled":false}`), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(140), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"name": "李四"}})
	require.NoError(t, err)
	assert.Contains(t, saved.Payload, `"memory_enabled":false`)
	assert.Contains(t, saved.Payload, `"name":"李四"`)
}
