// Package audit_entity 维护管理后台的审计日志（admin_audit_logs）：每一次管理员写操作一条，
// 与被审计的改动写在同一个事务里，记不下就不执行（规格 2026-12-03 决策 17）。
package audit_entity

import (
	"errors"
	"slices"
)

// 操作类型。它们同时是接口筛选条件的取值，改动这里等于改一处对外契约。
const (
	ActionBan            = "ban"
	ActionUnban          = "unban"
	ActionDeleteAccount  = "delete_account"
	ActionGrantAdmin     = "grant_admin"
	ActionRevokeAdmin    = "revoke_admin"
	ActionSignOutAll     = "sign_out_all"
	ActionRevokeDevice   = "revoke_device"
	ActionEndSession     = "end_session"
	ActionRevokeToken    = "revoke_token"
	ActionCloseForward   = "close_forward"
	ActionUpdateSettings = "update_settings"
	// 模型资料（规格 2026-12-22-token-usage「管理后台 · 模型」）。删除一条待生效的价格
	// 属于「更正」。
	ActionAddModel           = "add_model"
	ActionRepriceModel       = "reprice_model"
	ActionCorrectModelPrice  = "correct_model_price"
	ActionChangeModelContext = "change_model_context"
	ActionRestoreModel       = "restore_model"
	ActionDeleteModel        = "delete_model"
)

// 对象类型。
const (
	ObjectAccount     = "account"
	ObjectDevice      = "device"
	ObjectSession     = "session"
	ObjectToken       = "token"
	ObjectPortForward = "port_forward"
	ObjectSettings    = "settings"
	ObjectModel       = "model"
)

var (
	// ErrActionInvalid 表示操作类型不在上面那组字面量里。
	ErrActionInvalid = errors.New("audit action invalid")
	// ErrActorMissing 表示这次写操作没有操作者——审计里没有无主记录。
	ErrActorMissing = errors.New("audit actor missing")
)

// actions 是全部已知操作，Check 与 IsAction 只认这一组。
var actions = []string{
	ActionBan,
	ActionUnban,
	ActionDeleteAccount,
	ActionGrantAdmin,
	ActionRevokeAdmin,
	ActionSignOutAll,
	ActionRevokeDevice,
	ActionEndSession,
	ActionRevokeToken,
	ActionCloseForward,
	ActionUpdateSettings,
	ActionAddModel,
	ActionRepriceModel,
	ActionCorrectModelPrice,
	ActionChangeModelContext,
	ActionRestoreModel,
	ActionDeleteModel,
}

// IsAction 报告操作类型是否已知。
func IsAction(action string) bool { return slices.Contains(actions, action) }

// Entry 是 admin_audit_logs 的一行。
//
// 操作者的名字与邮箱、对象的名称都是**当时**的值：账号删掉之后这条记录仍然要能读懂，
// 所以这张表没有外键，也不跟着被引用的行一起变。
type Entry struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ActorID    int64  `gorm:"column:actor_id"`
	ActorName  string `gorm:"column:actor_name;default:''"`
	ActorEmail string `gorm:"column:actor_email;default:''"`
	IP         string `gorm:"column:ip;default:''"`
	Action     string `gorm:"column:action"`
	ObjectType string `gorm:"column:object_type;default:''"`
	ObjectID   string `gorm:"column:object_id;default:''"`
	ObjectName string `gorm:"column:object_name;default:''"`
	// Detail 是操作相关的补充信息（设置改动的前后值、封禁原因）的 JSON 原文。空串时
	// gorm 把这一列从 INSERT 里省掉，落 NULL。它是 json 列，所以是 string 而不是
	// json.RawMessage：开着 interpolateParams 时驱动把 []byte 插值成 `_binary'…'`，
	// MySQL 以 Error 3144 拒收。
	Detail string `gorm:"column:detail;default:null"`
	// Createtime 是写入时刻（unix 毫秒）。
	Createtime int64 `gorm:"column:createtime;default:0"`
}

func (*Entry) TableName() string { return "admin_audit_logs" }

// Check 校验一条待写入的记录：操作类型必须已知，且必须有操作者。
func (e *Entry) Check() error {
	if e == nil || e.ActorID == 0 {
		return ErrActorMissing
	}
	if !IsAction(e.Action) {
		return ErrActionInvalid
	}
	return nil
}
