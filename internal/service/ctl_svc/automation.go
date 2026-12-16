package ctl_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/ctldoc"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// 自动化作为 ctl 资源：定义住在 sync_objects 里，读直接投影成 CtlAutomation；写经
// automation_svc 的定义通道（校验、重名、执行设备与同步通知都在那里）。Webhook 的开关与
// 地址只在界面管理，密钥环境变量的值只存在执行设备上——这两条是执行者必须自己守的。

// automationRecentRuns 是 get automation 带回的最近运行记录条数。
const automationRecentRuns = 5

// automationDoc 把一行自动化载荷投影成 ctl 文档。引用换成 server 执行器的数字 id：项目 /
// Agent / 引擎配置与其它资源同一套（同步对象的行 id），供应商 / 模型沿用 ctl 的派生 id。
func (st *state) automationDoc(r *sync_entity.SyncObject) *agentrewire.CtlAutomation {
	if r == nil || r.Kind != sync_entity.KindAutomation || r.IsDeleted() {
		return nil
	}
	var p syncwire.AutomationPayload
	if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return nil
	}
	doc := &agentrewire.CtlAutomation{
		Id: r.ID, SyncId: r.SyncID, Name: p.Name, Enabled: p.Enabled,
		ExecutionDevice: p.ExecutionDeviceFingerprint, Device: p.SessionDeviceFingerprint,
		ScheduleEnabled: p.ScheduleEnabled, Cron: p.ScheduleCron, Timezone: p.ScheduleTimezone,
		WebhookEnabled: p.WebhookEnabled,
		SourceEnabled:  p.SourceEnabled, Interpreter: p.SourceInterpreter,
		InterpreterPath: p.SourceInterpreterPath, Script: p.SourceScript,
		ProjectId: st.idOf(p.ProjectSyncID), AgentId: st.idOf(p.AgentSyncID),
		EngineId:       st.idOf(p.EngineProfileSyncID),
		ProviderId:     st.providerID(p.LLMProviderKey),
		ModelId:        st.modelIDOf(p.LLMProviderKey, p.LLMModelKey),
		PermissionMode: p.PermissionMode, Prompt: p.Prompt,
	}
	// 名字只是装饰：设备不在账号里时退回指纹。
	if doc.ExecutionDevice != "" {
		doc.ExecutionDeviceName = st.deviceName(doc.ExecutionDevice)
	}
	if doc.Device != "" {
		doc.DeviceName = st.deviceName(doc.Device)
	}
	for _, env := range p.SourceEnv {
		value := env.Value
		if env.Secret {
			// server 上根本没有密钥的值：读出来只能是空，绝不复用载荷里可能残留的旧值。
			value = ""
		}
		doc.Env = append(doc.Env, &agentrewire.CtlAutomationEnv{
			Key: env.Key, Value: value, Secret: env.Secret,
		})
	}
	return doc
}

// providerID 把供应商的同步标识换成 ctl 的数字 id；查不到是 0（跟随）。
func (st *state) providerID(syncID string) int64 {
	row := st.bySync[syncID]
	if row == nil || row.Kind != sync_entity.KindLLMProvider {
		return 0
	}
	return row.ID
}

// afterRead 给读到的自动化补上运行记录：列表补「最近一次」，详情补最近 5 条。记录读不到
// 只记日志——定义本身仍然有用，不能因为 server 不可达就整条读失败。
func (s *ctlSvc) afterRead(ctx context.Context, userID int64, kind agentrewire.CtlKind, resp *agentrewire.CtlResponse) {
	if kind != agentrewire.CtlKind_CTL_KIND_AUTOMATION || resp == nil {
		return
	}
	runsSvc := automation_svc.Runs()
	if runsSvc == nil {
		return
	}
	if list := resp.GetList(); list != nil {
		last, err := runsSvc.LastRuns(ctx, userID)
		if err != nil || last == nil {
			if err != nil {
				logger.Ctx(ctx).Warn("ctl_svc.afterRead: read last runs failed", zap.Error(err))
			}
			return
		}
		bySyncID := make(map[string]syncwire.AutomationLastRun, len(last.Runs))
		for _, run := range last.Runs {
			bySyncID[run.AutomationSyncID] = run
		}
		for _, item := range list.GetItems() {
			if a := item.GetAutomation(); a != nil {
				if run, ok := bySyncID[a.GetSyncId()]; ok {
					a.LastRunStatus, a.LastRunAt = run.Status, run.FiredAt
				}
			}
		}
		return
	}
	doc := resp.GetGet().GetResource().GetAutomation()
	if doc == nil || doc.GetSyncId() == "" {
		return
	}
	runs, err := runsSvc.List(ctx, automation_svc.ListRunsInput{
		UserID: userID, AutomationSyncID: doc.GetSyncId(), Limit: automationRecentRuns,
	})
	if err != nil || runs == nil {
		if err != nil {
			logger.Ctx(ctx).Warn("ctl_svc.afterRead: read recent runs failed",
				zap.Int64("automationId", doc.GetId()), zap.Error(err))
		}
		return
	}
	for _, run := range runs.Runs {
		doc.RecentRuns = append(doc.RecentRuns, automationRunFromReport(run))
	}
	if len(runs.Runs) > 0 {
		doc.LastRunStatus, doc.LastRunAt = runs.Runs[0].Status, runs.Runs[0].FiredAt
	}
}

