// Package review_svc 是控制台审阅模块的业务服务层。
//
// 所有审阅对象（review / review_activity / review_thread / review_comment / review_mark）
// 全部住在既有 sync_objects 表里，走与看板（issue_svc）完全同一条写通道（orgwrite.WithBatch /
// MergeFields / WriteRow / 墓碑 / 提交后广播）。状态机、交付物演进、完成清单视图、
// 多位审阅者裁决、短标识与发给 agent 的消息文案全部委托给 pkg/syncwire/review，
// 本包不重复实现任何规则。
package review_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

//go:generate mockgen -source review.go -destination mock_review_svc/mock_review.go

// reviewNow 是本包取「现在」（Unix 毫秒）的唯一入口，便于测试固定时间。
var reviewNow = func() int64 { return time.Now().UnixMilli() }

var reviewReadKinds = []string{
	sync_entity.KindReview,
	sync_entity.KindReviewActivity,
	sync_entity.KindReviewThread,
	sync_entity.KindReviewComment,
	sync_entity.KindReviewMark,
}

var allReviewStatuses = []string{
	review.StatusPending,
	review.StatusChanges,
	review.StatusApproved,
	review.StatusMerged,
	review.StatusClosed,
}

const (
	DeliveryRoleOrigin   = "origin"
	DeliveryRoleReviewer = "reviewer"
)

// Delivery 是服务端在控制台审阅写入后交回给浏览器的待投递消息（契约 C4 / C5）。
// 服务端从不自己发消息，由浏览器通过中继投递到对应会话或新开会话。
type Delivery struct {
	Role              string // origin | reviewer
	Conversation      string
	DeviceFingerprint string
	AgentSyncID       string
	ProjectSyncID     string
	Text              string
	CommentID         string
}

// AttachmentRefInput 是请求里传入的附件引用（服务端校验哈希归属并从自身表取 size）。
type AttachmentRefInput struct {
	SHA256 string
	Name   string
	MIME   string
	Width  int
	Height int
}

// AttachmentView 是视图里的一条附件引用（含短标识与服务端是否已收到字节）。
type AttachmentView struct {
	ID       string
	SHA256   string
	Name     string
	MIME     string
	Size     int64
	Width    int
	Height   int
	Uploaded bool
}

// ManifestDiffView 是某轮附件清单相对上一轮的单条差异。
type ManifestDiffView struct {
	Attachment AttachmentView
	Prev       *AttachmentView
	Change     string // added | modified | removed | unchanged
}

// RoundView 是审阅单轮的交付视图。
type RoundView struct {
	Round            int
	At               int64
	ActorKind        string
	ActorAgentSyncID string
	Note             string
	Attachments      []AttachmentView
	ManifestDiff     []ManifestDiffView
	Checklist        []review.ChecklistItem
	HeadSHA          string
	BaseSHA          string
	Commits          []review.CommitInfo
}

// ListQuery 是控制台审阅列表的筛选参数。UserID 始终来自鉴权上下文。
type ListQuery struct {
	UserID        int64
	Status        string // "" | all | needs_me | pending | changes | approved | merged | closed
	ProjectSyncID string
	Keyword       string
	NeedsMe       bool
}

// ReviewView 是审阅主体加上控制台列表/详情所需的派生计数（无本地自增编号）。
type ReviewView struct {
	SyncID                  string
	ShortID                 string
	ProjectSyncID           string
	Title                   string
	SourceBranch            string
	BaseBranch              string
	HasCode                 bool
	OriginKind              string
	OriginAgentSyncID       string
	OriginConversation      string
	OriginTitle             string
	OriginDeviceFingerprint string
	Reviewers               []review.Reviewer
	HumanVerdict            string
	HumanVerdictRound       int
	HostKind                string
	HostDeviceFingerprint   string
	HostPath                string
	IssueSyncID             string
	Status                  string
	Round                   int
	HeadSHA                 string
	ApprovedHead            string
	MergedSHA               string
	MergeMethod             string
	UpstreamState           string
	UpstreamError           string
	Createtime              int64
	Updatetime              int64
	NeedsMe                 bool
	UnresolvedCount         int
	DraftCount              int
	UnseenCount             int
	AttachmentCount         int
	ChecklistCount          int
}

// ListResult 是审阅列表与状态计数的汇总视图。
type ListResult struct {
	// Revision 随账号下任何一行审阅数据（含评论、标记与撤回）变化，供控制台判断要不要刷新。
	Revision     string
	Items        []ReviewView
	StatusCounts map[string]int64
	NeedsMeCount int64
	OpenCount    int64
}

