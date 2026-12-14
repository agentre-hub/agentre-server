// Package automation_entity 是「自动化」的运行记录在 server 一侧的落点：一次运行的一份
// 快照，由执行设备上报，server 只存与展示（规格 2026-12-10-automation「运行记录上报与
// 查看」）。
//
// 运行记录是**追加型日志**，不是可编辑实体：不进 sync_objects、没有版本号、不参与冲突
// 合并，身份是 (账号, run_uid)，同一 uid 的重复上报按 revision 只前进不后退。线上结构归
// 共享契约 syncwire.AutomationRunReport，本包只负责「收不收」与「怎么存」。
//
// 这个包刻意不带任何执行环境：没有环境变量值、脚本正文、Webhook 请求体与签名——那几样
// 只存在于执行设备上，契约里连字段都没有。
package automation_entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/google/uuid"
	"github.com/oklog/ulid/v2"
)

// 运行状态（与桌面端 automation_entity 的跨端词表逐字相同，spec「一次运行」）。上报的
// 原样字符串就是这里的值；server 不翻译、不改写。
const (
	RunStatusQueued         = "queued"          // 排队中
	RunStatusRunning        = "running"         // 运行中
	RunStatusWaiting        = "waiting"         // 等你处理
	RunStatusCompleted      = "completed"       // 完成
	RunStatusFailed         = "failed"          // 出错
	RunStatusStopped        = "stopped"         // 已停止
	RunStatusSkipped        = "skipped"         // 已跳过
	RunStatusNoItems        = "no_items"        // 无新条目
	RunStatusScriptFailed   = "script_failed"   // 脚本失败
	RunStatusDispatchFailed = "dispatch_failed" // 派发失败
	RunStatusExpired        = "expired"         // 已过期
)

// 触发来源（与桌面端同一套词表）。
const (
	TriggerSchedule = "schedule" // 定时
	TriggerManual   = "manual"   // 手动（执行设备本机）
	TriggerRemote   = "remote"   // 远程（网页端 / 非执行设备 / agrctl 账号模式）
	TriggerWebhook  = "webhook"  // Webhook 收件箱
)

// ActiveRunStatuses 是「还没收尾」的三个状态。保留策略要让这些记录排在最后才被删：
// 一次运行可能停在等你处理过夜，删掉它等于把用户手里的会话从列表里抹掉。
var ActiveRunStatuses = []string{RunStatusQueued, RunStatusRunning, RunStatusWaiting}

// 上限。正文类上限由共享契约定（syncwire），这里只补契约没管、而列本身装不下的两格。
const (
	// MaxRunItems 是一条记录里条目数的上限。一份上报正文上限是
	// syncwire.AutomationReportRequestLimit（2 MiB），真实条目远达不到这个数；它只用来
	// 挡住一个畸形计数值把一行撑爆。
	MaxRunItems = 2000
	// MaxRunUIDBytes 是运行标识的字节上限。执行设备用 ULID（26 字符），留出余量给
	// 将来的生成器换形状；它是唯一键的一半，必须有界。
	MaxRunUIDBytes = 64
	// MaxAutomationSyncIDBytes 与 sync_objects.sync_id 的列宽一致。
	MaxAutomationSyncIDBytes = 255
	// MaxSessionDeviceNameBytes 与 devices.name 的列宽一致：会话设备名是那台机器的名字。
	MaxSessionDeviceNameBytes = 255
	// MaxFingerprintBytes 与 sync_objects.agentred_fingerprint / devices.fingerprint 的列宽一致。
	MaxFingerprintBytes = 255
)

// ErrRunInvalid 表示一条运行记录不合契约。错误文本只说是哪个字段（不带取值）：记录里有从
// 外部拉来的内容，不能因为一条坏记录把它写进日志或响应。
var ErrRunInvalid = errors.New("automation run is invalid")

// Run 是 automation_runs 的一行：一条自动化的一次运行在 server 上的快照。
type Run struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// UserID 是记录所属账号，所有查询都按它圈定范围。
	UserID int64 `gorm:"column:user_id"`
	// RunUID 是执行设备给的稳定标识，与 UserID 一起构成身份（uk_automation_runs_identity）。
	RunUID string `gorm:"column:run_uid"`
	// AutomationSyncID 指向 sync_objects 里那条 automation 的同步标识。
	AutomationSyncID string `gorm:"column:automation_sync_id"`
	// DeviceFingerprint 是**最后上报**这条记录的设备（取自凭据）。执行设备被改成另一台
	// 之后，旧设备在它已经开出的那条记录上仍要能继续上报；判据就是这一列。
	DeviceFingerprint string `gorm:"column:device_fingerprint"`
	// Revision 由执行设备单调递增，是「较新的一版」的唯一判据。
	Revision int64 `gorm:"column:revision"`

	RunStatus     string `gorm:"column:run_status"`
	TriggerSource string `gorm:"column:trigger_source"`

	FiredAt    int64 `gorm:"column:fired_at"`
	StartedAt  int64 `gorm:"column:started_at"`
	FinishedAt int64 `gorm:"column:finished_at"`
	DurationMs int64 `gorm:"column:duration_ms"`

	ItemCount int `gorm:"column:item_count"`
	// ItemsJSON 是 syncwire.AutomationRunReportItem 的数组：只带标题与去重键，payload
	// 留在执行设备上。
	ItemsJSON string `gorm:"column:items"`
	// Prompt / Reason 是发出去的提示词与给人看的原因，按
	// syncwire.AutomationReportTextLimit 裁剪。列是 mediumtext：text 装不下 256 KiB。
	Prompt string `gorm:"column:prompt"`
	Reason string `gorm:"column:reason"`

	ConversationID           string `gorm:"column:conversation_id"`
	SessionTitle             string `gorm:"column:session_title"`
	SessionDeviceFingerprint string `gorm:"column:session_device_fingerprint"`
	SessionDeviceName        string `gorm:"column:session_device_name"`

	Createtime int64 `gorm:"column:createtime;default:0"`
	Updatetime int64 `gorm:"column:updatetime;default:0"`
}

