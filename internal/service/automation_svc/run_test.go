package automation_svc

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

const (
	testUserID   = int64(7)
	testDeviceID = int64(42)
	testNowMs    = int64(1700000009000)

	executionFingerprint = "fp-exec"
	otherFingerprint     = "fp-other"
	automationSyncID     = "01JAUTOMATION000000000001"
)

type runFixture struct {
	runs    *mock_automation_repo.MockRunRepo
	objects *mock_sync_repo.MockSyncObjectRepo
	devices *mock_device_repo.MockDeviceRepo
	svc     *runSvc
}

func setupRunTest(t *testing.T) *runFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &runFixture{
		runs:    mock_automation_repo.NewMockRunRepo(ctrl),
		objects: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		devices: mock_device_repo.NewMockDeviceRepo(ctrl),
	}
	automation_repo.RegisterRun(f.runs)
	sync_repo.RegisterSyncObject(f.objects)
	device_repo.RegisterDevice(f.devices)
	f.svc = newRunSvc(func() int64 { return testNowMs })
	return f
}

// expectReportingDesktop 布置「这台设备是这个账号在用的一台桌面端」。
func (f *runFixture) expectReportingDesktop() {
	f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: executionFingerprint, Status: consts.ACTIVE,
	}, nil)
}

// expectRunNotStored 布置「这条 run_uid 还没有归属」：账号里任何一台桌面端都可以先报它。
func (f *runFixture) expectRunNotStored(uid string) {
	f.runs.EXPECT().Reporter(gomock.Any(), testUserID, uid).Return("", false, nil)
}

// liveAutomation 造一行存活自动化对象，载荷里的执行设备就是 executionFingerprint。
func liveAutomation() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		Kind:   sync_entity.KindAutomation,
		SyncID: automationSyncID,
		Payload: `{"name":"review","enabled":true,"execution_device_fingerprint":"` +
			executionFingerprint + `","session_device_fingerprint":""}`,
	}
}

func report(uid string, mutate func(*syncwire.AutomationRunReport)) syncwire.AutomationRunReport {
	out := syncwire.AutomationRunReport{
		RunUID: uid, Revision: 2, AutomationSyncID: automationSyncID,
		Status: automation_entity.RunStatusCompleted, Trigger: automation_entity.TriggerSchedule,
		FiredAt: 1700000000000, StartedAt: 1700000001000, FinishedAt: 1700000008000,
		DurationMs: 7000, ItemCount: 1,
		Items:  []syncwire.AutomationRunReportItem{{Title: "PR #1"}},
		Prompt: "review",
	}
	if mutate != nil {
		mutate(&out)
	}
	return out
}

func reportInput(reports ...syncwire.AutomationRunReport) ReportRunsInput {
	return ReportRunsInput{
		UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop, Runs: reports,
	}
}

func requireHTTPError(t *testing.T, err error, status, bizCode int) {
	t.Helper()
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, status, he.Status)
	assert.Equal(t, bizCode, he.Code)
}

// Given 执行设备上报它自己那条自动化的记录 When 收下 Then 落库、交回 accepted，并按契约
// 保留条数裁剪这条自动化。
func TestReport_GivenTheExecutionDevice_ThenStoredAndTrimmed(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.expectRunNotStored("01JRUN1")
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *automation_entity.Run) error {
			assert.Equal(t, testUserID, row.UserID)
			assert.Equal(t, executionFingerprint, row.DeviceFingerprint)
			assert.Equal(t, automation_entity.RunStatusCompleted, row.RunStatus)
			return nil
		})
	f.runs.EXPECT().Trim(gomock.Any(), testUserID, automationSyncID, syncwire.AutomationRunsKeptPerAutomation).
		Return(nil)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Equal(t, []string{"01JRUN1"}, result.Accepted)
	assert.Empty(t, result.Gone)
}

