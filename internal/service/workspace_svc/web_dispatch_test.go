package workspace_svc

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

// 派发计划（规格 2026-11-25「派发规则」）：控制台与 agrctl 账号模式用共享派发函数
// dispatch.Evaluate 判每台设备，输入是成员生效的引擎配置、「在哪跑」约束、账号设备顺序
// 与标签（device_pref）、已存的设备情况、在线态、供应商可达范围与项目路径。

type dispatchFixture struct {
	t      *testing.T
	ctx    context.Context
	mObj   *mock_sync_repo.MockSyncObjectRepo
	mPath  *mock_sync_repo.MockSyncLocalPathRepo
	mDev   *mock_device_repo.MockDeviceRepo
	svc    *workspaceSvc
	rows   []*sync_entity.SyncObject
	devs   []*device_entity.Device
	facts  []*device_facts_entity.DeviceFacts
	online map[string]bool
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	ctx, mObj, mPath, mDev, svc := setupWorkspaceTest(t)
	mFacts := mock_device_facts_repo.NewMockDeviceFactsRepo(gomock.NewController(t))
	device_facts_repo.RegisterDeviceFacts(mFacts)
	t.Cleanup(func() { device_facts_repo.RegisterDeviceFacts(nil) })
	f := &dispatchFixture{t: t, ctx: ctx, mObj: mObj, mPath: mPath, mDev: mDev, svc: svc, online: map[string]bool{}}
	// 按请求的类型筛：漏读一类对象（比如 device_pref）的实现在这里拿不到那些行。
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, kinds []string) ([]*sync_entity.SyncObject, error) {
			var out []*sync_entity.SyncObject
			for _, r := range f.rows {
				if slices.Contains(kinds, r.Kind) {
					out = append(out, r)
				}
			}
			return out, nil
		}).AnyTimes()
	mDev.EXPECT().ListByUser(gomock.Any(), int64(7)).DoAndReturn(
		func(context.Context, int64) ([]*device_entity.Device, error) { return f.devs, nil }).AnyTimes()
	mFacts.EXPECT().ListByUser(gomock.Any(), int64(7)).DoAndReturn(
		func(context.Context, int64) ([]*device_facts_entity.DeviceFacts, error) { return f.facts, nil }).AnyTimes()
	mPath.EXPECT().ListByDevice(gomock.Any(), int64(7), gomock.Any()).Return(nil, nil).AnyTimes()
	SetOnlineChecker(fakeOnlineChecker{online: f.online})
	return f
}

func (f *dispatchFixture) row(kind, syncID string, payload any) *sync_entity.SyncObject {
	r := &sync_entity.SyncObject{ID: int64(len(f.rows) + 1), Kind: kind, SyncID: syncID, Payload: mustJSON(f.t, payload)}
	f.rows = append(f.rows, r)
	return r
}

// agent 建一个成员；engine 为空 = 跟随部门链。
func (f *dispatchFixture) agent(syncID, dept, engine string, constraint syncwire.ExecConstraintPayload) {
	f.row(sync_entity.KindAgent, syncID, syncwire.AgentPayload{
		Name: "Member " + syncID, DepartmentSyncID: dept,
		Engine: syncwire.AgentEnginePayload{EngineProfileSyncID: engine, ExecConstraint: constraint},
	})
}

func (f *dispatchFixture) profile(syncID, typ, providerKey string, accountDefault bool) {
	f.row(syncwire.KindEngineProfile, syncID, syncwire.EngineProfilePayload{
		Type: typ, Name: "Engine " + syncID, ProviderKey: providerKey, AccountDefault: accountDefault,
	})
}

// device 登记一台设备；kind 为 agentred 或 desktop（cli 也可，验证它被排除）。
func (f *dispatchFixture) device(id int64, fp, kind string, online bool, lastSeen int64) {
	f.devs = append(f.devs, &device_entity.Device{
		ID: id, UserID: 7, Name: "host-" + fp, Kind: kind, Fingerprint: fp, Status: 1, LastSeenAt: lastSeen,
	})
	f.online[fp] = online
}

