package automation_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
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
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	testEventID  = "01JEVENT000000000000000001"
	testRunUID   = "01JRUN0000000000000000001"
	disabledBody = `{"name":"review","enabled":false,` +
		`"execution_device_fingerprint":"` + executionFingerprint + `",` +
		`"session_device_fingerprint":"","schedule_enabled":false,` +
		`"schedule_timezone":"Asia/Shanghai","webhook_enabled":false,"source_enabled":false}`
)

type inboxFixture struct {
	inbox   *mock_automation_repo.MockInboxRepo
	runs    *mock_automation_repo.MockRunRepo
	objects *mock_sync_repo.MockSyncObjectRepo
	devices *mock_device_repo.MockDeviceRepo
	signals *stubAccountChan
	online  *stubOnline
	svc     *inboxSvc
}

// stubAccountChan 记下广播出去的帧，并可以按需失败。
type stubAccountChan struct {
	frames []accountchan_svc.Frame
	err    error
}

func (s *stubAccountChan) Broadcast(_ context.Context, _ int64, frame accountchan_svc.Frame) error {
	s.frames = append(s.frames, frame)
	return s.err
}

func (s *stubAccountChan) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("not used")
}

// stubOnline 是「这台机器此刻在不在线」的替身。
type stubOnline struct {
	online map[string]bool
	err    error
}

func (s *stubOnline) IsDaemonOnline(_ context.Context, _ int64, fingerprint string) (bool, error) {
	return s.online[fingerprint], s.err
}

func setupInboxTest(t *testing.T) *inboxFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &inboxFixture{
		inbox:   mock_automation_repo.NewMockInboxRepo(ctrl),
		runs:    mock_automation_repo.NewMockRunRepo(ctrl),
		objects: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		devices: mock_device_repo.NewMockDeviceRepo(ctrl),
		signals: &stubAccountChan{},
		online:  &stubOnline{online: map[string]bool{executionFingerprint: true}},
	}
	automation_repo.RegisterInbox(f.inbox)
	automation_repo.RegisterRun(f.runs)
	sync_repo.RegisterSyncObject(f.objects)
	device_repo.RegisterDevice(f.devices)
	accountchan_svc.SetDefault(f.signals)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	SetOnlineChecker(f.online)
	t.Cleanup(func() { SetOnlineChecker(nil) })
	f.svc = newInboxSvc(func() int64 { return testNowMs },
		func(int64) string { return testEventID }, func(int64) string { return testRunUID })
	return f
}

func (f *inboxFixture) expectExecutionDevice() {
	f.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, executionFingerprint).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: executionFingerprint, Name: "mac", Status: consts.ACTIVE,
	}, nil)
}

func (f *inboxFixture) enqueueInput(source string) EnqueueInboxInput {
	return EnqueueInboxInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Source: source,
		Headers: map[string]string{"X-GitHub-Event": "pull_request"},
		Body:    []byte(`{"action":"opened"}`),
	}
}

// Given 一条存活的自动化 When 远程触发 Then 落一条 remote 事件、交回执行设备的名字与在线态，
// 并在提交之后发一条点名它的收件箱提醒。
func TestInboxEnqueue_GivenALiveAutomation_ThenEventStoredAnnouncedAndDeviceAnswered(t *testing.T) {
	f := setupInboxTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.expectExecutionDevice()
	f.inbox.EXPECT().CountPending(gomock.Any(), testUserID, automationSyncID).Return(3, nil)
	f.inbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, event *automation_entity.InboxEvent) error {
			assert.Equal(t, testUserID, event.UserID)
			assert.Equal(t, testEventID, event.EventID)
			assert.Equal(t, syncwire.AutomationEventSourceRemote, event.Source)
			assert.Equal(t, testNowMs+syncwire.AutomationEventRetentionMs, event.ExpiresAt)
			assert.JSONEq(t, `{"X-GitHub-Event":"pull_request"}`, event.HeadersJSON)
			assert.JSONEq(t, `{"action":"opened"}`, event.BodyJSON)
			return nil
		})

	result, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	require.NoError(t, err)
	assert.Equal(t, testEventID, result.EventID)
	assert.Equal(t, syncwire.AutomationRunDevice{
		Fingerprint: executionFingerprint, Name: "mac", Online: true,
	}, result.Device)
	assert.Equal(t, []accountchan_svc.Frame{{
		Type: accountchan_svc.FrameTypeAutomationInbox, Devices: []string{executionFingerprint},
	}}, f.signals.frames)
}

