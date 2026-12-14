package automation_entity

import (
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Given 一条远程触发事件 When 落成一行 Then 到期时刻是收到之后 24 小时，状态是待取，正文与
// 请求头原样保留，投影回契约时逐格一致。
func TestNewInboxEvent_GivenARemoteEvent_ThenTheRowRoundTrips(t *testing.T) {
	row, err := NewInboxEvent(7, "01JEVENT000000000000000001", "01JAUTOMATION000000000001",
		syncwire.AutomationEventSourceRemote, map[string]string{"X-GitHub-Event": "pull_request"},
		[]byte(`{"action":"opened"}`), testNow)
	require.NoError(t, err)

	assert.Equal(t, int64(7), row.UserID)
	assert.Equal(t, "01JEVENT000000000000000001", row.EventID)
	assert.Equal(t, "01JAUTOMATION000000000001", row.AutomationSyncID)
	assert.Equal(t, syncwire.AutomationEventSourceRemote, row.Source)
	assert.Equal(t, testNow, row.ReceivedAt)
	assert.Equal(t, testNow+syncwire.AutomationEventRetentionMs, row.ExpiresAt)
	assert.Equal(t, InboxEventStatePending, row.State)
	assert.Empty(t, row.ClaimedBy)
	assert.Zero(t, row.ClaimedUntil)

	event := row.TriggerEvent()
	assert.Equal(t, row.EventID, event.EventID)
	assert.Equal(t, row.AutomationSyncID, event.AutomationSyncID)
	assert.Equal(t, row.Source, event.Source)
	assert.Equal(t, row.ReceivedAt, event.ReceivedAt)
	assert.Equal(t, map[string]string{"X-GitHub-Event": "pull_request"}, event.Headers)
	assert.JSONEq(t, `{"action":"opened"}`, string(event.Body))
}

// Given 请求体不是 JSON（Webhook 收了任意正文） When 落库 Then 存成 JSON 字符串，读回来还是
// 同一段原文 —— 契约说的「非 JSON 存为字符串」是这一格。
func TestNewInboxEvent_GivenANonJSONBody_ThenStoredAsAString(t *testing.T) {
	row, err := NewInboxEvent(7, "01JEVENT000000000000000002", "01JAUTOMATION000000000001",
		syncwire.AutomationEventSourceWebhook, nil, []byte("hello=world"), testNow)
	require.NoError(t, err)

	assert.JSONEq(t, `"hello=world"`, row.BodyJSON)
	assert.JSONEq(t, `"hello=world"`, string(row.TriggerEvent().Body))
	assert.Equal(t, map[string]string{}, row.TriggerEvent().Headers, "没有请求头时是 {}，不是 null")
}

// Given 空请求体 When 落库 Then 存 JSON 的 null，读回来也是 null。
func TestNewInboxEvent_GivenAnEmptyBody_ThenStoredAsNull(t *testing.T) {
	row, err := NewInboxEvent(7, "01JEVENT000000000000000003", "01JAUTOMATION000000000001",
		syncwire.AutomationEventSourceRemote, nil, nil, testNow)
	require.NoError(t, err)

	assert.JSONEq(t, "null", row.BodyJSON)
	assert.JSONEq(t, "null", string(row.TriggerEvent().Body))
}

// Given 不合契约的输入 When 造一行 Then 逐条拒掉，错误只说是哪个字段（不带取值）。
func TestNewInboxEvent_GivenInvalidInput_ThenRejected(t *testing.T) {
	oversize := make([]byte, syncwire.AutomationEventBodyLimit+1)
	tests := []struct {
		name    string
		userID  int64
		eventID string
		syncID  string
		source  string
		body    []byte
		field   string
	}{
		{name: "no user", userID: 0, eventID: "01JEVENT", syncID: "01JAUTO",
			source: syncwire.AutomationEventSourceRemote, field: "user_id"},
		{name: "no event id", userID: 7, syncID: "01JAUTO",
			source: syncwire.AutomationEventSourceRemote, field: "event_id"},
		{name: "event id has a space", userID: 7, eventID: "01J EVENT", syncID: "01JAUTO",
			source: syncwire.AutomationEventSourceRemote, field: "event_id"},
		{name: "event id too long", userID: 7, eventID: string(make([]byte, MaxInboxEventIDBytes+1)),
			syncID: "01JAUTO", source: syncwire.AutomationEventSourceRemote, field: "event_id"},
		{name: "no automation", userID: 7, eventID: "01JEVENT",
			source: syncwire.AutomationEventSourceRemote, field: "automation_sync_id"},
		{name: "unknown source", userID: 7, eventID: "01JEVENT", syncID: "01JAUTO",
			source: "manual", field: "source"},
		{name: "body too large", userID: 7, eventID: "01JEVENT", syncID: "01JAUTO",
			source: syncwire.AutomationEventSourceWebhook, body: oversize, field: "body"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewInboxEvent(tt.userID, tt.eventID, tt.syncID, tt.source, nil, tt.body, testNow)
			require.ErrorIs(t, err, ErrInboxEventInvalid)
			assert.Equal(t, tt.field, InvalidInboxField(err))
		})
	}
}

// Given 库里那一行的正文被外部改坏 When 投影 Then 不 panic：请求头交回空表，正文原样交出。
func TestInboxEvent_GivenADamagedHeadersJSON_ThenTriggerEventFallsBackToEmpty(t *testing.T) {
	row := &InboxEvent{
		EventID: "01JEVENT", AutomationSyncID: "01JAUTO",
		Source: syncwire.AutomationEventSourceRemote, HeadersJSON: "not json", BodyJSON: "{}",
	}
	event := row.TriggerEvent()
	assert.Empty(t, event.Headers)
	assert.True(t, json.Valid(event.Body))
}

// Given 一个时刻 When 生成事件标识与运行标识 Then 都是可解析的 ULID，且按时间单调可排：
// 排查时同一批事件、记录直接按标识就能看出先后。
func TestNewIDs_GivenATimestamp_ThenOrderedULIDs(t *testing.T) {
	earlier := NewInboxEventID(testNow)
	later := NewInboxEventID(testNow + 1000)
	_, err := ulid.Parse(earlier)
	require.NoError(t, err)
	assert.Less(t, earlier, later)
	assert.Len(t, NewRunUID(testNow), len(earlier))
}
