// Package setting_entity 是管理后台改的运行设置（server_settings）：一个分节一行，
// 没存过的分节取 runtimesettings.Defaults（规格 2026-12-03「设置」、决策 8）。
package setting_entity

import "encoding/json"

// Setting 是 server_settings 的一行。value 存该分节的 JSON 原文，解释交给
// runtimesettings.ApplySection；updated_by 是最近一次保存的管理员账号。
type Setting struct {
	ID         int64           `gorm:"column:id;primaryKey;autoIncrement"`
	Section    string          `gorm:"column:section"`
	Value      json.RawMessage `gorm:"column:value"`
	UpdatedBy  int64           `gorm:"column:updated_by;default:0"`
	Updatetime int64           `gorm:"column:updatetime;default:0"`
}

func (*Setting) TableName() string { return "server_settings" }