// pref 写一台设备在账号顺序里的位次与标签。
func (f *dispatchFixture) pref(fp string, order int, labels ...string) {
	r := f.row(syncwire.KindDevicePref, "pref-"+fp, syncwire.DevicePrefPayload{Labels: labels, SortOrder: order})
	r.AgentredFingerprint = fp
}

// runtime 让设备上报装着某运行时（版本够、登录态未知）。
func (f *dispatchFixture) runtime(deviceID int64, runtimes ...string) {
	report := &syncwire.DeviceFactsReport{CollectedAt: 1}
	for _, rt := range runtimes {
		report.Runtimes = append(report.Runtimes, syncwire.RuntimeFact{Runtime: rt, Found: true, Version: "2.0.0"})
	}
	row, err := device_facts_entity.New(7, deviceID, report, 1)
	require.NoError(f.t, err)
	f.facts = append(f.facts, row)
}

func (f *dispatchFixture) location(projectSyncID, fp, path string) {
	r := f.row(sync_entity.KindProjectLocation, "loc-"+projectSyncID+"-"+fp, syncwire.ProjectLocationPayload{Path: path})
	r.ScopeSyncID, r.AgentredFingerprint = projectSyncID, fp
}

func (f *dispatchFixture) plan(in WebDispatchPlanInput) *WebDispatchPlan {
	f.t.Helper()
	in.UserID = 7
	plan, err := f.svc.WebDispatchPlan(f.ctx, in)
	require.NoError(f.t, err)
	return plan
}

func deviceOrder(plan *WebDispatchPlan) []string {
	var out []string
	for _, d := range plan.Devices {
		out = append(out, d.Fingerprint)
	}
	return out
}

func assertCode(t *testing.T, err error, want int) {
	t.Helper()
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, want, he.Code)
}

// 两台都能跑时，按账号设备顺序（device_pref 的 sort_order）选第一台；设备清单按同一顺序
// 列出，引擎是成员自己引用的那份配置。
func TestWebDispatchPlan_GivenTwoEligibleAgentreds_ThenAccountOrderPicksAndEngineIsTheMembers(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "any"})
	f.profile("eng-1", "claudecode", "", false)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.device(52, "fp-b", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")
	f.runtime(52, "claudecode")
	f.pref("fp-b", 0)
	f.pref("fp-a", 1)

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})

	assert.True(t, plan.Found)
	assert.Equal(t, DispatchEngineView{SyncID: "eng-1", Name: "Engine eng-1", Runtime: "claudecode"}, plan.Engine)
	assert.Equal(t, []string{"fp-b", "fp-a"}, deviceOrder(plan))
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "fp-b", plan.Chosen.DeviceFingerprint)
	assert.Equal(t, int64(52), plan.Chosen.DeviceID)
	assert.Equal(t, "host-fp-b", plan.Chosen.DeviceName)
	assert.Equal(t, device_entity.KindAgentred, plan.Chosen.Kind)
	// 发给执行端的引擎标识是引擎配置的同步标识（快照里只有引擎配置）。
	assert.Equal(t, "eng-1", plan.Chosen.EngineSyncID)
	assert.Equal(t, "claudecode", plan.Chosen.Runtime)
	assert.Equal(t, "account_order", plan.ChosenBy)
	assert.True(t, plan.Devices[0].Chosen)
	assert.True(t, plan.Devices[0].Eligible)
	assert.False(t, plan.Devices[1].Chosen)
}

// 成员没引用配置：先看所在部门（及上级部门）的成员默认引擎，都没有再用账号默认。
func TestWebDispatchPlan_GivenNoMemberEngine_ThenDepartmentChainThenAccountDefault(t *testing.T) {
	f := newDispatchFixture(t)
	f.row(sync_entity.KindDepartment, "dept-root", syncwire.DepartmentPayload{Name: "Root", DefaultEngineProfileSyncID: "eng-dept"})
	f.row(sync_entity.KindDepartment, "dept-child", syncwire.DepartmentPayload{Name: "Child", ParentSyncID: "dept-root", DefaultEngineProfileSyncID: ""})
	f.agent("agent-1", "dept-child", "", syncwire.ExecConstraintPayload{})
	f.agent("agent-2", "", "", syncwire.ExecConstraintPayload{})
	// 成员引用的配置已删：跟随上一级，不卡在一份不存在的配置上。
	f.agent("agent-3", "dept-child", "eng-gone", syncwire.ExecConstraintPayload{})
	f.profile("eng-dept", "codex", "", false)
	f.profile("eng-default", "claudecode", "", true)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)

	assert.Equal(t, "eng-dept", f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"}).Engine.SyncID)
	assert.Equal(t, "eng-default", f.plan(WebDispatchPlanInput{AgentSyncID: "agent-2"}).Engine.SyncID)
	assert.Equal(t, "eng-dept", f.plan(WebDispatchPlanInput{AgentSyncID: "agent-3"}).Engine.SyncID)
}

