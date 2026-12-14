package review_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/issue_svc"
)

const (
	maxTitleLen       = 500
	maxDescriptionLen = 65535
	maxBodyLen        = 65535
	maxSnippetLen     = 16384
	maxPathLen        = 1024
	maxBranchLen      = 255
	maxCommits        = 500
	maxReasonLen      = 2000
	minSHALen         = 7
	maxSHALen         = 64
)

var consoleActor = review.Actor{Kind: review.ActorUser}

// ── 写路径 ──────────────────────────────────────────────────────────────────

func (s *reviewSvc) Create(ctx context.Context, in CreateInput) (*MutationResult, error) {
	if err := validateCreateInput(ctx, in); err != nil {
		return nil, err
	}
	now := reviewNow()
	reviewID := orgwrite.NewSyncID(now)

	snap, acts, err := review.Create(now, review.CreateInput{
		SyncID:                    reviewID,
		ProjectSyncID:             in.ProjectSyncID,
		Title:                     strings.TrimSpace(in.Title),
		Description:               in.Description,
		SourceBranch:              in.SourceBranch,
		BaseBranch:                in.BaseBranch,
		OriginKind:                in.OriginKind,
		OriginAgentSyncID:         in.OriginAgentSyncID,
		OriginConversation:        in.OriginConversation,
		OriginTitle:               in.OriginTitle,
		OriginDeviceFingerprint:   in.OriginDeviceFingerprint,
		ReviewerKind:              in.ReviewerKind,
		ReviewerAgentSyncID:       in.ReviewerAgentSyncID,
		ReviewerConversation:      in.ReviewerConversation,
		ReviewerDeviceFingerprint: in.ReviewerDeviceFingerprint,
		HostKind:                  in.HostKind,
		HostDeviceFingerprint:     in.HostDeviceFingerprint,
		HostPath:                  in.HostPath,
		IssueSyncID:               in.IssueSyncID,
		Actor:                     consoleActor,
		HeadSHA:                   in.HeadSHA,
		BaseSHA:                   in.BaseSHA,
		Commits:                   in.Commits,
	})
	if err != nil {
		return nil, mapReviewError(ctx, err)
	}

	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		if err := validateCreateRefs(txCtx, in); err != nil {
			return err
		}
		v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReview, reviewID, reviewFields(snap.Review), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		for _, act := range acts {
			v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(reviewID, act), now)
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		if snap.Review.IssueSyncID != "" {
			if stage, move := review.StageFor(review.ActivityCreated); move {
				iv, err := moveIssueStageInTx(txCtx, in.UserID, snap.Review.IssueSyncID, stage)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, iv)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var delivery *Delivery
	if snap.Review.ReviewerKind == review.ActorAgent {
		delivery = &Delivery{
			Conversation:      snap.Review.ReviewerConversation,
			DeviceFingerprint: snap.Review.ReviewerDeviceFingerprint,
			AgentSyncID:       snap.Review.ReviewerAgentSyncID,
			ProjectSyncID:     snap.Review.ProjectSyncID,
			Text: review.ReviewerPrompt(review.ReviewerPromptInput{
				ReviewSyncID: snap.Review.SyncID,
				Title:        snap.Review.Title,
				Description:  snap.Review.Description,
				SourceBranch: snap.Review.SourceBranch,
				BaseBranch:   snap.Review.BaseBranch,
				Round:        snap.Review.Round,
				HeadSHA:      snap.Review.HeadSHA,
				BaseSHA:      in.BaseSHA,
			}),
		}
	}

	return &MutationResult{SyncID: reviewID, Version: maxVer, Delivery: delivery}, nil
}

// Patch 回写浏览器为修复 Agent 或审阅者 Agent 新开会话后的会话标识与设备指纹。
// 仅接受可核验归属当前账号的会话、设备与存活 Agent。
func (s *reviewSvc) Patch(ctx context.Context, in PatchInput) (*MutationResult, error) {
	hasOrigin := in.OriginConversation != nil && strings.TrimSpace(*in.OriginConversation) != ""
	hasReviewer := in.ReviewerConversation != nil && strings.TrimSpace(*in.ReviewerConversation) != ""
	if !hasOrigin && !hasReviewer {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.OriginTitle != nil && len(*in.OriginTitle) > maxTitleLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var reviewID string
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		row, _, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		reviewID = row.SyncID

		reqFP := ""
		if in.DeviceFingerprint != nil {
			reqFP = strings.TrimSpace(*in.DeviceFingerprint)
		}

		fields := map[string]any{"updatetime": reviewNow()}
		if hasOrigin {
			convID := strings.TrimSpace(*in.OriginConversation)
			fp, err := verifyAccountConversation(txCtx, in.UserID, convID, reqFP)
			if err != nil {
				return err
			}
			fields["origin_conversation"] = convID
			if fp != "" {
				fields["origin_device_fingerprint"] = fp
			}
			if in.OriginAgentSyncID != nil && strings.TrimSpace(*in.OriginAgentSyncID) != "" {
				agentID := strings.TrimSpace(*in.OriginAgentSyncID)
				agentRow, err := sync_repo.SyncObject().Find(txCtx, in.UserID, agentID)
				if err != nil {
					return err
				}
				if agentRow == nil || agentRow.IsDeleted() || agentRow.Kind != sync_entity.KindAgent {
					return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
				}
				fields["origin_agent_sync_id"] = agentID
			}
			if in.OriginTitle != nil && strings.TrimSpace(*in.OriginTitle) != "" {
				fields["origin_title"] = strings.TrimSpace(*in.OriginTitle)
			}
		}
		if hasReviewer {
			convID := strings.TrimSpace(*in.ReviewerConversation)
			fp, err := verifyAccountConversation(txCtx, in.UserID, convID, reqFP)
			if err != nil {
				return err
			}
			fields["reviewer_conversation"] = convID
			if fp != "" {
				fields["reviewer_device_fingerprint"] = fp
			}
		}

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, fields)
		if err != nil {
			return err
		}
		maxVer = v
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: reviewID, Version: maxVer}, nil
}

