package orgwrite

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/oklog/ulid/v2"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// ServerOriginFingerprint 是服务端直写这些行时记的来源标识（决策 21）：**空串**，
// 因为这些行不来自任何一台机器。
//
// 空串空得出来：这一列建表时的缺省值就是空串，建表注释写明「空串 = 服务端直写」
// （migrations/202612010103_sync_baseline.go），而唯一读它的分支——SyncObject.Wins
// 的平局判定——只在两行版本号相等时才看它，账号级单调序列保证了那永远不会发生。
//
// 它会经冲突应答回到桌面端（PushItemResult.OverwrittenOriginFingerprint /
// MergedOriginFingerprint），桌面端据此向用户交代「你的改动被谁覆盖了」，那一侧必须
// 把空串说成「服务端（浏览器）」而不是一台没名字的机器（agentre 的
// sync_svc.originDeviceOf）。
const ServerOriginFingerprint = ""

// NestedEngineKey 是 Agent 载荷里按子键合并的执行设置键。
//
// 浏览器每次只改 engine 里的一块（引擎卡、在哪跑、技能授权），所以它是一个嵌套对象、
// 按子键合并；别的键一律整键覆盖。
const NestedEngineKey = "engine"

// SaveRow 落这一行并广播：新版本号 + 服务端来源。它不读行：要在原载荷上合并的
// 写入必须在同一个事务里加锁读（组织面见 workspace_svc.writeLockedOrgRow），否则读与
// 写之间推上来的设备改动会被整行覆盖。
func SaveRow(ctx context.Context, userID int64, row *sync_entity.SyncObject) error {
	if err := WithTx(ctx, userID, func(ctx context.Context) error {
		return WriteRow(ctx, userID, row)
	}); err != nil {
		return err
	}
	// 广播留在提交之后（理由见 WithTx）。
	Broadcast(ctx, userID, row.Version)
	return nil
}

// WriteRow 是落库那一半：取一个新版本号、记下服务端来源、落库。
//
// **只能在事务里调用**（WithTx / WithBatch）——取号与落库分开就不再有「版本号顺序 ==
// 提交顺序」。单独拆出来是为了让「级联 + 主行墓碑」那种多行写入能与自己的级联同处一个
// 事务，而广播仍然发生在提交之后。
func WriteRow(ctx context.Context, userID int64, row *sync_entity.SyncObject) error {
	version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	row.Version = version
	row.SyncUpdatedAt = now
	row.Updatetime = now
	row.OriginFingerprint = ServerOriginFingerprint
	return sync_repo.SyncObject().Save(ctx, row)
}

// MergeFields 把这次请求涉及的键合进原载荷，**其余的键原样留下**。
//
// 必须走 map[string]any 往返，不能解进一个 Go 结构体：sync_objects 是整行
// last-write-wins（前置规格决策 4 把字段级合并列为非目标），任何结构体都只声明得出
// 这一侧当下认识的键，解进去再 marshal 回来就把别的键——桌面端新版本刚加的、
// 本轮没人读的——静默抹掉了。这不是假想的失误：此前照着读路径的结构体写写路径，
// 差点把 skills_json 抹掉。
//
// 例外只有成员的执行设置 engine：它是一个嵌套对象，浏览器每次只改其中一块（引擎卡、在哪跑、
// 技能授权），所以按子键合进原对象，没提到的子键同样留下。
func MergeFields(payload string, fields map[string]any) (string, error) {
	m := map[string]any{}
	if strings.TrimSpace(payload) != "" {
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			return "", err
		}
	}
	for k, v := range fields {
		if k == NestedEngineKey {
			if sub, ok := v.(map[string]any); ok {
				m[k] = mergeEngineFields(m[k], sub)
				continue
			}
		}
		m[k] = v
	}
	next, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(next), nil
}

// mergeEngineFields 把这次请求提到的执行设置子键合进原对象；没提到的子键原样留下。
//
// **显式 null 是清除那个子键**（成员的模型覆盖「改回跟随引擎配置」就是这么写的）：契约里
// 键缺省才表示没有覆盖，落一个 `"model_override": null` 会让两端读到的形状与「从来没设过」
// 不一样。别的子键没有「空值也是一个有意义的选择」这回事，所以这条只对 null 生效。
func mergeEngineFields(existing any, sub map[string]any) map[string]any {
	out := map[string]any{}
	if cur, ok := existing.(map[string]any); ok {
		maps.Copy(out, cur)
	}
	for k, v := range sub {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	return out
}

// newRowDefaults 是服务端新建的行里契约必填的那几个键（syncwire.RequirePayloadFields）的默认
// 值：不指定设备 / 引擎、任意设备、记忆默认开（与桌面端新建成员一致）。键不在就是损坏的载荷，
// 拉取的一端不会落库，所以请求没提到时也要写出明确的值。供应商的默认值在
// engine_svc.newProviderDoc。
var newRowDefaults = map[string]string{
	syncwire.KindProject:    `{"default_device_fingerprint":""}`,
	syncwire.KindDepartment: `{"default_engine_profile_sync_id":""}`,
	syncwire.KindAgent:      `{"memory_enabled":true,"ui_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`,
	syncwire.KindIssue:      `{"device_fingerprint":""}`,
	// 自动化的开关、时区与两个设备指纹都是必填键；时区与桌面端新建的默认值一致，
	// 否则「开定时但没给时区」的自动化会在执行设备上校验失败。
	syncwire.KindAutomation: `{"enabled":false,"schedule_enabled":false,` +
		`"schedule_timezone":"Asia/Shanghai","webhook_enabled":false,"source_enabled":false,` +
		`"execution_device_fingerprint":"","session_device_fingerprint":""}`,
}

// NewPayload 拼出新建一行的载荷：必填键的默认值，加上这次请求涉及的键。
func NewPayload(kind string, fields map[string]any) (string, error) {
	return MergeFields(newRowDefaults[kind], fields)
}

// KeysOf 只把**键名**排序后交给日志。载荷正文一律不进日志（里面有系统
// 提示词与简介），日志要回答的只是「这次改了哪几个键」。
func KeysOf(fields map[string]any) []string {
	return slices.Sorted(maps.Keys(fields))
}

// NewSyncID 给服务端直写的新行分配同步标识：与桌面端同一种形状（ULID，
// 前置规格决策 3），单调时钟源 + 加密随机熵，两个副本同时新建也不会撞。
func NewSyncID(nowMs int64) string {
	return ulid.MustNew(ulid.Timestamp(time.UnixMilli(nowMs)), rand.Reader).String()
}
