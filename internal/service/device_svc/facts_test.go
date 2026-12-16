package device_svc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

const factsNow = int64(1700000005000)

func setupFactsTest(t *testing.T) (*mock_device_repo.MockDeviceRepo, *mock_device_facts_repo.MockDeviceFactsRepo, *factsSvc) {
	t.Helper()
	ctrl := gomock.NewController(t)
	mD := mock_device_repo.NewMockDeviceRepo(ctrl)
	mF := mock_device_facts_repo.NewMockDeviceFactsRepo(ctrl)
	device_repo.RegisterDevice(mD)
	device_facts_repo.RegisterDeviceFacts(mF)
	return mD, mF, newFactsSvc(func() int64 { return factsNow })
}

func sampleReport() *syncwire.DeviceFactsReport {
	return &syncwire.DeviceFactsReport{
		CollectedAt: 1700000000000,
		Runtimes:    []syncwire.RuntimeFact{{Runtime: "claudecode", Found: true, Version: "2.1.3", NativeLogin: syncwire.NativeLoginLoggedIn}},
		LocalPaths:  []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work/p1"}},
	}
}

func storedFacts(t *testing.T, userID, deviceID, reportedAt int64) *device_facts_entity.DeviceFacts {
	t.Helper()
	row, err := device_facts_entity.New(userID, deviceID, sampleReport(), reportedAt)
	require.NoError(t, err)
	return row
}

func requireHTTPError(t *testing.T, err error, status, bizCode int) {
	t.Helper()
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, status, he.Status)
	assert.Equal(t, bizCode, he.Code)
}

// ---- Report ----

// Given 一台桌面端或 agentred 用自己的凭据上报，When 收下，Then 按调用方设备整份落库，
// 收到时刻取 server 自己的时钟（不是设备自报的探测时刻）。
func TestFactsReport_GivenASessionRunningDevice_ThenTheWholeReportIsStoredUnderThatDevice(t *testing.T) {
	for _, kind := range []string{device_entity.KindDesktop, device_entity.KindAgentred} {
		t.Run(kind, func(t *testing.T) {
			_, mF, svc := setupFactsTest(t)
			mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, nil)
			mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, f *device_facts_entity.DeviceFacts) error {
					assert.Equal(t, int64(7), f.UserID)
					assert.Equal(t, int64(42), f.DeviceID)
					assert.Equal(t, factsNow, f.ReportedAt)
					got, err := f.DecodeReport()
					require.NoError(t, err)
					assert.Equal(t, sampleReport(), got)
					return nil
				})

			err := svc.Report(context.Background(), ReportFactsInput{
				UserID: 7, DeviceID: 42, Kind: kind, Report: sampleReport(),
			})
			assert.NoError(t, err)
		})
	}
}

// cli 设备、个人 token、网页对端与浏览器会话都不跑会话，没有「这台设备的情况」可报：
// 一律 403，库一次都不碰。
func TestFactsReport_GivenACallerThatIsNotASessionRunningDevice_ThenForbiddenWithoutTouchingTheStore(t *testing.T) {
	cases := map[string]ReportFactsInput{
		"cli device":      {UserID: 7, DeviceID: 42, Kind: device_entity.KindCLI},
		"personal token":  {UserID: 7, Kind: KindPersonalToken},
		"web peer":        {UserID: 7, DeviceID: 42, Kind: device_entity.KindWeb},
		"browser session": {UserID: 7},
		"no account":      {DeviceID: 42, Kind: device_entity.KindDesktop},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			_, _, svc := setupFactsTest(t)
			in.Report = sampleReport()
			requireHTTPError(t, svc.Report(context.Background(), in), http.StatusForbidden, code.Forbidden)
		})
	}
}

func TestFactsReport_GivenAMalformedReport_ThenInvalidParameterWithoutTouchingTheStore(t *testing.T) {
	_, _, svc := setupFactsTest(t)
	report := sampleReport()
	report.Runtimes[0].NativeLogin = "maybe"

	err := svc.Report(context.Background(), ReportFactsInput{UserID: 7, DeviceID: 42, Kind: device_entity.KindDesktop, Report: report})
	requireHTTPError(t, err, http.StatusBadRequest, code.InvalidParameter)
}

