package sync_svc

import (
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 自动化是账号级同步组的普通一类：server 只按共享契约校验与存储，不解释它的定义，
// 也不把密钥值、state、去重与运行记录带过机（那些本机列本来就不在载荷里）。

// automationFields 是一份契约完整的自动化载荷。用例只在它上面做减法，避免手写
// 一份漏键的 JSON 把「这一条为什么被拒」变成猜谜。
func automationFields() map[string]any {
	return map[string]any{
		"name":                         "每日审查",
		"enabled":                      true,
		"execution_device_fingerprint": "fp-2",
		"schedule_enabled":             true,
		"schedule_cron":                "0 9 * * *",
		"schedule_timezone":            "Asia/Shanghai",
		"webhook_enabled":              false,
		"source_enabled":               true,
		"source_interpreter":           "bash",
		"source_interpreter_path":      "",
		"source_script":                "printf '{}'",
		"source_env": []any{
			map[string]any{"key": "BRANCH", "value": "main", "secret": false},
		},
		"project_sync_id":            "p-1",
		"agent_sync_id":              "a-1",
		"engine_profile_sync_id":     "ep-1",
		"session_device_fingerprint": "",
		"llm_provider_key":           "",
		"llm_model_key":              "",
		"permission_mode":            "",
		"prompt":                     "审一遍 {{items}}",
	}
}

func automationPayload(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	return raw
}

func automationItem(syncID string, payload []byte) PushItem {
	return PushItem{
		Kind:        sync_entity.KindAutomation,
		SyncID:      syncID,
		UpdatedAt:   testNow,
		Payload:     payload,
		ScopeSyncID: "",
	}
}

// Given 一份契约完整的自动化上行 When 推上来 Then 原样落库。
func TestPush_GivenAutomationObject_ThenAcceptedAndStoredVerbatim(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(11), nil)
	var saved []*sync_entity.SyncObject
	captureCreateBatch(m, &saved)
	payload := automationPayload(t, automationFields())

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{automationItem("auto-1", payload)}})

	require.NoError(t, err)
	require.Len(t, out.Results, 1)
	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	require.Len(t, saved, 1)
	assert.Equal(t, sync_entity.KindAutomation, saved[0].Kind)
	assert.Equal(t, syncwire.KindAutomation, saved[0].Kind, "本包的别名与共享契约逐字相同")
	assert.Equal(t, string(payload), saved[0].Payload)
	assert.False(t, hasNaturalKey(sync_entity.KindAutomation), "自动化没有账号内自然键")
}

// Given 一份自动化载荷带密钥值或缺必填键 When 与一份正常的上行同批推 Then 只有那一条
// 被拒，正常的那条照常落库。密钥值只存在执行设备上，不该出现在同步数据里。
func TestPush_GivenAutomationWithSecretEnvValueOrMissingRequiredField_ThenOnlyThatItemIsRejected(t *testing.T) {
	withSecretValue := func() map[string]any {
		fields := automationFields()
		fields["source_env"] = []any{
			map[string]any{"key": "GITHUB_TOKEN", "value": "ghp-should-not-sync", "secret": true},
		}
		return fields
	}
	withoutTimezone := func() map[string]any {
		fields := automationFields()
		delete(fields, "schedule_timezone")
		return fields
	}

	for name, fields := range map[string]map[string]any{
		"secret env value": withSecretValue(),
		"missing field":    withoutTimezone(),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)
			expectFindMany(m)
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(20), nil)
			var saved []*sync_entity.SyncObject
			captureCreateBatch(m, &saved)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{
					automationItem("auto-bad", automationPayload(t, fields)),
					automationItem("auto-good", automationPayload(t, automationFields())),
				}})

			require.NoError(t, err)
			require.Len(t, out.Results, 2)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
			assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
			require.Len(t, saved, 1)
			assert.Equal(t, "auto-good", saved[0].SyncID)
		})
	}
}

// Given 自动化在账号同步里 When 桌面端拉取 Then 它和别的类型一样出现在增量里。
func TestPull_GivenAutomationObject_ThenDesktopReceivesIt(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	payload := automationPayload(t, automationFields())
	m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(20), DefaultPullLimit).Return(
		[]*sync_entity.SyncObject{{
			Kind: sync_entity.KindAutomation, SyncID: "auto-1", Payload: string(payload),
			Version: 21, SyncUpdatedAt: testNow, OriginFingerprint: "fp-9",
		}}, nil)

	out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID, Cursor: 20})

	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	assert.Equal(t, sync_entity.KindAutomation, out.Items[0].Kind)
	assert.Equal(t, "auto-1", out.Items[0].SyncID)
	assert.JSONEq(t, string(payload), string(out.Items[0].Payload))
	assert.Equal(t, int64(21), out.NextCursor)
}
