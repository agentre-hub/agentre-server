package automation_entity

import (
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testNow = int64(1700000009000)

// sampleReport 是一份契约完整的上报。用例只在它上面做减法，避免每条都手写一遍。
func sampleReport() syncwire.AutomationRunReport {
	return syncwire.AutomationRunReport{
		RunUID:           "01JRUN0000000000000000001",
		Revision:         2,
		AutomationSyncID: "01JAUTOMATION000000000001",
		Status:           "completed",
		Trigger:          "schedule",
		FiredAt:          1700000000000,
		StartedAt:        1700000001000,
		FinishedAt:       1700000008000,
		DurationMs:       7000,
		ItemCount:        2,
		Items: []syncwire.AutomationRunReportItem{
			{Title: "PR #1", DedupeKey: "gh-1"},
			{Title: "PR #2"},
		},
		Prompt:                   "review these\n- PR #1\n- PR #2",
		Reason:                   "",
		ConversationID:           "0f0a8d9c-1111-4c2b-9a3f-4b7f1f2c3d4e",
		SessionTitle:             "review · 12-10",
		SessionDeviceFingerprint: "fp-session",
		SessionDeviceName:        "mac",
	}
}

// Given 一份契约完整的上报 When 落成一行 Then 每一格都对上，且投影回上报时往返一致。
func TestNewRun_GivenACompleteReport_ThenTheRowRoundTrips(t *testing.T) {
	report := sampleReport()

	row, err := NewRun(7, "fp-exec", report, testNow)
	require.NoError(t, err)

	assert.Equal(t, int64(7), row.UserID)
	assert.Equal(t, "fp-exec", row.DeviceFingerprint, "上报设备取自凭据，不来自载荷")
	assert.Equal(t, report.RunUID, row.RunUID)
	assert.Equal(t, report.AutomationSyncID, row.AutomationSyncID)
	assert.Equal(t, report.Revision, row.Revision)
	assert.Equal(t, report.Status, row.RunStatus)
	assert.Equal(t, report.Trigger, row.TriggerSource)
	assert.Equal(t, report.FiredAt, row.FiredAt)
	assert.Equal(t, report.StartedAt, row.StartedAt)
	assert.Equal(t, report.FinishedAt, row.FinishedAt)
	assert.Equal(t, report.DurationMs, row.DurationMs)
	assert.Equal(t, report.ItemCount, row.ItemCount)
	assert.Equal(t, report.Prompt, row.Prompt)
	assert.Equal(t, report.ConversationID, row.ConversationID)
	assert.Equal(t, report.SessionTitle, row.SessionTitle)
	assert.Equal(t, report.SessionDeviceFingerprint, row.SessionDeviceFingerprint)
	assert.Equal(t, report.SessionDeviceName, row.SessionDeviceName)
	assert.Equal(t, testNow, row.Createtime)
	assert.Equal(t, testNow, row.Updatetime)

	// 条目只带标题与去重键：payload 与正文留在执行设备上。
	items, err := row.DecodeItems()
	require.NoError(t, err)
	assert.Equal(t, report.Items, items)

	back := row.Report()
	assert.Equal(t, report, back)
}

// Given 词表外的状态或触发来源 When 落库 Then 判为不合契约，且只说是哪个字段。
func TestNewRun_GivenAnUnknownStatusOrTrigger_ThenInvalid(t *testing.T) {
	t.Run("status", func(t *testing.T) {
		report := sampleReport()
		report.Status = "bogus"
		_, err := NewRun(7, "fp", report, testNow)
		require.ErrorIs(t, err, ErrRunInvalid)
		assert.Contains(t, err.Error(), "status")
		assert.NotContains(t, err.Error(), "bogus", "错误文本不带取值")
	})
	t.Run("trigger", func(t *testing.T) {
		report := sampleReport()
		report.Trigger = "cron"
		_, err := NewRun(7, "fp", report, testNow)
		require.ErrorIs(t, err, ErrRunInvalid)
		assert.Contains(t, err.Error(), "trigger")
	})
	t.Run("empty status", func(t *testing.T) {
		report := sampleReport()
		report.Status = ""
		_, err := NewRun(7, "fp", report, testNow)
		require.ErrorIs(t, err, ErrRunInvalid)
	})
}

// Given 坏掉的身份与时间 When 落库 Then 判为不合契约。运行标识是唯一键的一半，
// 它不能是任意串；修订号从 1 起，0 是「从没写过」那条路自己的占位。
func TestNewRun_GivenDamagedIdentityOrTimes_ThenInvalid(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*syncwire.AutomationRunReport)
		field  string
	}{
		{"empty run uid", func(r *syncwire.AutomationRunReport) { r.RunUID = "" }, "run_uid"},
		{"run uid with a space", func(r *syncwire.AutomationRunReport) { r.RunUID = "run uid" }, "run_uid"},
		{"run uid too long", func(r *syncwire.AutomationRunReport) { r.RunUID = strings.Repeat("a", 65) }, "run_uid"},
		{"empty automation", func(r *syncwire.AutomationRunReport) { r.AutomationSyncID = "" }, "automation_sync_id"},
		{"revision zero", func(r *syncwire.AutomationRunReport) { r.Revision = 0 }, "revision"},
		{"negative revision", func(r *syncwire.AutomationRunReport) { r.Revision = -1 }, "revision"},
		{"no fired_at", func(r *syncwire.AutomationRunReport) { r.FiredAt = 0 }, "fired_at"},
		{"negative fired_at", func(r *syncwire.AutomationRunReport) { r.FiredAt = -1 }, "fired_at"},
		{"negative started_at", func(r *syncwire.AutomationRunReport) { r.StartedAt = -1 }, "started_at"},
		{"negative finished_at", func(r *syncwire.AutomationRunReport) { r.FinishedAt = -1 }, "finished_at"},
		{"negative duration", func(r *syncwire.AutomationRunReport) { r.DurationMs = -1 }, "duration_ms"},
		{"negative item count", func(r *syncwire.AutomationRunReport) { r.ItemCount = -1 }, "item_count"},
		{"item count over the cap", func(r *syncwire.AutomationRunReport) { r.ItemCount = MaxRunItems + 1 }, "item_count"},
		{"an item without a title", func(r *syncwire.AutomationRunReport) { r.Items = []syncwire.AutomationRunReportItem{{}} }, "items"},
		{"too many items", func(r *syncwire.AutomationRunReport) {
			r.Items = make([]syncwire.AutomationRunReportItem, MaxRunItems+1)
			for i := range r.Items {
				r.Items[i].Title = "x"
			}
			r.ItemCount = MaxRunItems
		}, "items"},
		{"conversation id is not a uuid", func(r *syncwire.AutomationRunReport) { r.ConversationID = "not-a-uuid" }, "conversation_id"},
		{"session device name too long", func(r *syncwire.AutomationRunReport) {
			r.SessionDeviceName = strings.Repeat("n", MaxSessionDeviceNameBytes+1)
		}, "session_device_name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			report := sampleReport()
			tc.mutate(&report)
			_, err := NewRun(7, "fp", report, testNow)
			require.ErrorIs(t, err, ErrRunInvalid)
			assert.Contains(t, err.Error(), tc.field)
		})
	}
}