// ActivityView 是审阅的一条仅追加动态记录。
type ActivityView struct {
	SyncID           string
	ReviewSyncID     string
	Kind             string
	ActorKind        string
	ActorAgentSyncID string
	At               int64
	Round            int
	Note             string
	Attachments      []AttachmentView
	Checklist        []review.ChecklistItem
	HeadSHA          string
	BaseSHA          string
	Commits          []review.CommitInfo
	Verdict          string
	CommentCount     int
	ThreadSyncIDs    []string
	Summary          string
	FixAgentSyncID   string
	ToAgentSyncID    string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

// CommentView 是对话串回复或概览时间线上的普通评论。
type CommentView struct {
	SyncID                string
	ReviewSyncID          string
	ThreadSyncID          string
	ActorKind             string
	ActorAgentSyncID      string
	Body                  string
	Attachments           []AttachmentView
	ToAgentSyncIDs        []string
	DeliveredConversation string
	DeliveredQueueID      string
	Createtime            int64
}

// ThreadView 是审阅的一个锚定对话串（含名下评论）。
type ThreadView struct {
	SyncID                string
	ReviewSyncID          string
	Round                 int
	Anchor                string
	Path                  string
	AttachmentSHA256      string
	Side                  string
	StartLine             int
	EndLine               int
	X                     float64
	Y                     float64
	ItemID                string
	Snippet               string
	Resolved              bool
	Draft                 bool
	ChatReplyConversation string
	ChatReplyMessage      string
	ChatReplyAgentSyncID  string
	ChatReplyAt           int64
	Createtime            int64
	Updatetime            int64
	Comments              []CommentView
}

// DetailResult 是审阅详情单次视图模型：审阅主体、轮次与附件差异、完成清单视图、动态、普通评论与对话串。
type DetailResult struct {
	Review        ReviewView
	Rounds        []RoundView
	Checklist     []review.ChecklistItemView
	Activities    []ActivityView
	PlainComments []CommentView
	Threads       []ThreadView
}

// MutationResult 是审阅状态写入后的返回，包含主对象同步标识、最高版本号与待投递消息列表。
type MutationResult struct {
	SyncID     string
	Version    int64
	Deliveries []Delivery
}

// ThreadMutationResult 是对话串写入后的返回。
type ThreadMutationResult struct {
	SyncID        string
	CommentSyncID string
	Version       int64
}

// CommentMutationResult 是评论写入/更新/撤回后的返回。
type CommentMutationResult struct {
	SyncID     string
	Version    int64
	Deliveries []Delivery
}

// CreateInput 是控制台发起审阅的输入参数（支持带代码与无代码交付物）。
type CreateInput struct {
	UserID                  int64
	ProjectSyncID           string
	Title                   string
	Note                    string
	Attachments             []AttachmentRefInput
	Checklist               []review.ChecklistItem
	SourceBranch            string
	BaseBranch              string
	OriginKind              string
	OriginAgentSyncID       string
	OriginConversation      string
	OriginTitle             string
	OriginDeviceFingerprint string
	Reviewers               []review.Reviewer
	HostKind                string
	HostDeviceFingerprint   string
	HostPath                string
	IssueSyncID             string
	HeadSHA                 string
	BaseSHA                 string
	Commits                 []review.CommitInfo
}

// PatchInput 是浏览器在为修复或审阅 Agent 新开会话后回写会话绑定的参数。
type PatchInput struct {
	UserID            int64
	ReviewRef         string
	Role              string // origin | reviewer
	AgentSyncID       string
	Conversation      string
	DeviceFingerprint string
	OriginTitle       *string
}

// ReadyInput 是请求重审的参数（支持更新说明、附件清单、完成清单与新提交）。
type ReadyInput struct {
	UserID            int64
	ReviewRef         string
	Note              string
	Attachments       []AttachmentRefInput
	RemoveAttachments []string
	Checklist         []review.ChecklistItem
	ChecklistSet      bool
	HeadSHA           string
	BaseSHA           string
	Commits           []review.CommitInfo
}

// SubmitInput 是提交审阅意见（需修改 / 通过）的参数。
type SubmitInput struct {
	UserID         int64
	ReviewRef      string
	Verdict        string
	Summary        string
	Attachments    []AttachmentRefInput
	ViewedRound    int
	FixAgentSyncID string
	ToAgents       []string
}

// MergedInput 是宿主完成合并后记录合并结果的参数。
type MergedInput struct {
	UserID    int64
	ReviewRef string
	HeadSHA   string
	Method    string
	MergedSHA string
}

// UpstreamInput 是记录托管仓库推向上游结果的参数。
type UpstreamInput struct {
	UserID    int64
	ReviewRef string
	OK        bool
	Reason    string
}

// CreateThreadInput 是新建草稿对话串的参数（支持全部 6 种锚点与评论附件）。
type CreateThreadInput struct {
	UserID           int64
	ReviewRef        string
	Round            int
	Anchor           string
	Path             string
	AttachmentSHA256 string
	Side             string
	StartLine        int
	EndLine          int
	X                float64
	Y                float64
	ItemID           string
	Snippet          string
	Body             string
	Attachments      []AttachmentRefInput
}

// UpdateThreadInput 是编辑草稿对话串或解决/重开已发布对话串的参数。
type UpdateThreadInput struct {
	UserID       int64
	ReviewRef    string
	ThreadSyncID string
	Body         *string
	Attachments  *[]AttachmentRefInput
	Resolved     *bool
}

// DeleteThreadInput 是删除草稿对话串的参数。
type DeleteThreadInput struct {
	UserID       int64
	ReviewRef    string
	ThreadSyncID string
}

// CreateCommentInput 是回复对话串或发概览普通评论的参数（支持附件与 @ agent）。
type CreateCommentInput struct {
	UserID       int64
	ReviewRef    string
	ThreadSyncID string
	Body         string
	Attachments  []AttachmentRefInput
	ToAgents     []string
	// PublishDrafts 连同用户还没提交的行评论与清单标记一起发出，不给结论、不改审阅状态；
	// 有草稿时正文可以为空。只用于概览评论，回复对话串时不接受。
	PublishDrafts bool
}

// UpdateCommentInput 是浏览器在消息排队投递后回写 delivered_conversation / delivered_queue_id 的参数。
type UpdateCommentInput struct {
	UserID                int64
	ReviewRef             string
	CommentSyncID         string
	DeliveredConversation string
	DeliveredQueueID      string
}

// DeleteCommentInput 是撤回本人评论的参数。
type DeleteCommentInput struct {
	UserID        int64
	ReviewRef     string
	CommentSyncID string
}

// SetMarkInput 是设置或清除单条完成清单草稿标记的参数。
type SetMarkInput struct {
	UserID    int64
	ReviewRef string
	ItemID    string
	Mark      string // "" | approved | changes
}

// ReviewerActionInput 是添加或移开审阅者的参数。
type ReviewerActionInput struct {
	UserID      int64
	ReviewRef   string
	AgentSyncID string // RemoveReviewer 时 "user" 表示用户本人
}

// ArrangeInput 是生成「整理成审阅」提示词的参数。
type ArrangeInput struct {
	UserID       int64
	Conversation string
	HasCode      bool
}

// ResumeInput 是「让它继续」生成续跑投递的参数。
type ResumeInput struct {
	UserID      int64
	ReviewRef   string
	AgentSyncID string
}

// ReviewSvc 是控制台审阅服务的接口。
type ReviewSvc interface {
	List(ctx context.Context, q ListQuery) (*ListResult, error)
	Get(ctx context.Context, userID int64, ref string) (*DetailResult, error)
	Create(ctx context.Context, in CreateInput) (*MutationResult, error)
	Patch(ctx context.Context, in PatchInput) (*MutationResult, error)
	Ready(ctx context.Context, in ReadyInput) (*MutationResult, error)
	Submit(ctx context.Context, in SubmitInput) (*MutationResult, error)
	Close(ctx context.Context, userID int64, ref string) (*MutationResult, error)
	Reopen(ctx context.Context, userID int64, ref string) (*MutationResult, error)
	Merged(ctx context.Context, in MergedInput) (*MutationResult, error)
	Upstream(ctx context.Context, in UpstreamInput) (*MutationResult, error)
	CreateThread(ctx context.Context, in CreateThreadInput) (*ThreadMutationResult, error)
	UpdateThread(ctx context.Context, in UpdateThreadInput) (*ThreadMutationResult, error)
	DeleteThread(ctx context.Context, in DeleteThreadInput) (*ThreadMutationResult, error)
	CreateComment(ctx context.Context, in CreateCommentInput) (*CommentMutationResult, error)
	UpdateComment(ctx context.Context, in UpdateCommentInput) (*CommentMutationResult, error)
	DeleteComment(ctx context.Context, in DeleteCommentInput) (*CommentMutationResult, error)
	SetMark(ctx context.Context, in SetMarkInput) (*MutationResult, error)
	AddReviewer(ctx context.Context, in ReviewerActionInput) (*MutationResult, error)
	RemoveReviewer(ctx context.Context, in ReviewerActionInput) (*MutationResult, error)
	Arrange(ctx context.Context, in ArrangeInput) (string, error)
	Resume(ctx context.Context, in ResumeInput) (*MutationResult, error)
}

type reviewSvc struct{}

// New 构造无状态的审阅服务。
func New() ReviewSvc { return &reviewSvc{} }

var defaultReview ReviewSvc = New()

func Default() ReviewSvc     { return defaultReview }
func SetDefault(s ReviewSvc) { defaultReview = s }

// ── 读路径 ──────────────────────────────────────────────────────────────────

// reviewRevision 概括这批存活行的状态：任何新增与修改都会取得更大的版本号，删除则让行数变少。
func reviewRevision(rows []*sync_entity.SyncObject) string {
	var latest int64
	for _, r := range rows {
		latest = max(latest, r.Version)
	}
	return fmt.Sprintf("%d.%d", latest, len(rows))
}

// List 一次查询取回账号下全部审阅相关对象，在单次扫描中完成筛选与计数（不做逐条审阅查询）。
func (s *reviewSvc) List(ctx context.Context, q ListQuery) (*ListResult, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, q.UserID, reviewReadKinds)
	if err != nil {
		return nil, err
	}
	snap := parseReviewSnapshot(rows)

	statusCounts := make(map[string]int64, len(allReviewStatuses))
	for _, st := range allReviewStatuses {
		statusCounts[st] = 0
	}

	var needsMeCount, openCount int64
	items := make([]ReviewView, 0, len(snap.reviews))
	kw := strings.ToLower(strings.TrimSpace(q.Keyword))

	for _, r := range snap.reviews {
		if q.ProjectSyncID != "" && r.ProjectSyncID != q.ProjectSyncID {
			continue
		}
		view := buildReviewView(r, snap)
		statusCounts[view.Status]++
		if view.NeedsMe {
			needsMeCount++
		}
		if review.IsOpen(view.Status) {
			openCount++
		}
		if !matchesListFilter(view, q, kw) {
			continue
		}
		items = append(items, view)
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Updatetime != items[j].Updatetime {
			return items[i].Updatetime > items[j].Updatetime
		}
		return items[i].SyncID > items[j].SyncID
	})

	return &ListResult{
		Revision:     reviewRevision(rows),
		Items:        items,
		StatusCounts: statusCounts,
		NeedsMeCount: needsMeCount,
		OpenCount:    openCount,
	}, nil
}

