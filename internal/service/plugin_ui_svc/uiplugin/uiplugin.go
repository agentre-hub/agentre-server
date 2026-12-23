// Package uiplugin 是「带界面的插件谁能改什么」的唯一一份规则，桌面端上行与控制台写入
// 共用：来源、版本、清单与启用只能经插件的安装、更新与启用接口修改，客户端写入的只有停用、
// 授权、工具设置、配置与运行位置。只有纯函数，不访问数据库。
package uiplugin

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// DeclaresUI 报告一份插件载荷的正文是否声明了界面。
//
// 键名不分大小写、逐个看：解码时大小写不同的键落进同一个字段、以后出现的为准，而 JSON 列
// 会重排键的次序，只看解码结果会让「现在读着没有、落库后读着有」的正文混进来。
func DeclaresUI(payload []byte) bool {
	for _, manifest := range valuesOf(payload, "manifest") {
		for _, ui := range valuesOf(manifest, "ui") {
			if !bytes.Equal(bytes.TrimSpace(ui), []byte("null")) {
				return true
			}
		}
	}
	return false
}

func valuesOf(object []byte, key string) []json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(object, &fields) != nil {
		return nil
	}
	var out []json.RawMessage
	for name, value := range fields {
		if strings.EqualFold(name, key) {
			out = append(out, value)
		}
	}
	return out
}

// UserFields 从客户端的整份定义 pushed 里取出它能改的字段，交给调用方合进 stored；其余
// 字段一律保持 stored 的值。pushed 可能是旧版本的定义，因此：
//   - 启停只取停用；
//   - 配置只收 stored 的清单仍声明的普通项，pushed 的清单还不认识的项保持原值；
//   - 运行位置在 stored 的清单下不成立时保持原样。
func UserFields(stored, pushed syncwire.PluginPayload) map[string]any {
	fields := map[string]any{
		"enabled":                 stored.Enabled && pushed.Enabled,
		"config":                  mergeConfig(stored, pushed),
		"tool_modes":              orEmpty(pushed.ToolModes),
		"agent_sync_ids":          append([]string{}, pushed.AgentSyncIDs...),
		"auto_grant":              pushed.AutoGrant,
		"excluded_agent_sync_ids": append([]string{}, pushed.ExcludedAgentSyncIDs...),
	}
	if placementFits(stored.Manifest, pushed.Placement) {
		fields["placement"] = pushed.Placement
	}
	return fields
}

func mergeConfig(stored, pushed syncwire.PluginPayload) map[string]string {
	known := map[string]bool{}
	for _, item := range pushed.Manifest.Config {
		known[item.Key] = true
	}
	out := map[string]string{}
	for _, item := range stored.Manifest.Config {
		if item.Secret {
			continue
		}
		from := stored.Config
		if known[item.Key] {
			from = pushed.Config
		}
		if value, ok := from[item.Key]; ok {
			out[item.Key] = value
		}
	}
	return out
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func placementFits(manifest syncwire.PluginManifest, placement syncwire.PluginPlacement) bool {
	switch placement.Mode {
	case syncwire.PluginPlacementSession:
		return !RequiresDevice(manifest)
	case syncwire.PluginPlacementDevice:
		return placement.DeviceFingerprint != ""
	}
	return false
}

// RequiresDevice 报告插件是否必须固定在一台设备上运行。
func RequiresDevice(manifest syncwire.PluginManifest) bool {
	return manifest.Placement == syncwire.PluginPlacementDevice ||
		len(manifest.Events) > 0 || len(manifest.Callbacks) > 0
}

// ChangesManagedFields 报告从 cur 到 next 是否动了客户端不能改的字段，含重新启用。
func ChangesManagedFields(cur, next syncwire.PluginPayload) bool {
	return next.Enabled && !cur.Enabled || !Same(managed(cur), managed(next))
}

func managed(p syncwire.PluginPayload) syncwire.PluginPayload {
	p.Enabled, p.AutoGrant = false, false
	p.Config, p.ToolModes, p.AgentSyncIDs, p.ExcludedAgentSyncIDs = nil, nil, nil, nil
	p.Placement = syncwire.PluginPlacement{}
	return p
}

// Same 报告两份定义在线上是否是同一份内容（空与缺省等价）。
func Same(a, b syncwire.PluginPayload) bool {
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(rawA, rawB)
}
