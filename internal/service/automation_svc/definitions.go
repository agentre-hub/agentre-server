package automation_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/robfig/cron/v3"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

// 自动化定义在 server 侧的写通道。定义住在 sync_objects 里（kind=automation），
// 与组织面 / 看板走同一条服务端直写通道：账号级序列给版本号、删除落墓碑、改只覆盖请求
// 明确涉及的键；校验在这里做，web 控制台与 agrctl 账号执行器共用同一份。
//
// 这里**只存定义**：server 不执行自动化、不跑脚本、不开会话。密钥环境变量在 server 上
// 只有键与「是否密钥」，值永远留在执行设备上；带值写密钥一律拒绝。

// DefaultAutomationTimezone 与桌面端新建时的默认值一致。
const DefaultAutomationTimezone = "Asia/Shanghai"

// DefaultAutomationInterpreter 与桌面端新建时的默认解释器一致。
const DefaultAutomationInterpreter = "bash"

// ValidAutomationInterpreters 是数据源脚本允许声明的解释器，与桌面端
// automation_entity.ValidInterpreters 同一份 allowlist。
var ValidAutomationInterpreters = map[string]struct{}{
	"bash": {}, "sh": {}, "node": {}, "python": {}, "pwsh": {}, "powershell": {}, "cmd": {},
}

// automationCronParser 只接受 5 段（分 时 日 月 周），与桌面端调度器同一套规则。
var automationCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// AutomationDefinitionEnv 是定义里的一项环境变量。密钥项没有值：server 上只存键与标记。
type AutomationDefinitionEnv struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret"`
}

// AutomationDefinition 是一条自动化定义的只读视图。
type AutomationDefinition struct {
	SyncID  string `json:"sync_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`

	ExecutionDeviceFingerprint string `json:"execution_device_fingerprint"`

	ScheduleEnabled  bool   `json:"schedule_enabled"`
	ScheduleCron     string `json:"schedule_cron"`
	ScheduleTimezone string `json:"schedule_timezone"`

	WebhookEnabled bool `json:"webhook_enabled"`

	SourceEnabled         bool                      `json:"source_enabled"`
	SourceInterpreter     string                    `json:"source_interpreter"`
	SourceInterpreterPath string                    `json:"source_interpreter_path"`
	SourceScript          string                    `json:"source_script"`
	SourceEnv             []AutomationDefinitionEnv `json:"source_env"`

	ProjectSyncID            string `json:"project_sync_id,omitempty"`
	AgentSyncID              string `json:"agent_sync_id,omitempty"`
	EngineProfileSyncID      string `json:"engine_profile_sync_id,omitempty"`
	SessionDeviceFingerprint string `json:"session_device_fingerprint"`
	LLMProviderKey           string `json:"llm_provider_key,omitempty"`
	LLMModelKey              string `json:"llm_model_key,omitempty"`
	PermissionMode           string `json:"permission_mode,omitempty"`
	Prompt                   string `json:"prompt"`
}

// AutomationWriteResult 是一次定义写入的回执：同步标识、server 行 id 与版本号。
type AutomationWriteResult struct {
	SyncID  string `json:"sync_id"`
	ID      int64  `json:"id"`
	Version int64  `json:"version"`
}

// DefinitionSvc 是自动化定义的读写服务。web 控制台与 agrctl 账号执行器都经它落库，
// 校验因此只有这一份。
type DefinitionSvc interface {
	List(ctx context.Context, userID int64) ([]*AutomationDefinition, error)
	Get(ctx context.Context, userID int64, syncID string) (*AutomationDefinition, error)
	Create(ctx context.Context, userID int64, fields map[string]any) (*AutomationWriteResult, error)
	Update(ctx context.Context, userID int64, syncID string, fields map[string]any) (*AutomationWriteResult, error)
	Delete(ctx context.Context, userID int64, syncID string) (*AutomationWriteResult, error)
	SetEnabled(ctx context.Context, userID int64, syncID string, enabled bool) (*AutomationWriteResult, error)
}

type definitionSvc struct {
	now func() int64
}

var defaultDefinitions DefinitionSvc = &definitionSvc{now: func() int64 { return time.Now().UnixMilli() }}