// automationRunFromReport 是运行记录摘要：状态、来源、时间、条目数、原因与会话；提示词不
// 重复下发（spec「agrctl」：最近 5 条运行记录带原因、不带提示词）。
func automationRunFromReport(run syncwire.AutomationRunReport) *agentrewire.CtlAutomationRun {
	return &agentrewire.CtlAutomationRun{
		RunUid: run.RunUID, Status: run.Status, Trigger: run.Trigger, FiredAt: run.FiredAt,
		DurationMs: run.DurationMs, ItemCount: int32(run.ItemCount), Reason: run.Reason,
		ConversationId: run.ConversationID, SessionTitle: run.SessionTitle,
	}
}

// resolveAutomationDevices 把两个设备引用（名字 / 指纹 / local）解析成承载者指纹，并把
// 引用换成同步载荷里的键。server 上没有「本机」这台机器：执行设备写 local / 本机 / auto
// 是用法错误，要指名一台桌面端。
func (w *kindWrite) resolveAutomationDevices(ctx context.Context, fields []string) error {
	a := w.next.GetAutomation()
	if a == nil {
		return nil
	}
	execRefs := w.st.executionDeviceRefs()
	sessionRefs := w.st.sessionDeviceRefs()
	has := func(field string) bool { return slices.Contains(fields, field) }

	if w.op() == agentrewire.CtlOp_CTL_OP_CREATE || has("executionDevice") {
		ref := strings.TrimSpace(a.GetExecutionDevice())
		if ctldoc.AutomationDeviceIsUnset(ref, ctldoc.AutomationExecutionDevice) {
			if ref != "" {
				return &Error{Status: http.StatusUnprocessableEntity,
					Msg: "this account has no local machine: name a device (one of its desktops) as the execution device"}
			}
			return &Error{Status: http.StatusUnprocessableEntity,
				Msg: "an automation needs an execution device: name one of this account's desktops"}
		}
		fingerprint, err := ctldoc.ResolveAutomationDevice(execRefs, ref, ctldoc.AutomationExecutionDevice)
		if err != nil {
			return &Error{Status: http.StatusUnprocessableEntity, Msg: err.Error()}
		}
		a.ExecutionDevice = fingerprint
	}
	if has("device") {
		ref := strings.TrimSpace(a.GetDevice())
		if ctldoc.AutomationDeviceIsUnset(ref, ctldoc.AutomationSessionDevice) {
			a.Device = ""
			return nil
		}
		fingerprint, err := ctldoc.ResolveAutomationDevice(sessionRefs, ref, ctldoc.AutomationSessionDevice)
		if err != nil {
			return &Error{Status: http.StatusUnprocessableEntity, Msg: err.Error()}
		}
		a.Device = fingerprint
	}
	return nil
}

// executionDeviceRefs 是执行设备的候选：账号里存活的桌面端（agentred 不能做执行设备）。
func (st *state) executionDeviceRefs() []ctldoc.DeviceRef {
	var refs []ctldoc.DeviceRef
	for _, d := range st.devices {
		if d.Kind != device_entity.KindDesktop || strings.TrimSpace(d.Fingerprint) == "" {
			continue
		}
		refs = append(refs, st.deviceRef(d, false))
	}
	return refs
}

// sessionDeviceRefs 是会话设备的候选：所有能跑会话的设备（桌面端 + agentred）。只有发起
// 请求的那台机器认 local 这个保留写法。
func (st *state) sessionDeviceRefs() []ctldoc.DeviceRef {
	var refs []ctldoc.DeviceRef
	for _, d := range st.devices {
		if !device_entity.RunsSessions(d.Kind) || strings.TrimSpace(d.Fingerprint) == "" {
			continue
		}
		refs = append(refs, st.deviceRef(d, true))
	}
	return refs
}

func (st *state) deviceRef(d *device_entity.Device, thisDevice bool) ctldoc.DeviceRef {
	ref := ctldoc.DeviceRef{
		ID: d.ID, Fingerprint: d.Fingerprint, Label: d.EffectiveName(),
		Names: []string{d.Name, d.DisplayName},
	}
	if thisDevice && st.caller != nil && st.caller.ID == d.ID {
		ref.Reserved = []string{"local", "本机", "this desktop"}
	}
	return ref
}

// checkAutomationSecretValues 拒绝任何带着值的密钥环境变量：值只能留在执行设备上，server
// 的库与日志里都不能出现。消息只点名键。
func checkAutomationSecretValues(ctx context.Context, a *agentrewire.CtlAutomation) error {
	for _, env := range a.GetEnv() {
		if env.GetSecret() && env.GetValue() != "" {
			return i18n.NewErrorWithStatus(ctx, http.StatusUnprocessableEntity,
				code.AutomationSecretValueRefused, strings.TrimSpace(env.GetKey()))
		}
	}
	return nil
}

