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

// AttachmentRefInput 是请求里传入的附件引用（服务端校验哈希归属并覆盖 size）。
type AttachmentRefInput struct {
	SHA256 string `json:"sha256" binding:"required,len=64"`
	Name   string `json:"name" binding:"required,max=255"`
	MIME   string `json:"mime" binding:"omitempty,max=128"`
	Width  int    `json:"width" binding:"omitempty,min=0"`
	Height int    `json:"height" binding:"omitempty,min=0"`
}

// AttachmentItem 是视图里返回的一条附件引用（含短标识与服务端是否已收到字节）。
type AttachmentItem struct {
	ID       string `json:"id"`
	SHA256   string `json:"sha256"`
	Name     string `json:"name"`
	MIME     string `json:"mime,omitempty"`
	Size     int64  `json:"size"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Uploaded bool   `json:"uploaded"`
}

// EvidenceItem 是完成清单条目的一条依据引用（附件名、文件路径或提交哈希）。
type EvidenceItem struct {
	Kind  string `json:"kind" binding:"required,oneof=attachment file commit"`
	Ref   string `json:"ref" binding:"required,max=1024"`
	Label string `json:"label,omitempty" binding:"omitempty,max=255"`
}

// ChecklistItem 是某一轮交付物里的单条完成清单项。
type ChecklistItem struct {
	ID       string         `json:"id,omitempty" binding:"omitempty,max=64"`
	Title    string         `json:"title" binding:"required,max=255"`
	Note     string         `json:"note,omitempty" binding:"omitempty,max=8192"`
	State    string         `json:"state" binding:"required,oneof=done partial skipped"`
	Reason   string         `json:"reason,omitempty" binding:"omitempty,max=8192"`
	Evidence []EvidenceItem `json:"evidence,omitempty" binding:"omitempty,max=20,dive"`
}

// MarkItem 是某个审阅者对单条完成清单项的已发布标记。
type MarkItem struct {
	Round            int    `json:"round"`
	ItemID           string `json:"item_id"`
	ActorKind        string `json:"actor_kind"`
	ActorAgentSyncID string `json:"actor_agent_sync_id,omitempty"`
	Mark             string `json:"mark"`
}

// ChecklistItemView 是面向当前用户的单条完成清单视图（含跨轮变化、沿用认可与我的草稿标记）。
type ChecklistItemView struct {
	Item          ChecklistItem  `json:"item"`
	Change        string         `json:"change,omitempty"`
	Previous      *ChecklistItem `json:"previous,omitempty"`
	PublishedMark string         `json:"published_mark,omitempty"`
	DraftMark     *string        `json:"draft_mark,omitempty"`
	EffectiveMark string         `json:"effective_mark,omitempty"`
	KeptApproved  bool           `json:"kept_approved,omitempty"`
	OtherMarks    []MarkItem     `json:"other_marks,omitempty"`
}

// ManifestDiffItem 是某轮附件清单相对上一轮的单条差异。
type ManifestDiffItem struct {
	Attachment AttachmentItem  `json:"attachment"`
	Prev       *AttachmentItem `json:"prev,omitempty"`
	Change     string          `json:"change"`
}

// RoundItem 是审阅单轮的完整交付视图（含交付说明、附件清单及与上一轮的差异、完成清单与代码提交）。
type RoundItem struct {
	Round            int                `json:"round"`
	At               int64              `json:"at"`
	ActorKind        string             `json:"actor_kind"`
	ActorAgentSyncID string             `json:"actor_agent_sync_id,omitempty"`
	Note             string             `json:"note,omitempty"`
	Attachments      []AttachmentItem   `json:"attachments,omitempty"`
	ManifestDiff     []ManifestDiffItem `json:"manifest_diff,omitempty"`
	Checklist        []ChecklistItem    `json:"checklist,omitempty"`
	HeadSHA          string             `json:"head_sha,omitempty"`
	BaseSHA          string             `json:"base_sha,omitempty"`
	Commits          []CommitItem       `json:"commits,omitempty"`
}

// ReviewerInput 是发起审阅时传入的审阅者条目。
type ReviewerInput struct {
	Kind              string `json:"kind" binding:"required,oneof=user agent"`
	AgentSyncID       string `json:"agent_sync_id,omitempty" binding:"omitempty,max=128"`
	Conversation      string `json:"conversation,omitempty" binding:"omitempty,max=128"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty" binding:"omitempty,max=128"`
}

