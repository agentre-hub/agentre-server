// Package git 定义 git 托管管理端点与短期凭据端点的传输契约（契约 C5）。
package git

import "github.com/cago-frame/cago/server/mux"

// IssueCredentialRequest 换取 1 小时有效的短期 git 凭据（仅桌面端与 agentred 设备可用）。
type IssueCredentialRequest struct {
	mux.Meta `path:"/v1/git/credentials" method:"POST"`
}

// IssueCredentialResponse 返回用于 /git/* Basic 鉴权的短期凭据。
type IssueCredentialResponse struct {
	Username  string `json:"username"`
	Password  string `json:"password"`
	ExpiresAt int64  `json:"expires_at"`
}

// RepoItem 是单个托管仓库的对外视图。
type RepoItem struct {
	ProjectSyncID    string `json:"project_sync_id"`
	URL              string `json:"url"`
	UpstreamURL      string `json:"upstream_url"`
	UpstreamTokenSet bool   `json:"upstream_token_set"`
	DefaultBranch    string `json:"default_branch"`
	SizeBytes        int64  `json:"size_bytes"`
	QuotaBytes       int64  `json:"quota_bytes"`
	LastSyncAt       int64  `json:"last_sync_at"`
	LastSyncOk       bool   `json:"last_sync_ok"`
	LastSyncError    string `json:"last_sync_error"`
	Empty            bool   `json:"empty"`
	Enabled          bool   `json:"enabled"`
}

// ListReposRequest 列出当前账号下全部托管仓库。
type ListReposRequest struct {
	mux.Meta `path:"/v1/git/repos" method:"GET"`
}

// ListReposResponse 返回当前账号下的托管仓库列表。
type ListReposResponse struct {
	Items []RepoItem `json:"items"`
}

// EnableRepoRequest 启用或重新启用某个项目的 git 托管（仅桌面端设备）。
type EnableRepoRequest struct {
	mux.Meta `path:"/v1/git/repos/:project" method:"PUT"`
	Project  string `uri:"project" binding:"required"`
}

// EnableRepoResponse 返回启用后的仓库视图。
type EnableRepoResponse struct {
	RepoItem
}

// DisableRepoRequest 停用某个项目的 git 托管，保留磁盘文件（仅桌面端设备）。
type DisableRepoRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/disable" method:"POST"`
	Project  string `uri:"project" binding:"required"`
}

// DisableRepoResponse 停用成功答复。
type DisableRepoResponse struct{}

// DeleteRepoRequest 永久删除某个项目的托管仓库及其磁盘文件（仅桌面端设备）。
type DeleteRepoRequest struct {
	mux.Meta `path:"/v1/git/repos/:project" method:"DELETE"`
	Project  string `uri:"project" binding:"required"`
}

// DeleteRepoResponse 删除成功答复。
type DeleteRepoResponse struct{}
