// Package uiplugin 是「带界面的插件谁能改什么」的唯一一份规则，桌面端上行与控制台写入
// 共用：来源、版本、清单与启用只能经插件的安装、更新与启用接口修改，客户端写入的只有停用、
// 授权、工具设置、配置、运行位置与 link（事件订阅、回调权限与绑定人员），桌面端上行还可以
// 推后 claimed_at。只有纯函数，不访问数据库。
package uiplugin

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Holder 是一个启用中的界面插件在决定内容归谁时的那一份；停用着或没有界面时 ok 为 false。
func Holder(syncID string, p syncwire.PluginPayload) (holder syncwire.PluginUIHolder, ok bool) {
	if !p.Enabled || p.Manifest.UI == nil {
		return syncwire.PluginUIHolder{}, false
	}
	return syncwire.PluginUIHolder{SyncID: syncID, UI: p.Manifest.UI, ClaimedAt: p.ClaimedAt}, true
}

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
//   - claimed_at 只增不减，也不晚于 server 的此刻 nowMs；
//   - 配置只收 stored 的清单仍声明的普通项，pushed 的清单还不认识的项保持原值；
//   - link 同理：只收 stored 的清单仍声明的事件、正文与回调，pushed 的清单还不认识的保持
//     原值，绑定人员以 pushed 为准（见 mergeLink）；
//   - 运行位置在 stored 的清单下不成立时保持原样。
func UserFields(stored, pushed syncwire.PluginPayload, nowMs int64) map[string]any {
	fields := map[string]any{
		"enabled":                 stored.Enabled && pushed.Enabled,
		"config":                  mergeConfig(stored, pushed),
		"tool_modes":              orEmpty(pushed.ToolModes),
		"agent_sync_ids":          append([]string{}, pushed.AgentSyncIDs...),
		"auto_grant":              pushed.AutoGrant,
		"excluded_agent_sync_ids": append([]string{}, pushed.ExcludedAgentSyncIDs...),
	}
	if claimedAt := min(pushed.ClaimedAt, nowMs); claimedAt > stored.ClaimedAt {
		fields["claimed_at"] = claimedAt
	}
	if link := mergeLink(stored, pushed); link != nil || stored.Link != nil {
		fields["link"] = link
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

// mergeLink 按清单逐项合并：事件对应同名订阅，event_body 对应 include_body，回调 reply /
// approve / create 对应 can 的同名权限。可开新会话的 agent 与默认 agent 随 create 一起取自
// 同一边，「默认 agent 必须在名单里」因此不会被合并打破。
func mergeLink(stored, pushed syncwire.PluginPayload) *syncwire.PluginLink {
	if len(pushed.Manifest.Events) == 0 && len(pushed.Manifest.Callbacks) == 0 {
		return stored.Link
	}
	var from, kept syncwire.PluginLink
	if pushed.Link != nil {
		from = *pushed.Link
	}
	if stored.Link != nil {
		kept = *stored.Link
	}
	out := syncwire.PluginLink{People: from.People}
	for _, event := range stored.Manifest.Events {
		side := kept.Events
		if slices.Contains(pushed.Manifest.Events, event) {
			side = from.Events
		}
		if on, ok := side[event]; ok {
			if out.Events == nil {
				out.Events = map[string]bool{}
			}
			out.Events[event] = on
		}
	}
	if stored.Manifest.EventBody {
		out.IncludeBody = kept.IncludeBody
		if pushed.Manifest.EventBody {
			out.IncludeBody = from.IncludeBody
		}
	}
	for _, callback := range stored.Manifest.Callbacks {
		side := kept
		if slices.Contains(pushed.Manifest.Callbacks, callback) {
			side = from
		}
		switch callback {
		case pluginspec.CallbackReply:
			out.Can.Reply = side.Can.Reply
		case pluginspec.CallbackApprove:
			out.Can.Approve = side.Can.Approve
		case pluginspec.CallbackCreate:
			out.Can.Create = side.Can.Create
			out.CreateAgentSyncIDs, out.DefaultAgentSyncID = side.CreateAgentSyncIDs, side.DefaultAgentSyncID
		}
	}
	if pushed.Link == nil && reflect.ValueOf(out).IsZero() {
		return nil
	}
	return &out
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
	p.Placement, p.Link = syncwire.PluginPlacement{}, nil
	return p
}

// Same 报告两份定义在线上是否是同一份内容（空与缺省等价）。
func Same(a, b syncwire.PluginPayload) bool {
	rawA, errA := json.Marshal(a)
	rawB, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(rawA, rawB)
}