// ReviewerItem 是审阅里的单个审阅者及其当前结论。
type ReviewerItem struct {
	Kind              string `json:"kind"`
	AgentSyncID       string `json:"agent_sync_id,omitempty"`
	Conversation      string `json:"conversation,omitempty"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	Verdict           string `json:"verdict,omitempty"`
	VerdictRound      int    `json:"verdict_round,omitempty"`
}

// DeliveryItem 是服务端交回给浏览器的待投递消息（契约 C4 / C5）。
type DeliveryItem struct {
	Role              string `json:"role,omitempty"`
	Conversation      string `json:"conversation,omitempty"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	AgentSyncID       string `json:"agent_sync_id,omitempty"`
	ProjectSyncID     string `json:"project_sync_id,omitempty"`
	Text              string `json:"text"`
	CommentID         string `json:"comment_id,omitempty"`
}

// ReviewItem 是控制台审阅列表与详情共用的审阅视图（无本地编号）。
type ReviewItem struct {
	SyncID                  string         `json:"sync_id"`
	ShortID                 string         `json:"short_id"`
	ProjectSyncID           string         `json:"project_sync_id"`
	Title                   string         `json:"title"`
	SourceBranch            string         `json:"source_branch,omitempty"`
	BaseBranch              string         `json:"base_branch,omitempty"`
	HasCode                 bool           `json:"has_code"`
	OriginKind              string         `json:"origin_kind"`
	OriginAgentSyncID       string         `json:"origin_agent_sync_id,omitempty"`
	OriginConversation      string         `json:"origin_conversation,omitempty"`
	OriginTitle             string         `json:"origin_title,omitempty"`
	OriginDeviceFingerprint string         `json:"origin_device_fingerprint,omitempty"`
	Reviewers               []ReviewerItem `json:"reviewers"`
	HumanVerdict            string         `json:"human_verdict,omitempty"`
	HumanVerdictRound       int            `json:"human_verdict_round"`
	HostKind                string         `json:"host_kind,omitempty"`
	HostDeviceFingerprint   string         `json:"host_device_fingerprint,omitempty"`
	HostPath                string         `json:"host_path,omitempty"`
	IssueSyncID             string         `json:"issue_sync_id,omitempty"`
	Status                  string         `json:"status"`
	Round                   int            `json:"round"`
	HeadSHA                 string         `json:"head_sha,omitempty"`
	ApprovedHead            string         `json:"approved_head,omitempty"`
	MergedSHA               string         `json:"merged_sha,omitempty"`
	MergeMethod             string         `json:"merge_method,omitempty"`
	UpstreamState           string         `json:"upstream_state,omitempty"`
	UpstreamError           string         `json:"upstream_error,omitempty"`
	Createtime              int64          `json:"createtime"`
	Updatetime              int64          `json:"updatetime"`
	NeedsMe                 bool           `json:"needs_me"`
	UnresolvedCount         int            `json:"unresolved_count"`
	DraftCount              int            `json:"draft_count"`
	UnseenCount             int            `json:"unseen_count"`
	AttachmentCount         int            `json:"attachment_count"`
	ChecklistCount          int            `json:"checklist_count"`
}

// ActivityItem 是审阅的一条仅追加动态记录。
type ActivityItem struct {
	SyncID           string           `json:"sync_id"`
	ReviewSyncID     string           `json:"review_sync_id"`
	Kind             string           `json:"kind"`
	ActorKind        string           `json:"actor_kind"`
	ActorAgentSyncID string           `json:"actor_agent_sync_id,omitempty"`
	At               int64            `json:"at"`
	Round            int              `json:"round"`
	Note             string           `json:"note,omitempty"`
	Attachments      []AttachmentItem `json:"attachments,omitempty"`
	Checklist        []ChecklistItem  `json:"checklist,omitempty"`
	HeadSHA          string           `json:"head_sha,omitempty"`
	BaseSHA          string           `json:"base_sha,omitempty"`
	Commits          []CommitItem     `json:"commits,omitempty"`
	Verdict          string           `json:"verdict,omitempty"`
	CommentCount     int              `json:"comment_count,omitempty"`
	ThreadSyncIDs    []string         `json:"thread_sync_ids,omitempty"`
	Summary          string           `json:"summary,omitempty"`
	FixAgentSyncID   string           `json:"fix_agent_sync_id,omitempty"`
	ToAgentSyncID    string           `json:"to_agent_sync_id,omitempty"`
	MergeMethod      string           `json:"merge_method,omitempty"`
	MergedSHA        string           `json:"merged_sha,omitempty"`
	OK               bool             `json:"ok"`
	Reason           string           `json:"reason,omitempty"`
}