// Given 自动化已经停用 When 远程触发 Then 照样排队：停用只挡定时与 Webhook，手动与远程仍可
// 立即运行。
func TestInboxEnqueue_GivenADisabledAutomation_ThenStillQueued(t *testing.T) {
	f := setupInboxTest(t)
	disabled := liveAutomation()
	disabled.Payload = disabledBody
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(disabled, nil)
	f.expectExecutionDevice()
	f.inbox.EXPECT().CountPending(gomock.Any(), testUserID, automationSyncID).Return(0, nil)
	f.inbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(nil)

	result, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	require.NoError(t, err)
	assert.Equal(t, testEventID, result.EventID)
}

// Given 自动化不存在或已删除 When 远程触发 Then 404：不给出一条「跑不起来的自动化」的假成功。
func TestInboxEnqueue_GivenAnUnknownOrDeletedAutomation_ThenNotFound(t *testing.T) {
	t.Run("unknown", func(t *testing.T) {
		f := setupInboxTest(t)
		f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)
		_, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
		requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	})
	t.Run("tombstone", func(t *testing.T) {
		f := setupInboxTest(t)
		obj := liveAutomation()
		obj.DeletedAt = 1700000005000
		f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)
		_, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
		requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	})
	t.Run("damaged payload", func(t *testing.T) {
		f := setupInboxTest(t)
		obj := liveAutomation()
		obj.Payload = "not json"
		f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)
		_, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
		requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	})
}

// Given 一个来源不在词表里 When 入队 Then 400，且不去查库：Webhook 与远程运行是仅有的两种
// 会经过 server 的触发。
func TestInboxEnqueue_GivenAnUnknownSource_ThenRejected(t *testing.T) {
	f := setupInboxTest(t)

	_, err := f.svc.Enqueue(context.Background(), f.enqueueInput("schedule"))
	requireHTTPError(t, err, http.StatusBadRequest, code.InvalidParameter)
}

// Given 这条自动化已经排满 When 再入队 Then 429 + 专用业务码：拒绝新事件而不丢已排队的。
func TestInboxEnqueue_GivenAFullInbox_ThenTooManyRequests(t *testing.T) {
	f := setupInboxTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.inbox.EXPECT().CountPending(gomock.Any(), testUserID, automationSyncID).
		Return(automation_entity.MaxPendingInboxEventsPerAutomation, nil)

	_, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	requireHTTPError(t, err, http.StatusTooManyRequests, code.AutomationInboxFull)
}

// Given 提醒发不出去（通道没装 / Redis 抖） When 入队 Then 事件照常落库、调用方看到成功：
// 权威在数据库，提醒只是「现在就来取」，漏了还有 30 秒轮的兜底。
func TestInboxEnqueue_GivenABroadcastFailure_ThenStillQueued(t *testing.T) {
	f := setupInboxTest(t)
	f.signals.err = errors.New("redis down")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.expectExecutionDevice()
	f.inbox.EXPECT().CountPending(gomock.Any(), testUserID, automationSyncID).Return(0, nil)
	f.inbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(nil)

	result, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	require.NoError(t, err)
	assert.Equal(t, testEventID, result.EventID)
}

