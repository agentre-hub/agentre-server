package ctl_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

type recordingAutomationWriter struct {
	createFields map[string]any
	updateFields map[string]any
	updateSyncID string
	deletedSync  string
	createResult automation_svc.AutomationWriteResult
	updateResult automation_svc.AutomationWriteResult
	deleteResult automation_svc.AutomationWriteResult
	err          error
}

func (r *recordingAutomationWriter) Create(_ context.Context, _ int64, fields map[string]any) (*automation_svc.AutomationWriteResult, error) {
	r.createFields = fields
	if r.err != nil {
		return nil, r.err
	}
	return &r.createResult, nil
}

func (r *recordingAutomationWriter) Update(_ context.Context, _ int64, syncID string, fields map[string]any) (*automation_svc.AutomationWriteResult, error) {
	r.updateSyncID, r.updateFields = syncID, fields
	if r.err != nil {
		return nil, r.err
	}
	return &r.updateResult, nil
}

func (r *recordingAutomationWriter) Delete(_ context.Context, _ int64, syncID string) (*automation_svc.AutomationWriteResult, error) {
	r.deletedSync = syncID
	if r.err != nil {
		return nil, r.err
	}
	return &r.deleteResult, nil
}

type stubRuns struct {
	list    *syncwire.AutomationRunsList
	last    *syncwire.AutomationLastRunsList
	listErr error
}

func (s *stubRuns) Report(context.Context, automation_svc.ReportRunsInput) (*syncwire.AutomationRunsResult, error) {
	return &syncwire.AutomationRunsResult{}, nil
}
func (s *stubRuns) List(context.Context, automation_svc.ListRunsInput) (*syncwire.AutomationRunsList, error) {
	return s.list, s.listErr
}
func (s *stubRuns) LastRuns(context.Context, int64) (*syncwire.AutomationLastRunsList, error) {
	return s.last, nil
}

func automationRow() *sync_entity.SyncObject {
	payload, _ := json.Marshal(syncwire.AutomationPayload{
		Name: "daily review", Enabled: true, ExecutionDeviceFingerprint: "fp-mac",
		ScheduleEnabled: true, ScheduleCron: "0 9 * * 1-5", ScheduleTimezone: "Asia/Shanghai",
		SourceEnabled: true, SourceInterpreter: "bash", SourceScript: "echo hi",
		SourceEnv: []syncwire.AutomationEnvVar{
			{Key: "BRANCH", Value: "main"},
			{Key: "TOKEN", Value: "must-not-leak", Secret: true},
		},
		ProjectSyncID: "proj-1", AgentSyncID: "agent-1", EngineProfileSyncID: "be-1",
		LLMProviderKey: "prov-1", LLMModelKey: "mk-1", Prompt: "review {{items}}",
	})
	return &sync_entity.SyncObject{ID: 70, UserID: userID, Kind: sync_entity.KindAutomation, SyncID: "auto-1", Payload: string(payload)}
}

func setupAutomation(t *testing.T) (*harness, *recordingAutomationWriter, *stubRuns) {
	t.Helper()
	rows := append(fixtureRows(), automationRow())
	h := setupWith(t, rows)
	aw := &recordingAutomationWriter{}
	h.svc.automations = aw
	runs := &stubRuns{}
	automation_svc.SetRuns(runs)
	t.Cleanup(func() { automation_svc.SetRuns(nil) })
	return h, aw, runs
}