// CommentItem 是对话串里的一条回复或概览时间线上的一条普通评论。
type CommentItem struct {
	SyncID                string           `json:"sync_id"`
	ReviewSyncID          string           `json:"review_sync_id"`
	ThreadSyncID          string           `json:"thread_sync_id,omitempty"`
	ActorKind             string           `json:"actor_kind"`
	ActorAgentSyncID      string           `json:"actor_agent_sync_id,omitempty"`
	Body                  string           `json:"body,omitempty"`
	Attachments           []AttachmentItem `json:"attachments,omitempty"`
	ToAgentSyncIDs        []string         `json:"to_agent_sync_ids,omitempty"`
	DeliveredConversation string           `json:"delivered_conversation,omitempty"`
	DeliveredQueueID      string           `json:"delivered_queue_id,omitempty"`
	Createtime            int64            `json:"createtime"`
}

// ThreadItem 是审阅的一个锚定对话串（含名下评论）。
type ThreadItem struct {
	SyncID                string        `json:"sync_id"`
	ReviewSyncID          string        `json:"review_sync_id"`
	Round                 int           `json:"round"`
	Anchor                string        `json:"anchor"`
	Path                  string        `json:"path,omitempty"`
	AttachmentSHA256      string        `json:"attachment_sha256,omitempty"`
	Side                  string        `json:"side,omitempty"`
	StartLine             int           `json:"start_line,omitempty"`
	EndLine               int           `json:"end_line,omitempty"`
	X                     float64       `json:"x,omitempty"`
	Y                     float64       `json:"y,omitempty"`
	ItemID                string        `json:"item_id,omitempty"`
	Snippet               string        `json:"snippet,omitempty"`
	Resolved              bool          `json:"resolved"`
	Draft                 bool          `json:"draft"`
	ChatReplyConversation string        `json:"chat_reply_conversation,omitempty"`
	ChatReplyMessage      string        `json:"chat_reply_message,omitempty"`
	ChatReplyAgentSyncID  string        `json:"chat_reply_agent_sync_id,omitempty"`
	ChatReplyAt           int64         `json:"chat_reply_at,omitempty"`
	Createtime            int64         `json:"createtime"`
	Updatetime            int64         `json:"updatetime"`
	Comments              []CommentItem `json:"comments"`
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
	// Revision 随账号下任何审阅数据变化（评论、对话串、标记、撤回都算），不受筛选影响；值不透明。
	Revision     string           `json:"revision"`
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
	Review        ReviewItem          `json:"review"`
	Rounds        []RoundItem         `json:"rounds"`
	Checklist     []ChecklistItemView `json:"checklist"`
	Activities    []ActivityItem      `json:"activities"`
	PlainComments []CommentItem       `json:"plain_comments"`
	Threads       []ThreadItem        `json:"threads"`
}

// ── 写端点 ──────────────────────────────────────────────────────────────────

type MutationResponse struct {
	SyncID     string         `json:"sync_id"`
	Version    int64          `json:"version"`
	Deliveries []DeliveryItem `json:"deliveries,omitempty"`
}