// Get 取回单条审阅的完整视图模型（轮次及附件差异、完成清单视图、审阅者与结论、动态、普通评论与对话串）。
// 桌面端同步上来的附件引用在字节未上传前照常可读，视图里标记 uploaded: false。
func (s *reviewSvc) Get(ctx context.Context, userID int64, ref string) (*DetailResult, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, reviewReadKinds)
	if err != nil {
		return nil, err
	}
	snap := parseReviewSnapshot(rows)

	ids := make([]string, 0, len(snap.reviews))
	for _, r := range snap.reviews {
		ids = append(ids, r.SyncID)
	}
	matchedID, err := review.MatchID(ids, ref)
	if err != nil {
		return nil, mapReviewError(ctx, err)
	}
	r, ok := snap.byID[matchedID]
	if !ok {
		return nil, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}

	rawActs := snap.activitiesByReview[matchedID]
	sort.Slice(rawActs, func(i, j int) bool {
		if rawActs[i].At != rawActs[j].At {
			return rawActs[i].At < rawActs[j].At
		}
		return rawActs[i].SyncID < rawActs[j].SyncID
	})

	rawThreads := snap.threadsByReview[matchedID]
	sort.Slice(rawThreads, func(i, j int) bool {
		if rawThreads[i].Createtime != rawThreads[j].Createtime {
			return rawThreads[i].Createtime < rawThreads[j].Createtime
		}
		return rawThreads[i].SyncID < rawThreads[j].SyncID
	})

	rawComments := snap.commentsByReview[matchedID]
	sort.Slice(rawComments, func(i, j int) bool {
		if rawComments[i].Createtime != rawComments[j].Createtime {
			return rawComments[i].Createtime < rawComments[j].Createtime
		}
		return rawComments[i].SyncID < rawComments[j].SyncID
	})

	// 批量查询本审阅引用的全部附件哈希，标记服务端是否已收到字节（避免逐条查询）。
	uploadedMap, err := lookupUploadedAttachments(ctx, userID, rawActs, rawComments)
	if err != nil {
		return nil, err
	}

	activities := make([]ActivityView, 0, len(rawActs))
	var rounds []RoundView
	var prevAttachments []review.Attachment
	for _, a := range rawActs {
		av := ActivityView{
			SyncID:           a.SyncID,
			ReviewSyncID:     a.ReviewSyncID,
			Kind:             a.Kind,
			ActorKind:        a.ActorKind,
			ActorAgentSyncID: a.ActorAgentSyncID,
			At:               a.At,
			Round:            a.Round,
			Note:             a.Note,
			Attachments:      toAttachmentViews(a.Attachments, uploadedMap),
			Checklist:        a.Checklist,
			HeadSHA:          a.HeadSHA,
			BaseSHA:          a.BaseSHA,
			Commits:          a.Commits,
			Verdict:          a.Verdict,
			CommentCount:     a.CommentCount,
			ThreadSyncIDs:    a.ThreadSyncIDs,
			Summary:          a.Summary,
			FixAgentSyncID:   a.FixAgentSyncID,
			ToAgentSyncID:    a.ToAgentSyncID,
			MergeMethod:      a.MergeMethod,
			MergedSHA:        a.MergedSHA,
			OK:               a.OK,
			Reason:           a.Reason,
		}
		activities = append(activities, av)

		if a.Kind == review.ActivityCreated || a.Kind == review.ActivityPushed {
			diff := review.ManifestDiff(prevAttachments, a.Attachments)
			diffViews := make([]ManifestDiffView, 0, len(diff))
			for _, d := range diff {
				entry := ManifestDiffView{
					Attachment: toAttachmentView(d.Attachment, uploadedMap),
					Change:     d.Change,
				}
				if d.Prev != nil {
					pv := toAttachmentView(*d.Prev, uploadedMap)
					entry.Prev = &pv
				}
				diffViews = append(diffViews, entry)
			}
			rounds = append(rounds, RoundView{
				Round:            a.Round,
				At:               a.At,
				ActorKind:        a.ActorKind,
				ActorAgentSyncID: a.ActorAgentSyncID,
				Note:             a.Note,
				Attachments:      av.Attachments,
				ManifestDiff:     diffViews,
				Checklist:        a.Checklist,
				HeadSHA:          a.HeadSHA,
				BaseSHA:          a.BaseSHA,
				Commits:          a.Commits,
			})
			prevAttachments = a.Attachments
		}
	}
	if rounds == nil {
		rounds = []RoundView{}
	}

	plainComments := make([]CommentView, 0)
	commentsByThread := make(map[string][]CommentView)
	for _, c := range rawComments {
		cv := CommentView{
			SyncID:                c.SyncID,
			ReviewSyncID:          c.ReviewSyncID,
			ThreadSyncID:          c.ThreadSyncID,
			ActorKind:             c.ActorKind,
			ActorAgentSyncID:      c.ActorAgentSyncID,
			Body:                  c.Body,
			Attachments:           toAttachmentViews(c.Attachments, uploadedMap),
			ToAgentSyncIDs:        c.ToAgentSyncIDs,
			DeliveredConversation: c.DeliveredConversation,
			DeliveredQueueID:      c.DeliveredQueueID,
			Createtime:            c.Createtime,
		}
		if c.ThreadSyncID == "" {
			plainComments = append(plainComments, cv)
		} else {
			commentsByThread[c.ThreadSyncID] = append(commentsByThread[c.ThreadSyncID], cv)
		}
	}

	threads := make([]ThreadView, 0, len(rawThreads))
	for _, t := range rawThreads {
		tc := commentsByThread[t.SyncID]
		if tc == nil {
			tc = []CommentView{}
		}
		t.Comments = tc
		threads = append(threads, t)
	}

	checklist := snap.checklistViews[matchedID]
	if checklist == nil {
		checklist = []review.ChecklistItemView{}
	}

	return &DetailResult{
		Review:        buildReviewView(r, snap),
		Rounds:        rounds,
		Checklist:     checklist,
		Activities:    activities,
		PlainComments: plainComments,
		Threads:       threads,
	}, nil
}