// Given 一条自动化 When list / get Then 文档里的引用、设备与运行时状态按 ctl 的 id 方案带出，
// 密钥环境变量的值永远不出现。
func TestAutomationRead_GivenADefinition_ThenRefsDevicesAndRecentRuns(t *testing.T) {
	h, _, runs := setupAutomation(t)
	runs.list = &syncwire.AutomationRunsList{Runs: []syncwire.AutomationRunReport{{
		RunUID: "run-1", Status: "completed", Trigger: "manual", FiredAt: 100, DurationMs: 5,
		ItemCount: 2, ConversationID: "conv-1", SessionTitle: "daily review · 01-02",
	}}}
	runs.last = &syncwire.AutomationLastRunsList{Runs: []syncwire.AutomationLastRun{{
		AutomationSyncID: "auto-1", Status: "completed", FiredAt: 100,
	}}}

	resp, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_AUTOMATION), false)
	require.NoError(t, err)
	items := resp.GetList().GetItems()
	require.Len(t, items, 1)
	a := items[0].GetAutomation()
	require.NotNil(t, a)
	assert.Equal(t, int64(70), a.GetId())
	assert.Equal(t, "auto-1", a.GetSyncId())
	assert.Equal(t, "fp-mac", a.GetExecutionDevice())
	assert.Equal(t, "mac", a.GetExecutionDeviceName())
	assert.Equal(t, int64(60), a.GetProjectId())
	assert.Equal(t, int64(20), a.GetAgentId())
	assert.Equal(t, int64(40), a.GetEngineId())
	assert.Equal(t, int64(50), a.GetProviderId())
	assert.Equal(t, "completed", a.GetLastRunStatus())
	assert.Equal(t, int64(100), a.GetLastRunAt())
	require.Len(t, a.GetEnv(), 2)
	assert.Equal(t, "", a.GetEnv()[1].GetValue(), "密钥值不上行")
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "must-not-leak")

	got, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AUTOMATION, 70), false)
	require.NoError(t, err)
	doc := got.GetGet().GetResource().GetAutomation()
	require.NotNil(t, doc)
	require.Len(t, doc.GetRecentRuns(), 1)
	assert.Equal(t, "run-1", doc.GetRecentRuns()[0].GetRunUid())
	assert.Equal(t, "conv-1", doc.GetRecentRuns()[0].GetConversationId())
}

// Given 写入里带着密钥的值 When 创建 / 更新 Then 422，消息让用户去执行设备的桌面端上填，
// 且写网关一次都没被调用。
func TestAutomationWrite_GivenASecretValue_ThenRefusedWithoutEchoingIt(t *testing.T) {
	h, aw, _ := setupAutomation(t)
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, Id: 70,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Env: []*agentrewire.CtlAutomationEnv{{Key: "TOKEN", Value: "s3cr3t", Secret: true}},
		}}},
		Fields: []string{"env"},
	}
	_, err := h.do(t, fromAgentred, write(req), false)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err))
	assert.Contains(t, err.Error(), "execution device")
	assert.NotContains(t, err.Error(), "s3cr3t")
	assert.Nil(t, aw.updateFields)
}

// Given 执行设备写成 local When 创建 Then 422：账号里没有「本机」这台机器，要指名一台设备。
func TestAutomationWrite_GivenLocalExecutionDevice_ThenUsageError(t *testing.T) {
	h, aw, _ := setupAutomation(t)
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Name: "x", AgentId: 20, Prompt: "p", ExecutionDevice: "local",
		}}},
		Fields: []string{"name", "agentId", "prompt", "executionDevice"},
	}
	_, err := h.do(t, fromAgentred, write(req), false)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err))
	assert.Contains(t, err.Error(), "name a device")
	assert.Nil(t, aw.createFields)
}

// Given 非桌面调用方创建自动化时未指定执行设备 When 预览 Then 出审批之前就 422 拒绝，
// 不会为一条必然失败的创建弹出审批卡。
func TestAutomationWrite_GivenCreateWithoutExecutionDeviceFromNonDesktop_ThenRefusedBeforePreview(t *testing.T) {
	h, aw, _ := setupAutomation(t)
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Name: "x", AgentId: 20, Prompt: "p",
		}}},
		Fields: []string{"name", "agentId", "prompt"},
	}
	_, err := h.do(t, fromAgentred, write(req), true)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err))
	assert.Contains(t, err.Error(), "execution device")
	assert.Nil(t, aw.createFields)
}

// Given 设备写的是名字 When 写入 Then 解析成指纹再交给服务层；引用换成同步标识。
func TestAutomationWrite_GivenNamesAndNumericRefs_ThenResolvedBeforeTheGateway(t *testing.T) {
	h, aw, _ := setupAutomation(t)
	aw.createResult = automation_svc.AutomationWriteResult{SyncID: "auto-new", ID: 88, Version: 9}
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Name: "x", AgentId: 20, ProjectId: 60, EngineId: 40, ProviderId: 50, ModelId: modelID("prov-1", "mk-1"),
			ExecutionDevice: "mac", Device: "red-box", Prompt: "p",
			Timezone: "Asia/Shanghai", Interpreter: "bash",
		}}},
		Fields: []string{"name", "agentId", "projectId", "engineId", "providerId", "modelId",
			"executionDevice", "device", "prompt", "timezone", "interpreter"},
	}
	resp, err := h.do(t, fromAgentred, write(req), false)
	require.NoError(t, err)
	assert.Equal(t, int64(88), resp.GetWrite().GetId())
	require.NotNil(t, aw.createFields)
	assert.Equal(t, "fp-mac", aw.createFields["execution_device_fingerprint"])
	assert.Equal(t, "fp-red", aw.createFields["session_device_fingerprint"])
	assert.Equal(t, "agent-1", aw.createFields["agent_sync_id"])
	assert.Equal(t, "proj-1", aw.createFields["project_sync_id"])
	assert.Equal(t, "be-1", aw.createFields["engine_profile_sync_id"])
	assert.Equal(t, "prov-1", aw.createFields["llm_provider_key"])
	assert.Equal(t, "mk-1", aw.createFields["llm_model_key"])
}