type CreateRequest struct {
	mux.Meta                `path:"/v1/reviews" method:"POST"`
	ProjectSyncID           string               `json:"project_sync_id" binding:"required,max=128"`
	Title                   string               `json:"title" binding:"required,max=500"`
	Note                    string               `json:"note" binding:"omitempty,max=262144"`
	Attachments             []AttachmentRefInput `json:"attachments" binding:"omitempty,max=50,dive"`
	Checklist               []ChecklistItem      `json:"checklist" binding:"omitempty,max=100,dive"`
	SourceBranch            string               `json:"source_branch" binding:"omitempty,max=255"`
	BaseBranch              string               `json:"base_branch" binding:"omitempty,max=255"`
	OriginKind              string               `json:"origin_kind" binding:"omitempty,oneof=session agent user"`
	OriginAgentSyncID       string               `json:"origin_agent_sync_id" binding:"omitempty,max=128"`
	OriginConversation      string               `json:"origin_conversation" binding:"omitempty,max=128"`
	OriginTitle             string               `json:"origin_title" binding:"omitempty,max=500"`
	OriginDeviceFingerprint string               `json:"origin_device_fingerprint" binding:"omitempty,max=128"`
	Reviewers               []ReviewerInput      `json:"reviewers" binding:"omitempty,max=32,dive"`
	HostKind                string               `json:"host_kind" binding:"omitempty,oneof=server machine"`
	HostDeviceFingerprint   string               `json:"host_device_fingerprint" binding:"omitempty,max=128"`
	HostPath                string               `json:"host_path" binding:"omitempty,max=1024"`
	IssueSyncID             string               `json:"issue_sync_id" binding:"omitempty,max=128"`
	HeadSHA                 string               `json:"head_sha" binding:"omitempty,min=7,max=64"`
	BaseSHA                 string               `json:"base_sha" binding:"omitempty,min=7,max=64"`
	Commits                 []CommitItem         `json:"commits" binding:"omitempty,max=500,dive"`
}

type PatchRequest struct {
	mux.Meta          `path:"/v1/reviews/:id" method:"PATCH"`
	ID                string  `uri:"id" binding:"required,max=128"`
	Role              string  `json:"role" binding:"required,oneof=origin reviewer"`
	AgentSyncID       string  `json:"agent_sync_id" binding:"omitempty,max=128"`
	Conversation      string  `json:"conversation" binding:"required,max=128"`
	DeviceFingerprint string  `json:"device_fingerprint" binding:"omitempty,max=128"`
	OriginTitle       *string `json:"origin_title" binding:"omitempty,max=500"`
}

type ReadyRequest struct {
	mux.Meta          `path:"/v1/reviews/:id/ready" method:"POST"`
	ID                string               `uri:"id" binding:"required,max=128"`
	Note              string               `json:"note" binding:"omitempty,max=262144"`
	Attachments       []AttachmentRefInput `json:"attachments" binding:"omitempty,max=50,dive"`
	RemoveAttachments []string             `json:"remove_attachments" binding:"omitempty,max=50"`
	Checklist         []ChecklistItem      `json:"checklist" binding:"omitempty,max=100,dive"`
	ChecklistSet      bool                 `json:"checklist_set"`
	HeadSHA           string               `json:"head_sha" binding:"omitempty,min=7,max=64"`
	BaseSHA           string               `json:"base_sha" binding:"omitempty,min=7,max=64"`
	Commits           []CommitItem         `json:"commits" binding:"omitempty,max=500,dive"`
}

type SubmitRequest struct {
	mux.Meta       `path:"/v1/reviews/:id/submit" method:"POST"`
	ID             string               `uri:"id" binding:"required,max=128"`
	Verdict        string               `json:"verdict" binding:"required,oneof=changes approve"`
	Summary        string               `json:"summary" binding:"omitempty,max=65536"`
	Attachments    []AttachmentRefInput `json:"attachments" binding:"omitempty,max=10,dive"`
	ViewedRound    int                  `json:"viewed_round" binding:"omitempty,min=0"`
	FixAgentSyncID string               `json:"fix_agent_sync_id" binding:"omitempty,max=128"`
	ToAgents       []string             `json:"to_agents" binding:"omitempty,max=16"`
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
	mux.Meta         `path:"/v1/reviews/:id/threads" method:"POST"`
	ID               string               `uri:"id" binding:"required,max=128"`
	Round            int                  `json:"round" binding:"omitempty,min=1"`
	Anchor           string               `json:"anchor" binding:"required,oneof=code note_line file_line image file checklist"`
	Path             string               `json:"path" binding:"omitempty,max=1024"`
	AttachmentSHA256 string               `json:"attachment_sha256" binding:"omitempty,len=64"`
	Side             string               `json:"side" binding:"omitempty,oneof=base source"`
	StartLine        int                  `json:"start_line" binding:"omitempty,min=1"`
	EndLine          int                  `json:"end_line" binding:"omitempty,min=1"`
	X                float64              `json:"x" binding:"omitempty,min=0,max=100"`
	Y                float64              `json:"y" binding:"omitempty,min=0,max=100"`
	ItemID           string               `json:"item_id" binding:"omitempty,max=64"`
	Snippet          string               `json:"snippet" binding:"omitempty,max=16384"`
	Body             string               `json:"body" binding:"omitempty,max=65536"`
	Attachments      []AttachmentRefInput `json:"attachments" binding:"omitempty,max=10,dive"`
}

