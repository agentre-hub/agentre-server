// Package review_svc 是控制台审阅模块的业务服务层。
//
// 所有审阅对象（review / review_activity / review_thread / review_comment）全部住在既有
// sync_objects 表里，走与看板（issue_svc）完全同一条写通道（orgwrite.WithBatch /
// MergeFields / WriteRow / 墓碑 / 提交后广播）。状态机、校验、短标识与发给 agent 的消息
// 文案全部委托给 pkg/syncwire/review，本包不重复实现任何规则。
package review_svc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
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
}

var allReviewStatuses = []string{
	review.StatusPending,
	review.StatusChanges,
	review.StatusApproved,
	review.StatusMerged,
	review.StatusClosed,
}

// Delivery 是服务端在控制台审阅写入后交回给浏览器的待投递消息（契约 C4）。
// 服务端从不自己发消息，由浏览器通过中继投递到对应会话或新开会话。
type Delivery struct {
	Conversation      string
	DeviceFingerprint string
	AgentSyncID       string
	ProjectSyncID     string
	Text              string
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
	SyncID                    string
	ShortID                   string
	ProjectSyncID             string
	Title                     string
	Description               string
	SourceBranch              string
	BaseBranch                string
	OriginKind                string
	OriginAgentSyncID         string
	OriginConversation        string
	OriginTitle               string
	OriginDeviceFingerprint   string
	ReviewerKind              string
	ReviewerAgentSyncID       string
	ReviewerConversation      string
	ReviewerDeviceFingerprint string
	HostKind                  string
	HostDeviceFingerprint     string
	HostPath                  string
	IssueSyncID               string
	Status                    string
	Round                     int
	HeadSHA                   string
	ApprovedHead              string
	MergedSHA                 string
	MergeMethod               string
	UpstreamState             string
	UpstreamError             string
	HumanVerdictRound         int
	Createtime                int64
	Updatetime                int64
	NeedsMe                   bool
	UnresolvedCount           int
	DraftCount                int
}

// ListResult 是审阅列表与状态计数的汇总视图。
type ListResult struct {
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
	HeadSHA          string
	BaseSHA          string
	Commits          []review.CommitInfo
	Verdict          string
	CommentCount     int
	Summary          string
	FixAgentSyncID   string
	MergeMethod      string
	MergedSHA        string
	OK               bool
	Reason           string
}

// ThreadView 是审阅的一个行评论对话串。
type ThreadView struct {
	SyncID       string
	ReviewSyncID string
	Round        int
	Path         string
	Side         string
	StartLine    int
	EndLine      int
	Snippet      string
	Resolved     bool
	Draft        bool
	Createtime   int64
	Updatetime   int64
}

// CommentView 是挂在对话串或整体意见动态下的一条评论。
type CommentView struct {
	SyncID           string
	ReviewSyncID     string
	ThreadSyncID     string
	ActivitySyncID   string
	ActorKind        string
	ActorAgentSyncID string
	Body             string
	Createtime       int64
}

// DetailResult 是审阅详情：审阅主体、轮次动态、对话串与评论。
type DetailResult struct {
	Review     ReviewView
	Activities []ActivityView
	Threads    []ThreadView
	Comments   []CommentView
}

// MutationResult 是审阅状态写入后的返回，包含主对象同步标识、最高版本号与可选投递消息。
type MutationResult struct {
	SyncID   string
	Version  int64
	Delivery *Delivery
}

// ThreadMutationResult 是对话串写入后的返回。
type ThreadMutationResult struct {
	SyncID        string
	CommentSyncID string
	Version       int64
}

// CommentMutationResult 是评论写入后的返回。
type CommentMutationResult struct {
	SyncID   string
	Version  int64
	Delivery *Delivery
}

// CreateInput 是控制台发起审阅的输入参数。
type CreateInput struct {
	UserID                    int64
	ProjectSyncID             string
	Title                     string
	Description               string
	SourceBranch              string
	BaseBranch                string
	OriginKind                string
	OriginAgentSyncID         string
	OriginConversation        string
	OriginTitle               string
	OriginDeviceFingerprint   string
	ReviewerKind              string
	ReviewerAgentSyncID       string
	ReviewerConversation      string
	ReviewerDeviceFingerprint string
	HostKind                  string
	HostDeviceFingerprint     string
	HostPath                  string
	IssueSyncID               string
	HeadSHA                   string
	BaseSHA                   string
	Commits                   []review.CommitInfo
}

// PatchInput 是浏览器在为修复或审阅 Agent 新开会话后回写会话绑定的参数。
type PatchInput struct {
	UserID               int64
	ReviewRef            string
	OriginConversation   *string
	ReviewerConversation *string
	DeviceFingerprint    *string
	OriginAgentSyncID    *string
	OriginTitle          *string
}

// ReadyInput 是请求重审的参数。
type ReadyInput struct {
	UserID    int64
	ReviewRef string
	HeadSHA   string
	BaseSHA   string
	Commits   []review.CommitInfo
}

