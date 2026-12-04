package engine_svc

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

// ── 设备顺序与标签（规格 2026-11-25「设备页」：控制台没有「这台电脑」与本机优先开关，设备
// 顺序即账号顺序）──────────────────────────────────────────────────────────────────
//
// 一台设备的账号级偏好是一行 device_pref：AgentredFingerprint 装设备指纹（自然键），正文是
// {labels, sort_order}。参与派发的只有存活的桌面端与 agentred；整份顺序交给共享规则
// dispatch.OrderDevices：位次相同时按指纹，没有偏好行的按指纹排在有偏好的那些之后。

func prefDevices(t *testing.T) {
	t.Helper()
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	device_repo.RegisterDevice(devices)
	devices.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
		{ID: 1, UserID: 7, Name: "mac", Kind: device_entity.KindDesktop, Fingerprint: "fp-mac", Status: consts.ACTIVE},
		{ID: 2, UserID: 7, Name: "box", Kind: device_entity.KindAgentred, Fingerprint: "fp-box", Status: consts.ACTIVE},
		{ID: 3, UserID: 7, Name: "cli", Kind: device_entity.KindCLI, Fingerprint: "fp-cli", Status: consts.ACTIVE},
		{ID: 4, UserID: 7, Name: "gone", Kind: device_entity.KindAgentred, Fingerprint: "fp-gone", Status: consts.DELETE},
		{ID: 5, UserID: 7, Name: "gpu", Kind: device_entity.KindAgentred, Fingerprint: "fp-gpu", Status: consts.ACTIVE},
	}, nil).AnyTimes()
}

func prefRow(id int64, fp, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{ID: id, UserID: 7, Kind: syncwire.KindDevicePref, SyncID: "pref-" + fp,
		AgentredFingerprint: fp, Payload: payload}
}

func expectPrefs(objects *mock_sync_repo.MockSyncObjectRepo, rows ...*sync_entity.SyncObject) {
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindDevicePref}).Return(rows, nil).AnyTimes()
}

func fingerprintsOf(views []DevicePrefView) []string {
	var out []string
	for _, v := range views {
		out = append(out, v.Fingerprint)
	}
	return out
}

func TestListDevicePrefs_ThenAccountOrderFirstThenTheRestByFingerprintAndOnlyDispatchDevices(t *testing.T) {
	prefDevices(t)
	objects, _ := providerMocks(t)
	expectPrefs(objects,
		prefRow(20, "fp-gpu", `{"labels":["gpu","fast"],"sort_order":0}`),
		prefRow(21, "fp-box", `{"labels":[],"sort_order":1}`),
		prefRow(22, "fp-cli", `{"labels":["x"],"sort_order":2}`),
	)

	got, err := NewProfiles().ListDevicePrefs(context.Background(), 7)

	require.NoError(t, err)
	assert.Equal(t, []DevicePrefView{
		{DeviceID: 5, Fingerprint: "fp-gpu", Name: "gpu", Kind: device_entity.KindAgentred, Labels: []string{"gpu", "fast"}},
		{DeviceID: 2, Fingerprint: "fp-box", Name: "box", Kind: device_entity.KindAgentred, Labels: []string{}},
		{DeviceID: 1, Fingerprint: "fp-mac", Name: "mac", Kind: device_entity.KindDesktop, Labels: []string{}},
	}, got, "cli 与已撤销的设备不在设备顺序里；没有偏好的桌面端排在后面")
}

// 拖动之后浏览器交出完整的新顺序：位次变了的偏好行改写 sort_order（其余键原样），没有偏好行
// 的设备新建一行；位次没变的不写（多写一行就让每一端白拉一次）。
func TestReorderDevices_ThenOnlyMovedOrMissingRowsAreWrittenAndUnknownKeysSurvive(t *testing.T) {
	prefDevices(t)
	ctx, trace, objects, w := setupProfileWrite(t)
	expectPrefs(objects,
		prefRow(20, "fp-gpu", `{"labels":["gpu"],"sort_order":0,"future_key":1}`),
		prefRow(21, "fp-box", `{"labels":[],"sort_order":1}`),
	)

	got, err := NewProfiles().ReorderDevices(ctx, 7, []string{"fp-mac", "fp-box", "fp-gpu"})

	require.NoError(t, err)
	assert.Equal(t, []string{"fp-mac", "fp-box", "fp-gpu"}, fingerprintsOf(got))
	require.Len(t, w.saved, 2, "fp-box 的位次没变，不写")
	mac := w.saved[0]
	assert.Equal(t, syncwire.KindDevicePref, mac.Kind)
	assert.Equal(t, "fp-mac", mac.AgentredFingerprint)
	assert.NotEmpty(t, mac.SyncID)
	assert.JSONEq(t, `{"labels":[],"sort_order":0}`, mac.Payload)
	gpu := w.byID("pref-fp-gpu")
	require.NotNil(t, gpu)
	assert.JSONEq(t, `{"labels":["gpu"],"sort_order":2,"future_key":1}`, gpu.Payload)
	assert.Contains(t, trace.recorded(), "Broadcast inTx=false [BEGIN COMMIT]", "提交之后广播")
}

