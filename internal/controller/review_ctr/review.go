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
		Revision:     res.Revision,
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
	rounds := make([]api.RoundItem, 0, len(res.Rounds))
	for _, rd := range res.Rounds {
		rounds = append(rounds, toRoundItem(rd))
	}
	checklist := make([]api.ChecklistItemView, 0, len(res.Checklist))
	for _, cv := range res.Checklist {
		checklist = append(checklist, toChecklistItemView(cv))
	}
	acts := make([]api.ActivityItem, 0, len(res.Activities))
	for _, a := range res.Activities {
		acts = append(acts, toActivityItem(a))
	}
	plainComments := make([]api.CommentItem, 0, len(res.PlainComments))
	for _, cm := range res.PlainComments {
		plainComments = append(plainComments, toCommentItem(cm))
	}
	threads := make([]api.ThreadItem, 0, len(res.Threads))
	for _, t := range res.Threads {
		threads = append(threads, toThreadItem(t))
	}
	return &api.GetResponse{
		Review:        toReviewItem(res.Review),
		Rounds:        rounds,
		Checklist:     checklist,
		Activities:    acts,
		PlainComments: plainComments,
		Threads:       threads,
	}, nil
}

func (r *Review) Create(c *gin.Context, req *api.CreateRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Create(c.Request.Context(), review_svc.CreateInput{
		UserID:                  ginctx.UserID(c),
		ProjectSyncID:           req.ProjectSyncID,
		Title:                   req.Title,
		Note:                    req.Note,
		Attachments:             fromAttachmentRefInputs(req.Attachments),
		Checklist:               fromChecklistItems(req.Checklist),
		SourceBranch:            req.SourceBranch,
		BaseBranch:              req.BaseBranch,
		OriginKind:              req.OriginKind,
		OriginAgentSyncID:       req.OriginAgentSyncID,
		OriginConversation:      req.OriginConversation,
		OriginTitle:             req.OriginTitle,
		OriginDeviceFingerprint: req.OriginDeviceFingerprint,
		Reviewers:               fromReviewerInputs(req.Reviewers),
		HostKind:                req.HostKind,
		HostDeviceFingerprint:   req.HostDeviceFingerprint,
		HostPath:                req.HostPath,
		IssueSyncID:             req.IssueSyncID,
		HeadSHA:                 req.HeadSHA,
		BaseSHA:                 req.BaseSHA,
		Commits:                 fromCommitItems(req.Commits),
	}))
}

func (r *Review) Patch(c *gin.Context, req *api.PatchRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Patch(c.Request.Context(), review_svc.PatchInput{
		UserID:            ginctx.UserID(c),
		ReviewRef:         req.ID,
		Role:              req.Role,
		AgentSyncID:       req.AgentSyncID,
		Conversation:      req.Conversation,
		DeviceFingerprint: req.DeviceFingerprint,
		OriginTitle:       req.OriginTitle,
	}))
}

func (r *Review) Ready(c *gin.Context, req *api.ReadyRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Ready(c.Request.Context(), review_svc.ReadyInput{
		UserID:            ginctx.UserID(c),
		ReviewRef:         req.ID,
		Note:              req.Note,
		Attachments:       fromAttachmentRefInputs(req.Attachments),
		RemoveAttachments: req.RemoveAttachments,
		Checklist:         fromChecklistItems(req.Checklist),
		ChecklistSet:      req.ChecklistSet,
		HeadSHA:           req.HeadSHA,
		BaseSHA:           req.BaseSHA,
		Commits:           fromCommitItems(req.Commits),
	}))
}

