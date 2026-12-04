package engine_svc

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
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
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// ── 每设备 CLI 路径（规格 2026-11-25「设置 › 设备」：仅此设备的覆盖，空 = 自动探测）────
//
// 一条 device_cli_path 是（运行时类型, 设备）上的一个可执行文件路径：ScopeSyncID 装运行时，
// AgentredFingerprint 装设备，正文只有 cli_path。「空 = 自动探测」就是没有这一行——与桌面端
// device_pref_svc.SetCLIPath 同一套：清空即落墓碑，从没配过又清空则什么都不写。

var cliPathKey = sync_repo.NaturalKey{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "claudecode", AgentredFingerprint: "fp-1"}

func expectDevice(t *testing.T, fingerprint string, status int) {
	t.Helper()
	expectDeviceOfKind(t, fingerprint, status, device_entity.KindAgentred)
}

func expectDeviceOfKind(t *testing.T, fingerprint string, status int, kind string) {
	t.Helper()
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	device_repo.RegisterDevice(devices)
	var d *device_entity.Device
	if status != 0 {
		d = &device_entity.Device{UserID: 7, Fingerprint: fingerprint, Status: status, Kind: kind}
	}
	devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), fingerprint).Return(d, nil)
}

func expectLiveCLIPath(objects *mock_sync_repo.MockSyncObjectRepo, row *sync_entity.SyncObject) {
	live := map[sync_repo.NaturalKey]*sync_entity.SyncObject{}
	if row != nil {
		live[cliPathKey] = row
	}
	objects.EXPECT().FindLiveByNaturalKeys(gomock.Any(), int64(7), []sync_repo.NaturalKey{cliPathKey}).Return(live, nil)
}

func storedCLIPath(payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{ID: 9, UserID: 7, Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-1",
		ScopeSyncID: "claudecode", AgentredFingerprint: "fp-1", Payload: payload}
}

func TestListDeviceCLIPaths_ThenReturnsEveryLiveOverrideWithItsPath(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{syncwire.KindDeviceCLIPath}).Return([]*sync_entity.SyncObject{
		storedCLIPath(`{"cli_path":"/usr/local/bin/claude"}`),
		{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "codex", AgentredFingerprint: "fp-2", Payload: `{"cli_path":"/opt/codex"}`},
		{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "codex", AgentredFingerprint: "fp-1", DeletedAt: 1, Payload: `{"cli_path":"/gone"}`},
		{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "piagent", AgentredFingerprint: "fp-1", Payload: `{not json`},
	}, nil)

	got, err := NewProfiles().ListDeviceCLIPaths(context.Background(), 7)

	require.NoError(t, err)
	assert.Equal(t, []DeviceCLIPathView{
		{Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: "/usr/local/bin/claude"},
		{Runtime: "codex", Fingerprint: "fp-2", CLIPath: "/opt/codex"},
	}, got)
}

// Given 这台设备上还没有这种运行时的覆盖 When 设一条路径 Then 新建一行 device_cli_path，自然键
// 在列上、正文只有 cli_path（去掉首尾空白），提交后广播。
func TestSetDeviceCLIPath_GivenNoOverrideYet_ThenCreatesTheNaturalKeyRow(t *testing.T) {
	expectDevice(t, "fp-1", consts.ACTIVE)
	ctx, trace, objects, w := setupProfileWrite(t)
	expectLiveCLIPath(objects, nil)

	got, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{
		UserID: 7, Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: "  /usr/local/bin/claude ",
	})

	require.NoError(t, err)
	assert.Equal(t, &DeviceCLIPathView{Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: "/usr/local/bin/claude"}, got)
	require.Len(t, w.saved, 1)
	row := w.saved[0]
	assert.Equal(t, syncwire.KindDeviceCLIPath, row.Kind)
	assert.Equal(t, "claudecode", row.ScopeSyncID)
	assert.Equal(t, "fp-1", row.AgentredFingerprint)
	assert.NotEmpty(t, row.SyncID)
	assert.JSONEq(t, `{"cli_path":"/usr/local/bin/claude"}`, row.Payload)
	assert.Equal(t, committedWriteTrace, trace.recorded())
}