// --engine：本会话换用一份引擎配置；它不存在时是找不到，不静默回到成员那份。
func TestWebDispatchPlan_GivenEngineOverride_ThenUsesItAndUnknownIsNotFound(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{})
	f.profile("eng-1", "claudecode", "", true)
	f.profile("eng-2", "codex", "", false)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(51, "codex")

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1", EngineSyncID: "eng-2"})
	assert.Equal(t, "eng-2", plan.Engine.SyncID)
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "eng-2", plan.Chosen.EngineSyncID)
	assert.Equal(t, "codex", plan.Chosen.Runtime)

	_, err := f.svc.WebDispatchPlan(f.ctx, WebDispatchPlanInput{UserID: 7, AgentSyncID: "agent-1", EngineSyncID: "eng-missing"})
	assertCode(t, err, code.EngineProfileNotFound)
}

// 成员、部门链与账号都没有引擎配置：没有可跑的引擎，明确报错。
func TestWebDispatchPlan_GivenNoEngineAnywhere_ThenEngineProfileRequired(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "", syncwire.ExecConstraintPayload{})
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)

	_, err := f.svc.WebDispatchPlan(f.ctx, WebDispatchPlanInput{UserID: 7, AgentSyncID: "agent-1"})
	assertCode(t, err, code.DispatchEngineProfileRequired)
}

func TestWebDispatchPlan_GivenUnknownAgent_ThenNotFound(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("eng-1", "claudecode", "", true)

	_, err := f.svc.WebDispatchPlan(f.ctx, WebDispatchPlanInput{UserID: 7, AgentSyncID: "agent-missing"})
	assertCode(t, err, code.NotFound)
}

// 手动指定的设备排第一；它跑不了时退回账号顺序（共享派发函数的规则），ChosenBy 如实说明。
func TestWebDispatchPlan_GivenManualDevice_ThenItWinsAndIneligibleFallsBack(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{})
	f.profile("eng-1", "claudecode", "", true)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.device(52, "fp-b", device_entity.KindAgentred, true, 0)
	f.device(53, "fp-c", device_entity.KindAgentred, false, 1_700_000_000_000)
	f.runtime(51, "claudecode")
	f.runtime(52, "claudecode")
	f.pref("fp-a", 0)
	f.pref("fp-b", 1)
	f.pref("fp-c", 2)

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1", Device: "fp-b"})
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "fp-b", plan.Chosen.DeviceFingerprint)
	assert.Equal(t, "manual", plan.ChosenBy)
	assert.Equal(t, []string{"fp-b", "fp-a", "fp-c"}, deviceOrder(plan))

	plan = f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1", Device: "fp-c"})
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "fp-a", plan.Chosen.DeviceFingerprint)
	assert.Equal(t, "account_order", plan.ChosenBy)
	require.Equal(t, "fp-c", plan.Devices[0].Fingerprint)
	assert.Equal(t, DispatchReasonView{Code: "offline", LastSeen: 1_700_000_000_000}, plan.Devices[0].Reason)
}