func (*Run) TableName() string { return "automation_runs" }

// NewRunUID 生成一条运行记录的标识。它只由执行设备（或 server 的「已过期」记录）生成，
// 与 RunUID 的跨端语义一致：同一 uid 的重复上报按 revision 收敛。
func NewRunUID(nowMs int64) string {
	return ulid.MustNew(ulid.Timestamp(time.UnixMilli(nowMs)), ulid.DefaultEntropy()).String()
}

// NewRun 校验一份上报并落成一行。userID 是调用方账号，reporter 是调用方设备指纹（两者都
// 取自凭据，不来自请求体），nowMs 是 server 收到它的时刻。
func NewRun(userID int64, reporter string, report syncwire.AutomationRunReport, nowMs int64) (*Run, error) {
	if userID == 0 {
		return nil, invalid("user_id")
	}
	if err := opaque("run_uid", report.RunUID, MaxRunUIDBytes); err != nil {
		return nil, err
	}
	if err := opaque("automation_sync_id", report.AutomationSyncID, MaxAutomationSyncIDBytes); err != nil {
		return nil, err
	}
	if len(reporter) > MaxFingerprintBytes {
		return nil, invalid("device_fingerprint")
	}
	if report.Revision < 1 {
		return nil, invalid("revision")
	}
	if !IsKnownRunStatus(report.Status) {
		return nil, invalid("status")
	}
	if !IsKnownTriggerSource(report.Trigger) {
		return nil, invalid("trigger")
	}
	if report.FiredAt <= 0 {
		return nil, invalid("fired_at")
	}
	if report.StartedAt < 0 {
		return nil, invalid("started_at")
	}
	if report.FinishedAt < 0 {
		return nil, invalid("finished_at")
	}
	if report.DurationMs < 0 {
		return nil, invalid("duration_ms")
	}
	if report.ItemCount < 0 || report.ItemCount > MaxRunItems {
		return nil, invalid("item_count")
	}
	if len(report.Items) > MaxRunItems {
		return nil, invalid("items")
	}
	for _, item := range report.Items {
		// 标题是条目唯一必填的一格（spec「数据源脚本」）：空标题的条目在桌面端就被丢掉了。
		if strings.TrimSpace(item.Title) == "" {
			return nil, invalid("items")
		}
	}
	if len(report.SessionDeviceFingerprint) > MaxFingerprintBytes {
		return nil, invalid("session_device_fingerprint")
	}
	if len(report.SessionDeviceName) > MaxSessionDeviceNameBytes {
		return nil, invalid("session_device_name")
	}
	conversationID, err := canonicalConversationID(report.ConversationID)
	if err != nil {
		return nil, err
	}
	items, err := encodeItems(report.Items)
	if err != nil {
		return nil, err
	}
	return &Run{
		UserID:                   userID,
		RunUID:                   report.RunUID,
		AutomationSyncID:         report.AutomationSyncID,
		DeviceFingerprint:        reporter,
		Revision:                 report.Revision,
		RunStatus:                report.Status,
		TriggerSource:            report.Trigger,
		FiredAt:                  report.FiredAt,
		StartedAt:                report.StartedAt,
		FinishedAt:               report.FinishedAt,
		DurationMs:               report.DurationMs,
		ItemCount:                report.ItemCount,
		ItemsJSON:                items,
		Prompt:                   syncwire.TruncateAutomationReportText(report.Prompt),
		Reason:                   syncwire.TruncateAutomationReportText(report.Reason),
		ConversationID:           conversationID,
		SessionTitle:             report.SessionTitle,
		SessionDeviceFingerprint: report.SessionDeviceFingerprint,
		SessionDeviceName:        report.SessionDeviceName,
		Createtime:               nowMs,
		Updatetime:               nowMs,
	}, nil
}

