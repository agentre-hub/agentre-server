package automation_entity

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/oklog/ulid/v2"
)

// 收件箱事件的状态。只有两种：等执行设备来取，和已经被某台设备取走（租约期内不再交给
// 别人）。确认（ack）是把行删掉，所以没有「已处理」这种终态。
const (
	InboxEventStatePending = "pending"
	InboxEventStateClaimed = "claimed"
)

const (
	// MaxPendingInboxEventsPerAutomation 是一条自动化在收件箱里最多排多少条事件（规格
	// 2026-12-10-automation「触发收件箱」）。执行设备离线 24 小时、一次 Webhook 每个事件
	// 一条，500 条已经远超正常量；再往上堆只会让这一条自动化的取件、过期与删除都变慢。
	// 超了拒新事件（429），不丢已排队的。
	MaxPendingInboxEventsPerAutomation = 500
	// MaxInboxEventIDBytes 是事件标识的字节上限。server 用 ULID（26 字符）生成，留出余量
	// 给将来的生成器换形状；它是 (账号, 事件标识) 唯一键的一半，必须有界。
	MaxInboxEventIDBytes = 64
	// MaxInboxAutomationSyncIDBytes 与 sync_objects.sync_id 的列宽一致。
	MaxInboxAutomationSyncIDBytes = 255
)

// ErrInboxEventInvalid 表示一条收件箱事件不合契约。错误文本只说是哪个字段（不带取值）：
// 请求头与正文里有从外部拉来的内容，不能因为一条坏事件把它写进日志或响应。
var ErrInboxEventInvalid = errors.New("automation inbox event is invalid")

// InboxEvent 是 automation_inbox_events 的一行：一次远程 / Webhook 触发在 server 上的排队。
//
// 事件是**追加型队列**，不是同步对象：身份是 (账号, 事件标识)，由 server 生成；执行设备
// 认领后拿到 10 分钟租约，确认即删除。正文与请求头按契约原样保存，server 从不解析它们。
type InboxEvent struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// UserID 是事件所属账号，所有查询都按它圈定范围。
	UserID int64 `gorm:"column:user_id"`
	// EventID 是 server 生成的事件标识（ULID），与 UserID 一起构成身份。
	EventID string `gorm:"column:event_id"`
	// AutomationSyncID 指向 sync_objects 里那条 automation 的同步标识。它决定这条事件
	// 归哪台执行设备取——执行设备取自**当前**存活载荷，因此改了执行设备就自动转交。
	AutomationSyncID string `gorm:"column:automation_sync_id"`
	// Source 是 remote 或 webhook（与运行记录的触发来源同一套词表）。
	Source string `gorm:"column:source"`
	// HeadersJSON 是裁剪后的少数请求头（remote 事件为空对象）。
	HeadersJSON string `gorm:"column:headers"`
	// BodyJSON 是请求体原样：JSON 保留结构，非 JSON 存为字符串，没有正文存为 null。
	BodyJSON string `gorm:"column:body"`
	// ReceivedAt / ExpiresAt 是收到时刻与保留截止（收到之后 24 小时）。
	ReceivedAt int64 `gorm:"column:received_at"`
	ExpiresAt  int64 `gorm:"column:expires_at"`
	// State 是 pending / claimed；ClaimedBy 是租到它的设备指纹（取自凭据），
	// ClaimedUntil 是租约到期时刻。
	State        string `gorm:"column:state"`
	ClaimedBy    string `gorm:"column:claimed_by"`
	ClaimedUntil int64  `gorm:"column:claimed_until"`

	Createtime int64 `gorm:"column:createtime;default:0"`
	Updatetime int64 `gorm:"column:updatetime;default:0"`
}

func (*InboxEvent) TableName() string { return "automation_inbox_events" }

// NewInboxEventID 生成一条事件的标识。ULID 按收到时刻有序，排查时直接看得出先后；它只由
// server 生成，客户端提交的 id 一律不认。
func NewInboxEventID(nowMs int64) string {
	return ulid.MustNew(ulid.Timestamp(time.UnixMilli(nowMs)), ulid.DefaultEntropy()).String()
}