// 写 webhookEnabled 是只读字段：两个执行端说同一句话。
func TestAutomationWrite_GivenWebhookEnabled_ThenRefusedWithTheSharedNote(t *testing.T) {
	h, _, _ := setupAutomation(t)
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, Id: 70,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{WebhookEnabled: true}}},
		Fields:   []string{ctldoc.FieldWebhookEnabled},
	}
	_, err := h.do(t, fromAgentred, write(req), false)
	require.Error(t, err)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
	assert.Contains(t, err.Error(), "web console")
}

// Given 两个不同设备同名 When 改执行设备 Then 变更清单仍要列出这一项：判定按原始指纹，
// 不按展示出来的名字。
func TestAutomationChanges_GivenTwoDevicesWithTheSameName_ThenDeviceChangeIsStillListed(t *testing.T) {
	st := &state{devices: []*device_entity.Device{
		{Fingerprint: "fp-a", Name: "build"},
		{Fingerprint: "fp-b", Name: "build"},
	}}
	cur := &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
		ExecutionDevice: "fp-a",
	}}}
	next := &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
		ExecutionDevice: "fp-b",
	}}}
	changes, err := st.fieldChanges(agentrewire.CtlKind_CTL_KIND_AUTOMATION, cur, next, []string{"executionDevice"})
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, "executionDevice", changes[0].GetField())
	assert.Equal(t, "build", changes[0].GetBefore())
	assert.Equal(t, "build", changes[0].GetAfter())
}

// Given 只改密钥标记 When 算变更 Then 仍要列出 env：值都是空的，标记本身是改动。
func TestAutomationChanges_GivenOnlyTheSecretFlagChanges_ThenEnvIsListed(t *testing.T) {
	st := &state{}
	cur := &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
		Env: []*agentrewire.CtlAutomationEnv{{Key: "TOKEN", Secret: true}},
	}}}
	next := &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
		Env: []*agentrewire.CtlAutomationEnv{{Key: "TOKEN", Secret: false}},
	}}}
	changes, err := st.fieldChanges(agentrewire.CtlKind_CTL_KIND_AUTOMATION, cur, next, []string{"env"})
	require.NoError(t, err)
	require.Len(t, changes, 1)
	assert.Equal(t, "env", changes[0].GetField())
}

// Given 自动化写入的预览 When 预览 Then 变更算得出来，写网关一次都没被调用。
func TestAutomationWrite_GivenPreview_ThenNothingIsWritten(t *testing.T) {
	h, aw, _ := setupAutomation(t)
	req := &agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, Id: 70,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: &agentrewire.CtlAutomation{
			Name: "renamed",
		}}},
		Fields: []string{"name"},
	}
	resp, err := h.do(t, fromAgentred, write(req), true)
	require.NoError(t, err)
	require.Len(t, resp.GetWrite().GetChanges(), 1)
	require.Len(t, resp.GetWrite().GetChanges()[0].GetFields(), 1)
	assert.Equal(t, "name", resp.GetWrite().GetChanges()[0].GetFields()[0].GetField())
	assert.Nil(t, aw.updateFields, "预览不落库")
}

// Given 未知 id / 试运行 / 没有执行设备 When 远程运行 Then 404 / 422，且不写收件箱。
func TestAutomationRun_GivenUsageProblems_ThenRefusedBeforeEnqueue(t *testing.T) {
	h, _, _ := setupAutomation(t)
	cases := map[string]struct {
		req    *AutomationRunRequest
		status int
	}{
		"未知":  {&AutomationRunRequest{AutomationID: 999}, http.StatusNotFound},
		"试运行": {&AutomationRunRequest{AutomationID: 70, DryRun: true}, http.StatusUnprocessableEntity},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := h.svc.RunAutomation(context.Background(), fromAgentred, c.req)
			require.Error(t, err)
			assert.Equal(t, c.status, statusOf(t, err))
		})
	}
}