// SubmitInput 是提交审阅意见（需修改 / 通过）的参数。
type SubmitInput struct {
	UserID         int64
	ReviewRef      string
	Verdict        string
	Summary        string
	FixAgentSyncID string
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

// CreateThreadInput 是新建草稿对话串的参数。
type CreateThreadInput struct {
	UserID    int64
	ReviewRef string
	Round     int
	Path      string
	Side      string
	StartLine int
	EndLine   int
	Snippet   string
	Body      string
}

// UpdateThreadInput 是编辑草稿对话串正文或解决/重开已发布对话串的参数。
type UpdateThreadInput struct {
	UserID       int64
	ReviewRef    string
	ThreadSyncID string
	Body         *string
	Resolved     *bool
}

// DeleteThreadInput 是删除草稿对话串的参数。
type DeleteThreadInput struct {
	UserID       int64
	ReviewRef    string
	ThreadSyncID string
}

// CreateCommentInput 是回复对话串或整体意见动态的参数。
type CreateCommentInput struct {
	UserID         int64
	ReviewRef      string
	ThreadSyncID   string
	ActivitySyncID string
	Body           string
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
}

type reviewSvc struct{}

// New 构造无状态的审阅服务。
func New() ReviewSvc { return &reviewSvc{} }

var defaultReview ReviewSvc = New()

func Default() ReviewSvc     { return defaultReview }
func SetDefault(s ReviewSvc) { defaultReview = s }

// ── 读路径 ──────────────────────────────────────────────────────────────────

// List 一次查询取回账号下全部审阅相关对象，在 Go 里完成筛选与计数（与 issue_svc.Board 同口径）。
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
		Items:        items,
		StatusCounts: statusCounts,
		NeedsMeCount: needsMeCount,
		OpenCount:    openCount,
	}, nil
}

// Get 一次查询取回单条审阅及其全部轮次动态、对话串与评论，支持完整同步标识或短标识。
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

	activities := snap.activitiesByReview[matchedID]
	if activities == nil {
		activities = []ActivityView{}
	}
	sort.Slice(activities, func(i, j int) bool {
		if activities[i].At != activities[j].At {
			return activities[i].At < activities[j].At
		}
		return activities[i].SyncID < activities[j].SyncID
	})

	threads := snap.threadsByReview[matchedID]
	if threads == nil {
		threads = []ThreadView{}
	}
	sort.Slice(threads, func(i, j int) bool {
		if threads[i].Createtime != threads[j].Createtime {
			return threads[i].Createtime < threads[j].Createtime
		}
		return threads[i].SyncID < threads[j].SyncID
	})

	comments := snap.commentsByReview[matchedID]
	if comments == nil {
		comments = []CommentView{}
	}
	sort.Slice(comments, func(i, j int) bool {
		if comments[i].Createtime != comments[j].Createtime {
			return comments[i].Createtime < comments[j].Createtime
		}
		return comments[i].SyncID < comments[j].SyncID
	})

	return &DetailResult{
		Review:     buildReviewView(r, snap),
		Activities: activities,
		Threads:    threads,
		Comments:   comments,
	}, nil
}

type reviewSnapshot struct {
	reviews            []review.Review
	byID               map[string]review.Review
	activitiesByReview map[string][]ActivityView
	threadsByReview    map[string][]ThreadView
	commentsByReview   map[string][]CommentView
	userParticipated   map[string]bool
	unresolvedCount    map[string]int
	draftCount         map[string]int
}

func parseReviewSnapshot(rows []*sync_entity.SyncObject) *reviewSnapshot {
	snap := &reviewSnapshot{
		byID:               make(map[string]review.Review),
		activitiesByReview: make(map[string][]ActivityView),
		threadsByReview:    make(map[string][]ThreadView),
		commentsByReview:   make(map[string][]CommentView),
		userParticipated:   make(map[string]bool),
		unresolvedCount:    make(map[string]int),
		draftCount:         make(map[string]int),
	}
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
			av := ActivityView{
				SyncID:           row.SyncID,
				ReviewSyncID:     p.ReviewSyncID,
				Kind:             p.Kind,
				ActorKind:        p.ActorKind,
				ActorAgentSyncID: p.ActorAgentSyncID,
				At:               p.At,
				Round:            p.Round,
				HeadSHA:          p.HeadSHA,
				BaseSHA:          p.BaseSHA,
				Commits:          toCommitInfos(p.Commits),
				Verdict:          p.Verdict,
				CommentCount:     p.CommentCount,
				Summary:          p.Summary,
				FixAgentSyncID:   p.FixAgentSyncID,
				MergeMethod:      p.MergeMethod,
				MergedSHA:        p.MergedSHA,
				OK:               p.OK,
				Reason:           p.Reason,
			}
			snap.activitiesByReview[p.ReviewSyncID] = append(snap.activitiesByReview[p.ReviewSyncID], av)
			if p.ActorKind == review.ActorUser && p.Kind == review.ActivitySubmitted {
				snap.userParticipated[p.ReviewSyncID] = true
			}
		case sync_entity.KindReviewThread:
			var p syncwire.ReviewThreadPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			tv := ThreadView{
				SyncID:       row.SyncID,
				ReviewSyncID: p.ReviewSyncID,
				Round:        p.Round,
				Path:         p.Path,
				Side:         p.Side,
				StartLine:    p.StartLine,
				EndLine:      p.EndLine,
				Snippet:      p.Snippet,
				Resolved:     p.Resolved,
				Draft:        p.Draft,
				Createtime:   p.Createtime,
				Updatetime:   p.Updatetime,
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
			cv := CommentView{
				SyncID:           row.SyncID,
				ReviewSyncID:     p.ReviewSyncID,
				ThreadSyncID:     p.ThreadSyncID,
				ActivitySyncID:   p.ActivitySyncID,
				ActorKind:        p.ActorKind,
				ActorAgentSyncID: p.ActorAgentSyncID,
				Body:             p.Body,
				Createtime:       p.Createtime,
			}
			snap.commentsByReview[p.ReviewSyncID] = append(snap.commentsByReview[p.ReviewSyncID], cv)
			if p.ActorKind == review.ActorUser {
				snap.userParticipated[p.ReviewSyncID] = true
			}
		}
	}
	return snap
}

