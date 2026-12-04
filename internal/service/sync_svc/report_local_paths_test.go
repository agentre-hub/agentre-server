package sync_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// registerOrgWriteBroadcast 把 orgwrite 的广播出口接到账号通道替身上（生产上由
// bootstrap 装），交回替身供断言。清理时摘掉，理由同 registerAccountChanStub。
func registerOrgWriteBroadcast(t *testing.T) *stubAccountChan {
	t.Helper()
	stub := registerAccountChanStub(t)
	orgwrite.SetBroadcaster(accountchan_svc.BroadcastBestEffort)
	t.Cleanup(func() { orgwrite.SetBroadcaster(nil) })
	return stub
}

// expectAccountSeqLock 备好写入事务开头那次账号序列加锁（orgwrite.WithTx 的次序）。
func expectAccountSeqLock(m *syncMocks) *gomock.Call {
	return m.state.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil)
}

// projectRow 造一条项目行；payload 按原样存进去，用来断言「别的键原样留下」。
func projectRow(id int64, syncID, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID: id, UserID: testUserID, Kind: sync_entity.KindProject, SyncID: syncID,
		Version: 20, Payload: payload,
	}
}

func projectPayloadOf(t *testing.T, row *sync_entity.SyncObject) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &out))
	return out
}

// 上报里没有某个项目、而它正是这个项目的默认设备：同一事务里清掉默认设备，提交后
// 按这次写入的最高版本广播一次，别的键原样留下。
func TestReportLocalPaths_GivenTheReportMissesAProjectDefaultedToThisDevice_ThenClearsDefaultAndBroadcasts(t *testing.T) {
	convey.Convey("上报里缺了这个项目，而它默认设备正是这台机器", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"name":"alpha","default_device_fingerprint":"`+pushingFingerprint+`","future":{"k":1}}`)}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(21), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p2", Path: "/Users/me/p2"}}})

		require.NoError(t, err)
		require.Len(t, saved, 1)
		assert.Equal(t, "p1", saved[0].SyncID)
		assert.Equal(t, int64(21), saved[0].Version)
		assert.Equal(t, map[string]any{
			"name":                       "alpha",
			"default_device_fingerprint": "",
			"future":                     map[string]any{"k": float64(1)},
		}, projectPayloadOf(t, saved[0]), "只清默认设备，载荷里别的键原样留下")
		assert.Equal(t, []accountChanCall{{accountID: testUserID, version: 21}}, stub.recordedCalls(),
			"提交之后按最高版本广播一次")
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	})
}

// 项目仍在这次上报里：默认设备不动，既不取号也不广播。
func TestReportLocalPaths_GivenTheProjectIsStillInTheReport_ThenItsDefaultIsUntouched(t *testing.T) {
	convey.Convey("项目还在上报里", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil)
		// NextVersion / Save 刻意没有 EXPECT：一次默认设备清除都不该发生。

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		require.NoError(t, err)
		assert.Empty(t, stub.recordedCalls())
	})
}

// 路径为空的行等于「没配路径」：workspace_svc.deviceProjectPaths 与
// ProjectMachines 一律按 lp.Path != "" 判「配好了」，上报组因此把空路径算作这次
// 没报这个项目。
func TestReportLocalPaths_GivenAnEntryWithAnEmptyPath_ThenTheProjectCountsAsMissing(t *testing.T) {
	convey.Convey("空路径 = 这次没报这个项目", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(21), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: ""}}})

		require.NoError(t, err)
		require.Len(t, saved, 1)
		assert.Equal(t, "", projectPayloadOf(t, saved[0])["default_device_fingerprint"])
	})
}

// 别的项目的默认设备是另一台机器：一行都不碰。
func TestReportLocalPaths_GivenTheMissingProjectsDefaultIsAnotherDevice_ThenItIsUntouched(t *testing.T) {
	convey.Convey("默认设备是另一台机器", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"fp-9"}`)}, nil)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID})

		require.NoError(t, err)
		assert.Empty(t, stub.recordedCalls())
	})
}