func TestFactsReport_GivenAReportOverTheWholeReportLimit_ThenRequestEntityTooLarge(t *testing.T) {
	_, _, svc := setupFactsTest(t)
	report := sampleReport()
	ids := make([]string, device_facts_entity.MaxPackIDs)
	for i := range ids {
		ids[i] = strings.Repeat("k", device_facts_entity.MaxPackIDBytes)
	}
	for i := 0; i < 16; i++ {
		report.SkillPacks = append(report.SkillPacks, syncwire.RuntimeSkillPacks{Runtime: "claudecode", PackIDs: ids})
	}

	err := svc.Report(context.Background(), ReportFactsInput{UserID: 7, DeviceID: 42, Kind: device_entity.KindDesktop, Report: report})
	requireHTTPError(t, err, http.StatusRequestEntityTooLarge, code.InvalidParameter)
}

func TestFactsReport_GivenTheStoreFails_ThenServerError(t *testing.T) {
	_, mF, svc := setupFactsTest(t)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
	mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(errors.New("db down"))
	signals := recordExchangeSignals(t)

	err := svc.Report(context.Background(), ReportFactsInput{UserID: 7, DeviceID: 42, Kind: device_entity.KindDesktop, Report: sampleReport()})
	requireHTTPError(t, err, http.StatusInternalServerError, code.ServerError)
	assert.Empty(t, signals.ofType(accountchan_svc.FrameTypeDevicePresence))
}

type failingAccountChan struct {
	calls int
	err   error
}

func (f *failingAccountChan) Broadcast(context.Context, int64, accountchan_svc.Frame) error {
	f.calls++
	return f.err
}

func (f *failingAccountChan) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, accountchan_svc.ErrChannelUnconfigured
}

// 设备首次上报或内容有实质变化时，向该账号发一条 device_presence 通知前端重读。
func TestFactsReport_GivenChangedContent_ThenSignalsDevicePresence(t *testing.T) {
	t.Run("first report", func(t *testing.T) {
		_, mF, svc := setupFactsTest(t)
		mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, nil)
		mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
		signals := recordExchangeSignals(t)

		err := svc.Report(context.Background(), ReportFactsInput{
			UserID: 7, DeviceID: 42, Kind: device_entity.KindAgentred, Report: sampleReport(),
		})
		require.NoError(t, err)
		assert.Equal(t, []heardFrame{
			{accountID: 7, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeDevicePresence}},
		}, signals.ofType(accountchan_svc.FrameTypeDevicePresence))
	})

	t.Run("plugin state changed", func(t *testing.T) {
		_, mF, svc := setupFactsTest(t)
		prevReport := sampleReport()
		prevReport.Plugins = []syncwire.DevicePlugin{
			{SyncID: "plg-1", Key: "demo", State: syncwire.PluginStateNeedsConfig, MissingConfig: []string{"API_KEY"}},
		}
		prevRow, err := device_facts_entity.New(7, 42, prevReport, 1700000001000)
		require.NoError(t, err)

		nextReport := sampleReport()
		nextReport.CollectedAt = 1700000002000
		nextReport.Plugins = []syncwire.DevicePlugin{
			{
				SyncID:     "plg-1",
				Key:        "demo",
				State:      syncwire.PluginStateReady,
				SecretsSet: []string{"API_KEY"},
				Tools:      []syncwire.DevicePluginTool{{Name: "ping"}},
			},
		}
		mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(prevRow, nil)
		mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
		signals := recordExchangeSignals(t)

		err = svc.Report(context.Background(), ReportFactsInput{
			UserID: 7, DeviceID: 42, Kind: device_entity.KindAgentred, Report: nextReport,
		})
		require.NoError(t, err)
		assert.Equal(t, []heardFrame{
			{accountID: 7, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeDevicePresence}},
		}, signals.ofType(accountchan_svc.FrameTypeDevicePresence))
	})
}