// Definitions 取自动化定义服务。
func Definitions() DefinitionSvc { return defaultDefinitions }

// SetDefinitions 让控制器与接口测试注入替身；传 nil 恢复成默认实现。
func SetDefinitions(s DefinitionSvc) {
	if s == nil {
		s = &definitionSvc{now: func() int64 { return time.Now().UnixMilli() }}
	}
	defaultDefinitions = s
}

func (s *definitionSvc) List(ctx context.Context, userID int64) ([]*AutomationDefinition, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindAutomation})
	if err != nil {
		return nil, err
	}
	out := make([]*AutomationDefinition, 0, len(rows))
	for _, row := range rows {
		if payload, ok := automationPayload(row); ok {
			out = append(out, definitionOf(row.SyncID, payload))
		}
	}
	return out, nil
}

func (s *definitionSvc) Get(ctx context.Context, userID int64, syncID string) (*AutomationDefinition, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	if payload, ok := automationPayload(row); ok {
		return definitionOf(row.SyncID, payload), nil
	}
	return nil, i18n.NewNotFoundError(ctx, code.NotFound)
}

func (s *definitionSvc) Create(ctx context.Context, userID int64, fields map[string]any) (*AutomationWriteResult, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	fields = normalizeDefinitionFields(fields, true)
	payload, err := orgwrite.NewPayload(sync_entity.KindAutomation, fields)
	if err != nil {
		return nil, err
	}
	var res *AutomationWriteResult
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		if err := validateAutomationPayload(ctx, userID, payload, "", fields); err != nil {
			return err
		}
		version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
		if err != nil {
			return err
		}
		now := s.now()
		row := &sync_entity.SyncObject{
			UserID: userID, Kind: sync_entity.KindAutomation, SyncID: orgwrite.NewSyncID(now),
			Payload: payload, Version: version, SyncUpdatedAt: now,
			OriginFingerprint: orgwrite.ServerOriginFingerprint, Createtime: now, Updatetime: now,
		}
		if err := sync_repo.SyncObject().Save(ctx, row); err != nil {
			return err
		}
		res = &AutomationWriteResult{SyncID: row.SyncID, ID: row.ID, Version: version}
		return nil
	}); err != nil {
		return nil, err
	}
	accountchan_svc.BroadcastBestEffort(ctx, userID, res.Version)
	logger.Ctx(ctx).Info("automation_svc.Create: automation created from the console",
		zap.Int64("userId", userID), zap.String("syncId", res.SyncID),
		zap.Int64("version", res.Version), zap.Strings("fields", orgwrite.KeysOf(fields)))
	return res, nil
}

func (s *definitionSvc) Update(ctx context.Context, userID int64, syncID string, fields map[string]any) (*AutomationWriteResult, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	fields = normalizeDefinitionFields(fields, false)
	var res *AutomationWriteResult
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := lockAutomationRow(ctx, userID, syncID)
		if err != nil {
			return err
		}
		payload, err := orgwrite.MergeFields(row.Payload, fields)
		if err != nil {
			return err
		}
		if err := validateAutomationPayload(ctx, userID, payload, syncID, fields); err != nil {
			return err
		}
		row.Payload = payload
		if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
			return err
		}
		res = &AutomationWriteResult{SyncID: row.SyncID, ID: row.ID, Version: row.Version}
		return nil
	}); err != nil {
		return nil, err
	}
	accountchan_svc.BroadcastBestEffort(ctx, userID, res.Version)
	logger.Ctx(ctx).Info("automation_svc.Update: automation updated from the console",
		zap.Int64("userId", userID), zap.String("syncId", res.SyncID),
		zap.Int64("version", res.Version), zap.Strings("fields", orgwrite.KeysOf(fields)))
	return res, nil
}