// 引擎配置会用到的每一家供应商（主供应商与模型分级里的）都要可用：存在、已启用、这台设备连
// 得到；坏的「谁能连到」没有一台设备连得到（规格 2026-11-30「统一判断」）。
func TestWebDispatchPlan_GivenAProviderTheEngineUsesIsUnusable_ThenTheDeviceIsRefusedWithTheReason(t *testing.T) {
	reachable := syncwire.LLMProviderReach{Mode: "any"}
	main := syncwire.LLMProviderPayload{Name: "Main", Enabled: true, Reach: reachable}
	cases := map[string]struct {
		main, routed *syncwire.LLMProviderPayload
		want         DispatchReasonView
	}{
		"main provider missing": {nil, &main, DispatchReasonView{Code: "provider_not_found", Provider: "prov-main"}},
		"main provider disabled": {&syncwire.LLMProviderPayload{Name: "Main", Reach: reachable}, &main,
			DispatchReasonView{Code: "provider_disabled", Provider: "Main"}},
		"main provider with an empty reach": {&syncwire.LLMProviderPayload{Name: "Main", Enabled: true}, &main,
			DispatchReasonView{Code: "provider_unreachable", Provider: "Main"}},
		"main provider with an unknown reach": {
			&syncwire.LLMProviderPayload{Name: "Main", Enabled: true, Reach: syncwire.LLMProviderReach{Mode: "everyone", Devices: []string{"fp-a"}}}, &main,
			DispatchReasonView{Code: "provider_unreachable", Provider: "Main"}},
		"routed provider missing": {&main, nil, DispatchReasonView{Code: "provider_not_found", Provider: "prov-route"}},
		"routed provider disabled": {&main, &syncwire.LLMProviderPayload{Name: "Route", Reach: reachable},
			DispatchReasonView{Code: "provider_disabled", Provider: "Route"}},
		"routed provider reaches other devices": {&main,
			&syncwire.LLMProviderPayload{Name: "Route", Enabled: true, Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-z"}}},
			DispatchReasonView{Code: "provider_unreachable", Provider: "Route"}},
		"all usable": {&main, &main, DispatchReasonView{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDispatchFixture(t)
			f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "any"})
			f.row(syncwire.KindEngineProfile, "eng-1", syncwire.EngineProfilePayload{
				Type: "claudecode", Name: "Engine", ProviderKey: "prov-main",
				Config: syncwire.EngineProfileConfig{ModelRoutes: json.RawMessage(`{"OPUS":{"providerKey":"prov-route","modelKey":"m"}}`)},
			})
			if tc.main != nil {
				f.row(sync_entity.KindLLMProvider, "prov-main", tc.main)
			}
			if tc.routed != nil {
				f.row(sync_entity.KindLLMProvider, "prov-route", tc.routed)
			}
			f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
			f.runtime(51, "claudecode")

			plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})

			require.Len(t, plan.Devices, 1)
			assert.Equal(t, tc.want, plan.Devices[0].Reason)
			assert.Equal(t, tc.want.Code == "", plan.Found)
		})
	}
}

// 位次相同的设备按指纹排，与偏好写入的先后（行 id）无关——两端各自读出来的顺序因此相同。
func TestWebDispatchPlan_GivenEqualPlaces_ThenFingerprintDecides(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "any"})
	f.profile("eng-1", "claudecode", "", false)
	f.device(51, "fp-b", device_entity.KindAgentred, true, 0)
	f.device(52, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")
	f.runtime(52, "claudecode")
	f.pref("fp-b", 3)
	f.pref("fp-a", 3)

	assert.Equal(t, []string{"fp-a", "fp-b"}, deviceOrder(f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})))
}

// 带项目时：项目默认设备优先；没有这个项目路径的设备不通过（原因带项目名），选中设备的
// cwd 是项目在那台设备上的路径。
func TestWebDispatchPlan_GivenProject_ThenDefaultDeviceFirstAndPathRequiredAndCwdCarried(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{})
	f.profile("eng-1", "claudecode", "", true)
	f.row(sync_entity.KindProject, "proj-1", syncwire.ProjectPayload{Name: "Shop", DefaultDeviceFingerprint: "fp-c"})
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.device(52, "fp-b", device_entity.KindAgentred, true, 0)
	f.device(53, "fp-c", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")
	f.runtime(52, "claudecode")
	f.runtime(53, "claudecode")
	f.pref("fp-a", 0)
	f.pref("fp-b", 1)
	f.pref("fp-c", 2)
	f.location("proj-1", "fp-b", "/srv/shop-b")
	f.location("proj-1", "fp-c", "/srv/shop-c")

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1", ProjectSyncID: "proj-1"})
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "fp-c", plan.Chosen.DeviceFingerprint)
	assert.Equal(t, "project_default", plan.ChosenBy)
	assert.Equal(t, "/srv/shop-c", plan.Chosen.Cwd)
	assert.Equal(t, []string{"fp-c", "fp-a", "fp-b"}, deviceOrder(plan))
	assert.Equal(t, DispatchReasonView{Code: "no_project_path", Project: "Shop"}, plan.Devices[1].Reason)

	// 不带项目：不判路径，也不带 cwd。
	plan = f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})
	require.NotNil(t, plan.Chosen)
	assert.Equal(t, "fp-a", plan.Chosen.DeviceFingerprint)
	assert.Empty(t, plan.Chosen.Cwd)
}

