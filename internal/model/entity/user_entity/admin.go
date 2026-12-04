package user_entity

// Admin 是 user_admins 的一行：谁拥有管理员身份。
//
// 行身份由自增 ID 承担，user_id 是唯一自然键：一个账号至多一行，授予/撤销就是插入/删除。
type Admin struct {
	ID         int64 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID     int64 `gorm:"column:user_id"`
	Createtime int64 `gorm:"column:createtime;default:0"`
}

func (*Admin) TableName() string { return "user_admins" }

// AdminBootstrap 是 admin_bootstrap 的唯一一行（id 恒为 1）：第一个建成的账号认领过一次
// 就不会再认领，即使这位管理员之后被撤销。
type AdminBootstrap struct {
	ID         uint8 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID     int64 `gorm:"column:user_id"`
	Createtime int64 `gorm:"column:createtime;default:0"`
}

func (*AdminBootstrap) TableName() string { return "admin_bootstrap" }
