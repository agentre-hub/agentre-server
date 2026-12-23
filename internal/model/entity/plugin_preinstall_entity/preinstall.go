// Package plugin_preinstall_entity 记录账号里哪些附带插件已经预装过：每个账号每个
// 插件标识一条，有记录就不再创建。它不随插件行或同步删除记录消失，停用、卸载后的
// 同步删除记录被清理也不会让插件再回来。
package plugin_preinstall_entity

// PluginPreinstall 对应 plugin_preinstalls 表。
type PluginPreinstall struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID     int64  `gorm:"column:user_id"`
	PluginKey  string `gorm:"column:plugin_key"`
	Createtime int64  `gorm:"column:createtime;default:0"`
}

func (*PluginPreinstall) TableName() string { return "plugin_preinstalls" }