// 每条不通过的原因都来自共享派发函数：没上报的设备判没装运行时、桌面端 Agentre 没开、
// 缺标签、供应商够不到；cli 设备不是执行设备，根本不在清单里。全都跑不了时 Found=false。
func TestWebDispatchPlan_GivenNoDeviceQualifies_ThenPerDeviceReasonsAndNotFound(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{"gpu"}})
	f.profile("eng-1", "claudecode", "prov-1", true)
	f.row(sync_entity.KindLLMProvider, "prov-1", syncwire.LLMProviderPayload{
		Name: "Relay", Enabled: true, Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-a", "fp-c"}},
	})
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0) // 没上报
	f.device(52, "fp-b", device_entity.KindAgentred, true, 0) // 上报了但够不到供应商
	f.device(53, "fp-c", device_entity.KindAgentred, true, 0) // 缺标签
	f.device(54, "fp-d", device_entity.KindDesktop, false, 0) // Agentre 没开
	f.device(55, "fp-cli", device_entity.KindCLI, true, 0)
	f.runtime(52, "claudecode")
	f.runtime(53, "claudecode")
	f.pref("fp-a", 0, "gpu")
	f.pref("fp-b", 1, "gpu")
	f.pref("fp-c", 2)
	f.pref("fp-d", 3, "gpu")

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})

	assert.False(t, plan.Found)
	assert.Nil(t, plan.Chosen)
	assert.Empty(t, plan.ChosenBy)
	assert.Equal(t, []string{"fp-a", "fp-b", "fp-c", "fp-d"}, deviceOrder(plan))
	assert.Equal(t, DispatchReasonView{Code: "runtime_missing", Runtime: "claudecode"}, plan.Devices[0].Reason)
	assert.Equal(t, DispatchReasonView{Code: "provider_unreachable", Provider: "Relay"}, plan.Devices[1].Reason)
	assert.Equal(t, DispatchReasonView{Code: "label_missing", Labels: []string{"gpu"}}, plan.Devices[2].Reason)
	assert.Equal(t, DispatchReasonView{Code: "app_not_running"}, plan.Devices[3].Reason)
	assert.Equal(t, int64(54), plan.Devices[3].DeviceID)
	assert.Equal(t, device_entity.KindDesktop, plan.Devices[3].Kind)
	for _, d := range plan.Devices {
		assert.False(t, d.Eligible)
		assert.False(t, d.Chosen)
	}
}

// 设备被改名后，清单里的设备名与设备列表一致：用户设的备注名优先。
func TestWebDispatchPlan_GivenRenamedDevice_ThenCarriesDisplayName(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{})
	f.profile("eng-1", "claudecode", "", true)
	f.devs = append(f.devs, &device_entity.Device{
		ID: 51, UserID: 7, Name: "host.local", DisplayName: "verify-box", Kind: device_entity.KindAgentred, Fingerprint: "fp-ad", Status: 1,
	})

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"})
	require.Len(t, plan.Devices, 1)
	assert.Equal(t, "verify-box", plan.Devices[0].Name)
	assert.Equal(t, DispatchReasonView{Code: "offline"}, plan.Devices[0].Reason)
}

