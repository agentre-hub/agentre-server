// Package device_facts_entity 是设备情况上报(规格 2026-11-25「设备情况上报」)在
// server 一侧的落点:每台设备只留**最后一份**上报与 server 收到它的时刻。
//
// 设备情况是事实,不是意图:不进 sync_objects、没有版本号、不参与冲突合并。每次上报
// 都是整份,整体替换这台设备的上一份。线上结构归共享契约 syncwire.DeviceFactsReport,
// 本包只负责「收不收」与「怎么存」。
package device_facts_entity

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 上限。整份上限盖得住 syncwire.MaxLocalPathItems 条本机路径各取满长度的最坏情形
// (2000 × (128 + 1024) 字节约 2.3 MiB);其余条数上限远高于真实设备会报的量,只用来
// 挡住一份畸形上报把一行撑爆。
const (
	// MaxReportBytes 是一份上报编码后的上限,也是上报端点请求体的上限。
	MaxReportBytes = 4 << 20
	// MaxRuntimes / MaxEngines / MaxSkillPackRuntimes / MaxPackIDs 是各清单的条数上限。
	MaxRuntimes          = 64
	MaxEngines           = 1000
	MaxSkillPackRuntimes = 64
	MaxPackIDs           = 2000
	// MaxPlugins / MaxPluginTools / MaxPluginConfigKeys / MaxApps / MaxAppAgentSyncIDs 是插件与应用情况的条数上限。
	MaxPlugins          = 200
	MaxPluginTools      = 1000
	MaxPluginConfigKeys = 200
	MaxApps             = 100
	MaxAppAgentSyncIDs  = 1000
	// MaxShortField 是标识与版本串(运行时类型、版本、引擎配置 sync_id、项目 sync_id)的上限,
	// 与 syncwire.LocalPathItem 的 project_sync_id 标签同一个数。
	MaxShortField = 128
	// MaxNameField 是名称、标题与账号标识等展示字段的上限。
	MaxNameField = 256
	// MaxTextField 是原因、说明、图标等文本字段的上限。
	MaxTextField = 1024
	// MaxIconBytes 是应用图标（内置图标名或 data URI）的上限。
	MaxIconBytes = 8 << 10
	// MaxToolDescriptionBytes 是单个插件工具说明的上限。
	MaxToolDescriptionBytes = 2048
	// MaxExecutablePathBytes 是运行时可执行文件路径的上限。
	MaxExecutablePathBytes = 4096
	// MaxLocalPathBytes 与 syncwire.LocalPathItem 的 path 标签逐字相同。
	MaxLocalPathBytes = 1024
	// MaxPackIDBytes 是一个技能包 ID 的上限。
	MaxPackIDBytes = 512
)

// ErrReportInvalid 表示上报的形状不合契约。错误文本只说是哪一类字段,不带取值。
var ErrReportInvalid = errors.New("device facts report is invalid")

// ErrReportTooLarge 表示每一项都合法、合起来却超过 MaxReportBytes。
var ErrReportTooLarge = errors.New("device facts report is too large")

// DeviceFacts 是 device_facts 的一行:一台设备最后一份上报。
type DeviceFacts struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// UserID 冗余记下设备所属账号,读账号下全部设备时按它取;DeviceID 是唯一键。
	UserID   int64 `gorm:"column:user_id"`
	DeviceID int64 `gorm:"column:device_id"`
	// Report 是 syncwire.DeviceFactsReport 的 JSON,由 New 按契约结构重新编码——请求体里
	// 契约之外的键不落库。
	Report string `gorm:"column:report"`
	// ReportedAt 是 server 收到这份上报的时刻(Unix 毫秒),不是设备自报的探测时刻。
	ReportedAt int64 `gorm:"column:reported_at;default:0"`
	Createtime int64 `gorm:"column:createtime;default:0"`
	Updatetime int64 `gorm:"column:updatetime;default:0"`
}

func (*DeviceFacts) TableName() string { return "device_facts" }

// New 校验一份上报并落成一行,nowMs 是 server 收到它的时刻。
func New(userID, deviceID int64, report *syncwire.DeviceFactsReport, nowMs int64) (*DeviceFacts, error) {
	if err := validate(report); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, fmt.Errorf("encode device facts report: %w", err)
	}
	if len(raw) > MaxReportBytes {
		return nil, ErrReportTooLarge
	}
	return &DeviceFacts{
		UserID: userID, DeviceID: deviceID, Report: string(raw),
		ReportedAt: nowMs, Createtime: nowMs, Updatetime: nowMs,
	}, nil
}

