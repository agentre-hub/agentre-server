// Package sync_entity 维护工作区多端同步的账号级对象与两处账号维度状态。
//
// 分两组，语义不同：
//   - 同步组 SyncObject：项目 / 部门 / Agent / 引擎配置 / 设备偏好与 CLI 路径 / 成员关系 /
//     agentred 路径 / 看板 / 记忆，以（账号, 同步标识）为身份，携带同步版本号、最后修改时间、
//     最后修改来源与删除时间，双向同步。
//   - 上报组 DeviceLocalPath：只有本机路径一类，按上报设备分命名空间，整份快照
//     替换，因此不需要删除时间与冲突元数据。
package sync_entity

import "github.com/agentre-hub/agentre/pkg/syncwire"

// 同步组承载的对象类型归共享契约 pkg/syncwire 所有——桌面端与本仓消费同一份词表
// （syncwire.Kinds / syncwire.KindValid），成员资格只有一份枚举。两个宿主要是各自
// 枚举，任何一边漏掉一个新 kind，那一类对象就在那一端整类静默不同步。
//
// 这里只做**别名再导出**：本仓有几十处 sync_entity.Kind* 的调用点，别名让它们一行
// 不用改。判成员资格请直接用 syncwire.KindValid，本包刻意不留第二份枚举。
//
// 桌面端的本地自增主键不过机，跨机引用一律用同步标识（字符串）或 agentred 指纹表达。
const (
	KindProject         = syncwire.KindProject
	KindDepartment      = syncwire.KindDepartment
	KindAgent           = syncwire.KindAgent
	KindProjectAgent    = syncwire.KindProjectAgent
	KindProjectLocation = syncwire.KindProjectLocation
	KindLLMProvider     = syncwire.KindLLMProvider
	// 看板三件（规格 2026-08-27-issues-board-project-scope「同步（跨仓）」）：
	// 标签目录、任务本身，以及两者的关联。引用方向是 label ← issue_label → issue，
	// 契约里 Kinds 的次序按「被引用者在前」排。
	KindLabel      = syncwire.KindLabel
	KindIssue      = syncwire.KindIssue
	KindIssueLabel = syncwire.KindIssueLabel
	// 记忆条目：归属以 owner_kind + owner_sync_id 引用 agent / 部门 / 项目；删除归属方时
	// 控制台一并给名下记忆落墓碑（workspace_svc.cascadeMemoryDelete）。
	KindMemory = syncwire.KindMemory
	// 插件市场来源、插件定义（不含密钥值）与单文件网页应用。
	KindPluginSource = syncwire.KindPluginSource
	KindPlugin       = syncwire.KindPlugin
	KindWebApp       = syncwire.KindWebApp
	// 自动化定义（定时 / Webhook / 手动 / 远程触发后调用 Agent）。执行归属与任务同一套
	// 写法：项目 / Agent / 引擎配置用同步标识，执行设备与会话设备用承载者指纹。
	KindAutomation = syncwire.KindAutomation
	// 审阅五件（契约 C2）：审阅主体、仅追加动态、对话串、评论、完成清单标记。
	KindReview         = syncwire.KindReview
	KindReviewActivity = syncwire.KindReviewActivity
	KindReviewThread   = syncwire.KindReviewThread
	KindReviewComment  = syncwire.KindReviewComment
	KindReviewMark     = syncwire.KindReviewMark
)