// ---- 写 ----

func (w *kindWrite) automation(ctx context.Context) (int64, error) {
	svc := w.s.automationWriter()
	if w.op() == agentrewire.CtlOp_CTL_OP_DELETE {
		row := w.st.byID[w.cur.GetAutomation().GetId()]
		res, err := svc.Delete(ctx, w.st.userID, row.SyncID)
		if err != nil {
			return 0, err
		}
		return res.ID, nil
	}
	a := w.next.GetAutomation()
	fields, err := w.automationFields(a)
	if err != nil {
		return 0, err
	}
	if w.cur == nil {
		res, err := svc.Create(ctx, w.st.userID, fields)
		if err != nil {
			return 0, err
		}
		return res.ID, nil
	}
	row := w.st.byID[w.cur.GetAutomation().GetId()]
	res, err := svc.Update(ctx, w.st.userID, row.SyncID, fields)
	if err != nil {
		return 0, err
	}
	return res.ID, nil
}

// automationFields 把本次写入涉及的 ctl 字段翻译成同步载荷的键。只送请求里列出的字段：
// 没提到的键由服务层的读-合并-写原样留下，两个副本同时改不同字段才不会互相覆盖。
func (w *kindWrite) automationFields(a *agentrewire.CtlAutomation) (map[string]any, error) {
	fields := map[string]any{}
	setString := func(ctlField, payloadField, value string) {
		if w.fields[ctlField] {
			fields[payloadField] = strings.TrimSpace(value)
		}
	}
	if w.fields["name"] {
		fields["name"] = strings.TrimSpace(a.GetName())
	}
	if w.fields["enabled"] {
		fields["enabled"] = a.GetEnabled()
	}
	if w.fields["executionDevice"] {
		fields["execution_device_fingerprint"] = a.GetExecutionDevice()
	}
	if w.fields["scheduleEnabled"] {
		fields["schedule_enabled"] = a.GetScheduleEnabled()
	}
	if w.fields["cron"] {
		fields["schedule_cron"] = strings.TrimSpace(a.GetCron())
	}
	if w.fields["timezone"] {
		fields["schedule_timezone"] = strings.TrimSpace(a.GetTimezone())
	}
	if w.fields["sourceEnabled"] {
		fields["source_enabled"] = a.GetSourceEnabled()
	}
	if w.fields["interpreter"] {
		fields["source_interpreter"] = strings.TrimSpace(a.GetInterpreter())
	}
	if w.fields["interpreterPath"] {
		fields["source_interpreter_path"] = strings.TrimSpace(a.GetInterpreterPath())
	}
	if w.fields["script"] {
		fields["source_script"] = a.GetScript()
	}
	if w.fields["env"] {
		env := make([]any, 0, len(a.GetEnv()))
		for _, e := range a.GetEnv() {
			value := ""
			if !e.GetSecret() {
				value = e.GetValue()
			}
			env = append(env, map[string]any{"key": strings.TrimSpace(e.GetKey()), "value": value, "secret": e.GetSecret()})
		}
		fields["source_env"] = env
	}
	if w.fields["projectId"] {
		sid, err := w.syncOf(agentrewire.CtlKind_CTL_KIND_PROJECT, a.GetProjectId())
		if err != nil {
			return nil, err
		}
		fields["project_sync_id"] = sid
	}
	if w.fields["agentId"] {
		sid, err := w.syncOf(agentrewire.CtlKind_CTL_KIND_AGENT, a.GetAgentId())
		if err != nil {
			return nil, err
		}
		fields["agent_sync_id"] = sid
	}
	if w.fields["engineId"] {
		sid, err := w.syncOf(agentrewire.CtlKind_CTL_KIND_ENGINE, a.GetEngineId())
		if err != nil {
			return nil, err
		}
		fields["engine_profile_sync_id"] = sid
	}
	if w.fields["device"] {
		fields["session_device_fingerprint"] = a.GetDevice()
	}
	if w.fields["providerId"] {
		sid, err := w.syncOf(agentrewire.CtlKind_CTL_KIND_PROVIDER, a.GetProviderId())
		if err != nil {
			return nil, err
		}
		fields["llm_provider_key"] = sid
	}
	if w.fields["modelId"] {
		key := ""
		if id := a.GetModelId(); id != 0 {
			ref := w.st.modelByID(id)
			if ref == nil {
				return nil, notFound(agentrewire.CtlKind_CTL_KIND_MODEL, id)
			}
			key = ref.key
		}
		fields["llm_model_key"] = key
	}
	setString("permissionMode", "permission_mode", a.GetPermissionMode())
	if w.fields["prompt"] {
		fields["prompt"] = a.GetPrompt()
	}
	return fields, nil
}