// 仅 collected_at / reported_at 变化、上报内容完全相同时不得发信号，避免定时上报引发无谓刷新。
func TestFactsReport_GivenUnchangedContent_ThenDoesNotSignal(t *testing.T) {
	_, mF, svc := setupFactsTest(t)
	prevRow := storedFacts(t, 7, 42, 1700000001000)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(prevRow, nil)
	mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
	signals := recordExchangeSignals(t)

	nextReport := sampleReport()
	nextReport.CollectedAt = 1700000099000
	err := svc.Report(context.Background(), ReportFactsInput{
		UserID: 7, DeviceID: 42, Kind: device_entity.KindAgentred, Report: nextReport,
	})
	require.NoError(t, err)
	assert.Empty(t, signals.ofType(accountchan_svc.FrameTypeDevicePresence))
}

// 广播失败只记日志、不影响已落库的上报。
func TestFactsReport_GivenSignalPublishFails_ThenReportStillSucceeds(t *testing.T) {
	_, mF, svc := setupFactsTest(t)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, nil)
	mF.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)

	failing := &failingAccountChan{err: errors.New("redis down")}
	accountchan_svc.SetDefault(failing)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })

	err := svc.Report(context.Background(), ReportFactsInput{
		UserID: 7, DeviceID: 42, Kind: device_entity.KindAgentred, Report: sampleReport(),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, failing.calls)
}

// ---- List ----

// Given 账号下一台上报过的桌面、一台没上报过的 agentred 与一台 cli 设备，When 列出，
// Then 两台会跑会话的设备都在（没上报过的那台 reported=false），cli 不在；离线与否不影响
// ——最后一份上报与它的收到时刻照样交出去。另一台已撤销设备遗留的上报行不出现。
func TestFactsList_GivenTheAccountsDevices_ThenEverySessionRunningDeviceAppearsWithItsLastReport(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
		{ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-desk", Name: "mac", DisplayName: "办公室", Status: consts.ACTIVE},
		{ID: 43, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "sha256:abcdef0123", Status: consts.ACTIVE},
		{ID: 44, UserID: 7, Kind: device_entity.KindCLI, Fingerprint: "fp-cli", Status: consts.ACTIVE},
	}, nil)
	mF.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_facts_entity.DeviceFacts{
		storedFacts(t, 7, 42, 1700000001000),
		storedFacts(t, 7, 99, 1700000002000), // 已撤销设备遗留的行
	}, nil)

	got, err := svc.List(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, got.Devices, 2)

	desk := got.Devices[0]
	assert.Equal(t, int64(42), desk.DeviceID)
	assert.Equal(t, "fp-desk", desk.Fingerprint)
	assert.Equal(t, "办公室", desk.Name, "名字按账号级备注名优先，与设备列表同一口径")
	assert.Equal(t, device_entity.KindDesktop, desk.Kind)
	assert.True(t, desk.Reported)
	assert.Equal(t, int64(1700000001000), desk.ReportedAt)
	assert.Equal(t, sampleReport(), desk.Report)

	daemon := got.Devices[1]
	assert.Equal(t, int64(43), daemon.DeviceID)
	assert.Equal(t, "abcdef01", daemon.Name, "没有名字时回退到指纹缩写")
	assert.False(t, daemon.Reported)
	assert.Zero(t, daemon.ReportedAt)
	assert.Nil(t, daemon.Report)
}

// 账号下一台设备都没有时是一个空数组，不是 null：桌面端与控制台按数组遍历。
func TestFactsList_GivenNoDevices_ThenAnEmptyNonNilList(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return(nil, nil)
	mF.EXPECT().ListByUser(gomock.Any(), int64(7)).Return(nil, nil)

	got, err := svc.List(context.Background(), 7)
	require.NoError(t, err)
	assert.NotNil(t, got.Devices)
	assert.Empty(t, got.Devices)
}

// 落库那一格坏了只影响那一台：它按没上报过呈现，其余设备照常交出。
func TestFactsList_GivenACorruptRow_ThenOnlyThatDeviceReadsAsNotReported(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
		{ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-a", Status: consts.ACTIVE},
		{ID: 43, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-b", Status: consts.ACTIVE},
	}, nil)
	mF.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_facts_entity.DeviceFacts{
		{UserID: 7, DeviceID: 42, Report: "{broken", ReportedAt: 1},
		storedFacts(t, 7, 43, 2),
	}, nil)

	got, err := svc.List(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, got.Devices, 2)
	assert.False(t, got.Devices[0].Reported)
	assert.True(t, got.Devices[1].Reported)
}

