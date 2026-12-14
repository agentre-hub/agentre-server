// Package review_ctr 是控制台审阅模块的薄控制器：取鉴权账号、转调 review_svc、把视图映成 DTO。
package review_ctr

import (
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/review"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
)

type Review struct {
	svc review_svc.ReviewSvc
}

func New(svc review_svc.ReviewSvc) *Review {
	return &Review{svc: svc}
}

func (r *Review) service() review_svc.ReviewSvc {
	if r.svc != nil {
		return r.svc
	}
	return review_svc.Default()
}

func (r *Review) List(c *gin.Context, req *api.ListRequest) (*api.ListResponse, error) {
	res, err := r.service().List(c.Request.Context(), review_svc.ListQuery{
		UserID:        ginctx.UserID(c),
		Status:        req.Status,
		ProjectSyncID: req.ProjectSyncID,
		Keyword:       req.Keyword,
		NeedsMe:       req.NeedsMe,
	})
	if err != nil {
		return nil, err
	}
	items := make([]api.ReviewItem, 0, len(res.Items))
	for _, it := range res.Items {
		items = append(items, toReviewItem(it))
	}
	return &api.ListResponse{
		Items:        items,
		StatusCounts: res.StatusCounts,
		NeedsMeCount: res.NeedsMeCount,
		OpenCount:    res.OpenCount,
	}, nil
}

func (r *Review) Get(c *gin.Context, req *api.GetRequest) (*api.GetResponse, error) {
	res, err := r.service().Get(c.Request.Context(), ginctx.UserID(c), req.ID)
	if err != nil {
		return nil, err
	}
	acts := make([]api.ActivityItem, 0, len(res.Activities))
	for _, a := range res.Activities {
		acts = append(acts, toActivityItem(a))
	}
	threads := make([]api.ThreadItem, 0, len(res.Threads))
	for _, t := range res.Threads {
		threads = append(threads, toThreadItem(t))
	}
	comments := make([]api.CommentItem, 0, len(res.Comments))
	for _, cm := range res.Comments {
		comments = append(comments, toCommentItem(cm))
	}
	return &api.GetResponse{
		Review:     toReviewItem(res.Review),
		Activities: acts,
		Threads:    threads,
		Comments:   comments,
	}, nil
}

func (r *Review) Create(c *gin.Context, req *api.CreateRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Create(c.Request.Context(), review_svc.CreateInput{
		UserID:                    ginctx.UserID(c),
		ProjectSyncID:             req.ProjectSyncID,
		Title:                     req.Title,
		Description:               req.Description,
		SourceBranch:              req.SourceBranch,
		BaseBranch:                req.BaseBranch,
		OriginKind:                req.OriginKind,
		OriginAgentSyncID:         req.OriginAgentSyncID,
		OriginConversation:        req.OriginConversation,
		OriginTitle:               req.OriginTitle,
		OriginDeviceFingerprint:   req.OriginDeviceFingerprint,
		ReviewerKind:              req.ReviewerKind,
		ReviewerAgentSyncID:       req.ReviewerAgentSyncID,
		ReviewerConversation:      req.ReviewerConversation,
		ReviewerDeviceFingerprint: req.ReviewerDeviceFingerprint,
		HostKind:                  req.HostKind,
		HostDeviceFingerprint:     req.HostDeviceFingerprint,
		HostPath:                  req.HostPath,
		IssueSyncID:               req.IssueSyncID,
		HeadSHA:                   req.HeadSHA,
		BaseSHA:                   req.BaseSHA,
		Commits:                   fromCommitItems(req.Commits),
	}))
}

func (r *Review) Patch(c *gin.Context, req *api.PatchRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Patch(c.Request.Context(), review_svc.PatchInput{
		UserID:               ginctx.UserID(c),
		ReviewRef:            req.ID,
		OriginConversation:   req.OriginConversation,
		ReviewerConversation: req.ReviewerConversation,
		DeviceFingerprint:    req.DeviceFingerprint,
		OriginAgentSyncID:    req.OriginAgentSyncID,
		OriginTitle:          req.OriginTitle,
	}))
}

func (r *Review) Ready(c *gin.Context, req *api.ReadyRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Ready(c.Request.Context(), review_svc.ReadyInput{
		UserID:    ginctx.UserID(c),
		ReviewRef: req.ID,
		HeadSHA:   req.HeadSHA,
		BaseSHA:   req.BaseSHA,
		Commits:   fromCommitItems(req.Commits),
	}))
}

