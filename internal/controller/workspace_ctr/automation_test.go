package workspace_ctr_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type stubDefinitions struct {
	createUser   int64
	createFields map[string]any
	updateUser   int64
	updateSync   string
	updateFields map[string]any
	toggleUser   int64
	toggleSync   string
	toggleOn     bool
	items        []*automation_svc.AutomationDefinition
}

func (s *stubDefinitions) List(context.Context, int64) ([]*automation_svc.AutomationDefinition, error) {
	return s.items, nil
}
func (s *stubDefinitions) Get(context.Context, int64, string) (*automation_svc.AutomationDefinition, error) {
	return s.items[0], nil
}
func (s *stubDefinitions) Create(_ context.Context, userID int64, fields map[string]any) (*automation_svc.AutomationWriteResult, error) {
	s.createUser, s.createFields = userID, fields
	return &automation_svc.AutomationWriteResult{SyncID: "auto-1", Version: 9}, nil
}
func (s *stubDefinitions) Update(_ context.Context, userID int64, syncID string, fields map[string]any) (*automation_svc.AutomationWriteResult, error) {
	s.updateUser, s.updateSync, s.updateFields = userID, syncID, fields
	return &automation_svc.AutomationWriteResult{SyncID: syncID, Version: 10}, nil
}
func (s *stubDefinitions) Delete(_ context.Context, userID int64, syncID string) (*automation_svc.AutomationWriteResult, error) {
	return &automation_svc.AutomationWriteResult{SyncID: syncID, Version: 11}, nil
}
func (s *stubDefinitions) SetEnabled(_ context.Context, userID int64, syncID string, enabled bool) (*automation_svc.AutomationWriteResult, error) {
	s.toggleUser, s.toggleSync, s.toggleOn = userID, syncID, enabled
	return &automation_svc.AutomationWriteResult{SyncID: syncID, Version: 12}, nil
}

func newAutomationTestServer(t *testing.T) (string, *stubDefinitions, *http.Cookie, string) {
	t.Helper()
	stub := &stubDefinitions{}
	server := newWorkspaceTestServer(t, &stubWorkspaceSvc{})
	automation_svc.SetDefinitions(stub)
	t.Cleanup(func() { automation_svc.SetDefinitions(nil) })
	cookie, csrf := newSessionCookieWithCSRF(t, 7)
	return server.URL, stub, cookie, csrf
}

// 创建：账号只来自会话，字段按「指针非 nil 才写」摊平；密钥值原样交给服务层，由它拒绝。
func TestCreateAutomation_TakesAccountFromSessionAndMapsOnlyMentionedFields(t *testing.T) {
	base, stub, cookie, csrf := newAutomationTestServer(t)
	resp := testutils.PostJSON(t, base+"/v1/workspace/automations", cookie.Value, csrf,
		`{"name":"daily","enabled":false,"execution_device_fingerprint":"fp-a",
		  "schedule_enabled":true,"schedule_cron":"0 9 * * 1-5","schedule_timezone":"Asia/Shanghai",
		  "source_enabled":true,"source_interpreter":"bash","source_script":"echo hi","webhook_enabled":true,
		  "source_env":[{"key":"TOKEN","value":"s3cr3t","secret":true}],
		  "agent_sync_id":"agent-1","prompt":"review","user_id":9}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	var got struct {
		SyncID  string `json:"sync_id"`
		Version int64  `json:"version"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Equal(t, "auto-1", got.SyncID)
	require.NotNil(t, stub.createFields)
	assert.Equal(t, int64(7), stub.createUser, "账号来自会话")
	assert.Equal(t, false, stub.createFields["enabled"])
	assert.Equal(t, "fp-a", stub.createFields["execution_device_fingerprint"])
	assert.Equal(t, "agent-1", stub.createFields["agent_sync_id"])
	assert.Equal(t, true, stub.createFields["webhook_enabled"])
	env, ok := stub.createFields["source_env"].([]any)
	require.True(t, ok)
	require.Len(t, env, 1)
	assert.Equal(t, "s3cr3t", env[0].(map[string]any)["value"],
		"controller 不吞值：密钥值由服务层拒绝，且拒绝消息不回显它")
}

// 更新与启停：只把请求里提到的键交给 service，账号与同步标识都来自会话 / 路径。
func TestUpdateAndToggleAutomation_PassOnlyTheMentionedKeys(t *testing.T) {
	base, stub, cookie, csrf := newAutomationTestServer(t)
	resp := testutils.PostJSON(t, base+"/v1/workspace/automations/update", cookie.Value, csrf,
		`{"sync_id":"auto-1","name":"renamed","prompt":"","webhook_enabled":false}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.updateUser)
	assert.Equal(t, "auto-1", stub.updateSync)
	assert.Equal(t, false, stub.updateFields["webhook_enabled"])
	assert.Equal(t, map[string]any{"name": "renamed", "prompt": "", "webhook_enabled": false}, stub.updateFields,
		"空串是一个有意义的取值；没提到的键一个都不出现")

	resp = testutils.PostJSON(t, base+"/v1/workspace/automations/toggle", cookie.Value, csrf,
		`{"sync_id":"auto-1","enabled":false}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, int64(7), stub.toggleUser)
	assert.Equal(t, "auto-1", stub.toggleSync)
	assert.False(t, stub.toggleOn)
}

// 列表 / 详情：密钥值不回显，布尔与引用原样带出。
func TestListAutomations_GivenARowThenSecretValuesAreBlank(t *testing.T) {
	base, stub, cookie, _ := newAutomationTestServer(t)
	stub.items = []*automation_svc.AutomationDefinition{{
		SyncID: "auto-1", Name: "daily", Enabled: true,
		ExecutionDeviceFingerprint: "fp-a", AgentSyncID: "agent-1", Prompt: "review",
		SourceEnv: []automation_svc.AutomationDefinitionEnv{{Key: "TOKEN", Secret: true}},
	}}
	resp := get(t, base+"/v1/workspace/automations", cookie.Value)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	var got struct {
		Automations []struct {
			SyncID    string `json:"sync_id"`
			SourceEnv []struct {
				Key   string `json:"key"`
				Value string `json:"value"`
			} `json:"source_env"`
		} `json:"automations"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	require.Len(t, got.Automations, 1)
	require.Len(t, got.Automations[0].SourceEnv, 1)
	assert.Empty(t, got.Automations[0].SourceEnv[0].Value)
}