// DecodeReport 把落库的那一格解回契约结构。
func (f *DeviceFacts) DecodeReport() (*syncwire.DeviceFactsReport, error) {
	var report syncwire.DeviceFactsReport
	if err := json.Unmarshal([]byte(f.Report), &report); err != nil {
		return nil, fmt.Errorf("decode device facts report: %w", err)
	}
	return &report, nil
}

func invalid(field string) error { return fmt.Errorf("%w: %s", ErrReportInvalid, field) }

// field 判一个字符串字段:required 时不能为空,且不超过 limit 字节。
func field(name, value string, required bool, limit int) error {
	if (required && value == "") || len(value) > limit {
		return invalid(name)
	}
	return nil
}

// validate 判这份上报收不收。两套闭合词表(原生登录态、上次连接结果)是契约里的字面量,
// 界面与共享派发函数按它们判定;运行时类型等开放词表只判长度,新运行时不该因为 server
// 没升级就让整份上报被拒。
func validate(r *syncwire.DeviceFactsReport) error {
	if r == nil {
		return invalid("report")
	}
	if r.CollectedAt < 0 {
		return invalid("collected_at")
	}
	if len(r.Runtimes) > MaxRuntimes {
		return invalid("runtimes")
	}
	for _, rt := range r.Runtimes {
		if err := validateRuntime(rt); err != nil {
			return err
		}
	}
	if len(r.ACPEngines) > MaxEngines {
		return invalid("acp_engines")
	}
	for _, e := range r.ACPEngines {
		if err := field("acp_engines.engine_sync_id", e.EngineSyncID, true, MaxShortField); err != nil {
			return err
		}
	}
	if len(r.ServiceEngines) > MaxEngines {
		return invalid("service_engines")
	}
	for _, e := range r.ServiceEngines {
		if err := validateServiceEngine(e); err != nil {
			return err
		}
	}
	if len(r.SkillPacks) > MaxSkillPackRuntimes {
		return invalid("skill_packs")
	}
	for _, sp := range r.SkillPacks {
		if err := validateSkillPacks(sp); err != nil {
			return err
		}
	}
	if len(r.LocalPaths) > syncwire.MaxLocalPathItems {
		return invalid("local_paths")
	}
	for _, lp := range r.LocalPaths {
		if err := field("local_paths.project_sync_id", lp.ProjectSyncID, true, MaxShortField); err != nil {
			return err
		}
		if err := field("local_paths.path", lp.Path, false, MaxLocalPathBytes); err != nil {
			return err
		}
	}
	if len(r.Plugins) > MaxPlugins {
		return invalid("plugins")
	}
	for _, p := range r.Plugins {
		if err := validatePlugin(p); err != nil {
			return err
		}
	}
	if len(r.Apps) > MaxApps {
		return invalid("apps")
	}
	for _, a := range r.Apps {
		if err := validateApp(a); err != nil {
			return err
		}
	}
	return nil
}

func validateRuntime(rt syncwire.RuntimeFact) error {
	for _, f := range []struct {
		name, value string
		required    bool
		limit       int
	}{
		{"runtimes.runtime", rt.Runtime, true, MaxShortField},
		{"runtimes.version", rt.Version, false, MaxShortField},
		{"runtimes.minimum_version", rt.MinimumVersion, false, MaxShortField},
		{"runtimes.path", rt.Path, false, MaxExecutablePathBytes},
		// 登录方式只用于显示（「已登录 · <方式>」），是开放词表：新方式不该让整份上报被拒。
		{"runtimes.native_login_method", rt.NativeLoginMethod, false, MaxShortField},
	} {
		if err := field(f.name, f.value, f.required, f.limit); err != nil {
			return err
		}
	}
	switch rt.NativeLogin {
	case "", syncwire.NativeLoginLoggedIn, syncwire.NativeLoginLoggedOut, syncwire.NativeLoginUnknown:
		return nil
	default:
		return invalid("runtimes.native_login")
	}
}