func (r *Review) Submit(c *gin.Context, req *api.SubmitRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Submit(c.Request.Context(), review_svc.SubmitInput{
		UserID:         ginctx.UserID(c),
		ReviewRef:      req.ID,
		Verdict:        req.Verdict,
		Summary:        req.Summary,
		FixAgentSyncID: req.FixAgentSyncID,
	}))
}

func (r *Review) Close(c *gin.Context, req *api.CloseRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Close(c.Request.Context(), ginctx.UserID(c), req.ID))
}

func (r *Review) Reopen(c *gin.Context, req *api.ReopenRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Reopen(c.Request.Context(), ginctx.UserID(c), req.ID))
}

func (r *Review) Merged(c *gin.Context, req *api.MergedRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Merged(c.Request.Context(), review_svc.MergedInput{
		UserID:    ginctx.UserID(c),
		ReviewRef: req.ID,
		HeadSHA:   req.HeadSHA,
		Method:    req.Method,
		MergedSHA: req.MergedSHA,
	}))
}

func (r *Review) Upstream(c *gin.Context, req *api.UpstreamRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Upstream(c.Request.Context(), review_svc.UpstreamInput{
		UserID:    ginctx.UserID(c),
		ReviewRef: req.ID,
		OK:        req.OK,
		Reason:    req.Reason,
	}))
}

func (r *Review) CreateThread(c *gin.Context, req *api.CreateThreadRequest) (*api.ThreadMutationResponse, error) {
	res, err := r.service().CreateThread(c.Request.Context(), review_svc.CreateThreadInput{
		UserID:    ginctx.UserID(c),
		ReviewRef: req.ID,
		Round:     req.Round,
		Path:      req.Path,
		Side:      req.Side,
		StartLine: req.StartLine,
		EndLine:   req.EndLine,
		Snippet:   req.Snippet,
		Body:      req.Body,
	})
	if err != nil {
		return nil, err
	}
	return &api.ThreadMutationResponse{
		SyncID:        res.SyncID,
		CommentSyncID: res.CommentSyncID,
		Version:       res.Version,
	}, nil
}

func (r *Review) UpdateThread(c *gin.Context, req *api.UpdateThreadRequest) (*api.ThreadMutationResponse, error) {
	res, err := r.service().UpdateThread(c.Request.Context(), review_svc.UpdateThreadInput{
		UserID:       ginctx.UserID(c),
		ReviewRef:    req.ID,
		ThreadSyncID: req.TID,
		Body:         req.Body,
		Resolved:     req.Resolved,
	})
	if err != nil {
		return nil, err
	}
	return &api.ThreadMutationResponse{
		SyncID:  res.SyncID,
		Version: res.Version,
	}, nil
}

func (r *Review) DeleteThread(c *gin.Context, req *api.DeleteThreadRequest) (*api.ThreadMutationResponse, error) {
	res, err := r.service().DeleteThread(c.Request.Context(), review_svc.DeleteThreadInput{
		UserID:       ginctx.UserID(c),
		ReviewRef:    req.ID,
		ThreadSyncID: req.TID,
	})
	if err != nil {
		return nil, err
	}
	return &api.ThreadMutationResponse{
		SyncID:  res.SyncID,
		Version: res.Version,
	}, nil
}

func (r *Review) CreateComment(c *gin.Context, req *api.CreateCommentRequest) (*api.CommentMutationResponse, error) {
	res, err := r.service().CreateComment(c.Request.Context(), review_svc.CreateCommentInput{
		UserID:         ginctx.UserID(c),
		ReviewRef:      req.ID,
		ThreadSyncID:   req.ThreadSyncID,
		ActivitySyncID: req.ActivitySyncID,
		Body:           req.Body,
	})
	if err != nil {
		return nil, err
	}
	return &api.CommentMutationResponse{
		SyncID:   res.SyncID,
		Version:  res.Version,
		Delivery: toDeliveryItem(res.Delivery),
	}, nil
}

func toMutationResponse(res *review_svc.MutationResult, err error) (*api.MutationResponse, error) {
	if err != nil {
		return nil, err
	}
	return &api.MutationResponse{
		SyncID:   res.SyncID,
		Version:  res.Version,
		Delivery: toDeliveryItem(res.Delivery),
	}, nil
}

func toDeliveryItem(d *review_svc.Delivery) *api.DeliveryItem {
	if d == nil {
		return nil
	}
	return &api.DeliveryItem{
		Conversation:      d.Conversation,
		DeviceFingerprint: d.DeviceFingerprint,
		AgentSyncID:       d.AgentSyncID,
		ProjectSyncID:     d.ProjectSyncID,
		Text:              d.Text,
	}
}