// ── 快照解析与视图构造 ───────────────────────────────────────────────────────

type rawActivity struct {
	SyncID           string
	ReviewSyncID     string
	Kind             string
	ActorKind        string
	ActorAgentSyncID string
	At               int64
	Round            int
	Note             string
	Attachments      []review.Attachment
	Checklist        []review.ChecklistItem
	HeadSHA          string
	BaseSHA          string
	Commits          []review.CommitInfo
	Verdict          string
	CommentCount     int
	ThreadSyncIDs    []string
	Summary          string
	FixAgentSyncID   string
	ToAgentSyncID    string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

type rawComment struct {
	SyncID                string
	ReviewSyncID          string
	ThreadSyncID          string
	ActorKind             string
	ActorAgentSyncID      string
	Body                  string
	Attachments           []review.Attachment
	ToAgentSyncIDs        []string
	DeliveredConversation string
	DeliveredQueueID      string
	Createtime            int64
}

type reviewSnapshot struct {
	reviews            []review.Review
	byID               map[string]review.Review
	activitiesByReview map[string][]rawActivity
	threadsByReview    map[string][]ThreadView
	commentsByReview   map[string][]rawComment
	marksByReview      map[string][]review.Mark
	checklistViews     map[string][]review.ChecklistItemView
	userParticipated   map[string]bool
	unresolvedCount    map[string]int
	draftCount         map[string]int
	unseenCount        map[string]int
	attachmentCount    map[string]int
	checklistCount     map[string]int
}

func parseReviewSnapshot(rows []*sync_entity.SyncObject) *reviewSnapshot {
	snap := &reviewSnapshot{
		byID:               make(map[string]review.Review),
		activitiesByReview: make(map[string][]rawActivity),
		threadsByReview:    make(map[string][]ThreadView),
		commentsByReview:   make(map[string][]rawComment),
		marksByReview:      make(map[string][]review.Mark),
		checklistViews:     make(map[string][]review.ChecklistItemView),
		userParticipated:   make(map[string]bool),
		unresolvedCount:    make(map[string]int),
		draftCount:         make(map[string]int),
		unseenCount:        make(map[string]int),
		attachmentCount:    make(map[string]int),
		checklistCount:     make(map[string]int),
	}
	roundChecklists := make(map[string][]review.RoundChecklist)
	latestRound := make(map[string]int)

	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindReview:
			r, ok := decodeReviewRow(row)
			if !ok {
				continue
			}
			snap.reviews = append(snap.reviews, r)
			snap.byID[r.SyncID] = r

		case sync_entity.KindReviewActivity:
			var p syncwire.ReviewActivityPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			ra := rawActivity{
				SyncID:           row.SyncID,
				ReviewSyncID:     p.ReviewSyncID,
				Kind:             p.Kind,
				ActorKind:        p.ActorKind,
				ActorAgentSyncID: p.ActorAgentSyncID,
				At:               p.At,
				Round:            p.Round,
				Note:             p.Note,
				Attachments:      fromAttachmentPayloads(p.Attachments),
				Checklist:        fromChecklistPayloads(p.Checklist),
				HeadSHA:          p.HeadSHA,
				BaseSHA:          p.BaseSHA,
				Commits:          toCommitInfos(p.Commits),
				Verdict:          p.Verdict,
				CommentCount:     p.CommentCount,
				ThreadSyncIDs:    p.ThreadSyncIDs,
				Summary:          p.Summary,
				FixAgentSyncID:   p.FixAgentSyncID,
				ToAgentSyncID:    p.ToAgentSyncID,
				MergeMethod:      p.MergeMethod,
				MergedSHA:        p.MergedSHA,
				OK:               p.OK,
				Reason:           p.Reason,
			}
			snap.activitiesByReview[p.ReviewSyncID] = append(snap.activitiesByReview[p.ReviewSyncID], ra)
			// 「我发起 / 审阅过」与桌面端同一口径：我的任何活动、评论与清单标记都算参与过。
			if p.ActorKind == review.ActorUser {
				snap.userParticipated[p.ReviewSyncID] = true
			}
			if p.Kind == review.ActivityCreated || p.Kind == review.ActivityPushed {
				roundChecklists[p.ReviewSyncID] = append(roundChecklists[p.ReviewSyncID], review.RoundChecklist{
					Round: p.Round,
					Items: ra.Checklist,
				})
				if p.Round >= latestRound[p.ReviewSyncID] {
					latestRound[p.ReviewSyncID] = p.Round
					snap.attachmentCount[p.ReviewSyncID] = len(ra.Attachments)
					snap.checklistCount[p.ReviewSyncID] = len(ra.Checklist)
				}
			}

		case sync_entity.KindReviewThread:
			var p syncwire.ReviewThreadPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			tv := ThreadView{
				SyncID:                row.SyncID,
				ReviewSyncID:          p.ReviewSyncID,
				Round:                 p.Round,
				Anchor:                p.Anchor,
				Path:                  p.Path,
				AttachmentSHA256:      p.AttachmentSHA256,
				Side:                  p.Side,
				StartLine:             p.StartLine,
				EndLine:               p.EndLine,
				X:                     p.X,
				Y:                     p.Y,
				ItemID:                p.ItemID,
				Snippet:               p.Snippet,
				Resolved:              p.Resolved,
				Draft:                 p.Draft,
				ChatReplyConversation: p.ChatReplyConversation,
				ChatReplyMessage:      p.ChatReplyMessage,
				ChatReplyAgentSyncID:  p.ChatReplyAgentSyncID,
				ChatReplyAt:           p.ChatReplyAt,
				Createtime:            p.Createtime,
				Updatetime:            p.Updatetime,
			}
			snap.threadsByReview[p.ReviewSyncID] = append(snap.threadsByReview[p.ReviewSyncID], tv)
			if p.Draft {
				snap.draftCount[p.ReviewSyncID]++
			} else if !p.Resolved {
				snap.unresolvedCount[p.ReviewSyncID]++
			}

		case sync_entity.KindReviewComment:
			var p syncwire.ReviewCommentPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			rc := rawComment{
				SyncID:                row.SyncID,
				ReviewSyncID:          p.ReviewSyncID,
				ThreadSyncID:          p.ThreadSyncID,
				ActorKind:             p.ActorKind,
				ActorAgentSyncID:      p.ActorAgentSyncID,
				Body:                  p.Body,
				Attachments:           fromAttachmentPayloads(p.Attachments),
				ToAgentSyncIDs:        p.ToAgentSyncIDs,
				DeliveredConversation: p.DeliveredConversation,
				DeliveredQueueID:      p.DeliveredQueueID,
				Createtime:            p.Createtime,
			}
			snap.commentsByReview[p.ReviewSyncID] = append(snap.commentsByReview[p.ReviewSyncID], rc)
			if p.ActorKind == review.ActorUser {
				snap.userParticipated[p.ReviewSyncID] = true
			}

		case sync_entity.KindReviewMark:
			var p syncwire.ReviewMarkPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			snap.marksByReview[p.ReviewSyncID] = append(snap.marksByReview[p.ReviewSyncID], review.Mark{
				Round:            p.Round,
				ItemID:           p.ItemID,
				ActorKind:        p.ActorKind,
				ActorAgentSyncID: p.ActorAgentSyncID,
				Mark:             p.Mark,
				Draft:            p.Draft,
			})
			if p.ActorKind == review.ActorUser {
				snap.userParticipated[p.ReviewSyncID] = true
			}
		}
	}

	// 单次遍历每条审阅计算完成清单视图与未看条数。
	for _, r := range snap.reviews {
		rc := roundChecklists[r.SyncID]
		if len(rc) == 0 {
			continue
		}
		cv := review.ChecklistView(rc, snap.marksByReview[r.SyncID], consoleActor)
		snap.checklistViews[r.SyncID] = cv
		unseen := 0
		for _, item := range cv {
			if item.Change == review.ChangeRemoved {
				continue
			}
			if item.EffectiveMark == review.MarkNone {
				unseen++
			}
		}
		snap.unseenCount[r.SyncID] = unseen
	}
	return snap
}