func (s *definitionSvc) Delete(ctx context.Context, userID int64, syncID string) (*AutomationWriteResult, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	var res *AutomationWriteResult
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := lockAutomationRow(ctx, userID, syncID)
		if err != nil {
			return err
		}
		row.DeletedAt = s.now()
		if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
			return err
		}
		res = &AutomationWriteResult{SyncID: row.SyncID, ID: row.ID, Version: row.Version}
		return nil
	}); err != nil {
		return nil, err
	}
	accountchan_svc.BroadcastBestEffort(ctx, userID, res.Version)
	logger.Ctx(ctx).Info("automation_svc.Delete: automation tombstoned from the console",
		zap.Int64("userId", userID), zap.String("syncId", res.SyncID), zap.Int64("version", res.Version))
	return res, nil
}

func (s *definitionSvc) SetEnabled(
	ctx context.Context, userID int64, syncID string, enabled bool,
) (*AutomationWriteResult, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	var res *AutomationWriteResult
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := lockAutomationRow(ctx, userID, syncID)
		if err != nil {
			return err
		}
		// 启停只改一个开关：与桌面端 SetEnabled 同口径，不拿整份定义再校验一遍——一条引用的
		// Agent 刚好被删掉的自动化仍然要被能停掉。
		payload, err := orgwrite.MergeFields(row.Payload, map[string]any{"enabled": enabled})
		if err != nil {
			return err
		}
		row.Payload = payload
		if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
			return err
		}
		res = &AutomationWriteResult{SyncID: row.SyncID, ID: row.ID, Version: row.Version}
		return nil
	}); err != nil {
		return nil, err
	}
	accountchan_svc.BroadcastBestEffort(ctx, userID, res.Version)
	logger.Ctx(ctx).Info("automation_svc.SetEnabled: automation enabled flag changed",
		zap.Int64("userId", userID), zap.String("syncId", res.SyncID), zap.Bool("enabled", enabled))
	return res, nil
}

