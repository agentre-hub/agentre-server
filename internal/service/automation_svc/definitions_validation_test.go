package automation_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

func definitionAgentRow() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"Eva"}`}
}

func definitionProviderRow(t *testing.T) *sync_entity.SyncObject {
	t.Helper()
	payload := `{"name":"openrouter","type":"openai","base_url":"https://openrouter.ai/api","api_key":"sk-x",` +
		`"default_model_key":"mk-1","enabled":true,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT","enabled":true}],"reach":{"mode":"any"}}`
	sealed, err := providerkey.SealPayload(providerkey.Default(),
		providerkey.Ref{UserID: testUserID, SyncID: "prov-1"}, payload)
	require.NoError(t, err)
	return &sync_entity.SyncObject{Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: sealed}
}

func definitionFieldsWith(key string, value any) map[string]any {
	fields := definitionFields()
	fields[key] = value
	return fields
}

func definitionFieldsWithout(key string) map[string]any {
	fields := definitionFields()
	delete(fields, key)
	return fields
}

// Given 各种不合法的定义 When 创建 Then 每一种拒绝都有自己的错误码，消息里没有同步标识或
// 设备指纹；密钥值被拒时只点名键，绝不回显值。
func TestDefinitionCreate_GivenEachInvalidField_ThenItHasItsOwnCode(t *testing.T) {
	execDesktop := map[string]*device_entity.Device{
		executionFingerprint: desktopDevice(executionFingerprint),
	}
	cases := []struct {
		name     string
		fields   map[string]any
		rows     []*sync_entity.SyncObject
		devices  map[string]*device_entity.Device
		wantCode int
	}{
		{
			name: "name required", fields: definitionFieldsWithout("name"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationNameRequired,
		},
		{
			name: "name duplicated", fields: definitionFields(),
			rows:    []*sync_entity.SyncObject{definitionAgentRow(), definitionRow("a-other", "daily review")},
			devices: execDesktop, wantCode: code.AutomationNameDuplicated,
		},
		{
			name: "agent required", fields: definitionFieldsWith("agent_sync_id", ""),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationAgentRequired,
		},
		{
			name: "agent not found", fields: definitionFieldsWith("agent_sync_id", "agent-missing"),
			devices: execDesktop, wantCode: code.AutomationAgentNotFound,
		},
		{
			name: "prompt required", fields: definitionFieldsWith("prompt", ""),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationPromptRequired,
		},
		{
			name: "execution device required", fields: definitionFieldsWith("execution_device_fingerprint", ""),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationExecutionDeviceRequired,
		},
		{
			name: "execution device not a desktop", fields: definitionFieldsWith("execution_device_fingerprint", "fp-cli"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: map[string]*device_entity.Device{
				"fp-cli": {ID: 9, UserID: testUserID, Kind: device_entity.KindCLI, Fingerprint: "fp-cli"},
			}, wantCode: code.AutomationExecutionDeviceInvalid,
		},
		{
			name: "schedule invalid", fields: definitionFieldsWith("schedule_cron", "61 * * * *"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationInvalidSchedule,
		},
		{
			name: "schedule never fires", fields: definitionFieldsWith("schedule_cron", "0 0 30 2 *"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationInvalidSchedule,
		},
		{
			name: "timezone invalid", fields: definitionFieldsWith("schedule_timezone", "Mars/Olympus"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationInvalidTimezone,
		},
		{
			name: "interpreter unsupported", fields: definitionFieldsWith("source_interpreter", "ruby"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationInvalidInterpreter,
		},
		{
			name: "script required", fields: definitionFieldsWith("source_script", ""),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationScriptRequired,
		},
		{
			name: "env key missing", fields: definitionFieldsWith("source_env", []any{
				map[string]any{"key": "", "value": "v", "secret": false},
			}), rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationInvalidEnv,
		},
		{
			name: "secret value refused", fields: definitionFieldsWith("source_env", []any{
				map[string]any{"key": "TOKEN", "value": "s3cr3t", "secret": true},
			}), rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationSecretValueRefused,
		},
		{
			name: "session device invalid", fields: definitionFieldsWith("session_device_fingerprint", "fp-cli"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: map[string]*device_entity.Device{
				executionFingerprint: desktopDevice(executionFingerprint),
				"fp-cli":             {ID: 9, UserID: testUserID, Kind: device_entity.KindCLI, Fingerprint: "fp-cli"},
			}, wantCode: code.AutomationSessionDeviceInvalid,
		},
		{
			name: "project not found", fields: definitionFieldsWith("project_sync_id", "proj-missing"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationProjectNotFound,
		},
		{
			name: "engine profile not found", fields: definitionFieldsWith("engine_profile_sync_id", "be-missing"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationEngineProfileNotFound,
		},
		{
			name: "provider not found", fields: definitionFieldsWith("llm_provider_key", "prov-missing"),
			rows: []*sync_entity.SyncObject{definitionAgentRow()}, devices: execDesktop,
			wantCode: code.AutomationProviderNotFound,
		},
		{
			name: "model not found", fields: definitionFieldsWith("llm_model_key", "mk-missing"),
			rows:    []*sync_entity.SyncObject{definitionAgentRow(), definitionProviderRow(t)},
			devices: execDesktop, wantCode: code.AutomationModelNotFound,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := setupDefinitionTest(t)
			f.expectRefRows(tc.rows...)
			f.expectRefDevices(tc.devices)
			_, err := f.svc.Create(f.ctx, testUserID, tc.fields)
			require.Error(t, err)
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, http.StatusUnprocessableEntity, httpErr.Status)
			assert.Equal(t, tc.wantCode, httpErr.Code)
			for _, secret := range []string{"agent-1", executionFingerprint, "proj-missing", "be-missing", "prov-missing", "mk-missing", "fp-cli"} {
				assert.NotContains(t, httpErr.Msg, secret)
			}
			assert.NotContains(t, httpErr.Msg, "s3cr3t")
			if tc.wantCode == code.AutomationSecretValueRefused {
				assert.Contains(t, httpErr.Msg, "TOKEN")
			}
		})
	}
}

// Given 一条引用的 Agent 已经不在账号里 When 只改名称 Then 仍然可以保存：没提到的引用不核对。
func TestDefinitionUpdate_GivenAnUnmentionedStaleAgent_ThenRenameStillSucceeds(t *testing.T) {
	f := setupDefinitionTest(t)
	current := definitionRow(automationSyncID, "daily review")
	f.expectRefRows(current)
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(current, nil)
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(41), nil)
	var saved *sync_entity.SyncObject
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	_, err := f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"name": "renamed"})
	require.NoError(t, err)
	require.NotNil(t, saved)
	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
	assert.Equal(t, "renamed", p.Name)
	assert.Equal(t, "agent-1", p.AgentSyncID)
}

// Given 先后只改名称、再只改提示词 When 两次更新 Then 两个字段都留下。
func TestDefinitionUpdate_GivenTwoSequentialUpdates_ThenBothFieldsSurvive(t *testing.T) {
	f := setupDefinitionTest(t)
	current := definitionRow(automationSyncID, "daily review")
	f.expectRefRows(current, definitionAgentRow())
	f.expectRefDevices(map[string]*device_entity.Device{
		executionFingerprint: desktopDevice(executionFingerprint),
	})
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).
		DoAndReturn(func(context.Context, int64, string) (*sync_entity.SyncObject, error) {
			return current, nil
		}).AnyTimes()
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(42), nil).AnyTimes()
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		current = row
		return nil
	}).AnyTimes()

	_, err := f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"name": "renamed"})
	require.NoError(t, err)
	_, err = f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"prompt": "new prompt"})
	require.NoError(t, err)

	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(current.Payload), &p))
	assert.Equal(t, "renamed", p.Name)
	assert.Equal(t, "new prompt", p.Prompt)
}