func (s *reviewSvc) Ready(ctx context.Context, in ReadyInput) (*MutationResult, error) {
	if !validSHA(in.HeadSHA) || (in.BaseSHA != "" && !validSHA(in.BaseSHA)) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := validateCommits(ctx, in.Commits); err != nil {
		return nil, err
	}

	var updated review.Review
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		now := reviewNow()
		next, act, err := review.Ready(cur, consoleActor, in.HeadSHA, in.BaseSHA, in.Commits, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, act), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		if next.IssueSyncID != "" {
			if stage, move := review.StageFor("ready"); move {
				iv, err := moveIssueStageInTx(txCtx, in.UserID, next.IssueSyncID, stage)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, iv)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var delivery *Delivery
	if updated.ReviewerKind == review.ActorAgent {
		delivery = &Delivery{
			Conversation:      updated.ReviewerConversation,
			DeviceFingerprint: updated.ReviewerDeviceFingerprint,
			AgentSyncID:       updated.ReviewerAgentSyncID,
			ProjectSyncID:     updated.ProjectSyncID,
			Text: review.ReviewerPrompt(review.ReviewerPromptInput{
				ReviewSyncID: updated.SyncID,
				Title:        updated.Title,
				Description:  updated.Description,
				SourceBranch: updated.SourceBranch,
				BaseBranch:   updated.BaseBranch,
				Round:        updated.Round,
				HeadSHA:      updated.HeadSHA,
				BaseSHA:      in.BaseSHA,
			}),
		}
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Delivery: delivery}, nil
}

func (s *reviewSvc) Submit(ctx context.Context, in SubmitInput) (*MutationResult, error) {
	if len(in.Summary) > maxBodyLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var updated review.Review
	var maxVer int64
	var delivery *Delivery

	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		auxRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{
			sync_entity.KindReviewActivity, sync_entity.KindReviewThread,
			sync_entity.KindReviewComment, sync_entity.KindAgent,
		})
		if err != nil {
			return err
		}

		agentNames := map[string]string{}
		var draftRows []*sync_entity.SyncObject
		var allThreads []ThreadView
		var lastSentAt int64
		commentsByThread := map[string][]CommentView{}

		for _, r := range auxRows {
			if r == nil || r.IsDeleted() {
				continue
			}
			switch r.Kind {
			case sync_entity.KindAgent:
				var p syncwire.AgentPayload
				if json.Unmarshal([]byte(r.Payload), &p) == nil {
					agentNames[r.SyncID] = p.Name
				}
			case sync_entity.KindReviewActivity:
				var p syncwire.ReviewActivityPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID {
					continue
				}
				if p.Kind == review.ActivitySubmitted && p.Verdict == review.VerdictChanges &&
					p.Round == cur.Round && p.At > lastSentAt {
					lastSentAt = p.At
				}
			case sync_entity.KindReviewThread:
				var p syncwire.ReviewThreadPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID {
					continue
				}
				if p.Draft {
					draftRows = append(draftRows, r)
				}
				allThreads = append(allThreads, ThreadView{
					SyncID: r.SyncID, ReviewSyncID: p.ReviewSyncID, Round: p.Round,
					Path: p.Path, Side: p.Side, StartLine: p.StartLine, EndLine: p.EndLine,
					Snippet: p.Snippet, Resolved: p.Resolved, Draft: p.Draft,
					Createtime: p.Createtime, Updatetime: p.Updatetime,
				})
			case sync_entity.KindReviewComment:
				var p syncwire.ReviewCommentPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID || p.ThreadSyncID == "" {
					continue
				}
				commentsByThread[p.ThreadSyncID] = append(commentsByThread[p.ThreadSyncID], CommentView{
					SyncID: r.SyncID, ReviewSyncID: p.ReviewSyncID, ThreadSyncID: p.ThreadSyncID,
					ActorKind: p.ActorKind, ActorAgentSyncID: p.ActorAgentSyncID,
					Body: p.Body, Createtime: p.Createtime,
				})
			}
		}

		if in.FixAgentSyncID != "" {
			if _, ok := agentNames[in.FixAgentSyncID]; !ok {
				return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
			}
		}

		now := reviewNow()
		next, act, err := review.Submit(cur, consoleActor, in.Verdict, in.Summary, len(draftRows), in.FixAgentSyncID, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next

		// 逐条发布草稿对话串（只改 draft / updatetime，保留未知字段）。
		for _, dr := range draftRows {
			v, err := mergeAndWriteRow(txCtx, in.UserID, dr, map[string]any{
				"draft":      false,
				"updatetime": now,
			})
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, act), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		if next.IssueSyncID != "" {
			if stage, move := review.StageFor(in.Verdict); move {
				iv, err := moveIssueStageInTx(txCtx, in.UserID, next.IssueSyncID, stage)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, iv)
			}
		}

		if in.Verdict == review.VerdictChanges {
			delivery = buildChangesDelivery(next, in.Summary, in.FixAgentSyncID, allThreads, lastSentAt, commentsByThread, agentNames)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Delivery: delivery}, nil
}