// lockAutomationRow 在写入事务里带行锁取出要写的那一行：行在当前账号下不存在、类型不符
// 或已是墓碑一律 404 / 409（与组织面同一套判据）。只能在事务里调用。
func lockAutomationRow(ctx context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
	if syncID == "" {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Kind != sync_entity.KindAutomation {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if row.IsDeleted() {
		return nil, i18n.NewError(ctx, code.OrgObjectDeleted)
	}
	return row, nil
}

// normalizeDefinitionFields 补上新建时的默认值并修剪几个文本键。update 只在请求真的
// 提到那个键时动手——没提到的键不能被默认值覆盖回去。
func normalizeDefinitionFields(fields map[string]any, create bool) map[string]any {
	out := make(map[string]any, len(fields)+6)
	for k, v := range fields {
		out[k] = v
	}
	trim := func(key string) {
		if v, ok := out[key]; ok {
			s, _ := v.(string)
			out[key] = strings.TrimSpace(s)
		}
	}
	trim("name")
	trim("schedule_cron")
	trim("schedule_timezone")
	trim("source_interpreter")
	trim("source_interpreter_path")
	trim("permission_mode")
	trim("execution_device_fingerprint")
	trim("session_device_fingerprint")
	trim("agent_sync_id")
	trim("project_sync_id")
	trim("engine_profile_sync_id")
	trim("llm_provider_key")
	trim("llm_model_key")
	if v, ok := out["schedule_timezone"]; ok && strings.TrimSpace(toString(v)) == "" {
		out["schedule_timezone"] = DefaultAutomationTimezone
	}
	if v, ok := out["source_interpreter"]; ok && strings.TrimSpace(toString(v)) == "" {
		out["source_interpreter"] = DefaultAutomationInterpreter
	}
	if create {
		if _, ok := out["schedule_timezone"]; !ok {
			out["schedule_timezone"] = DefaultAutomationTimezone
		}
		if _, ok := out["source_interpreter"]; !ok {
			out["source_interpreter"] = DefaultAutomationInterpreter
		}
	}
	return out
}

// definitionRefKinds 是一次校验要读的同步组：自动化用来查重名，其余用来核对本次请求
// 提到的引用。
var definitionRefKinds = []string{
	sync_entity.KindAutomation, sync_entity.KindAgent, sync_entity.KindProject,
	sync_entity.KindLLMProvider, syncwire.KindEngineProfile,
}

// validateAutomationPayload 校验合并后的完整定义。syncID 是 update 的那一行（名称唯一性
// 排除它自己），create 传空；fields 是**这次请求真正提到的键**，引用只在提到时才核对，
// 这样引用的 Agent / 设备消失后，改名、修提示词、停用仍然做得成。
func validateAutomationPayload(
	ctx context.Context, userID int64, payload, syncID string, fields map[string]any,
) error {
	var p syncwire.AutomationPayload
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return invalidAutomation(ctx, code.InvalidParameter)
	}
	if strings.TrimSpace(p.Name) == "" {
		return invalidAutomation(ctx, code.AutomationNameRequired)
	}
	if strings.TrimSpace(p.AgentSyncID) == "" {
		return invalidAutomation(ctx, code.AutomationAgentRequired)
	}
	if strings.TrimSpace(p.Prompt) == "" {
		return invalidAutomation(ctx, code.AutomationPromptRequired)
	}
	if strings.TrimSpace(p.ExecutionDeviceFingerprint) == "" {
		return invalidAutomation(ctx, code.AutomationExecutionDeviceRequired)
	}
	if p.ScheduleEnabled {
		if err := validateSchedule(ctx, p.ScheduleCron, p.ScheduleTimezone); err != nil {
			return err
		}
	}
	if p.SourceEnabled {
		if _, ok := ValidAutomationInterpreters[strings.TrimSpace(p.SourceInterpreter)]; !ok {
			return invalidAutomation(ctx, code.AutomationInvalidInterpreter)
		}
		if strings.TrimSpace(p.SourceScript) == "" {
			return invalidAutomation(ctx, code.AutomationScriptRequired)
		}
	}
	for _, env := range p.SourceEnv {
		key := strings.TrimSpace(env.Key)
		if key == "" {
			return invalidAutomation(ctx, code.AutomationInvalidEnv)
		}
		if env.Secret && env.Value != "" {
			return invalidAutomation(ctx, code.AutomationSecretValueRefused, key)
		}
	}

	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, definitionRefKinds)
	if err != nil {
		return err
	}
	live := map[string]map[string]*sync_entity.SyncObject{}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		if live[row.Kind] == nil {
			live[row.Kind] = map[string]*sync_entity.SyncObject{}
		}
		live[row.Kind][row.SyncID] = row
	}
	mentioned := func(key string) (string, bool) {
		raw, ok := fields[key]
		if !ok {
			return "", false
		}
		return strings.TrimSpace(toString(raw)), true
	}

	if name, ok := mentioned("name"); ok {
		for _, row := range live[sync_entity.KindAutomation] {
			if row.SyncID == syncID {
				continue
			}
			var other syncwire.AutomationPayload
			if json.Unmarshal([]byte(row.Payload), &other) == nil &&
				strings.TrimSpace(other.Name) == name {
				return invalidAutomation(ctx, code.AutomationNameDuplicated)
			}
		}
	}
	if agent, ok := mentioned("agent_sync_id"); ok && agent != "" {
		if live[sync_entity.KindAgent][agent] == nil {
			return invalidAutomation(ctx, code.AutomationAgentNotFound)
		}
	}
	if fingerprint, ok := mentioned("execution_device_fingerprint"); ok && fingerprint != "" {
		device, err := device_repo.Device().FindByFingerprint(ctx, userID, fingerprint)
		if err != nil {
			return err
		}
		if !device.UsableBy(userID) || device.Kind != device_entity.KindDesktop {
			return invalidAutomation(ctx, code.AutomationExecutionDeviceInvalid)
		}
	}
	if fingerprint, ok := mentioned("session_device_fingerprint"); ok && fingerprint != "" {
		session, err := device_repo.Device().FindByFingerprint(ctx, userID, fingerprint)
		if err != nil {
			return err
		}
		if !session.UsableBy(userID) || !device_entity.RunsSessions(session.Kind) {
			return invalidAutomation(ctx, code.AutomationSessionDeviceInvalid)
		}
	}
	for key, ref := range map[string]struct {
		kind string
		code int
	}{
		"project_sync_id":        {sync_entity.KindProject, code.AutomationProjectNotFound},
		"engine_profile_sync_id": {syncwire.KindEngineProfile, code.AutomationEngineProfileNotFound},
		"llm_provider_key":       {sync_entity.KindLLMProvider, code.AutomationProviderNotFound},
	} {
		value, ok := mentioned(key)
		if !ok || value == "" {
			continue
		}
		if live[ref.kind][value] == nil {
			return invalidAutomation(ctx, ref.code)
		}
	}
	_, providerMentioned := mentioned("llm_provider_key")
	_, modelMentioned := mentioned("llm_model_key")
	if model := strings.TrimSpace(p.LLMModelKey); (modelMentioned || providerMentioned) && model != "" {
		provider := live[sync_entity.KindLLMProvider][strings.TrimSpace(p.LLMProviderKey)]
		if provider == nil || !providerHasModel(ctx, userID, provider, model) {
			return invalidAutomation(ctx, code.AutomationModelNotFound)
		}
	}
	return nil
}