// 已有覆盖：在原行上只改 cli_path，同一个 sync_id，存着的其它键原样保留。
func TestSetDeviceCLIPath_GivenAnExistingOverride_ThenRewritesOnlyThePath(t *testing.T) {
	expectDevice(t, "fp-1", consts.ACTIVE)
	ctx, _, objects, w := setupProfileWrite(t)
	expectLiveCLIPath(objects, storedCLIPath(`{"cli_path":"/old","future_key":1}`))

	_, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: "/new"})

	require.NoError(t, err)
	require.Len(t, w.saved, 1)
	assert.Equal(t, "cli-1", w.saved[0].SyncID)
	assert.JSONEq(t, `{"cli_path":"/new","future_key":1}`, w.saved[0].Payload)
	assert.False(t, w.saved[0].IsDeleted())
}

// 清空 = 回到自动探测 = 没有这一行：已有的覆盖落墓碑（随下行传到每一端）。
func TestSetDeviceCLIPath_GivenEmptyPathAndAnExistingOverride_ThenTombstonesIt(t *testing.T) {
	expectDevice(t, "fp-1", consts.ACTIVE)
	ctx, _, objects, w := setupProfileWrite(t)
	expectLiveCLIPath(objects, storedCLIPath(`{"cli_path":"/old"}`))

	got, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: "  "})

	require.NoError(t, err)
	assert.Equal(t, "", got.CLIPath)
	require.Len(t, w.saved, 1)
	assert.True(t, w.saved[0].IsDeleted())
}

// 从没配过又清空：什么都不写、不广播。
func TestSetDeviceCLIPath_GivenEmptyPathAndNoOverride_ThenWritesNothing(t *testing.T) {
	expectDevice(t, "fp-1", consts.ACTIVE)
	ctx, trace, objects, w := setupProfileWrite(t)
	expectLiveCLIPath(objects, nil)

	_, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: "claudecode", Fingerprint: "fp-1", CLIPath: ""})

	require.NoError(t, err)
	assert.Empty(t, w.saved)
	assert.NotContains(t, trace.recorded(), "Broadcast inTx=false [BEGIN COMMIT]")
}

// 只有自带 CLI 的运行时有路径（桌面端 AllowsCLIPath：claudecode / codex / piagent /
// antigravity）；别的类型或空类型不落库，连设备都不必查。
func TestSetDeviceCLIPath_GivenARuntimeWithoutACLI_ThenRejectsWithoutWriting(t *testing.T) {
	for _, runtime := range []string{"", "openclaw", "hermes", "acp", "builtin", "unknown"} {
		t.Run(runtime, func(t *testing.T) {
			providerMocks(t)
			ctx, _ := hubtest.TxDatabase(t)

			_, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: runtime, Fingerprint: "fp-1", CLIPath: "/x"})

			assert.Equal(t, code.InvalidParameter, engineErrorCode(t, err))
		})
	}
}

// 设备不在账号内（查不到或已撤销）：报「所选设备已不在账号内」，不落库。
func TestSetDeviceCLIPath_GivenADeviceNotActiveInTheAccount_ThenRejectsWithoutWriting(t *testing.T) {
	for name, status := range map[string]int{"missing": 0, "revoked": consts.DELETE} {
		t.Run(name, func(t *testing.T) {
			expectDevice(t, "fp-1", status)
			providerMocks(t)
			ctx, _ := hubtest.TxDatabase(t)

			_, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: "codex", Fingerprint: "fp-1", CLIPath: "/x"})

			assert.Equal(t, code.EngineProfileDeviceNotFound, engineErrorCode(t, err))
		})
	}
}

// CLI 路径只对跑会话的设备（桌面端、agentred）有意义：cli / web 设备不跑 CLI，与设备偏好、
// 供应商「谁能连到」同一条判据，拒绝且不落库。
func TestSetDeviceCLIPath_GivenADeviceThatRunsNoSessions_ThenRejectsWithoutWriting(t *testing.T) {
	for _, kind := range []string{device_entity.KindCLI, device_entity.KindWeb} {
		t.Run(kind, func(t *testing.T) {
			expectDeviceOfKind(t, "fp-1", consts.ACTIVE, kind)
			providerMocks(t)
			ctx, _ := hubtest.TxDatabase(t)

			_, err := NewProfiles().SetDeviceCLIPath(ctx, DeviceCLIPathWriteInput{UserID: 7, Runtime: "codex", Fingerprint: "fp-1", CLIPath: "/x"})

			assert.Equal(t, code.InvalidParameter, engineErrorCode(t, err))
		})
	}
}