// Report 把一行投影回契约结构。读出去的就是当初上报的那一份（条目除外——它们只带标题
// 与去重键）。
func (r *Run) Report() syncwire.AutomationRunReport {
	items, _ := r.DecodeItems()
	if items == nil {
		items = []syncwire.AutomationRunReportItem{}
	}
	return syncwire.AutomationRunReport{
		RunUID:                   r.RunUID,
		Revision:                 r.Revision,
		AutomationSyncID:         r.AutomationSyncID,
		Status:                   r.RunStatus,
		Trigger:                  r.TriggerSource,
		FiredAt:                  r.FiredAt,
		StartedAt:                r.StartedAt,
		FinishedAt:               r.FinishedAt,
		DurationMs:               r.DurationMs,
		ItemCount:                r.ItemCount,
		Items:                    items,
		Prompt:                   r.Prompt,
		Reason:                   r.Reason,
		ConversationID:           r.ConversationID,
		SessionTitle:             r.SessionTitle,
		SessionDeviceFingerprint: r.SessionDeviceFingerprint,
		SessionDeviceName:        r.SessionDeviceName,
	}
}

// LastRun 把一行投影成「每条自动化最近一次运行」的那一格。多副本与两端都只读这三格。
func (r *Run) LastRun() syncwire.AutomationLastRun {
	return syncwire.AutomationLastRun{
		AutomationSyncID: r.AutomationSyncID, Status: r.RunStatus, FiredAt: r.FiredAt,
	}
}

// DecodeItems 把落库的条目数组解回契约结构。落库的是本包刚编码过的同一份 JSON，
// 解不开只可能是数据被外部改坏了；那时交回空条目而不是让整页读失败。
func (r *Run) DecodeItems() ([]syncwire.AutomationRunReportItem, error) {
	var items []syncwire.AutomationRunReportItem
	if strings.TrimSpace(r.ItemsJSON) == "" {
		return items, nil
	}
	if err := json.Unmarshal([]byte(r.ItemsJSON), &items); err != nil {
		return nil, fmt.Errorf("%w: items", ErrRunInvalid)
	}
	return items, nil
}

// IsKnownRunStatus 报告状态是否属于跨端词表（空串不算）。
func IsKnownRunStatus(status string) bool {
	switch status {
	case RunStatusQueued, RunStatusRunning, RunStatusWaiting, RunStatusCompleted, RunStatusFailed,
		RunStatusStopped, RunStatusSkipped, RunStatusNoItems, RunStatusScriptFailed,
		RunStatusDispatchFailed, RunStatusExpired:
		return true
	default:
		return false
	}
}

// IsActiveRunStatus 报告这次运行是否还在进行（排队中 / 运行中 / 等你处理）。
func IsActiveRunStatus(status string) bool {
	switch status {
	case RunStatusQueued, RunStatusRunning, RunStatusWaiting:
		return true
	default:
		return false
	}
}

// IsTerminalRunStatus 报告这次运行是否已经收尾。
func IsTerminalRunStatus(status string) bool {
	return IsKnownRunStatus(status) && !IsActiveRunStatus(status)
}

// IsKnownTriggerSource 报告触发来源是否属于跨端词表（空串不算）。
func IsKnownTriggerSource(source string) bool {
	switch source {
	case TriggerSchedule, TriggerManual, TriggerRemote, TriggerWebhook:
		return true
	default:
		return false
	}
}

// invalidFieldError 是「哪个字段不合契约」。做成类型是为了让调用方能把字段名与 run_uid
// 拼成一句给机器看的话，而不必去解错误文本。
type invalidFieldError struct{ field string }

func (e *invalidFieldError) Error() string { return "automation run is invalid: " + e.field }

func (e *invalidFieldError) Is(target error) bool { return target == ErrRunInvalid }

// InvalidField 交回这条错误点名的字段；不是「不合契约」那一类时交回空串。
func InvalidField(err error) string {
	var target *invalidFieldError
	if errors.As(err, &target) {
		return target.field
	}
	return ""
}

// invalid 造一条「哪个字段不合契约」的错误。不带取值。
func invalid(field string) error { return &invalidFieldError{field: field} }

// opaque 判一个客户端自带的不透明标识：非空、不超过 limit 字节、且只含可见 ASCII。
// 标识进唯一键与 WHERE，逐字节比较，所以空白与控制字符在这里就挡掉，不留进库。
func opaque(field, value string, limit int) error {
	if value == "" || len(value) > limit {
		return invalid(field)
	}
	for i := range len(value) {
		if value[i] <= ' ' || value[i] > '~' {
			return invalid(field)
		}
	}
	return nil
}

// canonicalConversationID 把会话标识收敛成规范形式：空串（没有会话）原样留下，其余必须
// 是 uuid，存小写规范形式——它与 agent_session_saves.conversation_id 按字节比较。
func canonicalConversationID(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	parsed, err := uuid.Parse(value)
	if err != nil {
		return "", invalid("conversation_id")
	}
	return parsed.String(), nil
}

// encodeItems 把条目编码成库里的 JSON。空数组写成 `[]` 而不是 `null`：读的一端按数组解。
func encodeItems(items []syncwire.AutomationRunReportItem) (string, error) {
	if len(items) == 0 {
		return "[]", nil
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return "", invalid("items")
	}
	return string(raw), nil
}