func decodeReviewRow(row *sync_entity.SyncObject) (review.Review, bool) {
	var p syncwire.ReviewPayload
	if err := json.Unmarshal([]byte(row.Payload), &p); err != nil {
		return review.Review{}, false
	}
	return review.Review{
		SyncID:                  row.SyncID,
		ProjectSyncID:           p.ProjectSyncID,
		Title:                   p.Title,
		SourceBranch:            p.SourceBranch,
		BaseBranch:              p.BaseBranch,
		OriginKind:              p.OriginKind,
		OriginAgentSyncID:       p.OriginAgentSyncID,
		OriginConversation:      p.OriginConversation,
		OriginTitle:             p.OriginTitle,
		OriginDeviceFingerprint: p.OriginDeviceFingerprint,
		Reviewers:               fromReviewerPayloads(p.Reviewers),
		HumanVerdict:            p.HumanVerdict,
		HumanVerdictRound:       p.HumanVerdictRound,
		HostKind:                p.HostKind,
		HostDeviceFingerprint:   p.HostDeviceFingerprint,
		HostPath:                p.HostPath,
		IssueSyncID:             p.IssueSyncID,
		Status:                  p.Status,
		Round:                   p.Round,
		HeadSHA:                 p.HeadSHA,
		ApprovedHead:            p.ApprovedHead,
		MergedSHA:               p.MergedSHA,
		MergeMethod:             p.MergeMethod,
		UpstreamState:           p.UpstreamState,
		UpstreamError:           p.UpstreamError,
		Createtime:              p.Createtime,
		Updatetime:              p.Updatetime,
	}, true
}