// SyncObject 是同步组的一行。
//
// AgentredFingerprint 单独成列（而不是埋在 payload 里）有两个用处：设备级对象（路径、
// 设备偏好、CLI 路径）据此 join 到 devices，web 控制台不需要额外映射表；路径记录的账号内自然键
// （项目同步标识, 指纹）也建在它上面，R4b 的重复由数据库唯一约束一次性挡住。
type SyncObject struct {
	ID     int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID int64  `gorm:"column:user_id"`
	Kind   string `gorm:"column:kind"`
	SyncID string `gorm:"column:sync_id"`
	// ScopeSyncID 是这一行自然键的第二段：它装什么取决于 kind。
	// project_location 装项目的 sync_id, device_cli_path 装**运行时类型**;
	// 其余 kind 恒为空串。叫 project_sync_id 时它对后者是句假话。
	ScopeSyncID         string `gorm:"column:scope_sync_id;default:''"`
	AgentredFingerprint string `gorm:"column:agentred_fingerprint;default:''"`
	Payload             string `gorm:"column:payload"`
	// Version 由账号级单调序列分配，是 R4 唯一的胜负依据。
	Version int64 `gorm:"column:version"`
	// SyncUpdatedAt 是客户端提交的最后修改时间，只用于展示与 30 天窗口计算，
	// 不参与任何胜负比较。
	//
	// 列叫 updated_at（sync_objects 是同步元数据的专表，前缀冗余，
	// 2026-08-27-schema-overhaul.md 决策 13），字段却**刻意**不叫 UpdatedAt：
	// GORM 按字段名认自己的自动时间戳列，取名 UpdatedAt 会让任何一条普通 Updates
	// 都把客户端报的时刻改写成服务端的当下——正是决策 10 在会话表上刚拆掉的那个陷阱。
	SyncUpdatedAt int64 `gorm:"column:updated_at;default:0"`
	// OriginFingerprint 是最后一次修改来自哪台机器（决策 14：跨机引用一律用指纹）。
	// 空串 = 不是任何一台设备推上来的（server 自己落的墓碑）。
	OriginFingerprint string `gorm:"column:origin_fingerprint;default:''"`
	DeletedAt         int64  `gorm:"column:deleted_at;default:0"`
	Createtime        int64  `gorm:"column:createtime;default:0"`
	Updatetime        int64  `gorm:"column:updatetime;default:0"`
}

func (*SyncObject) TableName() string { return "sync_objects" }

// IsDeleted 判断这一行是不是墓碑。
func (o *SyncObject) IsDeleted() bool { return o != nil && o.DeletedAt > 0 }

// 账号级单调递增的版本序列住在 sync_account_seqs 表里，这里**刻意没有**对应的
// entity：分配版本必须由数据库一次做完（`INSERT … ON DUPLICATE KEY UPDATE` 配
// `LAST_INSERT_ID`）
// （见 sync_repo.NextVersion），一个 gorm 结构体只会引来先读后写那种用法，而先读
// 后写在多副本并发上行时会把同一个版本号发给两次上行，R4 的「较大者胜」立刻失去
// 可比性。表结构以迁移里的 DDL 为准。

// DeviceSyncState 记录每台设备最近一次**把增量消费干净**的时刻，供 R6a 判超窗口
// （见 sync_svc.Pull：只有拉回空页才刷新它）。没有这一行 = 首次登录，不算超窗口。
type DeviceSyncState struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// (user_id, device_id) 是自然键，落在唯一索引上；行身份由 ID 承担。
	UserID     int64 `gorm:"column:user_id"`
	DeviceID   int64 `gorm:"column:device_id"`
	LastSyncAt int64 `gorm:"column:last_sync_at;default:0"`
	Updatetime int64 `gorm:"column:updatetime;default:0"`
}

func (*DeviceSyncState) TableName() string { return "sync_device_states" }

// SyncAvatar 按内容哈希存放头像正文，与设备无关。
type SyncAvatar struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// (user_id, content_hash) 是自然键，落在唯一索引上；行身份由 ID 承担。
	UserID      int64  `gorm:"column:user_id"`
	ContentHash string `gorm:"column:content_hash"`
	ContentType string `gorm:"column:content_type;default:''"`
	Content     string `gorm:"column:content"`
	Createtime  int64  `gorm:"column:createtime;default:0"`
}

func (*SyncAvatar) TableName() string { return "sync_avatars" }

// DeviceLocalPath 是上报组的一行：某台设备上某个项目的本机路径。
type DeviceLocalPath struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// (user_id, device_id, project_sync_id) 是自然键，落在唯一索引上；行身份由 ID 承担。
	UserID        int64  `gorm:"column:user_id"`
	DeviceID      int64  `gorm:"column:device_id"`
	ProjectSyncID string `gorm:"column:project_sync_id"`
	Path          string `gorm:"column:path"`
	Updatetime    int64  `gorm:"column:updatetime;default:0"`
}

func (*DeviceLocalPath) TableName() string { return "device_local_paths" }