// Given 执行设备那台机器已经不在账号里（撤销 / 换机） When 远程触发 Then 照常入队，名字回落到
// 指纹缩写、在线为否：事件仍会保留 24 小时，改回执行设备后还能取到。
func TestInboxEnqueue_GivenAnUnknownExecutionDevice_ThenFallbackNameAndOffline(t *testing.T) {
	f := setupInboxTest(t)
	f.online.online = map[string]bool{}
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(liveAutomation(), nil)
	f.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, executionFingerprint).Return(nil, nil)
	f.inbox.EXPECT().CountPending(gomock.Any(), testUserID, automationSyncID).Return(0, nil)
	f.inbox.EXPECT().Enqueue(gomock.Any(), gomock.Any()).Return(nil)

	result, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	require.NoError(t, err)
	assert.Equal(t, executionFingerprint, result.Device.Fingerprint)
	assert.Equal(t, device_entity.DisplayName("", executionFingerprint), result.Device.Name)
	assert.False(t, result.Device.Online)
}

// Given 自动化的执行设备是空串（服务端造出来、还没指定设备） When 远程触发 Then 404：server
// 上没有哪台机器能接下它，排进队列只会等到过期。
func TestInboxEnqueue_GivenNoExecutionDevice_ThenNotFound(t *testing.T) {
	f := setupInboxTest(t)
	obj := liveAutomation()
	obj.Payload = `{"name":"review","enabled":true,"execution_device_fingerprint":"",` +
		`"session_device_fingerprint":""}`
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)

	_, err := f.svc.Enqueue(context.Background(), f.enqueueInput(syncwire.AutomationEventSourceRemote))
	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
}

// Given 账号里两条自动化都由这台设备执行、一条由别的设备执行 When 认领 Then 只认领属于它的
// 那些自动化的事件（执行设备取自当前存活载荷）。
func TestInboxClaim_GivenTheCallingDeviceExecutesSomeAutomations_ThenOnlyThose(t *testing.T) {
	f := setupInboxTest(t)
	f.expectClaimingDesktop()
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindAutomation}).
		Return([]*sync_entity.SyncObject{liveAutomation(), otherDeviceAutomation(), anotherAutomation()}, nil)
	f.inbox.EXPECT().Claim(gomock.Any(), testUserID,
		[]string{automationSyncID, "01JAUTOMATION000000000003"}, executionFingerprint,
		testNowMs, syncwire.AutomationInboxClaimLimit).Return([]*automation_entity.InboxEvent{
		{
			UserID: testUserID, EventID: testEventID, AutomationSyncID: automationSyncID,
			Source: syncwire.AutomationEventSourceWebhook, ReceivedAt: 1700000000000,
			HeadersJSON: `{"X-GitHub-Event":"issues"}`, BodyJSON: `{"action":"opened"}`,
		},
	}, true, nil)

	claim, err := f.svc.Claim(context.Background(), ClaimInboxInput{
		UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop, Limit: 1000,
	})
	require.NoError(t, err)
	require.Len(t, claim.Events, 1)
	assert.Equal(t, syncwire.AutomationTriggerEvent{
		EventID: testEventID, AutomationSyncID: automationSyncID,
		Source: syncwire.AutomationEventSourceWebhook, ReceivedAt: 1700000000000,
		Headers: map[string]string{"X-GitHub-Event": "issues"},
		Body:    json.RawMessage(`{"action":"opened"}`),
	}, claim.Events[0])
	assert.True(t, claim.More)
}

// Given 这台设备不是任何自动化的执行设备 When 认领 Then 不查事件表，交回空清单（不是 null）。
func TestInboxClaim_GivenNoAutomationOfThisDevice_ThenEmpty(t *testing.T) {
	f := setupInboxTest(t)
	f.expectClaimingDesktop()
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindAutomation}).
		Return([]*sync_entity.SyncObject{otherDeviceAutomation()}, nil)

	claim, err := f.svc.Claim(context.Background(), ClaimInboxInput{
		UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop,
	})
	require.NoError(t, err)
	assert.Empty(t, claim.Events)
	assert.NotNil(t, claim.Events)
	assert.False(t, claim.More)
}