// 「在哪跑」约束与桌面端同一套规范化：去空白、去重；labels / devices 模式清单为空时读作
// 任意设备（桌面端 agent_entity.GetExecConstraint）。不规范化时控制台判每台都不通过，
// 桌面端却照跑。
func TestWebDispatchPlan_GivenUnnormalizedConstraint_ThenReadLikeTheDesktop(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-empty-devices", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{}})
	f.agent("agent-blank-labels", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{" ", ""}})
	f.agent("agent-padded-label", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "labels", Labels: []string{" gpu", "gpu"}})
	f.agent("agent-padded-device", "", "eng-1", syncwire.ExecConstraintPayload{Mode: "devices", Devices: []string{" fp-a "}})
	f.profile("eng-1", "claudecode", "", true)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")
	f.pref("fp-a", 0, "gpu")

	for _, agent := range []string{"agent-empty-devices", "agent-blank-labels", "agent-padded-label", "agent-padded-device"} {
		plan := f.plan(WebDispatchPlanInput{AgentSyncID: agent})
		assert.True(t, plan.Found, agent)
		require.NotNil(t, plan.Chosen, agent)
		assert.Equal(t, "fp-a", plan.Chosen.DeviceFingerprint, agent)
	}
}

// 路径为空的项目位置不算配了路径（与 project_location.go 的徽标、桌面端派发同一判据）。
func TestWebDispatchPlan_GivenEmptyProjectPath_ThenNoProjectPath(t *testing.T) {
	f := newDispatchFixture(t)
	f.agent("agent-1", "", "eng-1", syncwire.ExecConstraintPayload{})
	f.profile("eng-1", "claudecode", "", true)
	f.row(sync_entity.KindProject, "proj-1", syncwire.ProjectPayload{Name: "Shop"})
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")
	f.location("proj-1", "fp-a", "")

	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1", ProjectSyncID: "proj-1"})
	assert.False(t, plan.Found)
	require.Len(t, plan.Devices, 1)
	assert.Equal(t, DispatchReasonView{Code: "no_project_path", Project: "Shop"}, plan.Devices[0].Reason)
}

// 两台离线桌面端各自建了第一份配置并都带着账号默认推上来：不论读出的行序，都取同一份——
// 版本号最大的那份（桌面端按版本序拉取，后到的 SetAccountDefault 胜出）。
func TestWebDispatchPlan_GivenTwoFlaggedDefaults_ThenHighestVersionWinsRegardlessOfOrder(t *testing.T) {
	for _, order := range [][]string{{"eng-old", "eng-new"}, {"eng-new", "eng-old"}} {
		f := newDispatchFixture(t)
		f.agent("agent-1", "", "", syncwire.ExecConstraintPayload{})
		for _, id := range order {
			f.profile(id, "claudecode", "", true)
			f.rows[len(f.rows)-1].Version = map[string]int64{"eng-old": 5, "eng-new": 9}[id]
		}
		f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
		assert.Equal(t, "eng-new", f.plan(WebDispatchPlanInput{AgentSyncID: "agent-1"}).Engine.SyncID, order)
	}
}

