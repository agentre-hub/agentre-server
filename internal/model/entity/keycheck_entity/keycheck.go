// Package keycheck_entity 是 server_key_checks：每个加密用途一行「首次使用时算出的
// 校验值」，用来在启动时确认配置的密钥就是这套库当初用的那一把（规格 2026-12-03
// 「加密密钥」）。校验值由主密钥单向算出，库里不存密钥，也反推不出密钥。
package keycheck_entity

// PurposeMaster 是主加密密钥的用途名：server_key_checks.purpose 的取值。
const PurposeMaster = "master"

// KeyCheck 是 server_key_checks 的一行。
type KeyCheck struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	Purpose    string `gorm:"column:purpose"`
	CheckValue string `gorm:"column:check_value"`
	Createtime int64  `gorm:"column:createtime;default:0"`
	Updatetime int64  `gorm:"column:updatetime;default:0"`
}

func (*KeyCheck) TableName() string { return "server_key_checks" }
