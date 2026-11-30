package sync_svc

import (
	"encoding/json"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

// 规格 2026-11-25「组织成员与执行位置解耦」带来的三种新 kind 与新可选字段。
//
// device_pref 的账号内自然键是设备指纹（agentred_fingerprint 列），device_cli_path 的是
// （运行时类型, 设备指纹）——ScopeSyncID 装运行时类型。两者与 project_location /
// agent_backend_cli 走同一套 R4b：缺键单条拒，撞键合并。

func TestPush_GivenDeviceScopedKindWithoutNaturalKey_ThenRejected(t *testing.T) {
	cases := []struct {
		name string
		item PushItem
	}{
		{"device_pref 缺设备指纹", PushItem{Kind: syncwire.KindDevicePref, SyncID: "pref-1",
			Payload: []byte(`{"labels":[],"sort_order":0}`)}},
		{"device_cli_path 缺运行时类型", PushItem{Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-1",
			AgentredFingerprint: "fp-a", Payload: []byte(`{"cli_path":"/bin/claude"}`)}},
		{"device_cli_path 缺设备指纹", PushItem{Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-2",
			ScopeSyncID: "claudecode", Payload: []byte(`{"cli_path":"/bin/claude"}`)}},
	}
	for _, tc := range cases {
		convey.Convey(tc.name, t, func() {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{tc.item}})

			assert.NoError(t, err)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, PushRejectReasonKind, out.Results[0].Reason)
		})
	}
}

// 墓碑不带自然键（桌面端删除分支不读本地行），照常受理——与路径记录同一条规则。
func TestPush_GivenDeviceScopedTombstoneWithoutNaturalKey_ThenAccepted(t *testing.T) {
	for _, kind := range []string{syncwire.KindDevicePref, syncwire.KindDeviceCLIPath} {
		convey.Convey("墓碑: "+kind, t, func() {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)
			expectFindMany(m)
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(3), nil)
			var saved []*sync_entity.SyncObject
			captureCreateBatch(m, &saved)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{{
				Kind: kind, SyncID: "gone", DeletedAt: testNow,
			}}})

			assert.NoError(t, err)
			assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
		})
	}
}

// 两台桌面端各自为同一台设备（或同一 (运行时, 设备)）建了一行：server 合并成一行，
// 沿用胜者的同步标识，落败那份落墓碑。
func TestPush_GivenDeviceScopedNaturalKeyTaken_ThenMerged(t *testing.T) {
	for _, kind := range []string{syncwire.KindDevicePref, syncwire.KindDeviceCLIPath} {
		convey.Convey("自然键被库里另一行占着: "+kind, t, func() {
			ctx, _, m, svc, store := setupPushStoreTest(t, &sync_entity.SyncObject{
				ID: 55, UserID: testUserID, Kind: kind, SyncID: "old", ScopeSyncID: "scope-1",
				AgentredFingerprint: "fp-a", Payload: `{"from":"old"}`, Version: 4, OriginFingerprint: "fp-9",
			})
			gomock.InOrder(
				m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil),
				m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(9), nil),
			)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{locationItem(kind, "new", 0)}})

			assert.NoError(t, err)
			assert.Equal(t, "old", out.Results[0].MergedSyncID)
			snap := store.snapshot()
			require.Len(t, snap, 2)
			assert.True(t, snap[0].IsDeleted(), "落败那份落墓碑")
			assert.False(t, snap[1].IsDeleted())
			assert.Equal(t, "new", snap[1].SyncID)
		})
	}
}

// 引擎配置与带新可选字段的旧 kind：server 按原样存载荷，不解析也不改写。
func TestPush_GivenEngineProfileAndNewOptionalFields_ThenStoredVerbatim(t *testing.T) {
	items := []PushItem{
		{Kind: syncwire.KindEngineProfile, SyncID: "ep-1", UpdatedAt: testNow,
			Payload: []byte(`{"type":"claudecode","name":"Claude","provider_key":"","model_key":"","env_json":"{}","reasoning_effort":"","config":{},"account_default":true}`)},
		{Kind: syncwire.KindAgent, SyncID: "ag-1", UpdatedAt: testNow,
			Payload: []byte(`{"name":"a","engine":{"engine_profile_sync_id":"ep-1","exec_constraint":{"mode":"devices","devices":["fp-a"]},"skill_grants_runtime":"claudecode","skill_grants_json":"[]"}}`)},
		{Kind: syncwire.KindDepartment, SyncID: "dep-1", UpdatedAt: testNow,
			Payload: []byte(`{"name":"d","default_engine_profile_sync_id":"ep-1"}`)},
		{Kind: syncwire.KindProject, SyncID: "proj-1", UpdatedAt: testNow,
			Payload: []byte(`{"name":"p","default_device_fingerprint":"fp-a"}`)},
		// 带 reach 的 llm_provider 不在此列：它的 api_key 落库前加密，见 provider_key_test.go。
		{Kind: syncwire.KindLLMProvider, SyncID: "prov-1", UpdatedAt: testNow,
			Payload: []byte(`{"name":"x","api_key":"","reach":{"mode":"devices","devices":["fp-a"]}}`)},
	}
	convey.Convey("新 kind 与新可选字段", t, func() {
		ctx, m, svc := setupSyncTest(t)
		onlineDevice(m)
		expectTx(m)
		expectFindMany(m)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(len(items))).Return(int64(len(items)), nil)
		var saved []*sync_entity.SyncObject
		captureCreateBatch(m, &saved)

		out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: items})

		assert.NoError(t, err)
		require.Len(t, saved, len(items))
		for i, item := range items {
			assert.Equal(t, PushStatusAccepted, out.Results[i].Status, item.Kind)
			assert.Equal(t, string(item.Payload), saved[i].Payload, item.Kind)
		}
	})
}

