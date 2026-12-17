// Package git_repo_entity 定义账号托管 git 仓库的持久化实体。
package git_repo_entity

const (
	// StatusEnabled 表示仓库已启用托管，可通过 smart HTTP 访问。
	StatusEnabled int8 = 1
	// StatusDisabled 表示仓库已停用托管：保留磁盘文件，不再提供 smart HTTP 访问。
	StatusDisabled int8 = 2

	// UpstreamStateNone 表示未配置上游仓库。
	UpstreamStateNone = ""
	// UpstreamStateCloning 表示正在执行首次上游克隆。
	UpstreamStateCloning = "cloning"
	// UpstreamStateOK 表示托管基线与上游已同步。
	UpstreamStateOK = "ok"
	// UpstreamStatePendingPush 表示托管基线已有尚未推回上游的合并提交。
	UpstreamStatePendingPush = "pending_push"
	// UpstreamStateFailed 表示最近一次上游同步或克隆失败。
	UpstreamStateFailed = "failed"
)

// GitRepo 是一个项目在 server 上的托管裸仓库元数据。
// 磁盘路径严格由整数 (user_id, id) 拼出，从不使用请求文本或项目名。
type GitRepo struct {
	ID                  int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID              int64  `gorm:"column:user_id"`
	ProjectSyncID       string `gorm:"column:project_sync_id"`
	DefaultBranch       string `gorm:"column:default_branch;default:''"`
	UpstreamURL         string `gorm:"column:upstream_url;default:''"`
	UpstreamTokenEnc    string `gorm:"column:upstream_token_enc;default:''"`
	SizeBytes           int64  `gorm:"column:size_bytes;default:0"`
	LastSyncAt          int64  `gorm:"column:last_sync_at;default:0"`
	LastSyncOk          bool   `gorm:"column:last_sync_ok;default:false"`
	LastSyncErrorCode   string `gorm:"column:last_sync_error_code;default:''"`
	LastSyncErrorDetail string `gorm:"column:last_sync_error_detail;default:''"`
	UpstreamState       string `gorm:"column:upstream_state;default:''"`
	PendingPushBranch   string `gorm:"column:pending_push_branch;default:''"`
	Status              int8   `gorm:"column:status;default:1"`
	Createtime          int64  `gorm:"column:createtime;default:0"`
	Updatetime          int64  `gorm:"column:updatetime;default:0"`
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