// providerHasModel 在供应商载荷的模型列表里找 model_key。供应商载荷落库时是密文，先按
// 生产路径解开；打不开或解出来不是这个形状时按「没有这个模型」处理，绝不猜。
func providerHasModel(ctx context.Context, userID int64, row *sync_entity.SyncObject, modelKey string) bool {
	plain := row.Payload
	if cipher := providerkey.Default(); cipher != nil {
		if opened, err := providerkey.OpenPayload(cipher, providerkey.Ref{
			UserID: userID, SyncID: row.SyncID,
		}, row.Payload); err == nil {
			plain = opened
		}
	}
	var p syncwire.LLMProviderPayload
	if json.Unmarshal([]byte(plain), &p) != nil {
		return false
	}
	for _, model := range p.Models {
		if strings.TrimSpace(model.ModelKey) == modelKey {
			return true
		}
	}
	return false
}

func validateSchedule(ctx context.Context, expr, timezone string) error {
	location, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil {
		return invalidAutomation(ctx, code.AutomationInvalidTimezone)
	}
	schedule, err := automationCronParser.Parse(strings.TrimSpace(expr))
	if err != nil {
		return invalidAutomation(ctx, code.AutomationInvalidSchedule)
	}
	if schedule.Next(time.Now().In(location)).IsZero() {
		return invalidAutomation(ctx, code.AutomationInvalidSchedule)
	}
	return nil
}

// invalidAutomation 是一条可读的定义拒绝：422 + 自己的错误码，文案由语言包给出。参数只
// 用来点名密钥环境变量的**键**，调用方绝不传值。
func invalidAutomation(ctx context.Context, c int, args ...any) error {
	return i18n.NewErrorWithStatus(ctx, http.StatusUnprocessableEntity, c, args...)
}

func definitionOf(syncID string, p *syncwire.AutomationPayload) *AutomationDefinition {
	if p == nil {
		return nil
	}
	out := &AutomationDefinition{
		SyncID: syncID, Name: p.Name, Enabled: p.Enabled,
		ExecutionDeviceFingerprint: p.ExecutionDeviceFingerprint,
		ScheduleEnabled:            p.ScheduleEnabled, ScheduleCron: p.ScheduleCron,
		ScheduleTimezone: p.ScheduleTimezone, WebhookEnabled: p.WebhookEnabled,
		SourceEnabled: p.SourceEnabled, SourceInterpreter: p.SourceInterpreter,
		SourceInterpreterPath: p.SourceInterpreterPath, SourceScript: p.SourceScript,
		ProjectSyncID: p.ProjectSyncID, AgentSyncID: p.AgentSyncID,
		EngineProfileSyncID: p.EngineProfileSyncID, SessionDeviceFingerprint: p.SessionDeviceFingerprint,
		LLMProviderKey: p.LLMProviderKey, LLMModelKey: p.LLMModelKey,
		PermissionMode: p.PermissionMode, Prompt: p.Prompt,
	}
	for _, env := range p.SourceEnv {
		item := AutomationDefinitionEnv{Key: env.Key, Secret: env.Secret}
		if !env.Secret {
			item.Value = env.Value
		}
		out.SourceEnv = append(out.SourceEnv, item)
	}
	return out
}

func toString(v any) string {
	s, _ := v.(string)
	return s
}
