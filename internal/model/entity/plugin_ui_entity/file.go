// Package plugin_ui_entity 定义插件界面文件的元数据实体与哈希校验规则。
package plugin_ui_entity

// PluginUIFile 对应 plugin_ui_files 表：每个 (user_id, sha256) 至多一行，
// 界面文件正文按内容寻址存在共享文件卷上，不进数据库。
type PluginUIFile struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID           int64  `gorm:"column:user_id"`
	SHA256           string `gorm:"column:sha256"`
	Size             int64  `gorm:"column:size;default:0"`
	LastReferencedAt int64  `gorm:"column:last_referenced_at;default:0"`
	Createtime       int64  `gorm:"column:createtime;default:0"`
}

func (*PluginUIFile) TableName() string { return "plugin_ui_files" }

// IsValidSHA256 校验是否为 64 位小写十六进制 SHA-256 摘要。
// 所有涉及磁盘路径或数据库查询的入口必须先通过此校验。
func IsValidSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