// Given 自动化已经不在（从没同步上来或已删除） When 上报 Then 不落库，交回 gone ——
// 客户端据此停止再上报这些记录。
func TestReport_GivenAnUnknownOrDeletedAutomation_ThenGone(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		f := setupRunTest(t)
		f.expectReportingDesktop()
		f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
			Return(map[string]*sync_entity.SyncObject{}, nil)

		result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
		require.NoError(t, err)
		assert.Empty(t, result.Accepted)
		assert.Equal(t, []string{"01JRUN1"}, result.Gone)
	})
	t.Run("tombstone", func(t *testing.T) {
		f := setupRunTest(t)
		f.expectReportingDesktop()
		obj := liveAutomation()
		obj.DeletedAt = 1700000005000
		f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
			Return(map[string]*sync_entity.SyncObject{automationSyncID: obj}, nil)

		result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
		require.NoError(t, err)
		assert.Equal(t, []string{"01JRUN1"}, result.Gone)
	})
}

// Given 同一账号里的另一台桌面端、这条 run_uid 还没落库 When 上报 Then 收下：执行设备可以被
// 任意一台桌面端改掉，拒绝别的桌面端保护不了任何东西，而 403 会让它的上报器把整轮当成登录
// 问题、永远重试同一条记录。
func TestReport_GivenAnotherDesktopOfTheSameAccountAndANewRun_ThenAccepted(t *testing.T) {
	f := setupRunTest(t)
	f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: otherFingerprint, Status: consts.ACTIVE,
	}, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.runs.EXPECT().Reporter(gomock.Any(), testUserID, "01JRUN1").Return("", false, nil)
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
	f.runs.EXPECT().Trim(gomock.Any(), testUserID, automationSyncID, syncwire.AutomationRunsKeptPerAutomation).
		Return(nil)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Equal(t, []string{"01JRUN1"}, result.Accepted)
	assert.Empty(t, result.Gone)
}

// Given 这条 run_uid 已经属于另一台设备 When 上报 Then 不覆盖，交回 gone（不是 4xx）：
// 客户端据此停止再上报它，而不是重试到永远。
func TestReport_GivenARunStoredForAnotherDevice_ThenGone(t *testing.T) {
	f := setupRunTest(t)
	f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: otherFingerprint, Status: consts.ACTIVE,
	}, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.runs.EXPECT().Reporter(gomock.Any(), testUserID, "01JRUN1").Return(executionFingerprint, true, nil)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Empty(t, result.Accepted)
	assert.Equal(t, []string{"01JRUN1"}, result.Gone)
}

// Given 执行设备被改成另一台、这条记录是旧设备开出的 When 旧设备继续上报 Then 收下：
// 这条 run_uid 已经归它，谁都无权覆盖。
func TestReport_GivenTheFormerExecutionDeviceOnItsOwnRun_ThenAccepted(t *testing.T) {
	f := setupRunTest(t)
	f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: otherFingerprint, Status: consts.ACTIVE,
	}, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.runs.EXPECT().Reporter(gomock.Any(), testUserID, "01JRUN1").Return(otherFingerprint, true, nil)
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
	f.runs.EXPECT().Trim(gomock.Any(), testUserID, automationSyncID, syncwire.AutomationRunsKeptPerAutomation).
		Return(nil)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Equal(t, []string{"01JRUN1"}, result.Accepted)
}

// Given 一条记录不合契约（状态不在词表里） When 上报 Then 4xx，只点名那条 run_uid ——
// 不回显别的取值。
func TestReport_GivenAnInvalidRun_ThenRejectedNamingOnlyItsUID(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()

	_, err := f.svc.Report(context.Background(), reportInput(report("01JBAD", func(r *syncwire.AutomationRunReport) {
		r.Status = "bogus"
	})))
	var rejected *RejectedError
	require.ErrorAs(t, err, &rejected)
	assert.Equal(t, http.StatusBadRequest, rejected.Status)
	assert.Contains(t, rejected.Msg, "01JBAD")
	assert.NotContains(t, rejected.Msg, "bogus")
}

// Given 同一条记录上报了两次 When 第二次的修订号更小 Then 仍然交回 accepted（落库那一步自己
// 挡住旧版本），客户端据此推进游标。
func TestReport_GivenAnOlderRevision_ThenStillAccepted(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.expectRunNotStored("01JRUN1")
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
	f.runs.EXPECT().Trim(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)

	result, err := f.svc.Report(context.Background(),
		reportInput(report("01JRUN1", func(r *syncwire.AutomationRunReport) { r.Revision = 1 })))
	require.NoError(t, err)
	assert.Equal(t, []string{"01JRUN1"}, result.Accepted)
}