func buildReviewView(r review.Review, snap *reviewSnapshot) ReviewView {
	reviewers := r.Reviewers
	if reviewers == nil {
		reviewers = []review.Reviewer{}
	}
	return ReviewView{
		SyncID:                  r.SyncID,
		ShortID:                 review.ShortID(r.SyncID),
		ProjectSyncID:           r.ProjectSyncID,
		Title:                   r.Title,
		SourceBranch:            r.SourceBranch,
		BaseBranch:              r.BaseBranch,
		HasCode:                 r.HasCode(),
		OriginKind:              r.OriginKind,
		OriginAgentSyncID:       r.OriginAgentSyncID,
		OriginConversation:      r.OriginConversation,
		OriginTitle:             r.OriginTitle,
		OriginDeviceFingerprint: r.OriginDeviceFingerprint,
		Reviewers:               reviewers,
		HumanVerdict:            r.HumanVerdict,
		HumanVerdictRound:       r.HumanVerdictRound,
		HostKind:                r.HostKind,
		HostDeviceFingerprint:   r.HostDeviceFingerprint,
		HostPath:                r.HostPath,
		IssueSyncID:             r.IssueSyncID,
		Status:                  r.Status,
		Round:                   r.Round,
		HeadSHA:                 r.HeadSHA,
		ApprovedHead:            r.ApprovedHead,
		MergedSHA:               r.MergedSHA,
		MergeMethod:             r.MergeMethod,
		UpstreamState:           r.UpstreamState,
		UpstreamError:           r.UpstreamError,
		Createtime:              r.Createtime,
		Updatetime:              r.Updatetime,
		NeedsMe:                 review.NeedsMe(r, snap.userParticipated[r.SyncID]),
		UnresolvedCount:         snap.unresolvedCount[r.SyncID],
		DraftCount:              snap.draftCount[r.SyncID],
		UnseenCount:             snap.unseenCount[r.SyncID],
		AttachmentCount:         snap.attachmentCount[r.SyncID],
		ChecklistCount:          snap.checklistCount[r.SyncID],
	}
}