func decodeReviewRow(row *sync_entity.SyncObject) (review.Review, bool) {
	var p syncwire.ReviewPayload
	if err := json.Unmarshal([]byte(row.Payload), &p); err != nil {
		return review.Review{}, false
	}
	return review.Review{
		SyncID:                    row.SyncID,
		ProjectSyncID:             p.ProjectSyncID,
		Title:                     p.Title,
		Description:               p.Description,
		SourceBranch:              p.SourceBranch,
		BaseBranch:                p.BaseBranch,
		OriginKind:                p.OriginKind,
		OriginAgentSyncID:         p.OriginAgentSyncID,
		OriginConversation:        p.OriginConversation,
		OriginTitle:               p.OriginTitle,
		OriginDeviceFingerprint:   p.OriginDeviceFingerprint,
		ReviewerKind:              p.ReviewerKind,
		ReviewerAgentSyncID:       p.ReviewerAgentSyncID,
		ReviewerConversation:      p.ReviewerConversation,
		ReviewerDeviceFingerprint: p.ReviewerDeviceFingerprint,
		HostKind:                  p.HostKind,
		HostDeviceFingerprint:     p.HostDeviceFingerprint,
		HostPath:                  p.HostPath,
		IssueSyncID:               p.IssueSyncID,
		Status:                    p.Status,
		Round:                     p.Round,
		HeadSHA:                   p.HeadSHA,
		ApprovedHead:              p.ApprovedHead,
		MergedSHA:                 p.MergedSHA,
		MergeMethod:               p.MergeMethod,
		UpstreamState:             p.UpstreamState,
		UpstreamError:             p.UpstreamError,
		HumanVerdictRound:         p.HumanVerdictRound,
		Createtime:                p.Createtime,
		Updatetime:                p.Updatetime,
	}, true
}

func buildReviewView(r review.Review, snap *reviewSnapshot) ReviewView {
	return ReviewView{
		SyncID:                    r.SyncID,
		ShortID:                   review.ShortID(r.SyncID),
		ProjectSyncID:             r.ProjectSyncID,
		Title:                     r.Title,
		Description:               r.Description,
		SourceBranch:              r.SourceBranch,
		BaseBranch:                r.BaseBranch,
		OriginKind:                r.OriginKind,
		OriginAgentSyncID:         r.OriginAgentSyncID,
		OriginConversation:        r.OriginConversation,
		OriginTitle:               r.OriginTitle,
		OriginDeviceFingerprint:   r.OriginDeviceFingerprint,
		ReviewerKind:              r.ReviewerKind,
		ReviewerAgentSyncID:       r.ReviewerAgentSyncID,
		ReviewerConversation:      r.ReviewerConversation,
		ReviewerDeviceFingerprint: r.ReviewerDeviceFingerprint,
		HostKind:                  r.HostKind,
		HostDeviceFingerprint:     r.HostDeviceFingerprint,
		HostPath:                  r.HostPath,
		IssueSyncID:               r.IssueSyncID,
		Status:                    r.Status,
		Round:                     r.Round,
		HeadSHA:                   r.HeadSHA,
		ApprovedHead:              r.ApprovedHead,
		MergedSHA:                 r.MergedSHA,
		MergeMethod:               r.MergeMethod,
		UpstreamState:             r.UpstreamState,
		UpstreamError:             r.UpstreamError,
		HumanVerdictRound:         r.HumanVerdictRound,
		Createtime:                r.Createtime,
		Updatetime:                r.Updatetime,
		NeedsMe:                   review.NeedsMe(r, snap.userParticipated[r.SyncID]),
		UnresolvedCount:           snap.unresolvedCount[r.SyncID],
		DraftCount:                snap.draftCount[r.SyncID],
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
			strings.Contains(strings.ToLower(v.Description), kw) ||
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