// Given 一批超过契约条数 When 上报 Then 413，且一条都不落库。
func TestReport_GivenTooManyRuns_Then413(t *testing.T) {
	f := setupRunTest(t)
	reports := make([]syncwire.AutomationRunReport, syncwire.AutomationReportMaxRuns+1)
	for i := range reports {
		reports[i] = report("01JRUN", nil)
	}

	_, err := f.svc.Report(context.Background(), reportInput(reports...))
	requireHTTPError(t, err, http.StatusRequestEntityTooLarge, code.InvalidParameter)
}

// Given 不是桌面端、或设备不归这个账号（已撤销） When 上报 Then 403，一条都不落库。
func TestReport_GivenACallerThatIsNotAnActiveDesktop_ThenForbidden(t *testing.T) {
	t.Run("cli device", func(t *testing.T) {
		f := setupRunTest(t)
		in := reportInput(report("01JRUN1", nil))
		in.Kind = device_entity.KindCLI
		_, err := f.svc.Report(context.Background(), in)
		requireHTTPError(t, err, http.StatusForbidden, code.Forbidden)
	})
	t.Run("device of another account", func(t *testing.T) {
		f := setupRunTest(t)
		f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
			ID: testDeviceID, UserID: 99, Kind: device_entity.KindDesktop,
			Fingerprint: executionFingerprint, Status: consts.ACTIVE,
		}, nil)
		_, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
		requireHTTPError(t, err, http.StatusForbidden, code.Forbidden)
	})
	t.Run("revoked device", func(t *testing.T) {
		f := setupRunTest(t)
		f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
			ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
			Fingerprint: executionFingerprint, Status: consts.DELETE,
		}, nil)
		_, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
		requireHTTPError(t, err, http.StatusForbidden, code.Forbidden)
	})
}

// Given 一条记录都没带 When 上报 Then 空结果，不查库：客户端在空批次上不该撞出错误。
func TestReport_GivenNoRuns_ThenEmptyResult(t *testing.T) {
	f := setupRunTest(t)

	result, err := f.svc.Report(context.Background(), reportInput())
	require.NoError(t, err)
	assert.Empty(t, result.Accepted)
	assert.Empty(t, result.Gone)
}

// Given 一条自动化的记录 When 读列表 Then 新在前、按请求的条数取（上限夹在 200）。
func TestList_GivenAnAutomation_ThenNewestFirst(t *testing.T) {
	f := setupRunTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.runs.EXPECT().List(gomock.Any(), testUserID, automationSyncID, MaxRunListLimit).Return(
		[]*automation_entity.Run{
			{AutomationSyncID: automationSyncID, RunUID: "01J2", RunStatus: automation_entity.RunStatusRunning, Revision: 2},
			{AutomationSyncID: automationSyncID, RunUID: "01J1", RunStatus: automation_entity.RunStatusSkipped, Revision: 1},
		}, nil)

	list, err := f.svc.List(context.Background(), ListRunsInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Limit: 1000,
	})
	require.NoError(t, err)
	require.Len(t, list.Runs, 2)
	assert.Equal(t, "01J2", list.Runs[0].RunUID)
	assert.Equal(t, "01J1", list.Runs[1].RunUID)
}

// Given 没给条数 When 读列表 Then 按默认的 50 条。
func TestList_GivenNoLimit_ThenTheDefault(t *testing.T) {
	f := setupRunTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.runs.EXPECT().List(gomock.Any(), testUserID, automationSyncID, DefaultRunListLimit).Return(nil, nil)

	list, err := f.svc.List(context.Background(), ListRunsInput{UserID: testUserID, AutomationSyncID: automationSyncID})
	require.NoError(t, err)
	assert.Empty(t, list.Runs)
	assert.NotNil(t, list.Runs, "空列表是 []，不是 null")
}