func matchesListFilter(v ReviewView, q ListQuery, kw string) bool {
	if q.NeedsMe && !v.NeedsMe {
		return false
	}
	switch q.Status {
	case "", "all":
	case "needs_me":
		if !v.NeedsMe {
			return false
		}
	default:
		if v.Status != q.Status {
			return false
		}
	}
	if kw != "" {
		hit := strings.Contains(strings.ToLower(v.Title), kw) ||
			strings.Contains(strings.ToLower(v.SourceBranch), kw) ||
			strings.Contains(strings.ToLower(v.BaseBranch), kw) ||
			strings.Contains(strings.ToLower(v.ShortID), kw) ||
			strings.Contains(strings.ToLower(v.SyncID), kw)
		if !hit {
			return false
		}
	}
	return true
}

func lookupUploadedAttachments(
	ctx context.Context, userID int64, acts []rawActivity, comments []rawComment,
) (map[string]*attachment_entity.ReviewAttachment, error) {
	seen := make(map[string]struct{})
	var hashes []string
	collect := func(atts []review.Attachment) {
		for _, a := range atts {
			sha := strings.ToLower(strings.TrimSpace(a.SHA256))
			if sha == "" {
				continue
			}
			if _, ok := seen[sha]; !ok {
				seen[sha] = struct{}{}
				hashes = append(hashes, sha)
			}
		}
	}
	for _, a := range acts {
		collect(a.Attachments)
	}
	for _, c := range comments {
		collect(c.Attachments)
	}
	if len(hashes) == 0 || attachment_repo.Attachment() == nil {
		return map[string]*attachment_entity.ReviewAttachment{}, nil
	}
	return attachment_repo.Attachment().FindBatch(ctx, userID, hashes)
}