// NewInboxEvent 校验一条触发事件并落成一行。userID 是调用方账号（取自凭据），eventID 由
// server 生成，nowMs 是收到它的时刻。body 是请求体原文：合法 JSON 原样存，非 JSON 存成
// JSON 字符串（契约 AutomationTriggerEvent.Body 的定义），空正文存 JSON 的 null。
func NewInboxEvent(
	userID int64, eventID, automationSyncID, source string,
	headers map[string]string, body []byte, nowMs int64,
) (*InboxEvent, error) {
	if userID == 0 {
		return nil, invalidInbox("user_id")
	}
	if err := opaqueInbox("event_id", eventID, MaxInboxEventIDBytes); err != nil {
		return nil, err
	}
	if err := opaqueInbox("automation_sync_id", automationSyncID, MaxInboxAutomationSyncIDBytes); err != nil {
		return nil, err
	}
	if !IsKnownInboxSource(source) {
		return nil, invalidInbox("source")
	}
	if len(body) > syncwire.AutomationEventBodyLimit {
		return nil, invalidInbox("body")
	}
	encodedHeaders, err := encodeHeaders(headers)
	if err != nil {
		return nil, err
	}
	encodedBody, err := encodeEventBody(body)
	if err != nil {
		return nil, err
	}
	return &InboxEvent{
		UserID:           userID,
		EventID:          eventID,
		AutomationSyncID: automationSyncID,
		Source:           source,
		HeadersJSON:      encodedHeaders,
		BodyJSON:         encodedBody,
		ReceivedAt:       nowMs,
		ExpiresAt:        nowMs + syncwire.AutomationEventRetentionMs,
		State:            InboxEventStatePending,
		Createtime:       nowMs,
		Updatetime:       nowMs,
	}, nil
}

// TriggerEvent 把一行投影成契约结构。headers 解不开只可能被外部改坏，那时交回空表而不让
// 整次认领失败；正文原样交出（server 从不解析它）。
func (e *InboxEvent) TriggerEvent() syncwire.AutomationTriggerEvent {
	headers := map[string]string{}
	if strings.TrimSpace(e.HeadersJSON) != "" {
		_ = json.Unmarshal([]byte(e.HeadersJSON), &headers)
	}
	if headers == nil {
		headers = map[string]string{}
	}
	return syncwire.AutomationTriggerEvent{
		EventID:          e.EventID,
		AutomationSyncID: e.AutomationSyncID,
		Source:           e.Source,
		ReceivedAt:       e.ReceivedAt,
		Headers:          headers,
		Body:             json.RawMessage(e.BodyJSON),
	}
}

// IsKnownInboxSource 报告来源是否属于收件箱词表（只有 remote 与 webhook；定时与手动在
// 执行设备本地发生，不经过 server）。
func IsKnownInboxSource(source string) bool {
	switch source {
	case syncwire.AutomationEventSourceRemote, syncwire.AutomationEventSourceWebhook:
		return true
	default:
		return false
	}
}

// invalidInboxFieldError 是「哪个字段不合契约」。做成类型是为了让调用方把字段名拼成一句
// 给机器看的话，而不必去解错误文本。
type invalidInboxFieldError struct{ field string }

func (e *invalidInboxFieldError) Error() string {
	return "automation inbox event is invalid: " + e.field
}

func (e *invalidInboxFieldError) Is(target error) bool { return target == ErrInboxEventInvalid }

// InvalidInboxField 交回这条错误点名的字段；不是「不合契约」那一类时交回空串。
func InvalidInboxField(err error) string {
	var target *invalidInboxFieldError
	if errors.As(err, &target) {
		return target.field
	}
	return ""
}

// invalidInbox 造一条「哪个字段不合契约」的错误。不带取值。
func invalidInbox(field string) error { return &invalidInboxFieldError{field: field} }

// opaqueInbox 判一个客户端自带的不透明标识：非空、不超过 limit 字节、且只含可见 ASCII。
// 它进唯一键与 WHERE，逐字节比较，所以空白与控制字符在这里就挡掉。
func opaqueInbox(field, value string, limit int) error {
	if value == "" || len(value) > limit {
		return invalidInbox(field)
	}
	for i := range len(value) {
		if value[i] <= ' ' || value[i] > '~' {
			return invalidInbox(field)
		}
	}
	return nil
}

// encodeHeaders 把请求头编成库里的 JSON。空表写成 `{}` 而不是 null：读的一端按对象解。
func encodeHeaders(headers map[string]string) (string, error) {
	if len(headers) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(headers)
	if err != nil {
		return "", invalidInbox("headers")
	}
	return string(raw), nil
}

// encodeEventBody 把请求体原文编成库里那一格 JSON：合法 JSON 原样保留（结构不变），非 JSON
// 存成 JSON 字符串，空正文存 null。
func encodeEventBody(body []byte) (string, error) {
	if len(body) == 0 {
		return "null", nil
	}
	if json.Valid(body) {
		return string(body), nil
	}
	raw, err := json.Marshal(string(body))
	if err != nil {
		return "", invalidInbox("body")
	}
	return string(raw), nil
}