// Given 自动化已删除或从没同步上来 When 读列表 Then 404：删除之后它的运行记录不再可见。
func TestList_GivenADeletedOrUnknownAutomation_ThenNotFound(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		f := setupRunTest(t)
		f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)
		_, err := f.svc.List(context.Background(), ListRunsInput{UserID: testUserID, AutomationSyncID: automationSyncID})
		requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	})
	t.Run("tombstone", func(t *testing.T) {
		f := setupRunTest(t)
		obj := liveAutomation()
		obj.DeletedAt = 1700000005000
		f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)
		_, err := f.svc.List(context.Background(), ListRunsInput{UserID: testUserID, AutomationSyncID: automationSyncID})
		requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	})
}

// Given 同一账号里的另一条 kind（同名的 sync_id 不属于自动化） When 读列表 Then 404。
func TestList_GivenANonAutomationObject_ThenNotFound(t *testing.T) {
	f := setupRunTest(t)
	obj := liveAutomation()
	obj.Kind = sync_entity.KindProject
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)

	_, err := f.svc.List(context.Background(), ListRunsInput{UserID: testUserID, AutomationSyncID: automationSyncID})
	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
}

// Given 账号里有若干自动化 When 读每条最近一次运行 Then 一条语句取回，并过滤掉已删除的那些。
func TestLastRuns_GivenSeveralAutomations_ThenOneQueryAndLiveOnesOnly(t *testing.T) {
	f := setupRunTest(t)
	f.runs.EXPECT().LastPerAutomation(gomock.Any(), testUserID).Return([]*automation_entity.Run{
		{AutomationSyncID: "01JAUTO1", RunStatus: automation_entity.RunStatusRunning, FiredAt: 1700000002000},
		{AutomationSyncID: "01JAUTO2", RunStatus: automation_entity.RunStatusFailed, FiredAt: 1700000001000},
	}, nil)
	gone := &sync_entity.SyncObject{Kind: sync_entity.KindAutomation, SyncID: "01JAUTO2", DeletedAt: 1700000005000}
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, gomock.Any()).Return(
		map[string]*sync_entity.SyncObject{
			"01JAUTO1": {Kind: sync_entity.KindAutomation, SyncID: "01JAUTO1"},
			"01JAUTO2": gone,
		}, nil)

	list, err := f.svc.LastRuns(context.Background(), testUserID)
	require.NoError(t, err)
	require.Len(t, list.Runs, 1)
	assert.Equal(t, syncwire.AutomationLastRun{
		AutomationSyncID: "01JAUTO1", Status: automation_entity.RunStatusRunning, FiredAt: 1700000002000,
	}, list.Runs[0])
}

// Given 一条记录都没有 When 读每条最近一次运行 Then 不查对象表，交回空列表。
func TestLastRuns_GivenNoRuns_ThenNoObjectQuery(t *testing.T) {
	f := setupRunTest(t)
	f.runs.EXPECT().LastPerAutomation(gomock.Any(), testUserID).Return(nil, nil)

	list, err := f.svc.LastRuns(context.Background(), testUserID)
	require.NoError(t, err)
	assert.Empty(t, list.Runs)
	assert.NotNil(t, list.Runs)
}

// Given 载荷解不开（损坏的自动化） When 上报 Then 当成不存在，交回 gone 而不是照收。
func TestReport_GivenADamagedAutomationPayload_ThenGone(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()
	obj := liveAutomation()
	obj.Payload = "not json"
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: obj}, nil)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Equal(t, []string{"01JRUN1"}, result.Gone)
}

// Given 落库失败（数据库不可用） When 上报 Then 错误如实上抛，不交回 accepted。
func TestReport_GivenASaveFailure_ThenPropagated(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	boom := errors.New("boom")
	f.expectRunNotStored("01JRUN1")
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(boom)

	_, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.ErrorIs(t, err, boom)
}

// Given Reporter 检查时尚未落库、并发 Save 撞上另一台设备先插进去 When 上报 Then 交回 gone 而不是 500。
func TestReport_GivenAConcurrentInsertByAnotherDevice_ThenGone(t *testing.T) {
	f := setupRunTest(t)
	f.expectReportingDesktop()
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID}).
		Return(map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.expectRunNotStored("01JRUN1")
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(automation_repo.ErrRunOwnedByOther)

	result, err := f.svc.Report(context.Background(), reportInput(report("01JRUN1", nil)))
	require.NoError(t, err)
	assert.Empty(t, result.Accepted)
	assert.Equal(t, []string{"01JRUN1"}, result.Gone)
}