// 引擎配置的身份载荷不得带 cli_path（每设备覆盖自成 device_cli_path）。
func TestPush_GivenEngineProfileCarryingCLIPath_ThenPayloadRejected(t *testing.T) {
	convey.Convey("engine_profile 载荷带 cli_path", t, func() {
		ctx, m, svc := setupSyncTest(t)
		onlineDevice(m)
		expectTx(m)

		out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{{
			Kind: syncwire.KindEngineProfile, SyncID: "ep-1", Payload: []byte(`{"type":"claudecode","cli_path":"/x"}`),
		}}})

		assert.NoError(t, err)
		assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
	})
}

// 设备离开账号时，它名下按（运行时, 设备）存的 CLI 覆盖与旧的按后端的覆盖一样落墓碑。
func TestPurgeDeviceSyncObjects_GivenDeviceCLIPath_ThenTombstonedAlong(t *testing.T) {
	convey.Convey("设备离开账号，device_cli_path 一并落墓碑", t, func() {
		ctx, _, m, svc := setupSyncTxTest(t)
		rows := []*sync_entity.SyncObject{
			{ID: 8, UserID: testUserID, Kind: syncwire.KindDeviceCLIPath, SyncID: "dcli-1",
				ScopeSyncID: "claudecode", AgentredFingerprint: testFingerprint},
			{ID: 9, UserID: testUserID, Kind: syncwire.KindEngineProfile, SyncID: "ep-1", AgentredFingerprint: testFingerprint},
		}
		expectListLiveByFingerprint(m, rows)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(20), nil)
		var tombstoned []int64
		m.object.EXPECT().Tombstone(gomock.Any(), gomock.Any(), int64(20), testNow).DoAndReturn(
			func(_ interface{}, id, _, _ int64) (int64, error) {
				tombstoned = append(tombstoned, id)
				return 1, nil
			})

		assert.NoError(t, svc.PurgeDeviceSyncObjects(ctx, testUserID, testFingerprint))
		assert.Equal(t, []int64{8}, tombstoned)
	})
}

// 「账号同步照旧把 key 交给账号下的**桌面端**设备」：别的设备拉到的 llm_provider 载荷
// 不含 api_key，其余键原样；别的 kind 不动。
func TestPull_GivenLLMProvider_ThenAPIKeyOnlyForDesktopDevices(t *testing.T) {
	provider := `{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[],"reach":{"mode":"any"}}`
	agent := `{"name":"a","api_key_hint":"keep"}`
	stored, err := providerkey.SealPayload(useProviderKeys(t, serverKey), provRef, provider)
	require.NoError(t, err)
	rows := func() []*sync_entity.SyncObject {
		return []*sync_entity.SyncObject{
			{Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: stored, Version: 1},
			{Kind: sync_entity.KindAgent, SyncID: "a1", Payload: agent, Version: 2},
			{Kind: sync_entity.KindLLMProvider, SyncID: "prov-gone", Payload: `{}`, Version: 3, DeletedAt: testNow},
		}
	}
	decode := func(t *testing.T, raw []byte) map[string]any {
		t.Helper()
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	for _, kind := range []string{device_entity.KindAgentred, device_entity.KindWeb, device_entity.KindCLI, ""} {
		convey.Convey("非桌面端设备拉取: "+kind, t, func() {
			ctx, m, svc := setupSyncTest(t)
			m.deviceKinds[testDeviceID] = kind
			m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return(rows(), nil)

			out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

			assert.NoError(t, err)
			got := decode(t, out.Items[0].Payload)
			assert.NotContains(t, got, "api_key")
			want := decode(t, []byte(provider))
			delete(want, "api_key")
			assert.Equal(t, want, got, "除 api_key 外其余键原样")
			assert.JSONEq(t, agent, string(out.Items[1].Payload), "别的 kind 不动")
			assert.JSONEq(t, `{}`, string(out.Items[2].Payload))
		})
	}
	convey.Convey("桌面端设备拉取", t, func() {
		ctx, m, svc := setupSyncTest(t)
		m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return(rows(), nil)

		out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

		assert.NoError(t, err)
		assert.JSONEq(t, provider, string(out.Items[0].Payload))
	})
	convey.Convey("设备行查不到：按非桌面端处置", t, func() {
		ctx, m, svc := setupSyncTest(t)
		m.missingDevices[testDeviceID] = true
		m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return(rows(), nil)

		out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

		assert.NoError(t, err)
		assert.NotContains(t, decode(t, out.Items[0].Payload), "api_key")
	})
}
