// Package git_repo_entity 定义账号托管 git 仓库的持久化实体。
package git_repo_entity

const (
	// StatusEnabled 表示仓库已启用托管，可通过 smart HTTP 访问。
	StatusEnabled int8 = 1
	// StatusDisabled 表示仓库已停用托管：保留磁盘文件，不再提供 smart HTTP 访问。
	StatusDisabled int8 = 2
)

// GitRepo 是一个项目在 server 上的托管裸仓库元数据。
// 磁盘路径严格由整数 (user_id, id) 拼出，从不使用请求文本或项目名。
type GitRepo struct {
	ID            int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID        int64  `gorm:"column:user_id"`
	ProjectSyncID string `gorm:"column:project_sync_id"`
	DefaultBranch string `gorm:"column:default_branch;default:''"`
	SizeBytes     int64  `gorm:"column:size_bytes;default:0"`
	Status        int8   `gorm:"column:status;default:1"`
	Createtime    int64  `gorm:"column:createtime;default:0"`
	Updatetime    int64  `gorm:"column:updatetime;default:0"`
}

func (*GitRepo) TableName() string { return "git_repos" }

// IsEnabled 报告仓库是否处于启用状态。
func (r *GitRepo) IsEnabled() bool {
	return r != nil && r.Status == StatusEnabled
}

// IsDisabled 报告仓库是否处于停用状态。
func (r *GitRepo) IsDisabled() bool {
	return r != nil && r.Status == StatusDisabled
}