// 混合：只清那个「默认是这台机器、这次没报」的项目，别的项目原样。
func TestReportLocalPaths_GivenMixedProjects_ThenOnlyTheMissingDefaultOfThisDeviceChanges(t *testing.T) {
	convey.Convey("混着几个项目时只清该清的那一个", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{
				projectRow(11, "cleared", `{"name":"cleared","default_device_fingerprint":"`+pushingFingerprint+`"}`),
				projectRow(12, "reported", `{"name":"reported","default_device_fingerprint":"`+pushingFingerprint+`"}`),
				projectRow(13, "other-device", `{"name":"other","default_device_fingerprint":"fp-9"}`),
				projectRow(14, "no-default", `{"name":"plain"}`),
			}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(31), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{
				{ProjectSyncID: "reported", Path: "/Users/me/reported"},
				{ProjectSyncID: "other-device", Path: "/Users/me/other"},
			}})

		require.NoError(t, err)
		require.Len(t, saved, 1)
		assert.Equal(t, "cleared", saved[0].SyncID)
		assert.Equal(t, []accountChanCall{{accountID: testUserID, version: 31}}, stub.recordedCalls())
	})
}

// 已删除的项目即便载荷里还写着这台机器，也不再被改写（墓碑不能像这样被复活）。
func TestReportLocalPaths_GivenADeletedProject_ThenItIsUntouched(t *testing.T) {
	convey.Convey("墓碑项目不碰", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		deleted := projectRow(11, "p1", `{"default_device_fingerprint":"`+pushingFingerprint+`"}`)
		deleted.DeletedAt = testNow
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{deleted}, nil)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID})

		require.NoError(t, err)
		assert.Empty(t, stub.recordedCalls())
	})
}

// 空上报是合法的：清单清空，同时把默认是这台机器的项目清掉。
func TestReportLocalPaths_GivenAnEmptyReport_ThenTheListsIsClearedAndDefaultsFollow(t *testing.T) {
	convey.Convey("空上报也清默认设备", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Len(0)).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(21), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID})

		require.NoError(t, err)
		require.Len(t, saved, 1)
		assert.Equal(t, []accountChanCall{{accountID: testUserID, version: 21}}, stub.recordedCalls())
	})
}

// 设备行查不到：路径照常替换，不清任何默认设备（没有指纹就指代不了具体机器）。
func TestReportLocalPaths_GivenAnUnknownDevice_ThenOnlyThePathsAreReplaced(t *testing.T) {
	convey.Convey("查不到设备行时不清默认设备", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		m.missingDevices[testDeviceID] = true
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID,
			gomock.Len(1)).Return(nil)
		// ListByKinds / NextVersion / Save 刻意没有 EXPECT。

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		require.NoError(t, err)
		assert.Empty(t, stub.recordedCalls())
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events(),
			"路径替换照旧，只是没人可清")
	})
}

// 设备行的指纹是空串：同上，一查都不用查项目。
func TestReportLocalPaths_GivenAnEmptyDeviceFingerprint_ThenOnlyThePathsAreReplaced(t *testing.T) {
	convey.Convey("设备指纹为空时不清默认设备", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		m.deviceFingerprints[testDeviceID] = ""
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		require.NoError(t, err)
		assert.Empty(t, stub.recordedCalls())
	})
}

// 查设备行失败：原样上抛，一行都不写（事务都没开）。
func TestReportLocalPaths_GivenTheDeviceLookupFails_ThenNothingIsWritten(t *testing.T) {
	convey.Convey("设备行查不出来就什么都不写", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		lookupErr := errors.New("devices: connection refused")
		m.deviceErrors[testDeviceID] = lookupErr
		// ReplaceSnapshot / ListByKinds / LockAccountSeq 刻意没有 EXPECT。

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		assert.ErrorIs(t, err, lookupErr)
		assert.Empty(t, txLog.Events())
		assert.Empty(t, stub.recordedCalls())
	})
}

// 路径替换失败：整段回滚，不清默认设备、不广播。
func TestReportLocalPaths_GivenThePathReplaceFails_ThenNothingIsCleared(t *testing.T) {
	convey.Convey("路径替换失败就整段回滚", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(
			errors.New("device_local_paths: deadlock"))

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		assert.Error(t, err)
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
		assert.Empty(t, stub.recordedCalls())
	})
}

// 读项目失败：路径更新跟着回滚（两者全有或全无），不广播。
func TestReportLocalPaths_GivenTheProjectReadFails_ThenThePathUpdateRollsBack(t *testing.T) {
	convey.Convey("读项目失败时路径更新也回滚", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(nil, errors.New("sync_objects: timeout"))

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p1", Path: "/Users/me/p1"}}})

		assert.Error(t, err)
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
		assert.Empty(t, stub.recordedCalls())
	})
}

