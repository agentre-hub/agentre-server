package accountchan_svc

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 通道上的信号种类。每一种都只说「这一类东西变了，该拉了」，收到的客户端照常走
// 自己的读取路径（规格「实时通道只送信号，不送数据」）。
//
// 客户端遇到不认识的种类**忽略但不断连**——两端的消费者都是这么写的，所以新增一种
// 可以先发后收，不必两端同时上线。
const (
	// FrameTypeSyncVersion：这个账号的同步版本推进到了 Version。只有这一种带版本号。
	FrameTypeSyncVersion = "sync_version"
	// FrameTypeMirrorChanged：这个账号的会话镜像变了（新消息、等待输入、未读、
	// 会话增删）。镜像不在 sync_objects 的版本序列上，因此不带版本号。
	FrameTypeMirrorChanged = "mirror_changed"
	// FrameTypeDevicePresence：这个账号的设备清单变了——有设备上线、配对或移除；各端收到
	// 它都只是重读设备清单。在线态是 relay 的 Redis TTL 键，同样不在版本序列上。
	//
	// **下线不发这条信号**：在线态的模型就是「键在即在线，断连或进程
	// 失联后自动过期，不主动删除」（规格「在线态」），因此下线根本没有代码路径跑到
	// ——过期是 Redis 自己做的。为它加一次显式删除会引入重连竞态（后到的连接刚写下
	// 的键会被先前那条连接的收尾删掉），代价远大于收益。各端按兜底轮询在一个 TTL
	// 之后看到离线。
	FrameTypeDevicePresence = "device_presence"
	// FrameTypeLeaseRevoked：agentred 立即丢弃内存里缓存的供应商租约（规格 2026-11-25
	// 「凭据 › agentred：按需租用」）——设备被移除、供应商被删除、改了 key 或端点，或
	// 「谁能连到」收窄把某台设备排除在外时发出。种类名归共享契约 syncwire。
	//
	// 它是唯一带作用域的信号（Devices / ProviderKeys），却同样**不带对象内容**：只说
	// 「这些租约作废了」，agentred 下次要用时照常重新申请，那时 server 重新判发放条件。
	FrameTypeLeaseRevoked = syncwire.AccountSignalLeaseRevoked
	// FrameTypeConnectionRecheck：每个副本**立即**对这个账号已经建好的连接（中继 daemon /
	// 客户端、端口转发）重跑一次「还能不能继续」的判定，不等下一次心跳（规格 2026-12-03
	// 决策 15「封禁立即生效」）。
	//
	// 它是**服务端内部**的信号：不上线，对端不认识它也不该知道。判据不在信号里，收到的一方
	// 照常问自己那一份（中继问 connguard，端口转发问账号闸门）——所以多发、重发都无害，
	// 漏掉也只是退回心跳复查。
	FrameTypeConnectionRecheck = "connection_recheck"
	// FrameTypeAutomationInbox：这些执行设备上有自动化收件箱事件待拉取（规格
	// 2026-12-10「触发收件箱」）。设备指纹在帧上，由桌面端收到后按本机指纹自筛：
	// server 不知道一条客户端连接背后是哪台桌面端（那类连接没有机器身份），所以
	// 它不按连接过滤。空列表不点名任何设备。
	FrameTypeAutomationInbox = "automation_inbox"
	// FrameTypeUsageUpdated：从机器上拉到了新的 token 用量，开着用量页的一端重新来读（规格
	// 2026-12-22-token-usage「即时更新」）。不带任何数字。
	FrameTypeUsageUpdated = "usage_updated"
)

// Frame 是账号通道服务与 Redis Pub/Sub 之间的 server-internal 业务信号。跨副本
// Pub/Sub 仍以 JSON 编解码这个内部形状；WebSocket 边界由 accountchan_ctr 映射成
// agentre-wire 的 typed Protobuf Notification，客户端不会解析这里的 JSON。
//
// 帧上带类型标记而不是只送一个裸版本号：通道是常连的账号级设施，日后会承载别的
// 通知，新增一种不必改协议（决策 20）。**不带对象内容**——那要求可靠投递与顺序，
// 而只送信号时漏一条最多退化成 30 秒轮询，不丢数据（决策 18）。
type Frame struct {
	// Type 是信号种类，取值见 FrameType* 常量。客户端遇到不认识的种类应当忽略。
	Type string `json:"type"`
	// Version 是该账号同步版本序列推进到的位置。它只用于「该拉了」的判断，
	// 拉哪些由客户端自己的游标决定，因此重复与乱序都无害。
	Version int64 `json:"version"`
	// Devices 用于带设备作用域的信号：lease_revoked 是作废哪几台设备（指纹，空 = 账号下
	// 每一台）的租约；automation_inbox 是哪些执行设备有收件箱事件（空 = 不点名任何设备）。
	Devices []string `json:"devices,omitempty"`
	// ProviderKeys 只用于 lease_revoked：作废哪几个供应商的租约；空 = 那几台设备的全部租约。
	ProviderKeys []string `json:"provider_keys,omitempty"`
}

// merge 把同种的两条待发信号合成一条。版本类信号取版本较大者（Pub/Sub 不保证顺序，取
// 最大值才不会把游标往回带）；吊销信号取作用域的并集——丢掉其中一条就等于留下一份
// 本该作废的 key，而多作废的只是让 agentred 多申请一次。「空 = 全部」在并集里吸收一切。
func (f Frame) merge(other Frame) Frame {
	if f.Type == FrameTypeLeaseRevoked {
		return Frame{
			Type:         f.Type,
			Devices:      unionScope(f.Devices, other.Devices),
			ProviderKeys: unionScope(f.ProviderKeys, other.ProviderKeys),
		}
	}
	// 收件箱提醒取设备并集：丢一台就是那台机器要等兜底轮询。与租约吊销不同，
	// 这里的空列表是「不点名任何设备」，不是「全部」，因此不吸收别的设备。
	if f.Type == FrameTypeAutomationInbox {
		return Frame{
			Type:    f.Type,
			Devices: normalizeScope(append(append([]string(nil), f.Devices...), other.Devices...)),
		}
	}
	if other.Version > f.Version {
		return other
	}
	return f
}

// unionScope 合两个作用域：任一为空（全部）即为空，否则按首次出现顺序去重。
func unionScope(a, b []string) []string {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	return normalizeScope(append(append([]string(nil), a...), b...))
}

// normalizeScope 去空白、去空串、按首次出现顺序去重；一个都不剩时交回 nil（= 全部）。
func normalizeScope(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// Encode 把一帧编成线上字节。编码只此一处，广播方与连接侧共用。
func (f Frame) Encode() ([]byte, error) {
	payload, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("encode account channel frame: %w", err)
	}
	return payload, nil
}

// DecodeFrame 解一帧。跨副本送来的字节由它还原，同时挡住不成形的载荷。
func DecodeFrame(payload []byte) (Frame, error) {
	var frame Frame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return Frame{}, fmt.Errorf("decode account channel frame: %w", err)
	}
	if frame.Type == "" {
		return Frame{}, fmt.Errorf("decode account channel frame: missing type")
	}
	return frame, nil
}