func toReviewItem(v review_svc.ReviewView) api.ReviewItem {
	return api.ReviewItem{
		SyncID:                    v.SyncID,
		ShortID:                   v.ShortID,
		ProjectSyncID:             v.ProjectSyncID,
		Title:                     v.Title,
		Description:               v.Description,
		SourceBranch:              v.SourceBranch,
		BaseBranch:                v.BaseBranch,
		OriginKind:                v.OriginKind,
		OriginAgentSyncID:         v.OriginAgentSyncID,
		OriginConversation:        v.OriginConversation,
		OriginTitle:               v.OriginTitle,
		OriginDeviceFingerprint:   v.OriginDeviceFingerprint,
		ReviewerKind:              v.ReviewerKind,
		ReviewerAgentSyncID:       v.ReviewerAgentSyncID,
		ReviewerConversation:      v.ReviewerConversation,
		ReviewerDeviceFingerprint: v.ReviewerDeviceFingerprint,
		HostKind:                  v.HostKind,
		HostDeviceFingerprint:     v.HostDeviceFingerprint,
		HostPath:                  v.HostPath,
		IssueSyncID:               v.IssueSyncID,
		Status:                    v.Status,
		Round:                     v.Round,
		HeadSHA:                   v.HeadSHA,
		ApprovedHead:              v.ApprovedHead,
		MergedSHA:                 v.MergedSHA,
		MergeMethod:               v.MergeMethod,
		UpstreamState:             v.UpstreamState,
		UpstreamError:             v.UpstreamError,
		HumanVerdictRound:         v.HumanVerdictRound,
		Createtime:                v.Createtime,
		Updatetime:                v.Updatetime,
		NeedsMe:                   v.NeedsMe,
		UnresolvedCount:           v.UnresolvedCount,
		DraftCount:                v.DraftCount,
	}
}

func toActivityItem(a review_svc.ActivityView) api.ActivityItem {
	var commits []api.CommitItem
	if len(a.Commits) > 0 {
		commits = make([]api.CommitItem, len(a.Commits))
		for i, c := range a.Commits {
			commits[i] = api.CommitItem{SHA: c.SHA, Subject: c.Subject}
		}
	}
	return api.ActivityItem{
		SyncID:           a.SyncID,
		ReviewSyncID:     a.ReviewSyncID,
		Kind:             a.Kind,
		ActorKind:        a.ActorKind,
		ActorAgentSyncID: a.ActorAgentSyncID,
		At:               a.At,
		Round:            a.Round,
		HeadSHA:          a.HeadSHA,
		BaseSHA:          a.BaseSHA,
		Commits:          commits,
		Verdict:          a.Verdict,
		CommentCount:     a.CommentCount,
		Summary:          a.Summary,
		FixAgentSyncID:   a.FixAgentSyncID,
		MergeMethod:      a.MergeMethod,
		MergedSHA:        a.MergedSHA,
		OK:               a.OK,
		Reason:           a.Reason,
	}
}

func toThreadItem(t review_svc.ThreadView) api.ThreadItem {
	return api.ThreadItem{
		SyncID:       t.SyncID,
		ReviewSyncID: t.ReviewSyncID,
		Round:        t.Round,
		Path:         t.Path,
		Side:         t.Side,
		StartLine:    t.StartLine,
		EndLine:      t.EndLine,
		Snippet:      t.Snippet,
		Resolved:     t.Resolved,
		Draft:        t.Draft,
		Createtime:   t.Createtime,
		Updatetime:   t.Updatetime,
	}
}

func toCommentItem(c review_svc.CommentView) api.CommentItem {
	return api.CommentItem{
		SyncID:           c.SyncID,
		ReviewSyncID:     c.ReviewSyncID,
		ThreadSyncID:     c.ThreadSyncID,
		ActivitySyncID:   c.ActivitySyncID,
		ActorKind:        c.ActorKind,
		ActorAgentSyncID: c.ActorAgentSyncID,
		Body:             c.Body,
		Createtime:       c.Createtime,
	}
}

func fromCommitItems(in []api.CommitItem) []review.CommitInfo {
	if len(in) == 0 {
		return nil
	}
	out := make([]review.CommitInfo, len(in))
	for i, c := range in {
		out[i] = review.CommitInfo{SHA: c.SHA, Subject: c.Subject}
	}
	return out
}
