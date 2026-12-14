// Package review 定义控制台审阅模块端点（/v1/reviews…，契约 C5）的 HTTP 传输契约。
//
// 所有对象全部住在既有的 sync_objects 里，标识一律使用同步标识（sync_id / short_id），
// 不含桌面端本地自增编号。账号始终取自鉴权上下文，请求体不含身份字段。
package review

import "github.com/cago-frame/cago/server/mux"

// CommitItem 是审阅轮次里的一条提交摘要。
type CommitItem struct {
	SHA     string `json:"sha" binding:"required,min=7,max=64"`
	Subject string `json:"subject" binding:"omitempty,max=500"`
}

// DeliveryItem 是服务端交回给浏览器的待投递消息（契约 C4）。
type DeliveryItem struct {
	Conversation      string `json:"conversation,omitempty"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	AgentSyncID       string `json:"agent_sync_id,omitempty"`
	ProjectSyncID     string `json:"project_sync_id,omitempty"`
	Text              string `json:"text"`
}

// ReviewItem 是控制台审阅列表与详情共用的审阅视图（无本地编号）。
type ReviewItem struct {
	SyncID                    string `json:"sync_id"`
	ShortID                   string `json:"short_id"`
	ProjectSyncID             string `json:"project_sync_id"`
	Title                     string `json:"title"`
	Description               string `json:"description,omitempty"`
	SourceBranch              string `json:"source_branch"`
	BaseBranch                string `json:"base_branch"`
	OriginKind                string `json:"origin_kind"`
	OriginAgentSyncID         string `json:"origin_agent_sync_id,omitempty"`
	OriginConversation        string `json:"origin_conversation,omitempty"`
	OriginTitle               string `json:"origin_title,omitempty"`
	OriginDeviceFingerprint   string `json:"origin_device_fingerprint,omitempty"`
	ReviewerKind              string `json:"reviewer_kind"`
	ReviewerAgentSyncID       string `json:"reviewer_agent_sync_id,omitempty"`
	ReviewerConversation      string `json:"reviewer_conversation,omitempty"`
	ReviewerDeviceFingerprint string `json:"reviewer_device_fingerprint,omitempty"`
	HostKind                  string `json:"host_kind"`
	HostDeviceFingerprint     string `json:"host_device_fingerprint,omitempty"`
	HostPath                  string `json:"host_path,omitempty"`
	IssueSyncID               string `json:"issue_sync_id,omitempty"`
	Status                    string `json:"status"`
	Round                     int    `json:"round"`
	HeadSHA                   string `json:"head_sha"`
	ApprovedHead              string `json:"approved_head,omitempty"`
	MergedSHA                 string `json:"merged_sha,omitempty"`
	MergeMethod               string `json:"merge_method,omitempty"`
	UpstreamState             string `json:"upstream_state,omitempty"`
	UpstreamError             string `json:"upstream_error,omitempty"`
	HumanVerdictRound         int    `json:"human_verdict_round"`
	Createtime                int64  `json:"createtime"`
	Updatetime                int64  `json:"updatetime"`
	NeedsMe                   bool   `json:"needs_me"`
	UnresolvedCount           int    `json:"unresolved_count"`
	DraftCount                int    `json:"draft_count"`
}

// ActivityItem 是审阅的一条仅追加动态记录。
type ActivityItem struct {
	SyncID           string       `json:"sync_id"`
	ReviewSyncID     string       `json:"review_sync_id"`
	Kind             string       `json:"kind"`
	ActorKind        string       `json:"actor_kind"`
	ActorAgentSyncID string       `json:"actor_agent_sync_id,omitempty"`
	At               int64        `json:"at"`
	Round            int          `json:"round"`
	HeadSHA          string       `json:"head_sha,omitempty"`
	BaseSHA          string       `json:"base_sha,omitempty"`
	Commits          []CommitItem `json:"commits,omitempty"`
	Verdict          string       `json:"verdict,omitempty"`
	CommentCount     int          `json:"comment_count,omitempty"`
	Summary          string       `json:"summary,omitempty"`
	FixAgentSyncID   string       `json:"fix_agent_sync_id,omitempty"`
	MergeMethod      string       `json:"merge_method,omitempty"`
	MergedSHA        string       `json:"merged_sha,omitempty"`
	OK               bool         `json:"ok"`
	Reason           string       `json:"reason,omitempty"`
}

// ThreadItem 是审阅的一个行评论对话串。
type ThreadItem struct {
	SyncID       string `json:"sync_id"`
	ReviewSyncID string `json:"review_sync_id"`
	Round        int    `json:"round"`
	Path         string `json:"path"`
	Side         string `json:"side"`
	StartLine    int    `json:"start_line"`
	EndLine      int    `json:"end_line"`
	Snippet      string `json:"snippet,omitempty"`
	Resolved     bool   `json:"resolved"`
	Draft        bool   `json:"draft"`
	Createtime   int64  `json:"createtime"`
	Updatetime   int64  `json:"updatetime"`
}

// CommentItem 是挂在对话串或整体意见动态下的一条评论。
type CommentItem struct {
	SyncID           string `json:"sync_id"`
	ReviewSyncID     string `json:"review_sync_id"`
	ThreadSyncID     string `json:"thread_sync_id,omitempty"`
	ActivitySyncID   string `json:"activity_sync_id,omitempty"`
	ActorKind        string `json:"actor_kind"`
	ActorAgentSyncID string `json:"actor_agent_sync_id,omitempty"`
	Body             string `json:"body"`
	Createtime       int64  `json:"createtime"`
}

// ── 读端点 ──────────────────────────────────────────────────────────────────

type ListRequest struct {
	mux.Meta      `path:"/v1/reviews" method:"GET"`
	Status        string `form:"status" binding:"omitempty,oneof=all needs_me pending changes approved merged closed"`
	ProjectSyncID string `form:"project_sync_id" binding:"omitempty,max=128"`
	Keyword       string `form:"keyword" binding:"omitempty,max=200"`
	NeedsMe       bool   `form:"needs_me"`
}

type ListResponse struct {
	Items        []ReviewItem     `json:"items"`
	StatusCounts map[string]int64 `json:"status_counts"`
	NeedsMeCount int64            `json:"needs_me_count"`
	OpenCount    int64            `json:"open_count"`
}

type GetRequest struct {
	mux.Meta `path:"/v1/reviews/:id" method:"GET"`
	ID       string `uri:"id" binding:"required,max=128"`
}

type GetResponse struct {
	Review     ReviewItem     `json:"review"`
	Activities []ActivityItem `json:"activities"`
	Threads    []ThreadItem   `json:"threads"`
	Comments   []CommentItem  `json:"comments"`
}

// ── 写端点 ──────────────────────────────────────────────────────────────────

type MutationResponse struct {
	SyncID   string        `json:"sync_id"`
	Version  int64         `json:"version"`
	Delivery *DeliveryItem `json:"delivery,omitempty"`
}

type CreateRequest struct {
	mux.Meta                  `path:"/v1/reviews" method:"POST"`
	ProjectSyncID             string       `json:"project_sync_id" binding:"required,max=128"`
	Title                     string       `json:"title" binding:"required,max=500"`
	Description               string       `json:"description" binding:"omitempty,max=65535"`
	SourceBranch              string       `json:"source_branch" binding:"required,max=255"`
	BaseBranch                string       `json:"base_branch" binding:"required,max=255"`
	OriginKind                string       `json:"origin_kind" binding:"omitempty,oneof=session agent user"`
	OriginAgentSyncID         string       `json:"origin_agent_sync_id" binding:"omitempty,max=128"`
	OriginConversation        string       `json:"origin_conversation" binding:"omitempty,max=128"`
	OriginTitle               string       `json:"origin_title" binding:"omitempty,max=500"`
	OriginDeviceFingerprint   string       `json:"origin_device_fingerprint" binding:"omitempty,max=128"`
	ReviewerKind              string       `json:"reviewer_kind" binding:"omitempty,oneof=user agent"`
	ReviewerAgentSyncID       string       `json:"reviewer_agent_sync_id" binding:"omitempty,max=128"`
	ReviewerConversation      string       `json:"reviewer_conversation" binding:"omitempty,max=128"`
	ReviewerDeviceFingerprint string       `json:"reviewer_device_fingerprint" binding:"omitempty,max=128"`
	HostKind                  string       `json:"host_kind" binding:"required,oneof=server machine"`
	HostDeviceFingerprint     string       `json:"host_device_fingerprint" binding:"omitempty,max=128"`
	HostPath                  string       `json:"host_path" binding:"omitempty,max=1024"`
	IssueSyncID               string       `json:"issue_sync_id" binding:"omitempty,max=128"`
	HeadSHA                   string       `json:"head_sha" binding:"required,min=7,max=64"`
	BaseSHA                   string       `json:"base_sha" binding:"omitempty,min=7,max=64"`
	Commits                   []CommitItem `json:"commits" binding:"required,min=1,max=500,dive"`
}

type PatchRequest struct {
	mux.Meta             `path:"/v1/reviews/:id" method:"PATCH"`
	ID                   string  `uri:"id" binding:"required,max=128"`
	OriginConversation   *string `json:"origin_conversation" binding:"omitempty,max=128"`
	ReviewerConversation *string `json:"reviewer_conversation" binding:"omitempty,max=128"`
	DeviceFingerprint    *string `json:"device_fingerprint" binding:"omitempty,max=128"`
	OriginAgentSyncID    *string `json:"origin_agent_sync_id" binding:"omitempty,max=128"`
	OriginTitle          *string `json:"origin_title" binding:"omitempty,max=500"`
}

type ReadyRequest struct {
	mux.Meta `path:"/v1/reviews/:id/ready" method:"POST"`
	ID       string       `uri:"id" binding:"required,max=128"`
	HeadSHA  string       `json:"head_sha" binding:"required,min=7,max=64"`
	BaseSHA  string       `json:"base_sha" binding:"omitempty,min=7,max=64"`
	Commits  []CommitItem `json:"commits" binding:"required,min=1,max=500,dive"`
}

type SubmitRequest struct {
	mux.Meta       `path:"/v1/reviews/:id/submit" method:"POST"`
	ID             string `uri:"id" binding:"required,max=128"`
	Verdict        string `json:"verdict" binding:"required,oneof=changes approve"`
	Summary        string `json:"summary" binding:"omitempty,max=65535"`
	FixAgentSyncID string `json:"fix_agent_sync_id" binding:"omitempty,max=128"`
}

type CloseRequest struct {
	mux.Meta `path:"/v1/reviews/:id/close" method:"POST"`
	ID       string `uri:"id" binding:"required,max=128"`
}

type ReopenRequest struct {
	mux.Meta `path:"/v1/reviews/:id/reopen" method:"POST"`
	ID       string `uri:"id" binding:"required,max=128"`
}

type MergedRequest struct {
	mux.Meta  `path:"/v1/reviews/:id/merged" method:"POST"`
	ID        string `uri:"id" binding:"required,max=128"`
	HeadSHA   string `json:"head_sha" binding:"required,min=7,max=64"`
	Method    string `json:"method" binding:"required,oneof=squash merge"`
	MergedSHA string `json:"merged_sha" binding:"required,min=7,max=64"`
}

type UpstreamRequest struct {
	mux.Meta `path:"/v1/reviews/:id/upstream" method:"POST"`
	ID       string `uri:"id" binding:"required,max=128"`
	OK       bool   `json:"ok"`
	Reason   string `json:"reason" binding:"omitempty,max=2000"`
}

type ThreadMutationResponse struct {
	SyncID        string `json:"sync_id"`
	CommentSyncID string `json:"comment_sync_id,omitempty"`
	Version       int64  `json:"version"`
}

type CreateThreadRequest struct {
	mux.Meta  `path:"/v1/reviews/:id/threads" method:"POST"`
	ID        string `uri:"id" binding:"required,max=128"`
	Round     int    `json:"round" binding:"omitempty,min=1"`
	Path      string `json:"path" binding:"required,max=1024"`
	Side      string `json:"side" binding:"required,oneof=base source"`
	StartLine int    `json:"start_line" binding:"required,min=1"`
	EndLine   int    `json:"end_line" binding:"required,min=1"`
	Snippet   string `json:"snippet" binding:"omitempty,max=16384"`
	Body      string `json:"body" binding:"required,max=65535"`
}

type UpdateThreadRequest struct {
	mux.Meta `path:"/v1/reviews/:id/threads/:tid" method:"PATCH"`
	ID       string  `uri:"id" binding:"required,max=128"`
	TID      string  `uri:"tid" binding:"required,max=128"`
	Body     *string `json:"body" binding:"omitempty,max=65535"`
	Resolved *bool   `json:"resolved"`
}

type DeleteThreadRequest struct {
	mux.Meta `path:"/v1/reviews/:id/threads/:tid" method:"DELETE"`
	ID       string `uri:"id" binding:"required,max=128"`
	TID      string `uri:"tid" binding:"required,max=128"`
}

type CreateCommentRequest struct {
	mux.Meta       `path:"/v1/reviews/:id/comments" method:"POST"`
	ID             string `uri:"id" binding:"required,max=128"`
	ThreadSyncID   string `json:"thread_sync_id" binding:"omitempty,max=128"`
	ActivitySyncID string `json:"activity_sync_id" binding:"omitempty,max=128"`
	Body           string `json:"body" binding:"required,max=65535"`
}

type CommentMutationResponse struct {
	SyncID   string        `json:"sync_id"`
	Version  int64         `json:"version"`
	Delivery *DeliveryItem `json:"delivery,omitempty"`
}