// 只交了一部分设备时，没提到的按原来的相对次序接在后面；重复的、不参与派发的（cli、已撤销、
// 别的账号的）指纹当场拒，一行都不写。
func TestReorderDevices_GivenPartialOrBadOrders(t *testing.T) {
	t.Run("partial", func(t *testing.T) {
		prefDevices(t)
		ctx, _, objects, _ := setupProfileWrite(t)
		expectPrefs(objects)
		got, err := NewProfiles().ReorderDevices(ctx, 7, []string{"fp-gpu"})
		require.NoError(t, err)
		assert.Equal(t, []string{"fp-gpu", "fp-box", "fp-mac"}, fingerprintsOf(got),
			"没提到的两台都没位次，按共享顺序的指纹排在后面")
	})
	for name, order := range map[string][]string{
		"重复":   {"fp-box", "fp-box"},
		"cli":  {"fp-cli", "fp-box"},
		"已撤销":  {"fp-gone"},
		"不认识的": {"fp-nobody"},
	} {
		t.Run(name, func(t *testing.T) {
			prefDevices(t)
			ctx, _, objects, w := setupProfileWrite(t)
			expectPrefs(objects)
			_, err := NewProfiles().ReorderDevices(ctx, 7, order)
			assert.Equal(t, code.InvalidParameter, engineErrorCode(t, err))
			assert.Empty(t, w.saved)
		})
	}
}

// 标签整组替换（去掉首尾空白、空串与重复）；已有偏好行只改 labels、位次不动；没有偏好行的
// 设备新建一行，位次就是它此刻在设备顺序里的位置。
func TestSetDeviceLabels(t *testing.T) {
	t.Run("existing row keeps its position", func(t *testing.T) {
		prefDevices(t)
		ctx, _, objects, w := setupProfileWrite(t)
		expectPrefs(objects, prefRow(21, "fp-box", `{"labels":["old"],"sort_order":0,"future_key":1}`))
		got, err := NewProfiles().SetDeviceLabels(ctx, 7, "fp-box", []string{" gpu ", "", "gpu", "lab"})
		require.NoError(t, err)
		require.Len(t, w.saved, 1)
		assert.JSONEq(t, `{"labels":["gpu","lab"],"sort_order":0,"future_key":1}`, w.saved[0].Payload)
		assert.Equal(t, []string{"gpu", "lab"}, got[0].Labels)
	})
	t.Run("missing row is created at the device's current position", func(t *testing.T) {
		prefDevices(t)
		ctx, _, objects, w := setupProfileWrite(t)
		expectPrefs(objects, prefRow(21, "fp-box", `{"labels":[],"sort_order":0}`))
		_, err := NewProfiles().SetDeviceLabels(ctx, 7, "fp-gpu", []string{"gpu"})
		require.NoError(t, err)
		require.Len(t, w.saved, 1)
		assert.Equal(t, "fp-gpu", w.saved[0].AgentredFingerprint)
		assert.JSONEq(t, `{"labels":["gpu"],"sort_order":1}`, w.saved[0].Payload, "fp-box 有位次在前；它与 fp-mac 都没位次，按指纹它先")
	})
	t.Run("not a dispatch device", func(t *testing.T) {
		prefDevices(t)
		ctx, _, objects, w := setupProfileWrite(t)
		expectPrefs(objects)
		_, err := NewProfiles().SetDeviceLabels(ctx, 7, "fp-cli", []string{"x"})
		assert.Equal(t, code.InvalidParameter, engineErrorCode(t, err))
		assert.Empty(t, w.saved)
	})
}

// 设备顺序与共享派发函数同一份规则：位次相同的按指纹，没有位次的排在最后、彼此也按指纹
// （不再按行 id 或创建顺序）。
func TestDevicePrefOrdered_ThenMatchesTheSharedDispatchOrder(t *testing.T) {
	devices := []*device_entity.Device{
		{ID: 1, Fingerprint: "fp-b"},
		{ID: 2, Fingerprint: "fp-a"},
		{ID: 3, Fingerprint: "fp-n"},
		{ID: 4, Fingerprint: "fp-m"},
	}
	st := &devicePrefState{
		devices: devices,
		prefs: map[string]*sync_entity.SyncObject{
			"fp-b": prefRow(10, "fp-b", `{"sort_order":0}`),
			"fp-a": prefRow(11, "fp-a", `{"sort_order":0}`),
		},
	}

	var got []string
	for _, d := range st.ordered() {
		got = append(got, d.Fingerprint)
	}
	want := dispatch.OrderDevices(
		[]string{"fp-b", "fp-a", "fp-n", "fp-m"},
		[]dispatch.DevicePlace{{Fingerprint: "fp-b", SortOrder: 0}, {Fingerprint: "fp-a", SortOrder: 0}},
		"",
	)
	assert.Equal(t, want, got)
	assert.Equal(t, []string{"fp-a", "fp-b", "fp-m", "fp-n"}, got,
		"同序按指纹；没有位次的按指纹接在后面")
}