func validateServiceEngine(e syncwire.ServiceEngineFact) error {
	if err := field("service_engines.engine_sync_id", e.EngineSyncID, true, MaxShortField); err != nil {
		return err
	}
	if err := field("service_engines.runtime", e.Runtime, true, MaxShortField); err != nil {
		return err
	}
	if e.LastConnectionAt < 0 {
		return invalid("service_engines.last_connection_at")
	}
	switch e.LastConnection {
	case syncwire.ConnectionSucceeded, syncwire.ConnectionFailed, syncwire.ConnectionNever:
		return nil
	default:
		return invalid("service_engines.last_connection")
	}
}

func validateSkillPacks(sp syncwire.RuntimeSkillPacks) error {
	if err := field("skill_packs.runtime", sp.Runtime, true, MaxShortField); err != nil {
		return err
	}
	if len(sp.PackIDs) > MaxPackIDs {
		return invalid("skill_packs.pack_ids")
	}
	for _, id := range sp.PackIDs {
		if err := field("skill_packs.pack_ids", id, true, MaxPackIDBytes); err != nil {
			return err
		}
	}
	return nil
}

func validatePlugin(p syncwire.DevicePlugin) error {
	for _, f := range []struct {
		name, value string
		required    bool
		limit       int
	}{
		{"plugins.sync_id", p.SyncID, true, MaxShortField},
		{"plugins.key", p.Key, true, MaxShortField},
		{"plugins.version", p.Version, false, MaxShortField},
		{"plugins.reason", p.Reason, false, MaxTextField},
		{"plugins.account", p.Account, false, MaxNameField},
	} {
		if err := field(f.name, f.value, f.required, f.limit); err != nil {
			return err
		}
	}
	switch p.State {
	case syncwire.PluginStateReady, syncwire.PluginStateNeedsConfig, syncwire.PluginStateNeedsLogin,
		syncwire.PluginStateMissingRuntime, syncwire.PluginStateFailed, syncwire.PluginStateStopped:
	default:
		return invalid("plugins.state")
	}
	if len(p.MissingConfig) > MaxPluginConfigKeys {
		return invalid("plugins.missing_config")
	}
	for _, k := range p.MissingConfig {
		if err := field("plugins.missing_config", k, true, MaxShortField); err != nil {
			return err
		}
	}
	if len(p.SecretsSet) > MaxPluginConfigKeys {
		return invalid("plugins.secrets_set")
	}
	for _, k := range p.SecretsSet {
		if err := field("plugins.secrets_set", k, true, MaxShortField); err != nil {
			return err
		}
	}
	if len(p.Tools) > MaxPluginTools {
		return invalid("plugins.tools")
	}
	for _, tool := range p.Tools {
		if err := field("plugins.tools.name", tool.Name, true, MaxShortField); err != nil {
			return err
		}
		if err := field("plugins.tools.title", tool.Title, false, MaxNameField); err != nil {
			return err
		}
		if err := field("plugins.tools.description", tool.Description, false, MaxToolDescriptionBytes); err != nil {
			return err
		}
	}
	return nil
}

func validateApp(a syncwire.DeviceApp) error {
	for _, f := range []struct {
		name, value string
		required    bool
		limit       int
	}{
		{"apps.id", a.ID, true, MaxShortField},
		{"apps.name", a.Name, true, MaxNameField},
		{"apps.description", a.Description, false, MaxTextField},
		{"apps.icon", a.Icon, false, MaxIconBytes},
		{"apps.version", a.Version, false, MaxShortField},
		{"apps.reason", a.Reason, false, MaxTextField},
		{"apps.source", a.Source, false, MaxShortField},
		{"apps.entry", a.Entry, false, MaxLocalPathBytes},
	} {
		if err := field(f.name, f.value, f.required, f.limit); err != nil {
			return err
		}
	}
	switch a.Kind {
	case syncwire.AppKindProgram, syncwire.AppKindWeb:
	default:
		return invalid("apps.kind")
	}
	switch a.State {
	case syncwire.AppStateRunning, syncwire.AppStateStarting, syncwire.AppStateStopped, syncwire.AppStateFailed:
	default:
		return invalid("apps.state")
	}
	if a.AgentAccess != nil {
		if len(a.AgentAccess.AgentSyncIDs) > MaxAppAgentSyncIDs {
			return invalid("apps.agent_access.agent_sync_ids")
		}
		for _, id := range a.AgentAccess.AgentSyncIDs {
			if err := field("apps.agent_access.agent_sync_ids", id, true, MaxShortField); err != nil {
				return err
			}
		}
	}
	return nil
}