func (s *reviewSvc) Close(ctx context.Context, userID int64, ref string) (*MutationResult, error) {
	return s.simpleTransition(ctx, userID, ref, func(cur review.Review, now int64) (review.Review, review.Activity, error) {
		return review.Close(cur, consoleActor, now)
	})
}

func (s *reviewSvc) Reopen(ctx context.Context, userID int64, ref string) (*MutationResult, error) {
	return s.simpleTransition(ctx, userID, ref, func(cur review.Review, now int64) (review.Review, review.Activity, error) {
		return review.Reopen(cur, consoleActor, now)
	})
}

func (s *reviewSvc) Merged(ctx context.Context, in MergedInput) (*MutationResult, error) {
	if !validSHA(in.HeadSHA) || !validSHA(in.MergedSHA) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var updated review.Review
	var maxVer int64
	var idempotent bool
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		// 浏览器在丢响应后重试：同一 merged_sha 视为幂等成功，不再写动态、不挪看板、不重发消息。
		if cur.Status == review.StatusMerged && cur.MergedSHA == in.MergedSHA {
			updated = cur
			maxVer = row.Version
			idempotent = true
			return nil
		}
		now := reviewNow()
		next, act, err := review.Merged(cur, consoleActor, in.HeadSHA, in.Method, in.MergedSHA, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, act), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		if next.IssueSyncID != "" {
			if stage, move := review.StageFor(review.ActivityMerged); move {
				iv, err := moveIssueStageInTx(txCtx, in.UserID, next.IssueSyncID, stage)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, iv)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var delivery *Delivery
	if !idempotent && updated.OriginConversation != "" {
		delivery = &Delivery{
			Conversation:      updated.OriginConversation,
			DeviceFingerprint: updated.OriginDeviceFingerprint,
			AgentSyncID:       updated.OriginAgentSyncID,
			ProjectSyncID:     updated.ProjectSyncID,
			Text: review.MergedMessage(review.MergedMessageInput{
				ReviewSyncID: updated.SyncID,
				Title:        updated.Title,
				SourceBranch: updated.SourceBranch,
				BaseBranch:   updated.BaseBranch,
				MergeMethod:  updated.MergeMethod,
				MergedSHA:    updated.MergedSHA,
			}),
		}
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Delivery: delivery}, nil
}

func (s *reviewSvc) Upstream(ctx context.Context, in UpstreamInput) (*MutationResult, error) {
	if len(in.Reason) > maxReasonLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	var reviewID string
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		reviewID = cur.SyncID
		if cur.Status == review.StatusMerged {
			wantState, wantErr := review.UpstreamFailed, in.Reason
			if in.OK {
				wantState, wantErr = review.UpstreamOK, ""
			}
			if cur.UpstreamState == wantState && cur.UpstreamError == wantErr {
				maxVer = row.Version
				return nil
			}
		}
		now := reviewNow()
		next, act, err := review.UpstreamResult(cur, consoleActor, in.OK, in.Reason, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, act), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: reviewID, Version: maxVer}, nil
}