type UpdateThreadRequest struct {
	mux.Meta    `path:"/v1/reviews/:id/threads/:tid" method:"PATCH"`
	ID          string                `uri:"id" binding:"required,max=128"`
	TID         string                `uri:"tid" binding:"required,max=128"`
	Body        *string               `json:"body" binding:"omitempty,max=65536"`
	Attachments *[]AttachmentRefInput `json:"attachments" binding:"omitempty,max=10,dive"`
	Resolved    *bool                 `json:"resolved"`
}

type DeleteThreadRequest struct {
	mux.Meta `path:"/v1/reviews/:id/threads/:tid" method:"DELETE"`
	ID       string `uri:"id" binding:"required,max=128"`
	TID      string `uri:"tid" binding:"required,max=128"`
}

type CreateCommentRequest struct {
	mux.Meta     `path:"/v1/reviews/:id/comments" method:"POST"`
	ID           string               `uri:"id" binding:"required,max=128"`
	ThreadSyncID string               `json:"thread_sync_id" binding:"omitempty,max=128"`
	Body         string               `json:"body" binding:"omitempty,max=65536"`
	Attachments  []AttachmentRefInput `json:"attachments" binding:"omitempty,max=10,dive"`
	ToAgents     []string             `json:"to_agents" binding:"omitempty,max=16"`
	// PublishDrafts 把当前用户在这条审阅上的草稿对话串与清单标记一并发出，不改审阅状态；
	// 有草稿时正文可以为空。不能与 thread_sync_id 同传。
	PublishDrafts bool `json:"publish_drafts"`
}

type UpdateCommentRequest struct {
	mux.Meta              `path:"/v1/reviews/:id/comments/:cid" method:"PATCH"`
	ID                    string `uri:"id" binding:"required,max=128"`
	CID                   string `uri:"cid" binding:"required,max=128"`
	DeliveredConversation string `json:"delivered_conversation" binding:"omitempty,max=128"`
	DeliveredQueueID      string `json:"delivered_queue_id" binding:"omitempty,max=128"`
}

type DeleteCommentRequest struct {
	mux.Meta `path:"/v1/reviews/:id/comments/:cid" method:"DELETE"`
	ID       string `uri:"id" binding:"required,max=128"`
	CID      string `uri:"cid" binding:"required,max=128"`
}

type CommentMutationResponse struct {
	SyncID     string         `json:"sync_id"`
	Version    int64          `json:"version"`
	Deliveries []DeliveryItem `json:"deliveries,omitempty"`
}

type SetMarkRequest struct {
	mux.Meta `path:"/v1/reviews/:id/marks/:item" method:"PUT"`
	ID       string `uri:"id" binding:"required,max=128"`
	Item     string `uri:"item" binding:"required,max=64"`
	Mark     string `json:"mark" binding:"omitempty,oneof=approved changes"`
}

type AddReviewerRequest struct {
	mux.Meta `path:"/v1/reviews/:id/reviewers/:agent" method:"PUT"`
	ID       string `uri:"id" binding:"required,max=128"`
	Agent    string `uri:"agent" binding:"required,max=128"`
}

type RemoveReviewerRequest struct {
	mux.Meta `path:"/v1/reviews/:id/reviewers/:agent" method:"DELETE"`
	ID       string `uri:"id" binding:"required,max=128"`
	Agent    string `uri:"agent" binding:"required,max=128"`
}

type ArrangeRequest struct {
	mux.Meta     `path:"/v1/reviews/arrange" method:"POST"`
	Conversation string `json:"conversation" binding:"required,max=128"`
	HasCode      bool   `json:"has_code"`
}

type ArrangeResponse struct {
	Text string `json:"text"`
}

type ResumeRequest struct {
	mux.Meta    `path:"/v1/reviews/:id/resume" method:"POST"`
	ID          string `uri:"id" binding:"required,max=128"`
	AgentSyncID string `json:"agent_sync_id" binding:"required,max=128"`
}
