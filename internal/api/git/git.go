// Package git 定义 git 托管管理端点、短期凭据端点以及托管仓库读写接口的传输契约（契约 C5）。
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

// RepoItem 是单个托管仓库的对外视图。令牌永不返回，仅通过 upstream_token_set 反映是否已设置。
type RepoItem struct {
	ProjectSyncID     string `json:"project_sync_id"`
	URL               string `json:"url"`
	UpstreamURL       string `json:"upstream_url"`
	UpstreamTokenSet  bool   `json:"upstream_token_set"`
	DefaultBranch     string `json:"default_branch"`
	SizeBytes         int64  `json:"size_bytes"`
	QuotaBytes        int64  `json:"quota_bytes"`
	LastSyncAt        int64  `json:"last_sync_at"`
	LastSyncOk        bool   `json:"last_sync_ok"`
	LastSyncError     string `json:"last_sync_error"`
	LastSyncErrorCode string `json:"last_sync_error_code,omitempty"`
	UpstreamState     string `json:"upstream_state,omitempty"`
	Empty             bool   `json:"empty"`
	Enabled           bool   `json:"enabled"`
}

// ListReposRequest 列出当前账号下全部托管仓库。
type ListReposRequest struct {
	mux.Meta `path:"/v1/git/repos" method:"GET"`
}

// ListReposResponse 返回当前账号下的托管仓库列表。
type ListReposResponse struct {
	Items []RepoItem `json:"items"`
}

// EnableRepoRequest 启用、重新启用或更新某个项目的 git 托管与上游配置（仅桌面端设备）。
// UpstreamToken 省略表示保留原令牌，显式传空串表示清除令牌；更换上游主机时除非同时传入新令牌，否则丢弃旧令牌。
type EnableRepoRequest struct {
	mux.Meta      `path:"/v1/git/repos/:project" method:"PUT"`
	Project       string  `uri:"project" binding:"required"`
	UpstreamURL   string  `json:"upstream_url"`
	UpstreamToken *string `json:"upstream_token,omitempty"`
}

// EnableRepoResponse 返回启用或更新后的仓库视图。
type EnableRepoResponse struct {
	RepoItem
}

// SyncRepoRequest 手动触发一次上游基线分支同步（会话或设备）。
type SyncRepoRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/sync" method:"POST"`
	Project  string `uri:"project" binding:"required"`
}

// SyncRepoResponse 返回同步后的仓库视图。
type SyncRepoResponse struct {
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

// HeadItem 是托管仓库中的单个分支头。
type HeadItem struct {
	Name    string `json:"name"`
	SHA     string `json:"sha"`
	Current bool   `json:"current"`
}

// HeadsRequest 查询托管仓库的全部分支与默认基线。
type HeadsRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/heads" method:"GET"`
	Project  string `uri:"project" binding:"required"`
}

// HeadsResponse 返回托管仓库分支头列表与默认基线（与 C4 同形，snake_case）。
type HeadsResponse struct {
	Heads       []HeadItem `json:"heads"`
	DefaultBase string     `json:"default_base"`
	OriginHeads []string   `json:"origin_heads,omitempty"`
}

// FileChangeItem 是范围 diff 中的单个文件变更摘要。
type FileChangeItem struct {
	Path    string `json:"path"`
	OldPath string `json:"old_path,omitempty"`
	Status  string `json:"status"`
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	Binary  bool   `json:"binary"`
	OldSize int64  `json:"old_size"`
	NewSize int64  `json:"new_size"`
}

// CommitItem 是范围内的单条提交摘要。
type CommitItem struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	At      int64  `json:"at"`
}

// RangeRequest 查询两个引用之间的文件变更与提交列表。
type RangeRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/range" method:"GET"`
	Project  string `uri:"project" binding:"required"`
	Base     string `form:"base" binding:"required"`
	Head     string `form:"head" binding:"required"`
	Direct   bool   `form:"direct"`
}

// RangeResponse 返回 merge-base（或直接比较起点）、头提交、变更文件与提交列表。
type RangeResponse struct {
	MergeBase string           `json:"merge_base"`
	Head      string           `json:"head"`
	BaseSHA   string           `json:"base_sha"`
	Files     []FileChangeItem `json:"files"`
	Commits   []CommitItem     `json:"commits"`
	Truncated bool             `json:"truncated"`
}

// FileRequest 读取托管仓库指定提交下单个文件的内容。
type FileRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/file" method:"GET"`
	Project  string `uri:"project" binding:"required"`
	Commit   string `form:"commit" binding:"required"`
	Path     string `form:"path" binding:"required"`
}

// FileResponse 返回指定提交的文件字节内容（JSON base64）与存在/超限标记。
type FileResponse struct {
	Content  []byte `json:"content"`
	Exists   bool   `json:"exists"`
	TooLarge bool   `json:"too_large"`
}

// UpstreamPushStatus 描述合并后或重试推回上游的状态与失败分类。
type UpstreamPushStatus struct {
	State  string `json:"state"`          // none | ok | failed
	Code   string `json:"code,omitempty"` // diverged | auth_failed | network | rejected
	Detail string `json:"detail,omitempty"`
}

// MergeRequest 在托管裸仓库上无工作区合并源分支到基线，并按配置推回上游。
type MergeRequest struct {
	mux.Meta       `path:"/v1/git/repos/:project/merge" method:"POST"`
	Project        string `uri:"project"`
	Review         string `json:"review"`
	Base           string `json:"base" binding:"required"`
	Source         string `json:"source" binding:"required"`
	ExpectedSource string `json:"expected_source" binding:"required"`
	Method         string `json:"method"`
	Title          string `json:"title" binding:"required"`
	Body           string `json:"body"`
}

// MergeResponse 返回合并后的提交 SHA 与上游推回结果。
type MergeResponse struct {
	MergedSHA string             `json:"merged_sha"`
	Pushed    bool               `json:"pushed"`
	Upstream  UpstreamPushStatus `json:"upstream"`
}

// PushUpstreamRequest 重试将托管分支推回上游；Base 省略时推回默认分支。
type PushUpstreamRequest struct {
	mux.Meta `path:"/v1/git/repos/:project/push-upstream" method:"POST"`
	Project  string `uri:"project"`
	Base     string `json:"base,omitempty"`
}

// PushUpstreamResponse 返回上游推回结果。
type PushUpstreamResponse struct {
	Upstream UpstreamPushStatus `json:"upstream"`
}

// GitErrorData 是 gitkit 结构化错误在错误信封 data 字段中的载荷（契约 C5）。
type GitErrorData struct {
	Code   string   `json:"code"`
	Detail string   `json:"detail,omitempty"`
	Files  []string `json:"files,omitempty"`
}