func (s *reviewSvc) CreateThread(ctx context.Context, in CreateThreadInput) (*ThreadMutationResult, error) {
	if err := review.ValidateThread(in.Path, in.Side, in.StartLine, in.EndLine); err != nil {
		return nil, mapReviewError(ctx, err)
	}
	if len(in.Path) > maxPathLen || strings.ContainsRune(in.Path, 0) ||
		len(in.Snippet) > maxSnippetLen ||
		strings.TrimSpace(in.Body) == "" || len(in.Body) > maxBodyLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var threadID, commentID string
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		if !review.IsOpen(cur.Status) {
			return mapReviewError(txCtx, review.ErrNotOpen)
		}
		round := in.Round
		if round == 0 {
			round = cur.Round
		} else if round < 1 || round > cur.Round {
			return i18n.NewError(txCtx, code.InvalidParameter)
		}
		now := reviewNow()
		threadID = orgwrite.NewSyncID(now)
		commentID = orgwrite.NewSyncID(now)

		v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewThread, threadID, map[string]any{
			"review_sync_id": cur.SyncID,
			"round":          round,
			"path":           in.Path,
			"side":           in.Side,
			"start_line":     in.StartLine,
			"end_line":       in.EndLine,
			"snippet":        in.Snippet,
			"resolved":       false,
			"draft":          true,
			"createtime":     now,
			"updatetime":     now,
		}, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewComment, commentID, map[string]any{
			"review_sync_id": cur.SyncID,
			"thread_sync_id": threadID,
			"actor_kind":     review.ActorUser,
			"body":           in.Body,
			"createtime":     now,
		}, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &ThreadMutationResult{SyncID: threadID, CommentSyncID: commentID, Version: maxVer}, nil
}

func (s *reviewSvc) UpdateThread(ctx context.Context, in UpdateThreadInput) (*ThreadMutationResult, error) {
	if (in.Body == nil) == (in.Resolved == nil) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.Body != nil && (strings.TrimSpace(*in.Body) == "" || len(*in.Body) > maxBodyLen) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		if !review.IsOpen(cur.Status) {
			return mapReviewError(txCtx, review.ErrNotOpen)
		}
		thRow, th, err := lockThreadRow(txCtx, in.UserID, cur.SyncID, in.ThreadSyncID)
		if err != nil {
			return err
		}

		now := reviewNow()
		if in.Body != nil {
			if !th.Draft {
				return i18n.NewError(txCtx, code.ReviewThreadNotDraft)
			}
			// 找到该草稿对话串的首条评论并更新正文。
			commentRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewComment})
			if err != nil {
				return err
			}
			for _, cr := range commentRows {
				if cr == nil || cr.IsDeleted() {
					continue
				}
				var cp syncwire.ReviewCommentPayload
				if json.Unmarshal([]byte(cr.Payload), &cp) != nil || cp.ThreadSyncID != thRow.SyncID {
					continue
				}
				v, err := mergeAndWriteRow(txCtx, in.UserID, cr, map[string]any{"body": *in.Body})
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
				break
			}
			v, err := mergeAndWriteRow(txCtx, in.UserID, thRow, map[string]any{"updatetime": now})
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		} else {
			if th.Draft {
				return i18n.NewError(txCtx, code.ReviewThreadIsDraft)
			}
			v, err := mergeAndWriteRow(txCtx, in.UserID, thRow, map[string]any{
				"resolved":   *in.Resolved,
				"updatetime": now,
			})
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &ThreadMutationResult{SyncID: in.ThreadSyncID, Version: maxVer}, nil
}

