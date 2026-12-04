package device_facts_entity

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fullReport() *syncwire.DeviceFactsReport {
	return &syncwire.DeviceFactsReport{
		CollectedAt: 1700000000000,
		Runtimes: []syncwire.RuntimeFact{
			{Runtime: "claudecode", Found: true, Version: "2.1.3", Path: "/usr/local/bin/claude", NativeLogin: syncwire.NativeLoginLoggedIn,
				NativeLoginMethod: syncwire.NativeLoginMethodClaudeAccount},
			{Runtime: "piagent"},
		},
		ACPEngines: []syncwire.ACPEngineFact{{EngineSyncID: "eng-acp", Resolvable: true}},
		ServiceEngines: []syncwire.ServiceEngineFact{
			{EngineSyncID: "eng-hermes", Runtime: "hermes", CredentialPresent: true, LastConnection: syncwire.ConnectionFailed, LastConnectionAt: 1699999999000},
		},
		SkillPacks: []syncwire.RuntimeSkillPacks{{Runtime: "claudecode", PackIDs: []string{"superpowers@claude-plugins-official"}}},
		LocalPaths: []syncwire.LocalPathItem{{ProjectSyncID: "p-1", Path: "/work/p1"}},
	}
}

// Given 一份合法的完整上报，When 落成一行，Then 行上带着账号、设备与 server 收到的时刻，
// 读回来的情况与上报的逐项相同。
func TestNew_GivenAValidReport_ThenTheRowRoundTripsTheReportAndStampsTheReceiveTime(t *testing.T) {
	row, err := New(7, 42, fullReport(), 1700000005000)
	require.NoError(t, err)
	assert.Equal(t, int64(7), row.UserID)
	assert.Equal(t, int64(42), row.DeviceID)
	assert.Equal(t, int64(1700000005000), row.ReportedAt)
	assert.Equal(t, int64(1700000005000), row.Createtime)
	assert.Equal(t, int64(1700000005000), row.Updatetime)
	assert.True(t, json.Valid([]byte(row.Report)))

	back, err := row.DecodeReport()
	require.NoError(t, err)
	assert.Equal(t, fullReport(), back)
	assert.Contains(t, row.Report, `"native_login_method":"claudeAccount"`,
		"原生登录方式随契约结构一起落库，界面据它写「已登录 · <方式>」")
}

// 没上报过运行时的设备也是一份合法情况：空数组、空清单都收。
func TestNew_GivenAnEmptyReport_ThenItIsAccepted(t *testing.T) {
	_, err := New(7, 42, &syncwire.DeviceFactsReport{}, 1)
	assert.NoError(t, err)
}

func TestNew_GivenNoReport_ThenItIsRejected(t *testing.T) {
	_, err := New(7, 42, nil, 1)
	assert.ErrorIs(t, err, ErrReportInvalid)
}

// 两套闭合词表(原生登录态、上次连接结果)之外的取值一律拒收:界面与派发函数按这些
// 字面量判定,一个没见过的值落库之后谁都解释不了。
func TestNew_GivenAValueOutsideAClosedVocabulary_ThenItIsRejected(t *testing.T) {
	cases := map[string]func(r *syncwire.DeviceFactsReport){
		"native login": func(r *syncwire.DeviceFactsReport) { r.Runtimes[0].NativeLogin = "maybe" },
		"last connection": func(r *syncwire.DeviceFactsReport) {
			r.ServiceEngines[0].LastConnection = "timeout"
		},
		"missing last connection": func(r *syncwire.DeviceFactsReport) {
			r.ServiceEngines[0].LastConnection = ""
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := fullReport()
			mutate(r)
			_, err := New(7, 42, r, 1)
			assert.ErrorIs(t, err, ErrReportInvalid)
		})
	}
}

// 原生登录态只对 Claude Code 与 Codex 有值,其余运行时不带它:空串是合法的「没有这一项」。
func TestNew_GivenEveryNativeLoginValue_ThenEachIsAccepted(t *testing.T) {
	for _, v := range []string{"", syncwire.NativeLoginLoggedIn, syncwire.NativeLoginLoggedOut, syncwire.NativeLoginUnknown} {
		r := fullReport()
		r.Runtimes[0].NativeLogin = v
		_, err := New(7, 42, r, 1)
		assert.NoError(t, err, v)
	}
	for _, v := range []string{syncwire.ConnectionSucceeded, syncwire.ConnectionFailed, syncwire.ConnectionNever} {
		r := fullReport()
		r.ServiceEngines[0].LastConnection = v
		_, err := New(7, 42, r, 1)
		assert.NoError(t, err, v)
	}
}