func (r *Review) Submit(c *gin.Context, req *api.SubmitRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Submit(c.Request.Context(), review_svc.SubmitInput{
		UserID:         ginctx.UserID(c),
		ReviewRef:      req.ID,
		Verdict:        req.Verdict,
		Summary:        req.Summary,
		Attachments:    fromAttachmentRefInputs(req.Attachments),
		ViewedRound:    req.ViewedRound,
		FixAgentSyncID: req.FixAgentSyncID,
		ToAgents:       req.ToAgents,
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
		UserID:           ginctx.UserID(c),
		ReviewRef:        req.ID,
		Round:            req.Round,
		Anchor:           req.Anchor,
		Path:             req.Path,
		AttachmentSHA256: req.AttachmentSHA256,
		Side:             req.Side,
		StartLine:        req.StartLine,
		EndLine:          req.EndLine,
		X:                req.X,
		Y:                req.Y,
		ItemID:           req.ItemID,
		Snippet:          req.Snippet,
		Body:             req.Body,
		Attachments:      fromAttachmentRefInputs(req.Attachments),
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
	var atts *[]review_svc.AttachmentRefInput
	if req.Attachments != nil {
		converted := fromAttachmentRefInputs(*req.Attachments)
		atts = &converted
	}
	res, err := r.service().UpdateThread(c.Request.Context(), review_svc.UpdateThreadInput{
		UserID:       ginctx.UserID(c),
		ReviewRef:    req.ID,
		ThreadSyncID: req.TID,
		Body:         req.Body,
		Attachments:  atts,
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
		UserID:        ginctx.UserID(c),
		ReviewRef:     req.ID,
		ThreadSyncID:  req.ThreadSyncID,
		Body:          req.Body,
		Attachments:   fromAttachmentRefInputs(req.Attachments),
		ToAgents:      req.ToAgents,
		PublishDrafts: req.PublishDrafts,
	})
	if err != nil {
		return nil, err
	}
	return &api.CommentMutationResponse{
		SyncID:     res.SyncID,
		Version:    res.Version,
		Deliveries: toDeliveryItems(res.Deliveries),
	}, nil
}

func (r *Review) UpdateComment(c *gin.Context, req *api.UpdateCommentRequest) (*api.CommentMutationResponse, error) {
	res, err := r.service().UpdateComment(c.Request.Context(), review_svc.UpdateCommentInput{
		UserID:                ginctx.UserID(c),
		ReviewRef:             req.ID,
		CommentSyncID:         req.CID,
		DeliveredConversation: req.DeliveredConversation,
		DeliveredQueueID:      req.DeliveredQueueID,
	})
	if err != nil {
		return nil, err
	}
	return &api.CommentMutationResponse{
		SyncID:  res.SyncID,
		Version: res.Version,
	}, nil
}

func (r *Review) DeleteComment(c *gin.Context, req *api.DeleteCommentRequest) (*api.CommentMutationResponse, error) {
	res, err := r.service().DeleteComment(c.Request.Context(), review_svc.DeleteCommentInput{
		UserID:        ginctx.UserID(c),
		ReviewRef:     req.ID,
		CommentSyncID: req.CID,
	})
	if err != nil {
		return nil, err
	}
	return &api.CommentMutationResponse{
		SyncID:  res.SyncID,
		Version: res.Version,
	}, nil
}

func (r *Review) SetMark(c *gin.Context, req *api.SetMarkRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().SetMark(c.Request.Context(), review_svc.SetMarkInput{
		UserID:    ginctx.UserID(c),
		ReviewRef: req.ID,
		ItemID:    req.Item,
		Mark:      req.Mark,
	}))
}

func (r *Review) AddReviewer(c *gin.Context, req *api.AddReviewerRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().AddReviewer(c.Request.Context(), review_svc.ReviewerActionInput{
		UserID:      ginctx.UserID(c),
		ReviewRef:   req.ID,
		AgentSyncID: req.Agent,
	}))
}

func (r *Review) RemoveReviewer(c *gin.Context, req *api.RemoveReviewerRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().RemoveReviewer(c.Request.Context(), review_svc.ReviewerActionInput{
		UserID:      ginctx.UserID(c),
		ReviewRef:   req.ID,
		AgentSyncID: req.Agent,
	}))
}

func (r *Review) Arrange(c *gin.Context, req *api.ArrangeRequest) (*api.ArrangeResponse, error) {
	text, err := r.service().Arrange(c.Request.Context(), review_svc.ArrangeInput{
		UserID:       ginctx.UserID(c),
		Conversation: req.Conversation,
		HasCode:      req.HasCode,
	})
	if err != nil {
		return nil, err
	}
	return &api.ArrangeResponse{Text: text}, nil
}

func (r *Review) Resume(c *gin.Context, req *api.ResumeRequest) (*api.MutationResponse, error) {
	return toMutationResponse(r.service().Resume(c.Request.Context(), review_svc.ResumeInput{
		UserID:      ginctx.UserID(c),
		ReviewRef:   req.ID,
		AgentSyncID: req.AgentSyncID,
	}))
}

// ── DTO 转换辅助 ────────────────────────────────────────────────────────────

func toMutationResponse(res *review_svc.MutationResult, err error) (*api.MutationResponse, error) {
	if err != nil {
		return nil, err
	}
	return &api.MutationResponse{
		SyncID:     res.SyncID,
		Version:    res.Version,
		Deliveries: toDeliveryItems(res.Deliveries),
	}, nil
}

