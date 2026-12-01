package agent_session_svc

import (
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
)

func removedLookupRow(machineFingerprint string) *agent_session_entity.SessionSummary {
	return &agent_session_entity.SessionSummary{
		ConversationID:     "conv-42",
		PeerFingerprint:    "fp-browser",
		MachineFingerprint: machineFingerprint,
	}
}

func TestSessionIndex_ConversationLookup_SaysWhetherTheDeviceWasRemoved(t *testing.T) {
	active := &device_entity.Device{
		UserID: 7, Fingerprint: "fp-active", Name: "build-box", Status: consts.ACTIVE,
	}
	removedWithDisplayName := &device_entity.Device{
		UserID: 7, Fingerprint: "fp-removed", Name: "old-host", DisplayName: "  办公室那台  ",
		Status: consts.DELETE,
	}
	removedWithReportedName := &device_entity.Device{
		UserID: 7, Fingerprint: "fp-removed", Name: "  build-box  ", Status: consts.DELETE,
	}
	removedWithoutName := &device_entity.Device{
		UserID: 7, Fingerprint: "fp-removed", Status: consts.DELETE,
	}

	cases := []struct {
		name   string
		row    *agent_session_entity.SessionSummary
		device *device_entity.Device
		want   *SavedSessionRemovedDeviceView
	}{
		{
			name: "在用设备不算移除", row: removedLookupRow("fp-active"), device: active,
		},
		{
			name: "已移除：用户备注名优先，去掉首尾空白",
			row:  removedLookupRow("fp-removed"), device: removedWithDisplayName,
			want: &SavedSessionRemovedDeviceView{Name: "办公室那台"},
		},
		{
			name: "已移除：没有备注名时用设备自报名",
			row:  removedLookupRow("fp-removed"), device: removedWithReportedName,
			want: &SavedSessionRemovedDeviceView{Name: "build-box"},
		},
		{
			name: "已移除：两个名字都没有时是空串，不是指纹缩写",
			row:  removedLookupRow("fp-removed"), device: removedWithoutName,
			want: &SavedSessionRemovedDeviceView{Name: ""},
		},
		{
			name: "设备行已经不存在也算移除，名字为空",
			row:  removedLookupRow("fp-gone"), device: nil,
			want: &SavedSessionRemovedDeviceView{Name: ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, mSummary, _, _, svc := setupMirrorReadTest(t)
			devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
			device_repo.RegisterDevice(devices)
			t.Cleanup(func() { device_repo.RegisterDevice(device_repo.NewDevice()) })

			mSummary.EXPECT().ListSummariesPage(ctx, agent_session_repo.SummaryPageQuery{
				SummaryQuery: agent_session_repo.SummaryQuery{
					UserID: 7, ConversationID: "conv-42",
				},
			}).Return([]*agent_session_entity.SessionSummary{tc.row}, nil)
			devices.EXPECT().
				FindByFingerprint(ctx, int64(7), tc.row.MachineFingerprint).
				Return(tc.device, nil)

			page, err := svc.SessionIndex(ctx, SessionIndexQuery{
				UserID: 7, ConversationID: "conv-42",
			})
			require.NoError(t, err)
			require.Len(t, page.Items, 1)
			assert.Equal(t, tc.want, page.Items[0].RemovedDevice)
		})
	}
}

func TestSessionIndex_ConversationLookup_EmptyFingerprintNeverAsksForADevice(t *testing.T) {
	ctx, mSummary, _, _, svc := setupMirrorReadTest(t)
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	device_repo.RegisterDevice(devices)
	t.Cleanup(func() { device_repo.RegisterDevice(device_repo.NewDevice()) })

	mSummary.EXPECT().ListSummariesPage(ctx, gomock.Any()).
		Return([]*agent_session_entity.SessionSummary{removedLookupRow("")}, nil)

	page, err := svc.SessionIndex(ctx, SessionIndexQuery{
		UserID: 7, ConversationID: "conv-42",
	})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Nil(t, page.Items[0].RemovedDevice)
}

func TestSessionIndex_ConversationLookup_DeviceReadFailureFailsTheRequest(t *testing.T) {
	ctx, mSummary, _, _, svc := setupMirrorReadTest(t)
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	device_repo.RegisterDevice(devices)
	t.Cleanup(func() { device_repo.RegisterDevice(device_repo.NewDevice()) })

	boom := errors.New("devices unavailable")
	mSummary.EXPECT().ListSummariesPage(ctx, gomock.Any()).
		Return([]*agent_session_entity.SessionSummary{removedLookupRow("fp-removed")}, nil)
	devices.EXPECT().FindByFingerprint(ctx, int64(7), "fp-removed").Return(nil, boom)

	page, err := svc.SessionIndex(ctx, SessionIndexQuery{
		UserID: 7, ConversationID: "conv-42",
	})
	require.ErrorIs(t, err, boom)
	assert.Empty(t, page.Items, "读失败不能看起来像「已移除」或「没移除」")
}

func TestSessionIndex_ListAndScopeReadsNeverLookUpDevices(t *testing.T) {
	t.Run("时间轴", func(t *testing.T) {
		ctx, mSummary, _, _, svc := setupMirrorReadTest(t)
		devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
		device_repo.RegisterDevice(devices)
		t.Cleanup(func() { device_repo.RegisterDevice(device_repo.NewDevice()) })

		mSummary.EXPECT().CountSummaries(ctx, gomock.Any()).Return(int64(1), nil)
		mSummary.EXPECT().ListSummariesPage(ctx, gomock.Any()).
			Return([]*agent_session_entity.SessionSummary{removedLookupRow("fp-removed")}, nil)

		page, err := svc.SessionIndex(ctx, SessionIndexQuery{UserID: 7, Axis: AxisTime})
		require.NoError(t, err)
		require.Len(t, page.Groups, 1)
		assert.Nil(t, page.Groups[0].Items[0].RemovedDevice)
	})
	t.Run("一组", func(t *testing.T) {
		ctx, mSummary, _, _, svc := setupMirrorReadTest(t)
		devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
		device_repo.RegisterDevice(devices)
		t.Cleanup(func() { device_repo.RegisterDevice(device_repo.NewDevice()) })

		mSummary.EXPECT().CountSummaries(ctx, gomock.Any()).Return(int64(1), nil)
		mSummary.EXPECT().ListSummariesPage(ctx, gomock.Any()).
			Return([]*agent_session_entity.SessionSummary{removedLookupRow("fp-removed")}, nil)

		page, err := svc.SessionIndex(ctx, SessionIndexQuery{
			UserID: 7, Axis: AxisMachine, Scope: "machine:fp-removed",
		})
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		assert.Nil(t, page.Items[0].RemovedDevice)
	})
}