func TestFactsList_GivenAStoreFailure_ThenServerError(t *testing.T) {
	t.Run("devices", func(t *testing.T) {
		mD, _, svc := setupFactsTest(t)
		mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return(nil, errors.New("db down"))
		_, err := svc.List(context.Background(), 7)
		requireHTTPError(t, err, http.StatusInternalServerError, code.DeviceListFailed)
	})
	t.Run("facts", func(t *testing.T) {
		mD, mF, svc := setupFactsTest(t)
		mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return(nil, nil)
		mF.EXPECT().ListByUser(gomock.Any(), int64(7)).Return(nil, errors.New("db down"))
		_, err := svc.List(context.Background(), 7)
		requireHTTPError(t, err, http.StatusInternalServerError, code.ServerError)
	})
}

// ---- Of ----

func TestFactsOf_GivenAnOwnedDeviceThatReported_ThenItsLastReportAndReceiveTime(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(&device_entity.Device{
		ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.ACTIVE,
	}, nil)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(storedFacts(t, 7, 42, 1700000001000), nil)

	got, err := svc.Of(context.Background(), 7, 42)
	require.NoError(t, err)
	assert.True(t, got.Reported)
	assert.Equal(t, int64(1700000001000), got.ReportedAt)
	assert.Equal(t, sampleReport(), got.Report)
}

func TestFactsOf_GivenAnOwnedDeviceThatNeverReported_ThenReportedIsFalse(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(&device_entity.Device{
		ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, nil)

	got, err := svc.Of(context.Background(), 7, 42)
	require.NoError(t, err)
	assert.False(t, got.Reported)
	assert.Nil(t, got.Report)
}

// 别人的设备、已撤销的设备、根本不存在的设备、cli 设备：同一个 404，不告诉调用方
// 「这台设备存在，只是不是你的」。
func TestFactsOf_GivenADeviceTheCallerCannotRead_ThenDeviceNotFound(t *testing.T) {
	cases := map[string]*device_entity.Device{
		"another account": {ID: 42, UserID: 8, Kind: device_entity.KindDesktop, Status: consts.ACTIVE},
		"revoked":         {ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.DELETE},
		"missing":         nil,
		"cli device":      {ID: 42, UserID: 7, Kind: device_entity.KindCLI, Status: consts.ACTIVE},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			mD, _, svc := setupFactsTest(t)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(d, nil)
			_, err := svc.Of(context.Background(), 7, 42)
			requireHTTPError(t, err, http.StatusNotFound, code.DeviceNotFound)
		})
	}
}

func TestFactsOf_GivenAStoreFailure_ThenServerError(t *testing.T) {
	mD, mF, svc := setupFactsTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(&device_entity.Device{
		ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
	}, nil)
	mF.EXPECT().FindByDevice(gomock.Any(), int64(42)).Return(nil, errors.New("db down"))

	_, err := svc.Of(context.Background(), 7, 42)
	requireHTTPError(t, err, http.StatusInternalServerError, code.ServerError)
}

// ---- Revoke ----

// 撤销一台设备时它最后一份上报跟着消失：同一指纹重新配对会复用同一行 devices，留着
// 旧上报就会让一台刚回来的机器顶着撤销前的情况出现。
func TestRevoke_DeletesTheDevicesLastFactsReport(t *testing.T) {
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	expectRevokedDeviceLookup(mD)
	mF := mock_device_facts_repo.NewMockDeviceFactsRepo(gomock.NewController(t))
	device_facts_repo.RegisterDeviceFacts(mF)
	mF.EXPECT().DeleteByDevice(gomock.Any(), int64(42)).Return(nil)

	require.NoError(t, svc.Revoke(ctx, 42))
}

// 删上报失败不回滚已经生效的撤销（与清本机路径清单同一失效方向：只记日志）。
func TestRevoke_FactsDeletionFailureDoesNotUndoTheRevoke(t *testing.T) {
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	expectRevokedDeviceLookup(mD)
	mF := mock_device_facts_repo.NewMockDeviceFactsRepo(gomock.NewController(t))
	device_facts_repo.RegisterDeviceFacts(mF)
	mF.EXPECT().DeleteByDevice(gomock.Any(), int64(42)).Return(errors.New("db down"))

	require.NoError(t, svc.Revoke(ctx, 42))
}