// 清除默认设备落库失败：路径更新跟着回滚，不广播。
func TestReportLocalPaths_GivenClearingFails_ThenThePathUpdateRollsBack(t *testing.T) {
	convey.Convey("清默认设备写失败时整段回滚", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(21), nil)
		m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(errors.New("sync_objects: deadlock"))

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p2", Path: "/Users/me/p2"}}})

		assert.Error(t, err)
		assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txLog.Events())
		assert.Empty(t, stub.recordedCalls())
	})
}

// 同一份上报再来一次：默认设备已经清空，第二次既不取号也不广播（路径清单照旧整份替换）。
func TestReportLocalPaths_GivenTheSameReportTwice_ThenTheSecondWritesNoDefaultAndDoesNotBroadcast(t *testing.T) {
	convey.Convey("重复上报不再写默认设备、不再广播", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		expectAccountSeqLock(m)
		expectAccountSeqLock(m)
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).Return(nil).Times(2)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil)
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).Return(
			[]*sync_entity.SyncObject{projectRow(11, "p1",
				`{"default_device_fingerprint":""}`)}, nil)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(21), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved)
		in := LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p2", Path: "/Users/me/p2"}}}

		require.NoError(t, svc.ReportLocalPaths(ctx, in))
		require.NoError(t, svc.ReportLocalPaths(ctx, in))

		assert.Len(t, saved, 1, "第二次没有要写的默认设备")
		assert.Equal(t, []accountChanCall{{accountID: testUserID, version: 21}}, stub.recordedCalls(),
			"只有第一次推进了版本")
	})
}

// 加锁次序与 Push、控制台写、PurgeDeviceSyncObjects 同向：先锁账号序列那一行，再碰
// 路径行与 sync_objects 行，广播留在提交之后。
func TestReportLocalPaths_ThenLocksTheAccountSequenceBeforePathAndProjectRows(t *testing.T) {
	convey.Convey("先锁账号序列，再写路径与项目", t, func() {
		ctx, txLog, m, svc := setupSyncTxTest(t)
		stub := registerOrgWriteBroadcast(t)
		var steps []string
		record := func(ctx context.Context, step string) {
			steps = append(steps, fmt.Sprintf("%s inTx=%t %v", step, hubtest.InTransaction(ctx), txLog.Events()))
		}
		m.state.EXPECT().LockAccountSeq(gomock.Any(), testUserID).DoAndReturn(
			func(ctx context.Context, _ int64) error {
				record(ctx, "LockAccountSeq")
				return nil
			})
		m.localPath.EXPECT().ReplaceSnapshot(gomock.Any(), testUserID, testDeviceID, gomock.Any()).DoAndReturn(
			func(ctx context.Context, _, _ int64, _ []*sync_entity.DeviceLocalPath) error {
				record(ctx, "ReplaceSnapshot")
				return nil
			})
		m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindProject}).DoAndReturn(
			func(ctx context.Context, _ int64, _ []string) ([]*sync_entity.SyncObject, error) {
				record(ctx, "ListByKinds")
				return []*sync_entity.SyncObject{projectRow(11, "p1",
					`{"default_device_fingerprint":"`+pushingFingerprint+`"}`)}, nil
			})
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).DoAndReturn(
			func(ctx context.Context, _, _ int64) (int64, error) {
				record(ctx, "NextVersion")
				return 21, nil
			})
		m.object.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
			func(ctx context.Context, _ *sync_entity.SyncObject) error {
				record(ctx, "Save")
				return nil
			})
		stub.onBroadcast = func() { steps = append(steps, fmt.Sprintf("Broadcast %v", txLog.Events())) }

		err := svc.ReportLocalPaths(ctx, LocalPathsInput{UserID: testUserID, DeviceID: testDeviceID,
			Items: []LocalPathItem{{ProjectSyncID: "p2", Path: "/Users/me/p2"}}})

		require.NoError(t, err)
		assert.Equal(t, []string{
			"LockAccountSeq inTx=true [BEGIN]",
			"ReplaceSnapshot inTx=true [BEGIN]",
			"ListByKinds inTx=true [BEGIN]",
			"NextVersion inTx=true [BEGIN]",
			"Save inTx=true [BEGIN]",
			"Broadcast [BEGIN COMMIT]",
		}, steps)
	})
}