// Given 引用键带着首尾空白 When 新建 Then 落库的载荷也必须是修剪后的值，否则校验按修剪值
// 放行、收件箱却按原值比较，设备永远匹配不到自己的自动化。
func TestDefinitionCreate_GivenPaddedReferenceFields_ThenStoredTrimmed(t *testing.T) {
	f := setupDefinitionTest(t)
	f.expectRefRows(definitionAgentRow(), &sync_entity.SyncObject{
		UserID: testUserID, Kind: sync_entity.KindProject, SyncID: "proj-1", Payload: `{"name":"P"}`,
	}, &sync_entity.SyncObject{
		UserID: testUserID, Kind: syncwire.KindEngineProfile, SyncID: "ep-1", Payload: `{"name":"E"}`,
	}, definitionProviderRow(t))
	f.expectRefDevices(map[string]*device_entity.Device{
		executionFingerprint: desktopDevice(executionFingerprint),
	})
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(43), nil)
	var saved *sync_entity.SyncObject
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	_, err := f.svc.Create(f.ctx, testUserID, map[string]any{
		"name":                         "trimmed refs",
		"agent_sync_id":                " agent-1 ",
		"project_sync_id":              " proj-1 ",
		"engine_profile_sync_id":       " ep-1 ",
		"execution_device_fingerprint": " " + executionFingerprint + " ",
		"session_device_fingerprint":   " " + executionFingerprint + " ",
		"llm_provider_key":             " prov-1 ",
		"llm_model_key":                " mk-1 ",
		"prompt":                       "check",
	})
	require.NoError(t, err)
	require.NotNil(t, saved)
	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
	assert.Equal(t, "agent-1", p.AgentSyncID)
	assert.Equal(t, "proj-1", p.ProjectSyncID)
	assert.Equal(t, "ep-1", p.EngineProfileSyncID)
	assert.Equal(t, executionFingerprint, p.ExecutionDeviceFingerprint)
	assert.Equal(t, executionFingerprint, p.SessionDeviceFingerprint)
	assert.Equal(t, "prov-1", p.LLMProviderKey)
	assert.Equal(t, "mk-1", p.LLMModelKey)
}