// Given 不是桌面端、或设备不归这个账号 When 认领 Then 403，一个事件都不交。
func TestInboxClaim_GivenAnUnusableCaller_ThenForbidden(t *testing.T) {
	t.Run("cli device", func(t *testing.T) {
		f := setupInboxTest(t)
		_, err := f.svc.Claim(context.Background(), ClaimInboxInput{
			UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindCLI,
		})
		requireHTTPError(t, err, http.StatusForbidden, code.Forbidden)
	})
	t.Run("device of another account", func(t *testing.T) {
		f := setupInboxTest(t)
		f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
			ID: testDeviceID, UserID: 99, Kind: device_entity.KindDesktop,
			Fingerprint: executionFingerprint, Status: consts.ACTIVE,
		}, nil)
		_, err := f.svc.Claim(context.Background(), ClaimInboxInput{
			UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop,
		})
		requireHTTPError(t, err, http.StatusForbidden, code.Forbidden)
	})
}

// Given 一批确认 When 确认 Then 用凭据里的指纹删，不用请求体里的任何身份；未知 / 别人的 /
// 已处理的 id 混在里面也无害。
func TestInboxAck_GivenEventIDs_ThenDeletesWithTheCredentialFingerprint(t *testing.T) {
	f := setupInboxTest(t)
	f.expectClaimingDesktop()
	f.inbox.EXPECT().Ack(gomock.Any(), testUserID, executionFingerprint, []string{testEventID}).
		Return(nil)

	require.NoError(t, f.svc.Ack(context.Background(), AckInboxInput{
		UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop,
		EventIDs: []string{testEventID, testEventID, " ", "not an id"},
	}))
}

// Given 空清单 When 确认 Then 一个语句都不发。
func TestInboxAck_GivenNothing_ThenNoQuery(t *testing.T) {
	f := setupInboxTest(t)
	f.expectClaimingDesktop()

	require.NoError(t, f.svc.Ack(context.Background(), AckInboxInput{
		UserID: testUserID, DeviceID: testDeviceID, Kind: device_entity.KindDesktop,
	}))
}

// Given 过期事件分属两条存活自动化与一条已删除的 When 过期清理 Then 每条存活自动化写一条
// expired 记录（触发来源取该组最早那条事件、fired_at 取它的收到时刻、item_count 是条数），
// 已删除的那条只删事件不写记录，记录与删除在同一个事务里。
func TestInboxExpire_GivenExpiredEvents_ThenOneRecordPerLiveAutomationAndDeleteAllInOneTx(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)
	deletedSyncID := "01JAUTOMATION000000000002"

	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return(nil, nil)
	sqlMock.ExpectBegin()
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return([]*automation_entity.InboxEvent{
		{UserID: testUserID, EventID: "01JEVENT1", AutomationSyncID: automationSyncID,
			Source: syncwire.AutomationEventSourceRemote, ReceivedAt: 1700000000000},
		{UserID: testUserID, EventID: "01JEVENT2", AutomationSyncID: automationSyncID,
			Source: syncwire.AutomationEventSourceRemote, ReceivedAt: 1700000000500},
		{UserID: testUserID, EventID: "01JEVENT3", AutomationSyncID: deletedSyncID,
			Source: syncwire.AutomationEventSourceWebhook, ReceivedAt: 1700000000100},
	}, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, gomock.Any()).Return(
		map[string]*sync_entity.SyncObject{
			automationSyncID: liveAutomation(),
			deletedSyncID: {
				Kind: sync_entity.KindAutomation, SyncID: deletedSyncID,
				Payload: liveAutomation().Payload, DeletedAt: 1700000005000,
			},
		}, nil)
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, run *automation_entity.Run) error {
			assert.Equal(t, testUserID, run.UserID)
			assert.Equal(t, testRunUID, run.RunUID)
			assert.Equal(t, automationSyncID, run.AutomationSyncID)
			assert.Equal(t, automation_entity.RunStatusExpired, run.RunStatus)
			assert.Equal(t, syncwire.AutomationEventSourceRemote, run.TriggerSource)
			assert.Equal(t, int64(1700000000000), run.FiredAt, "fired_at 取最早那条事件的收到时刻")
			assert.Equal(t, 2, run.ItemCount)
			return nil
		})
	f.runs.EXPECT().Trim(gomock.Any(), testUserID, automationSyncID,
		syncwire.AutomationRunsKeptPerAutomation).Return(nil)
	f.inbox.EXPECT().Delete(gomock.Any(), testUserID, []string{"01JEVENT1", "01JEVENT2", "01JEVENT3"}).
		Return(nil)
	sqlMock.ExpectCommit()

	result, err := f.svc.Expire(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, result.Removed)
	assert.Equal(t, 1, result.Runs)
}