// 标识字段缺席的那一项指不到任何东西(哪个运行时、哪份引擎配置、哪个项目),整份拒收。
func TestNew_GivenAnItemWithoutItsIdentity_ThenItIsRejected(t *testing.T) {
	cases := map[string]func(r *syncwire.DeviceFactsReport){
		"runtime":                func(r *syncwire.DeviceFactsReport) { r.Runtimes[0].Runtime = "" },
		"acp engine":             func(r *syncwire.DeviceFactsReport) { r.ACPEngines[0].EngineSyncID = "" },
		"service engine":         func(r *syncwire.DeviceFactsReport) { r.ServiceEngines[0].EngineSyncID = "" },
		"service engine runtime": func(r *syncwire.DeviceFactsReport) { r.ServiceEngines[0].Runtime = "" },
		"skill pack runtime":     func(r *syncwire.DeviceFactsReport) { r.SkillPacks[0].Runtime = "" },
		"skill pack id":          func(r *syncwire.DeviceFactsReport) { r.SkillPacks[0].PackIDs[0] = "" },
		"local path project":     func(r *syncwire.DeviceFactsReport) { r.LocalPaths[0].ProjectSyncID = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := fullReport()
			mutate(r)
			_, err := New(7, 42, r, 1)
			assert.ErrorIs(t, err, ErrReportInvalid)
		})
	}
}

// 长度与条数都有上限:恰好到上限仍收,多一个就拒。
func TestNew_GivenFieldsAtAndOverTheirLimits(t *testing.T) {
	t.Run("version at limit is accepted, one over is rejected", func(t *testing.T) {
		r := fullReport()
		r.Runtimes[0].Version = strings.Repeat("v", MaxShortField)
		_, err := New(7, 42, r, 1)
		assert.NoError(t, err)
		r.Runtimes[0].Version = strings.Repeat("v", MaxShortField+1)
		_, err = New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
	t.Run("native login method is an open, length-limited vocabulary", func(t *testing.T) {
		r := fullReport()
		r.Runtimes[0].NativeLoginMethod = "someFutureMethod"
		_, err := New(7, 42, r, 1)
		assert.NoError(t, err, "登录方式只用于显示，新方式不该让整份上报被拒")
		r.Runtimes[0].NativeLoginMethod = strings.Repeat("m", MaxShortField+1)
		_, err = New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
	t.Run("local path longer than the sync contract allows is rejected", func(t *testing.T) {
		r := fullReport()
		r.LocalPaths[0].Path = strings.Repeat("p", MaxLocalPathBytes+1)
		_, err := New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
	t.Run("local paths at the sync contract's batch limit are accepted, one more is rejected", func(t *testing.T) {
		r := fullReport()
		r.LocalPaths = make([]syncwire.LocalPathItem, syncwire.MaxLocalPathItems)
		for i := range r.LocalPaths {
			r.LocalPaths[i] = syncwire.LocalPathItem{ProjectSyncID: "p", Path: "/p"}
		}
		_, err := New(7, 42, r, 1)
		assert.NoError(t, err)
		r.LocalPaths = append(r.LocalPaths, syncwire.LocalPathItem{ProjectSyncID: "p", Path: "/p"})
		_, err = New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
	t.Run("too many runtimes are rejected", func(t *testing.T) {
		r := fullReport()
		r.Runtimes = make([]syncwire.RuntimeFact, MaxRuntimes+1)
		for i := range r.Runtimes {
			r.Runtimes[i] = syncwire.RuntimeFact{Runtime: "x"}
		}
		_, err := New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
	t.Run("negative timestamps are rejected", func(t *testing.T) {
		r := fullReport()
		r.CollectedAt = -1
		_, err := New(7, 42, r, 1)
		assert.ErrorIs(t, err, ErrReportInvalid)
	})
}

// 每一项都在上限内、合起来却超过整份上限时,按「太大」拒收,而不是当成格式错误。
func TestNew_GivenAReportLargerThanTheWholeReportLimit_ThenItIsRejectedAsTooLarge(t *testing.T) {
	r := fullReport()
	ids := make([]string, MaxPackIDs)
	for i := range ids {
		ids[i] = strings.Repeat("k", MaxPackIDBytes)
	}
	r.SkillPacks = nil
	for i := 0; i < 16; i++ {
		r.SkillPacks = append(r.SkillPacks, syncwire.RuntimeSkillPacks{Runtime: "claudecode", PackIDs: ids})
	}
	_, err := New(7, 42, r, 1)
	assert.ErrorIs(t, err, ErrReportTooLarge)
}

// 拒收的原因只说是哪一类字段出了问题,不带字段的取值:路径与版本串会进日志。
func TestNew_RejectionReasonNeverCarriesTheRejectedValue(t *testing.T) {
	r := fullReport()
	r.Runtimes[0].NativeLogin = "secret-looking-value"
	_, err := New(7, 42, r, 1)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-looking-value")
}

// 落库那一格坏了(不是合法 JSON)是一次读错误,不能 panic,也不能读成一份空情况。
func TestDecodeReport_GivenACorruptRow_ThenItErrors(t *testing.T) {
	_, err := (&DeviceFacts{Report: "{not json"}).DecodeReport()
	assert.Error(t, err)
}