func toAttachmentView(a review.Attachment, uploaded map[string]*attachment_entity.ReviewAttachment) AttachmentView {
	sha := strings.ToLower(strings.TrimSpace(a.SHA256))
	return AttachmentView{
		ID:       review.AttachmentID(sha),
		SHA256:   sha,
		Name:     a.Name,
		MIME:     a.MIME,
		Size:     a.Size,
		Width:    a.Width,
		Height:   a.Height,
		Uploaded: uploaded[sha] != nil,
	}
}

func toAttachmentViews(in []review.Attachment, uploaded map[string]*attachment_entity.ReviewAttachment) []AttachmentView {
	if len(in) == 0 {
		return nil
	}
	out := make([]AttachmentView, len(in))
	for i, a := range in {
		out[i] = toAttachmentView(a, uploaded)
	}
	return out
}

// ── syncwire 载荷转换辅助 ────────────────────────────────────────────────────

func toCommitInfos(in []syncwire.ReviewCommitPayload) []review.CommitInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]review.CommitInfo, len(in))
	for i, c := range in {
		out[i] = review.CommitInfo{SHA: c.SHA, Subject: c.Subject}
	}
	return out
}

func toCommitPayloads(in []review.CommitInfo) []syncwire.ReviewCommitPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewCommitPayload, len(in))
	for i, c := range in {
		out[i] = syncwire.ReviewCommitPayload{SHA: c.SHA, Subject: c.Subject}
	}
	return out
}

func fromReviewerPayloads(in []syncwire.ReviewReviewerPayload) []review.Reviewer {
	if len(in) == 0 {
		return nil
	}
	out := make([]review.Reviewer, len(in))
	for i, r := range in {
		out[i] = review.Reviewer{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		}
	}
	return out
}

func toReviewerPayloads(in []review.Reviewer) []syncwire.ReviewReviewerPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewReviewerPayload, len(in))
	for i, r := range in {
		out[i] = syncwire.ReviewReviewerPayload{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		}
	}
	return out
}

func fromAttachmentPayloads(in []syncwire.ReviewAttachmentPayload) []review.Attachment {
	if len(in) == 0 {
		return nil
	}
	out := make([]review.Attachment, len(in))
	for i, a := range in {
		out[i] = review.Attachment{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Size:   a.Size,
			Width:  a.Width,
			Height: a.Height,
		}
	}
	return out
}

func toAttachmentPayloads(in []review.Attachment) []syncwire.ReviewAttachmentPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewAttachmentPayload, len(in))
	for i, a := range in {
		out[i] = syncwire.ReviewAttachmentPayload{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Size:   a.Size,
			Width:  a.Width,
			Height: a.Height,
		}
	}
	return out
}

func fromChecklistPayloads(in []syncwire.ReviewChecklistItemPayload) []review.ChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]review.ChecklistItem, len(in))
	for i, it := range in {
		var evs []review.Evidence
		if len(it.Evidence) > 0 {
			evs = make([]review.Evidence, len(it.Evidence))
			for j, e := range it.Evidence {
				evs[j] = review.Evidence{Kind: e.Kind, Ref: e.Ref, Label: e.Label}
			}
		}
		out[i] = review.ChecklistItem{
			ID:       it.ID,
			Title:    it.Title,
			Note:     it.Note,
			State:    it.State,
			Reason:   it.Reason,
			Evidence: evs,
		}
	}
	return out
}

func toChecklistPayloads(in []review.ChecklistItem) []syncwire.ReviewChecklistItemPayload {
	if len(in) == 0 {
		return nil
	}
	out := make([]syncwire.ReviewChecklistItemPayload, len(in))
	for i, it := range in {
		var evs []syncwire.ReviewChecklistEvidencePayload
		if len(it.Evidence) > 0 {
			evs = make([]syncwire.ReviewChecklistEvidencePayload, len(it.Evidence))
			for j, e := range it.Evidence {
				evs[j] = syncwire.ReviewChecklistEvidencePayload{Kind: e.Kind, Ref: e.Ref, Label: e.Label}
			}
		}
		out[i] = syncwire.ReviewChecklistItemPayload{
			ID:       it.ID,
			Title:    it.Title,
			Note:     it.Note,
			State:    it.State,
			Reason:   it.Reason,
			Evidence: evs,
		}
	}
	return out
}