// Given 一条执行设备不存在的自动化 When 远程运行 Then 422 并说明要指定设备。
func TestAutomationRun_GivenNoExecutionDevice_ThenUsageError(t *testing.T) {
	row := automationRow()
	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &p))
	p.ExecutionDeviceFingerprint = ""
	raw, _ := json.Marshal(p)
	row.Payload = string(raw)
	h := setupWith(t, append(fixtureRows(), row))
	_, err := h.svc.RunAutomation(context.Background(), fromAgentred, &AutomationRunRequest{AutomationID: 70})
	require.Error(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err))
}

// Given 一条可运行的自动化 When 账号执行器运行 Then 写一条 remote 收件箱事件，应答里带执行
// 设备的名字与在线态、状态是排队中。
func TestAutomationRun_GivenALiveAutomation_ThenEnqueuesRemoteAndAnswersSent(t *testing.T) {
	h, _, _ := setupAutomation(t)
	enqueued := &recordingInbox{}
	automation_svc.SetInbox(enqueued)
	t.Cleanup(func() { automation_svc.SetInbox(nil) })

	reply, err := h.svc.RunAutomation(context.Background(), fromAgentred,
		&AutomationRunRequest{AutomationID: 70})
	require.NoError(t, err)
	assert.Equal(t, "sent", reply.Outcome)
	assert.Equal(t, "queued", reply.Status)
	assert.Equal(t, "mac", reply.DeviceName)
	assert.True(t, reply.DeviceOnline)
	assert.Equal(t, "auto-1", enqueued.last.AutomationSyncID)
	assert.Equal(t, syncwire.AutomationEventSourceRemote, enqueued.last.Source)
}

type recordingInbox struct {
	last automation_svc.EnqueueInboxInput
}

func (r *recordingInbox) Enqueue(_ context.Context, in automation_svc.EnqueueInboxInput) (*syncwire.AutomationRunResult, error) {
	r.last = in
	return &syncwire.AutomationRunResult{EventID: "evt-1", Device: syncwire.AutomationRunDevice{
		Fingerprint: "fp-mac", Name: "mac", Online: true,
	}}, nil
}
func (r *recordingInbox) Claim(context.Context, automation_svc.ClaimInboxInput) (*syncwire.AutomationInboxClaim, error) {
	return &syncwire.AutomationInboxClaim{}, nil
}
func (r *recordingInbox) Ack(context.Context, automation_svc.AckInboxInput) error { return nil }
func (r *recordingInbox) Expire(context.Context) (automation_svc.InboxExpiryResult, error) {
	return automation_svc.InboxExpiryResult{}, nil
}

// 个人 token 的运行必须带 resources:write。
func TestAutomationRun_GivenAPersonalTokenWithoutScope_ThenForbidden(t *testing.T) {
	h, _, _ := setupAutomation(t)
	caller := Caller{UserID: userID, Kind: "personal_token", Scopes: []string{"read"}}
	_, err := h.svc.RunAutomation(context.Background(), caller, &AutomationRunRequest{AutomationID: 70})
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, statusOf(t, err))
}

// Given 变更清单里改了供应商或模型 When 预览写入 Then 展示的是提供方与模型的名字而不是数字 id；
// 同时 runsSvc.List 返回 (nil, nil) 时 Get 也不会空指针崩溃。
func TestAutomationPreview_GivenProviderAndModelChange_ThenFormatsNamesNotRawIDs(t *testing.T) {
	h, _, _ := setupAutomation(t)
	got, err := h.svc.Handle(context.Background(), fromAgentred, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{
			Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, Id: 70,
		}},
	}, false)
	require.NoError(t, err)
	cur := got.GetGet().GetResource().GetAutomation()
	require.NotZero(t, cur.GetProviderId())
	require.NotZero(t, cur.GetModelId())

	resp, err := h.svc.Handle(context.Background(), fromAgentred, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_Write{Write: &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AUTOMATION, Id: 70,
			Fields: []string{"providerId", "modelId"},
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{
				Automation: &agentrewire.CtlAutomation{ProviderId: 0, ModelId: 0},
			}},
		}},
	}, true)
	require.NoError(t, err)
	require.Len(t, resp.GetWrite().GetChanges(), 1)
	changes := map[string]string{}
	for _, f := range resp.GetWrite().GetChanges()[0].GetFields() {
		changes[f.GetField()] = f.GetBefore()
	}
	assert.Equal(t, "openrouter", changes["providerId"], "providerId 应展示供应商名而不是数字 id")
	assert.Equal(t, "openai/gpt-5.1", changes["modelId"], "modelId 应展示模型名而不是数字 id")
}