// Given 一批里没有过期事件 When 清理 Then 不开事务、不写记录。
func TestInboxExpire_GivenNoExpiredEvents_ThenNoRecordAndNoTransaction(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)
	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return(nil, nil)
	sqlMock.ExpectBegin()
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return(nil, nil)
	sqlMock.ExpectCommit()

	result, err := f.svc.Expire(ctx)
	require.NoError(t, err)
	assert.Zero(t, result.Removed)
	assert.Zero(t, result.Runs)
}

// Given 落库失败 When 清理 Then 整笔回滚：事件没被删、记录也没留下，下一轮照样是这两条。
func TestInboxExpire_GivenARecordFailure_ThenRolledBack(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)
	boom := errors.New("boom")
	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return(nil, nil)
	sqlMock.ExpectBegin()
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return([]*automation_entity.InboxEvent{
		{UserID: testUserID, EventID: "01JEVENT1", AutomationSyncID: automationSyncID,
			Source: syncwire.AutomationEventSourceRemote, ReceivedAt: 1700000000000},
	}, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, gomock.Any()).Return(
		map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation()}, nil)
	f.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(boom)
	sqlMock.ExpectRollback()

	_, err := f.svc.Expire(ctx)
	require.ErrorIs(t, err, boom)
}

// Given 一批装满 When 清理 Then 接着清下一批，直到取不满一批为止。
func TestInboxExpire_GivenABatchThatIsFull_ThenDrainsTheNextBatch(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)
	full := make([]*automation_entity.InboxEvent, expireBatchSize)
	for i := range full {
		full[i] = &automation_entity.InboxEvent{
			UserID: testUserID, EventID: fmt.Sprintf("01JEVENT%04d", i),
			AutomationSyncID: "01JAUTOMATION000000000099",
			Source:           syncwire.AutomationEventSourceRemote, ReceivedAt: 1700000000000,
		}
	}
	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return(nil, nil)
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()
	sqlMock.ExpectBegin()
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return(full, nil).Times(1)
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return(nil, nil).Times(1)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, gomock.Any()).Return(
		map[string]*sync_entity.SyncObject{}, nil)
	f.inbox.EXPECT().Delete(gomock.Any(), testUserID, gomock.Any()).Return(nil)
	sqlMock.ExpectCommit()

	result, err := f.svc.Expire(ctx)
	require.NoError(t, err)
	assert.Equal(t, expireBatchSize, result.Removed)
	assert.Zero(t, result.Runs, "自动化已经不在，只删事件不写记录")
}