func toDeliveryItems(in []review_svc.Delivery) []api.DeliveryItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]api.DeliveryItem, len(in))
	for i, d := range in {
		out[i] = api.DeliveryItem{
			Role:              d.Role,
			Conversation:      d.Conversation,
			DeviceFingerprint: d.DeviceFingerprint,
			AgentSyncID:       d.AgentSyncID,
			ProjectSyncID:     d.ProjectSyncID,
			Text:              d.Text,
			CommentID:         d.CommentID,
		}
	}
	return out
}

func toReviewItem(v review_svc.ReviewView) api.ReviewItem {
	revs := make([]api.ReviewerItem, 0, len(v.Reviewers))
	for _, r := range v.Reviewers {
		revs = append(revs, api.ReviewerItem{
			Kind:              r.Kind,
			AgentSyncID:       r.AgentSyncID,
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      r.VerdictRound,
		})
	}
	return api.ReviewItem{
		SyncID:                  v.SyncID,
		ShortID:                 v.ShortID,
		ProjectSyncID:           v.ProjectSyncID,
		Title:                   v.Title,
		SourceBranch:            v.SourceBranch,
		BaseBranch:              v.BaseBranch,
		HasCode:                 v.HasCode,
		OriginKind:              v.OriginKind,
		OriginAgentSyncID:       v.OriginAgentSyncID,
		OriginConversation:      v.OriginConversation,
		OriginTitle:             v.OriginTitle,
		OriginDeviceFingerprint: v.OriginDeviceFingerprint,
		Reviewers:               revs,
		HumanVerdict:            v.HumanVerdict,
		HumanVerdictRound:       v.HumanVerdictRound,
		HostKind:                v.HostKind,
		HostDeviceFingerprint:   v.HostDeviceFingerprint,
		HostPath:                v.HostPath,
		IssueSyncID:             v.IssueSyncID,
		Status:                  v.Status,
		Round:                   v.Round,
		HeadSHA:                 v.HeadSHA,
		ApprovedHead:            v.ApprovedHead,
		MergedSHA:               v.MergedSHA,
		MergeMethod:             v.MergeMethod,
		UpstreamState:           v.UpstreamState,
		UpstreamError:           v.UpstreamError,
		Createtime:              v.Createtime,
		Updatetime:              v.Updatetime,
		NeedsMe:                 v.NeedsMe,
		UnresolvedCount:         v.UnresolvedCount,
		DraftCount:              v.DraftCount,
		UnseenCount:             v.UnseenCount,
		AttachmentCount:         v.AttachmentCount,
		ChecklistCount:          v.ChecklistCount,
	}
}

func toAttachmentItem(a review_svc.AttachmentView) api.AttachmentItem {
	return api.AttachmentItem{
		ID:       a.ID,
		SHA256:   a.SHA256,
		Name:     a.Name,
		MIME:     a.MIME,
		Size:     a.Size,
		Width:    a.Width,
		Height:   a.Height,
		Uploaded: a.Uploaded,
	}
}

func toAttachmentItems(in []review_svc.AttachmentView) []api.AttachmentItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]api.AttachmentItem, len(in))
	for i, a := range in {
		out[i] = toAttachmentItem(a)
	}
	return out
}

func toChecklistItem(it review.ChecklistItem) api.ChecklistItem {
	var evs []api.EvidenceItem
	if len(it.Evidence) > 0 {
		evs = make([]api.EvidenceItem, len(it.Evidence))
		for i, e := range it.Evidence {
			evs[i] = api.EvidenceItem{Kind: e.Kind, Ref: e.Ref, Label: e.Label}
		}
	}
	return api.ChecklistItem{
		ID:       it.ID,
		Title:    it.Title,
		Note:     it.Note,
		State:    it.State,
		Reason:   it.Reason,
		Evidence: evs,
	}
}

func toChecklistItems(in []review.ChecklistItem) []api.ChecklistItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]api.ChecklistItem, len(in))
	for i, it := range in {
		out[i] = toChecklistItem(it)
	}
	return out
}

func toChecklistItemView(v review.ChecklistItemView) api.ChecklistItemView {
	out := api.ChecklistItemView{
		Item:          toChecklistItem(v.Item),
		Change:        v.Change,
		PublishedMark: v.PublishedMark,
		DraftMark:     v.DraftMark,
		EffectiveMark: v.EffectiveMark,
		KeptApproved:  v.KeptApproved,
	}
	if v.Previous != nil {
		p := toChecklistItem(*v.Previous)
		out.Previous = &p
	}
	if len(v.OtherMarks) > 0 {
		out.OtherMarks = make([]api.MarkItem, len(v.OtherMarks))
		for i, m := range v.OtherMarks {
			out.OtherMarks[i] = api.MarkItem{
				Round:            m.Round,
				ItemID:           m.ItemID,
				ActorKind:        m.ActorKind,
				ActorAgentSyncID: m.ActorAgentSyncID,
				Mark:             m.Mark,
			}
		}
	}
	return out
}