// Given 没有会话的记录（跳过 / 脚本失败 / 排队中） When 落库 Then 空会话标识不算错。
func TestNewRun_GivenARunWithoutASession_ThenAccepted(t *testing.T) {
	report := sampleReport()
	report.Status = "skipped"
	report.ConversationID = ""
	report.SessionTitle = ""
	report.SessionDeviceFingerprint = ""
	report.SessionDeviceName = ""
	report.Items = nil
	report.ItemCount = 0

	row, err := NewRun(7, "fp", report, testNow)
	require.NoError(t, err)
	assert.Empty(t, row.ConversationID)

	items, err := row.DecodeItems()
	require.NoError(t, err)
	assert.Empty(t, items)
	// 空条目投影回 []，不是 null：读的一端按数组解。
	report.Items = []syncwire.AutomationRunReportItem{}
	assert.Equal(t, report, row.Report())
}

// Given 会话标识是大写 uuid When 落库 Then 存成规范形式：它与索引里那份按字节比较。
func TestNewRun_GivenAnUppercaseUUID_ThenStoredCanonically(t *testing.T) {
	report := sampleReport()
	report.ConversationID = "0F0A8D9C-1111-4C2B-9A3F-4B7F1F2C3D4E"

	row, err := NewRun(7, "fp", report, testNow)
	require.NoError(t, err)
	assert.Equal(t, "0f0a8d9c-1111-4c2b-9a3f-4b7f1f2c3d4e", row.ConversationID)
}

// Given 超过契约上限的提示词与原因 When 落库 Then 按共享裁剪函数截断（旧客户端没裁过一次），
// 结果是列装得下的合法 UTF-8，而不是让整条记录丢掉。
func TestNewRun_GivenOversizedText_ThenTruncatedAtTheContractLimit(t *testing.T) {
	report := sampleReport()
	report.Prompt = strings.Repeat("提", syncwire.AutomationReportTextLimit)
	report.Reason = strings.Repeat("r", syncwire.AutomationReportTextLimit+10)

	row, err := NewRun(7, "fp", report, testNow)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(row.Prompt), syncwire.AutomationReportTextLimit)
	assert.LessOrEqual(t, len(row.Reason), syncwire.AutomationReportTextLimit)
	assert.True(t, strings.HasSuffix(row.Prompt, syncwire.AutomationTruncatedMarker))
	assert.True(t, strings.HasSuffix(row.Reason, syncwire.AutomationTruncatedMarker))
}

// 三套词表与桌面端逐字相同（跨端决定）。这里钉住的是「哪些值算数」。
func TestRunVocabulary(t *testing.T) {
	for _, status := range []string{
		"queued", "running", "waiting", "completed", "failed", "stopped", "skipped",
		"no_items", "script_failed", "dispatch_failed", "expired",
	} {
		assert.True(t, IsKnownRunStatus(status), status)
	}
	assert.False(t, IsKnownRunStatus(""), "空串不是词表里的值")
	assert.False(t, IsKnownRunStatus("done"))

	for _, trigger := range []string{"schedule", "manual", "remote", "webhook"} {
		assert.True(t, IsKnownTriggerSource(trigger), trigger)
	}
	assert.False(t, IsKnownTriggerSource(""))
	assert.False(t, IsKnownTriggerSource("cron"))

	for _, status := range []string{"queued", "running", "waiting"} {
		assert.True(t, IsActiveRunStatus(status), status)
		assert.False(t, IsTerminalRunStatus(status), status)
	}
	for _, status := range []string{
		"completed", "failed", "stopped", "skipped", "no_items", "script_failed",
		"dispatch_failed", "expired",
	} {
		assert.True(t, IsTerminalRunStatus(status), status)
		assert.False(t, IsActiveRunStatus(status), status)
	}
	assert.False(t, IsTerminalRunStatus(""), "未知状态不算收尾")
}