func (s *reviewSvc) DeleteThread(ctx context.Context, in DeleteThreadInput) (*ThreadMutationResult, error) {
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		if !review.IsOpen(cur.Status) {
			return mapReviewError(txCtx, review.ErrNotOpen)
		}
		thRow, th, err := lockThreadRow(txCtx, in.UserID, cur.SyncID, in.ThreadSyncID)
		if err != nil {
			return err
		}
		if !th.Draft {
			return i18n.NewError(txCtx, code.ReviewThreadNotDraft)
		}

		// 先给该草稿对话串名下的评论落墓碑，再给对话串本身落墓碑。
		commentRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewComment})
		if err != nil {
			return err
		}
		now := reviewNow()
		for _, cr := range commentRows {
			if cr == nil || cr.IsDeleted() {
				continue
			}
			var cp syncwire.ReviewCommentPayload
			if json.Unmarshal([]byte(cr.Payload), &cp) != nil || cp.ThreadSyncID != thRow.SyncID {
				continue
			}
			v, err := tombstoneRow(txCtx, in.UserID, cr, now)
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}
		v, err := tombstoneRow(txCtx, in.UserID, thRow, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &ThreadMutationResult{SyncID: in.ThreadSyncID, Version: maxVer}, nil
}

func (s *reviewSvc) CreateComment(ctx context.Context, in CreateCommentInput) (*CommentMutationResult, error) {
	if err := review.ValidateCommentTarget(in.ThreadSyncID, in.ActivitySyncID); err != nil {
		return nil, mapReviewError(ctx, err)
	}
	if strings.TrimSpace(in.Body) == "" || len(in.Body) > maxBodyLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var commentID string
	var maxVer int64
	var delivery *Delivery

	if err := orgwrite.WithBatch(ctx, in.UserID, func(txCtx context.Context) error {
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}

		var thPayload *syncwire.ReviewThreadPayload
		if in.ThreadSyncID != "" {
			thRow, err := sync_repo.SyncObject().Find(txCtx, in.UserID, in.ThreadSyncID)
			if err != nil {
				return err
			}
			if thRow == nil || thRow.IsDeleted() || thRow.Kind != sync_entity.KindReviewThread {
				return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
			}
			var tp syncwire.ReviewThreadPayload
			if json.Unmarshal([]byte(thRow.Payload), &tp) != nil || tp.ReviewSyncID != cur.SyncID {
				return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
			}
			if tp.Draft {
				return i18n.NewError(txCtx, code.ReviewThreadIsDraft)
			}
			thPayload = &tp
		} else {
			actRow, err := sync_repo.SyncObject().Find(txCtx, in.UserID, in.ActivitySyncID)
			if err != nil {
				return err
			}
			if actRow == nil || actRow.IsDeleted() || actRow.Kind != sync_entity.KindReviewActivity {
				return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
			}
			var ap syncwire.ReviewActivityPayload
			if json.Unmarshal([]byte(actRow.Payload), &ap) != nil || ap.ReviewSyncID != cur.SyncID {
				return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
			}
		}

		now := reviewNow()
		commentID = orgwrite.NewSyncID(now)
		fields := map[string]any{
			"review_sync_id": cur.SyncID,
			"actor_kind":     review.ActorUser,
			"body":           in.Body,
			"createtime":     now,
		}
		if in.ThreadSyncID != "" {
			fields["thread_sync_id"] = in.ThreadSyncID
		} else {
			fields["activity_sync_id"] = in.ActivitySyncID
		}

		v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewComment, commentID, fields, now)
		if err != nil {
			return err
		}
		maxVer = v
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		// 已发布对话串或整体意见下的回复立即投递给来源会话。
		if cur.OriginConversation != "" {
			msgIn := review.ReplyMessageInput{
				ReviewSyncID:   cur.SyncID,
				Title:          cur.Title,
				ThreadSyncID:   in.ThreadSyncID,
				ActivitySyncID: in.ActivitySyncID,
				ActorKind:      review.ActorUser,
				Body:           in.Body,
			}
			if thPayload != nil {
				msgIn.Path = thPayload.Path
				msgIn.Side = thPayload.Side
				msgIn.StartLine = thPayload.StartLine
				msgIn.EndLine = thPayload.EndLine
			}
			delivery = &Delivery{
				Conversation:      cur.OriginConversation,
				DeviceFingerprint: cur.OriginDeviceFingerprint,
				AgentSyncID:       cur.OriginAgentSyncID,
				ProjectSyncID:     cur.ProjectSyncID,
				Text:              review.ReplyMessage(msgIn),
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &CommentMutationResult{SyncID: commentID, Version: maxVer, Delivery: delivery}, nil
}

// ── 内部辅助 ────────────────────────────────────────────────────────────────

func (s *reviewSvc) simpleTransition(
	ctx context.Context, userID int64, ref string,
	fn func(review.Review, int64) (review.Review, review.Activity, error),
) (*MutationResult, error) {
	var reviewID string
	var maxVer int64
	if err := orgwrite.WithBatch(ctx, userID, func(txCtx context.Context) error {
		row, cur, err := lockReviewRow(txCtx, userID, ref)
		if err != nil {
			return err
		}
		reviewID = cur.SyncID
		now := reviewNow()
		next, act, err := fn(cur, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		v, err := mergeAndWriteRow(txCtx, userID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		v, err = createSyncRow(txCtx, userID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, act), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, userID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: reviewID, Version: maxVer}, nil
}

func lockReviewRow(ctx context.Context, userID int64, ref string) (*sync_entity.SyncObject, review.Review, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, ref)
	if err != nil {
		return nil, review.Review{}, err
	}
	if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindReview {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	r, ok := decodeReviewRow(row)
	if !ok {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	return row, r, nil
}

func lockThreadRow(ctx context.Context, userID int64, reviewSyncID, threadSyncID string) (*sync_entity.SyncObject, syncwire.ReviewThreadPayload, error) {
	threadSyncID = strings.TrimSpace(threadSyncID)
	if threadSyncID == "" {
		return nil, syncwire.ReviewThreadPayload{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, threadSyncID)
	if err != nil {
		return nil, syncwire.ReviewThreadPayload{}, err
	}
	if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindReviewThread {
		return nil, syncwire.ReviewThreadPayload{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	var p syncwire.ReviewThreadPayload
	if err := json.Unmarshal([]byte(row.Payload), &p); err != nil || p.ReviewSyncID != reviewSyncID {
		return nil, syncwire.ReviewThreadPayload{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	return row, p, nil
}

func createSyncRow(ctx context.Context, userID int64, kind, syncID string, fields map[string]any, now int64) (int64, error) {
	payload, err := orgwrite.NewPayload(kind, fields)
	if err != nil {
		return 0, err
	}
	obj := &sync_entity.SyncObject{
		UserID:     userID,
		Kind:       kind,
		SyncID:     syncID,
		Payload:    payload,
		Createtime: now,
		Updatetime: now,
	}
	if err := orgwrite.WriteRow(ctx, userID, obj); err != nil {
		return 0, err
	}
	return obj.Version, nil
}

func mergeAndWriteRow(ctx context.Context, userID int64, row *sync_entity.SyncObject, fields map[string]any) (int64, error) {
	payload, err := orgwrite.MergeFields(row.Payload, fields)
	if err != nil {
		return 0, err
	}
	row.Payload = payload
	if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
		return 0, err
	}
	return row.Version, nil
}

func tombstoneRow(ctx context.Context, userID int64, row *sync_entity.SyncObject, now int64) (int64, error) {
	row.DeletedAt = now
	if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
		return 0, err
	}
	return row.Version, nil
}

// moveIssueStageInTx 在当前写入批次事务内通过既有 issue_svc 移动关联任务阶段。
// 若任务已在看板上被删除则忽略，不阻塞审阅流转。
func moveIssueStageInTx(ctx context.Context, userID int64, issueSyncID, stage string) (int64, error) {
	res, err := issue_svc.IssueBoard().UpdateIssue(ctx, issue_svc.IssueWriteInput{
		UserID: userID,
		SyncID: issueSyncID,
		Fields: map[string]any{"stage": stage},
	})
	if err != nil {
		var he *httputils.Error
		if errors.As(err, &he) && (he.Code == code.OrgObjectNotFound || he.Code == code.OrgObjectDeleted) {
			logger.Ctx(ctx).Info("review_svc: linked issue missing or deleted, skipping stage move",
				zap.Int64("userId", userID), zap.String("issueSyncId", issueSyncID), zap.String("stage", stage))
			return 0, nil
		}
		return 0, err
	}
	return res.Version, nil
}

func verifyAccountConversation(ctx context.Context, userID int64, convID, reqFP string) (string, error) {
	saved, err := agent_session_repo.Save().FindByIdentity(ctx, userID, convID)
	if err != nil {
		return "", err
	}
	if saved == nil {
		return "", i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	fp := reqFP
	if fp == "" {
		fp = saved.DeviceFingerprint
	} else if saved.DeviceFingerprint != "" && saved.DeviceFingerprint != fp {
		return "", i18n.NewError(ctx, code.InvalidParameter)
	}
	if fp != "" {
		dev, err := device_repo.Device().FindByFingerprint(ctx, userID, fp)
		if err != nil {
			return "", err
		}
		if dev == nil || !dev.IsActive() || (dev.Kind != device_entity.KindDesktop && dev.Kind != device_entity.KindAgentred) {
			return "", i18n.NewNotFoundError(ctx, code.DeviceNotFound)
		}
	}
	return fp, nil
}

func validateCreateInput(ctx context.Context, in CreateInput) error {
	if strings.TrimSpace(in.ProjectSyncID) == "" ||
		len(in.Title) > maxTitleLen || len(in.Description) > maxDescriptionLen ||
		len(in.HostPath) > maxPathLen ||
		!validBranch(in.SourceBranch) || !validBranch(in.BaseBranch) ||
		!validSHA(in.HeadSHA) || (in.BaseSHA != "" && !validSHA(in.BaseSHA)) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return validateCommits(ctx, in.Commits)
}

func validateCreateRefs(ctx context.Context, in CreateInput) error {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{
		sync_entity.KindProject, sync_entity.KindAgent, sync_entity.KindIssue,
	})
	if err != nil {
		return err
	}
	live := map[string]map[string]bool{
		sync_entity.KindProject: {},
		sync_entity.KindAgent:   {},
		sync_entity.KindIssue:   {},
	}
	for _, r := range rows {
		if r != nil && !r.IsDeleted() {
			if set, ok := live[r.Kind]; ok {
				set[r.SyncID] = true
			}
		}
	}
	if !live[sync_entity.KindProject][in.ProjectSyncID] {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if in.OriginAgentSyncID != "" && !live[sync_entity.KindAgent][in.OriginAgentSyncID] {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if in.ReviewerAgentSyncID != "" && !live[sync_entity.KindAgent][in.ReviewerAgentSyncID] {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if in.IssueSyncID != "" && !live[sync_entity.KindIssue][in.IssueSyncID] {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if in.HostKind == review.HostMachine && in.HostDeviceFingerprint != "" {
		dev, err := device_repo.Device().FindByFingerprint(ctx, in.UserID, in.HostDeviceFingerprint)
		if err != nil {
			return err
		}
		if dev == nil || !dev.IsActive() || (dev.Kind != device_entity.KindDesktop && dev.Kind != device_entity.KindAgentred) {
			return i18n.NewNotFoundError(ctx, code.DeviceNotFound)
		}
	}
	return nil
}

func validateCommits(ctx context.Context, commits []review.CommitInfo) error {
	if len(commits) > maxCommits {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	for _, c := range commits {
		if !validSHA(c.SHA) || len(c.Subject) > maxTitleLen {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	}
	return nil
}

func validSHA(s string) bool {
	if len(s) < minSHALen || len(s) > maxSHALen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func validBranch(s string) bool {
	if s == "" || len(s) > maxBranchLen || strings.HasPrefix(s, "-") || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func reviewFields(r review.Review) map[string]any {
	m := map[string]any{
		"project_sync_id":     r.ProjectSyncID,
		"title":               r.Title,
		"description":         r.Description,
		"source_branch":       r.SourceBranch,
		"base_branch":         r.BaseBranch,
		"origin_kind":         r.OriginKind,
		"reviewer_kind":       r.ReviewerKind,
		"host_kind":           r.HostKind,
		"status":              r.Status,
		"round":               r.Round,
		"head_sha":            r.HeadSHA,
		"human_verdict_round": r.HumanVerdictRound,
		"createtime":          r.Createtime,
		"updatetime":          r.Updatetime,
	}
	putNonEmpty(m, "origin_agent_sync_id", r.OriginAgentSyncID)
	putNonEmpty(m, "origin_conversation", r.OriginConversation)
	putNonEmpty(m, "origin_title", r.OriginTitle)
	putNonEmpty(m, "origin_device_fingerprint", r.OriginDeviceFingerprint)
	putNonEmpty(m, "reviewer_agent_sync_id", r.ReviewerAgentSyncID)
	putNonEmpty(m, "reviewer_conversation", r.ReviewerConversation)
	putNonEmpty(m, "reviewer_device_fingerprint", r.ReviewerDeviceFingerprint)
	putNonEmpty(m, "host_device_fingerprint", r.HostDeviceFingerprint)
	putNonEmpty(m, "host_path", r.HostPath)
	putNonEmpty(m, "issue_sync_id", r.IssueSyncID)
	putNonEmpty(m, "approved_head", r.ApprovedHead)
	putNonEmpty(m, "merged_sha", r.MergedSHA)
	putNonEmpty(m, "merge_method", r.MergeMethod)
	putNonEmpty(m, "upstream_state", r.UpstreamState)
	putNonEmpty(m, "upstream_error", r.UpstreamError)
	return m
}

// reviewStateFields 只包含状态流转会改动的键，确保 MergeFields 保留载荷里的未知字段。
func reviewStateFields(r review.Review) map[string]any {
	return map[string]any{
		"status":              r.Status,
		"round":               r.Round,
		"head_sha":            r.HeadSHA,
		"approved_head":       r.ApprovedHead,
		"merged_sha":          r.MergedSHA,
		"merge_method":        r.MergeMethod,
		"upstream_state":      r.UpstreamState,
		"upstream_error":      r.UpstreamError,
		"human_verdict_round": r.HumanVerdictRound,
		"updatetime":          r.Updatetime,
	}
}

func activityFields(reviewSyncID string, act review.Activity) map[string]any {
	m := map[string]any{
		"review_sync_id": reviewSyncID,
		"kind":           act.Kind,
		"actor_kind":     act.ActorKind,
		"at":             act.At,
		"round":          act.Round,
		"ok":             act.OK,
	}
	putNonEmpty(m, "actor_agent_sync_id", act.ActorAgentSyncID)
	putNonEmpty(m, "head_sha", act.HeadSHA)
	putNonEmpty(m, "base_sha", act.BaseSHA)
	if len(act.Commits) > 0 {
		m["commits"] = toCommitPayloads(act.Commits)
	}
	putNonEmpty(m, "verdict", act.Verdict)
	if act.CommentCount > 0 {
		m["comment_count"] = act.CommentCount
	}
	putNonEmpty(m, "summary", act.Summary)
	putNonEmpty(m, "fix_agent_sync_id", act.FixAgentSyncID)
	putNonEmpty(m, "merge_method", act.MergeMethod)
	putNonEmpty(m, "merged_sha", act.MergedSHA)
	putNonEmpty(m, "reason", act.Reason)
	return m
}

func putNonEmpty(m map[string]any, key, val string) {
	if val != "" {
		m[key] = val
	}
}

func buildChangesDelivery(
	r review.Review, summary, fixAgentSyncID string,
	allThreads []ThreadView, lastSentAt int64,
	commentsByThread map[string][]CommentView, agentNames map[string]string,
) *Delivery {
	sort.Slice(allThreads, func(i, j int) bool {
		if allThreads[i].Createtime != allThreads[j].Createtime {
			return allThreads[i].Createtime < allThreads[j].Createtime
		}
		return allThreads[i].SyncID < allThreads[j].SyncID
	})

	states := make([]review.ThreadState, len(allThreads))
	byID := make(map[string]ThreadView, len(allThreads))
	for i, th := range allThreads {
		states[i] = review.ThreadState{
			SyncID:     th.SyncID,
			Round:      th.Round,
			Draft:      th.Draft,
			Resolved:   th.Resolved,
			Createtime: th.Createtime,
		}
		byID[th.SyncID] = th
	}
	selectedIDs := review.SelectMessageThreads(states, r.Round, lastSentAt)

	msgThreads := make([]review.MessageThread, 0, len(selectedIDs))
	for _, tid := range selectedIDs {
		th := byID[tid]
		cs := commentsByThread[th.SyncID]
		sort.Slice(cs, func(i, j int) bool {
			if cs[i].Createtime != cs[j].Createtime {
				return cs[i].Createtime < cs[j].Createtime
			}
			return cs[i].SyncID < cs[j].SyncID
		})
		msgComments := make([]review.MessageComment, 0, len(cs))
		for _, c := range cs {
			label := ""
			if c.ActorKind == review.ActorAgent {
				label = agentNames[c.ActorAgentSyncID]
			}
			msgComments = append(msgComments, review.MessageComment{
				ActorLabel: label,
				ActorKind:  c.ActorKind,
				Body:       c.Body,
			})
		}
		msgThreads = append(msgThreads, review.MessageThread{
			SyncID:    th.SyncID,
			Path:      th.Path,
			Side:      th.Side,
			StartLine: th.StartLine,
			EndLine:   th.EndLine,
			Snippet:   th.Snippet,
			Comments:  msgComments,
		})
	}

	text := review.ChangesMessage(review.ChangesMessageInput{
		ReviewSyncID: r.SyncID,
		Title:        r.Title,
		Round:        r.Round,
		Summary:      summary,
		Threads:      msgThreads,
	})

	d := &Delivery{
		ProjectSyncID: r.ProjectSyncID,
		Text:          text,
	}
	switch {
	case fixAgentSyncID != "":
		// 显式指定修复 agent 时必开新会话（调用方仅在原会话已失效时才传 fix_agent）。
		d.AgentSyncID = fixAgentSyncID
	case r.OriginConversation != "":
		d.Conversation = r.OriginConversation
		d.DeviceFingerprint = r.OriginDeviceFingerprint
		d.AgentSyncID = r.OriginAgentSyncID
	default:
		d.AgentSyncID = r.OriginAgentSyncID
	}
	return d
}