// 成员覆盖的跟随值（规格 2026-12-10「会话」）：派发计划用的是成员生效的那份配置时，带上成员覆盖后的
// 模型与力度；会话换用另一份配置、或成员覆盖对当前生效配置不适用时，回落到该引擎配置自己的值。
func TestWebDispatchPlan_GivenMemberOverride_ThenFollowValuesReflectEffectiveOverride(t *testing.T) {
	f := newDispatchFixture(t)
	reachable := syncwire.LLMProviderReach{Mode: "any"}
	f.row(sync_entity.KindLLMProvider, "prov-1", syncwire.LLMProviderPayload{
		Name: "Main", Enabled: true, Reach: reachable, Models: []syncwire.LLMProviderModel{
			{ModelKey: "mk-1", Enabled: true}, {ModelKey: "mk-2", Enabled: true}, {ModelKey: "mk-off", Enabled: false},
		},
	})
	f.row(sync_entity.KindLLMProvider, "prov-2", syncwire.LLMProviderPayload{
		Name: "Other", Enabled: true, Reach: reachable, Models: []syncwire.LLMProviderModel{{ModelKey: "mk-other", Enabled: true}},
	})
	f.row(syncwire.KindEngineProfile, "ep-prov", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "标准", ProviderKey: "prov-1", ModelKey: "mk-1",
		ReasoningEffort: "medium", AccountDefault: true,
	})
	f.row(syncwire.KindEngineProfile, "ep-other", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "备用", ProviderKey: "prov-2", ModelKey: "mk-other",
		ReasoningEffort: "low",
	})
	f.row(syncwire.KindEngineProfile, "ep-cli", syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "本机 Claude", ReasoningEffort: "high",
		Config: syncwire.EngineProfileConfig{DefaultModel: "sonnet"},
	})
	f.row(sync_entity.KindAgent, "agent-prov", syncwire.AgentPayload{
		Name: "Alice",
		Engine: syncwire.AgentEnginePayload{
			EngineProfileSyncID: "ep-prov",
			MemberOverride: syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-1", ModelKey: "mk-2",
				},
				ReasoningEffort: "xhigh",
			},
		},
	})
	f.row(sync_entity.KindAgent, "agent-stale", syncwire.AgentPayload{
		Name: "Bob",
		Engine: syncwire.AgentEnginePayload{
			EngineProfileSyncID: "ep-prov",
			MemberOverride: syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-2", ModelKey: "mk-other",
				},
				ReasoningEffort: "max",
			},
		},
	})
	f.row(sync_entity.KindAgent, "agent-cli", syncwire.AgentPayload{
		Name: "Ken",
		Engine: syncwire.AgentEnginePayload{
			EngineProfileSyncID: "ep-cli",
			MemberOverride: syncwire.MemberOverride{
				Model: &syncwire.ModelOverride{
					Source: syncwire.ModelOverrideSourceCLI, Runtime: "claudecode", CLIModel: "opus",
				},
			},
		},
	})
	for _, gone := range []string{"mk-off", "mk-gone"} {
		f.row(sync_entity.KindAgent, "agent-"+gone, syncwire.AgentPayload{
			Name: "Dan",
			Engine: syncwire.AgentEnginePayload{
				EngineProfileSyncID: "ep-prov",
				MemberOverride: syncwire.MemberOverride{
					Model: &syncwire.ModelOverride{
						Source: syncwire.ModelOverrideSourceProvider, ProviderKey: "prov-1", ModelKey: gone,
					},
					ReasoningEffort: "max",
				},
			},
		})
	}
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.runtime(51, "claudecode")

	// 1. 默认用成员生效配置：带上成员覆盖的模型与力度。
	plan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-prov"})
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"}, plan.EffectiveModel)
	assert.Equal(t, "xhigh", plan.EffectiveReasoningEffort)

	// 2. 显式点名同一份成员生效配置：同样带上成员覆盖。
	same := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-prov", EngineSyncID: "ep-prov"})
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2"}, same.EffectiveModel)
	assert.Equal(t, "xhigh", same.EffectiveReasoningEffort)

	// 3. 会话换用另一份配置：不用成员覆盖，按那份配置本身的值。
	switched := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-prov", EngineSyncID: "ep-other"})
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-2", ModelKey: "mk-other"}, switched.EffectiveModel)
	assert.Equal(t, "low", switched.EffectiveReasoningEffort)

	// 4. 覆盖不适用：模型回到引擎配置自己的值，力度与来源无关仍生效。
	stale := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-stale"})
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1"}, stale.EffectiveModel)
	assert.Equal(t, "max", stale.EffectiveReasoningEffort)

	// 6. 覆盖的固定模型已停用 / 删除：agentred 跑这一轮时回落到引擎配置的模型（力度覆盖照用），
	// 跟随显示的就是那个值。
	for _, gone := range []string{"mk-off", "mk-gone"} {
		p := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-" + gone})
		assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1"}, p.EffectiveModel, gone)
		assert.Equal(t, "max", p.EffectiveReasoningEffort, gone)
	}

	// 5. CLI 来源覆盖：带成员覆盖的 CLI 模型，力度跟随引擎配置。
	cliPlan := f.plan(WebDispatchPlanInput{AgentSyncID: "agent-cli"})
	assert.Equal(t, EffectiveModelView{CLIModel: "opus"}, cliPlan.EffectiveModel)
	assert.Equal(t, "high", cliPlan.EffectiveReasoningEffort)
}