// Given 自动化已绑定供应商与模型 When 只修改或清空供应商而不提模型 Then 残留模型不再属于新供应商，
// 必须以 AutomationModelNotFound 拒绝，不能留下悬空/错配的 (provider, model) 组合。
func TestDefinitionUpdate_GivenProviderChangedWithoutModel_ThenRejectsStaleModel(t *testing.T) {
	otherProvider := &sync_entity.SyncObject{
		UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-2",
		Payload: `{"name":"Other","models":[{"model_key":"mk-other"}]}`,
	}
	for name, nextProvider := range map[string]string{
		"cleared":  "",
		"switched": "prov-2",
	} {
		t.Run(name, func(t *testing.T) {
			f := setupDefinitionTest(t)
			current := definitionRow(automationSyncID, "daily review")
			current.Payload = `{"name":"daily review","enabled":true,"execution_device_fingerprint":"` +
				executionFingerprint + `","session_device_fingerprint":"","schedule_enabled":false,` +
				`"schedule_timezone":"Asia/Shanghai","webhook_enabled":false,"source_enabled":false,` +
				`"agent_sync_id":"agent-1","llm_provider_key":"prov-1","llm_model_key":"mk-1","prompt":"check"}`
			f.expectRefRows(current, definitionProviderRow(t), otherProvider)
			f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(current, nil)

			_, err := f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{
				"llm_provider_key": nextProvider,
			})
			var httpErr *httputils.Error
			require.ErrorAs(t, err, &httpErr)
			assert.Equal(t, http.StatusUnprocessableEntity, httpErr.Status)
			assert.Equal(t, code.AutomationModelNotFound, httpErr.Code)
		})
	}
}