func toRoundItem(rd review_svc.RoundView) api.RoundItem {
	var diff []api.ManifestDiffItem
	if len(rd.ManifestDiff) > 0 {
		diff = make([]api.ManifestDiffItem, len(rd.ManifestDiff))
		for i, d := range rd.ManifestDiff {
			entry := api.ManifestDiffItem{
				Attachment: toAttachmentItem(d.Attachment),
				Change:     d.Change,
			}
			if d.Prev != nil {
				p := toAttachmentItem(*d.Prev)
				entry.Prev = &p
			}
			diff[i] = entry
		}
	}
	var commits []api.CommitItem
	if len(rd.Commits) > 0 {
		commits = make([]api.CommitItem, len(rd.Commits))
		for i, c := range rd.Commits {
			commits[i] = api.CommitItem{SHA: c.SHA, Subject: c.Subject}
		}
	}
	return api.RoundItem{
		Round:            rd.Round,
		At:               rd.At,
		ActorKind:        rd.ActorKind,
		ActorAgentSyncID: rd.ActorAgentSyncID,
		Note:             rd.Note,
		Attachments:      toAttachmentItems(rd.Attachments),
		ManifestDiff:     diff,
		Checklist:        toChecklistItems(rd.Checklist),
		HeadSHA:          rd.HeadSHA,
		BaseSHA:          rd.BaseSHA,
		Commits:          commits,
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
		Note:             a.Note,
		Attachments:      toAttachmentItems(a.Attachments),
		Checklist:        toChecklistItems(a.Checklist),
		HeadSHA:          a.HeadSHA,
		BaseSHA:          a.BaseSHA,
		Commits:          commits,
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
}

func toCommentItem(c review_svc.CommentView) api.CommentItem {
	return api.CommentItem{
		SyncID:                c.SyncID,
		ReviewSyncID:          c.ReviewSyncID,
		ThreadSyncID:          c.ThreadSyncID,
		ActorKind:             c.ActorKind,
		ActorAgentSyncID:      c.ActorAgentSyncID,
		Body:                  c.Body,
		Attachments:           toAttachmentItems(c.Attachments),
		ToAgentSyncIDs:        c.ToAgentSyncIDs,
		DeliveredConversation: c.DeliveredConversation,
		DeliveredQueueID:      c.DeliveredQueueID,
		Createtime:            c.Createtime,
	}
}

func toThreadItem(t review_svc.ThreadView) api.ThreadItem {
	comments := make([]api.CommentItem, 0, len(t.Comments))
	for _, cm := range t.Comments {
		comments = append(comments, toCommentItem(cm))
	}
	return api.ThreadItem{
		SyncID:                t.SyncID,
		ReviewSyncID:          t.ReviewSyncID,
		Round:                 t.Round,
		Anchor:                t.Anchor,
		Path:                  t.Path,
		AttachmentSHA256:      t.AttachmentSHA256,
		Side:                  t.Side,
		StartLine:             t.StartLine,
		EndLine:               t.EndLine,
		X:                     t.X,
		Y:                     t.Y,
		ItemID:                t.ItemID,
		Snippet:               t.Snippet,
		Resolved:              t.Resolved,
		Draft:                 t.Draft,
		ChatReplyConversation: t.ChatReplyConversation,
		ChatReplyMessage:      t.ChatReplyMessage,
		ChatReplyAgentSyncID:  t.ChatReplyAgentSyncID,
		ChatReplyAt:           t.ChatReplyAt,
		Createtime:            t.Createtime,
		Updatetime:            t.Updatetime,
		Comments:              comments,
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

func fromAttachmentRefInputs(in []api.AttachmentRefInput) []review_svc.AttachmentRefInput {
	if len(in) == 0 {
		return nil
	}
	out := make([]review_svc.AttachmentRefInput, len(in))
	for i, a := range in {
		out[i] = review_svc.AttachmentRefInput{
			SHA256: a.SHA256,
			Name:   a.Name,
			MIME:   a.MIME,
			Width:  a.Width,
			Height: a.Height,
		}
	}
	return out
}

func fromChecklistItems(in []api.ChecklistItem) []review.ChecklistItem {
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

func fromReviewerInputs(in []api.ReviewerInput) []review.Reviewer {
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
		}
	}
	return out
}