// Given 一条已删除的自动化还留着**尚未过期**的事件 When 过期清理 Then 事件当场丢掉、不写
// 运行记录：删除自动化会让收件箱里未处理的事件立即失效，而不是等满 24 小时。
func TestInboxExpire_GivenADeletedAutomation_ThenItsEventsAreDroppedWithoutARecord(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)
	deletedSyncID := "01JAUTOMATION000000000002"
	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return([]*automation_repo.InboxAutomation{
		{UserID: testUserID, AutomationSyncID: automationSyncID},
		{UserID: testUserID, AutomationSyncID: deletedSyncID},
	}, nil)
	gone := liveAutomation()
	gone.SyncID = deletedSyncID
	gone.DeletedAt = 1700000005000
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{automationSyncID, deletedSyncID}).Return(
		map[string]*sync_entity.SyncObject{automationSyncID: liveAutomation(), deletedSyncID: gone}, nil)
	f.inbox.EXPECT().DeleteByAutomation(gomock.Any(), testUserID, deletedSyncID).Return(int64(2), nil)
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return(nil, nil)
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()

	result, err := f.svc.Expire(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, result.Removed, "已删除自动化的两条事件当场清掉")
	assert.Zero(t, result.Runs)
}

// Given 收件箱里前一整页都是存活自动化、已删除自动化排在下一页 When 过期清理 Then 翻页继续扫，
// 不会永远卡死在第一页把已删除自动化的孤儿事件饿死。
func TestInboxExpire_GivenMoreThanOnePageOfLiveAutomations_ThenContinuesToNextPageAndDropsDeleted(t *testing.T) {
	f := setupInboxTest(t)
	ctx, _, sqlMock := hubtest.Database(t)

	page1 := make([]*automation_repo.InboxAutomation, inboxAutomationScanLimit)
	page1Objs := make(map[string]*sync_entity.SyncObject, inboxAutomationScanLimit)
	for i := range inboxAutomationScanLimit {
		sid := fmt.Sprintf("01JLIVE%04d", i)
		page1[i] = &automation_repo.InboxAutomation{UserID: testUserID, AutomationSyncID: sid}
		obj := liveAutomation()
		obj.SyncID = sid
		page1Objs[sid] = obj
	}
	lastOfPage1 := page1[inboxAutomationScanLimit-1]
	deletedSyncID := "01JZDELETED00000000000001"

	f.inbox.EXPECT().Automations(gomock.Any(), int64(0), "", inboxAutomationScanLimit).Return(page1, nil)
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, gomock.Len(inboxAutomationScanLimit)).Return(page1Objs, nil)
	f.inbox.EXPECT().Automations(gomock.Any(), lastOfPage1.UserID, lastOfPage1.AutomationSyncID, inboxAutomationScanLimit).
		Return([]*automation_repo.InboxAutomation{
			{UserID: testUserID, AutomationSyncID: deletedSyncID},
		}, nil)
	gone := liveAutomation()
	gone.SyncID = deletedSyncID
	gone.DeletedAt = 1700000005000
	f.objects.EXPECT().FindMany(gomock.Any(), testUserID, []string{deletedSyncID}).Return(
		map[string]*sync_entity.SyncObject{deletedSyncID: gone}, nil)
	f.inbox.EXPECT().DeleteByAutomation(gomock.Any(), testUserID, deletedSyncID).Return(int64(3), nil)
	f.inbox.EXPECT().LockExpired(gomock.Any(), testNowMs, expireBatchSize).Return(nil, nil)
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()

	result, err := f.svc.Expire(ctx)
	require.NoError(t, err)
	assert.Equal(t, 3, result.Removed)
	assert.Zero(t, result.Runs)
}

func (f *inboxFixture) expectClaimingDesktop() {
	f.devices.EXPECT().Find(gomock.Any(), testDeviceID).Return(&device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: executionFingerprint, Status: consts.ACTIVE,
	}, nil)
}

func otherDeviceAutomation() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		Kind:   sync_entity.KindAutomation,
		SyncID: "01JAUTOMATION000000000002",
		Payload: `{"name":"other","enabled":true,"execution_device_fingerprint":"` +
			otherFingerprint + `","session_device_fingerprint":""}`,
	}
}

func anotherAutomation() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		Kind:   sync_entity.KindAutomation,
		SyncID: "01JAUTOMATION000000000003",
		Payload: `{"name":"third","enabled":true,"execution_device_fingerprint":"` +
			executionFingerprint + `","session_device_fingerprint":""}`,
	}
}
