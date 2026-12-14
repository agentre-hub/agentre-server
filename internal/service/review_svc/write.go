package review_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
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
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/issue_svc"
)

const (
	maxTitleLen        = 500
	maxSnippetLen      = 16384
	maxPathLen         = 1024
	maxBranchLen       = 255
	maxCommits         = 500
	maxReasonLen       = 2000
	minSHALen          = 7
	maxSHALen          = 64
	maxConflictRetries = 3
)

var consoleActor = review.Actor{Kind: review.ActorUser}

// withReviewRetry 在共享写入通道上执行审阅事务；遇到并发版本冲突或死锁时重试，
// 每次重试都通过 FindForUpdate 重读最新行并重算派生字段（reviewers / status），不丢结论。
func withReviewRetry(ctx context.Context, userID int64, fn func(txCtx context.Context) error) error {
	var err error
	for attempt := 0; attempt < maxConflictRetries; attempt++ {
		err = orgwrite.WithBatch(ctx, userID, fn)
		if err == nil || !isRetryableConflict(err) {
			return err
		}
		logger.Ctx(ctx).Info("review_svc: retrying write after concurrent conflict",
			zap.Int64("userId", userID), zap.Int("attempt", attempt+1), zap.Error(err))
	}
	return err
}

// ── 写路径 ──────────────────────────────────────────────────────────────────

func (s *reviewSvc) Create(ctx context.Context, in CreateInput) (*MutationResult, error) {
	if err := validateCreateInput(ctx, in); err != nil {
		return nil, err
	}
	now := reviewNow()
	reviewID := orgwrite.NewSyncID(now)

	var created review.Review
	var createdAct review.Activity
	var maxVer int64

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		if err := validateCreateRefs(txCtx, in); err != nil {
			return err
		}
		atts, hashes, err := resolveAttachments(txCtx, in.UserID, in.Attachments)
		if err != nil {
			return err
		}

		snap, acts, err := review.Create(review.CreateInput{
			SyncID:                  reviewID,
			ProjectSyncID:           in.ProjectSyncID,
			Title:                   strings.TrimSpace(in.Title),
			SourceBranch:            in.SourceBranch,
			BaseBranch:              in.BaseBranch,
			OriginKind:              in.OriginKind,
			OriginAgentSyncID:       in.OriginAgentSyncID,
			OriginConversation:      in.OriginConversation,
			OriginTitle:             in.OriginTitle,
			OriginDeviceFingerprint: in.OriginDeviceFingerprint,
			Reviewers:               in.Reviewers,
			HostKind:                in.HostKind,
			HostDeviceFingerprint:   in.HostDeviceFingerprint,
			HostPath:                in.HostPath,
			IssueSyncID:             in.IssueSyncID,
			HeadSHA:                 in.HeadSHA,
			BaseSHA:                 in.BaseSHA,
			Commits:                 in.Commits,
			Deliverables: review.Deliverables{
				Note:         in.Note,
				Attachments:  atts,
				Checklist:    in.Checklist,
				ChecklistSet: len(in.Checklist) > 0,
			},
		}, consoleActor, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		created = snap.Review
		if len(acts) > 0 {
			createdAct = acts[0]
		}

		if err := touchAttachments(txCtx, in.UserID, hashes, now); err != nil {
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
			if stage, move := review.StageFor(review.ActivityCreated, snap.Review.HasCode()); move {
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

	var deliveries []Delivery
	for _, rev := range created.Reviewers {
		if rev.Kind != review.ActorAgent {
			continue
		}
		deliveries = append(deliveries, Delivery{
			Role:              DeliveryRoleReviewer,
			Conversation:      rev.Conversation,
			DeviceFingerprint: rev.DeviceFingerprint,
			AgentSyncID:       rev.AgentSyncID,
			ProjectSyncID:     created.ProjectSyncID,
			Text: review.ReviewerPrompt(review.ReviewerPromptInput{
				ReviewSyncID: created.SyncID,
				Title:        created.Title,
				Round:        created.Round,
				SourceBranch: created.SourceBranch,
				BaseBranch:   created.BaseBranch,
				HeadSHA:      created.HeadSHA,
				BaseSHA:      createdAct.BaseSHA,
				Note:         createdAct.Note,
				Attachments:  createdAct.Attachments,
				Checklist:    createdAct.Checklist,
			}),
		})
	}

	return &MutationResult{SyncID: reviewID, Version: maxVer, Deliveries: deliveries}, nil
}

// Patch 回写浏览器为修复 Agent 或审阅者 Agent 新开会话后的会话标识与设备指纹。
// 仅接受可核验归属当前账号的会话、设备与存活 Agent。
func (s *reviewSvc) Patch(ctx context.Context, in PatchInput) (*MutationResult, error) {
	convID := strings.TrimSpace(in.Conversation)
	if convID == "" || (in.Role != DeliveryRoleOrigin && in.Role != DeliveryRoleReviewer) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.Role == DeliveryRoleReviewer && strings.TrimSpace(in.AgentSyncID) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.OriginTitle != nil && len(*in.OriginTitle) > maxTitleLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var reviewID string
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		reviewID = row.SyncID

		fp, err := verifyAccountConversation(txCtx, in.UserID, convID, strings.TrimSpace(in.DeviceFingerprint))
		if err != nil {
			return err
		}

		fields := map[string]any{"updatetime": reviewNow()}
		if in.Role == DeliveryRoleOrigin {
			fields["origin_conversation"] = convID
			if fp != "" {
				fields["origin_device_fingerprint"] = fp
			}
			if agentID := strings.TrimSpace(in.AgentSyncID); agentID != "" {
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
		} else {
			agentID := strings.TrimSpace(in.AgentSyncID)
			found := false
			reviewers := make([]review.Reviewer, len(cur.Reviewers))
			copy(reviewers, cur.Reviewers)
			for i := range reviewers {
				if reviewers[i].Kind == review.ActorAgent && reviewers[i].AgentSyncID == agentID {
					reviewers[i].Conversation = convID
					if fp != "" {
						reviewers[i].DeviceFingerprint = fp
					}
					found = true
					break
				}
			}
			if !found {
				return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
			}
			fields["reviewers"] = toReviewerPayloads(reviewers)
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
	if in.HeadSHA != "" && !validSHA(in.HeadSHA) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.BaseSHA != "" && !validSHA(in.BaseSHA) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := validateCommits(ctx, in.Commits); err != nil {
		return nil, err
	}

	var updated review.Review
	var pushedAct review.Activity
	var maxVer int64

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		atts, hashes, err := resolveAttachments(txCtx, in.UserID, in.Attachments)
		if err != nil {
			return err
		}

		actRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewActivity})
		if err != nil {
			return err
		}
		prevState := latestRoundState(cur.SyncID, actRows)

		now := reviewNow()
		next, act, err := review.Ready(cur, prevState, consoleActor, review.ReadyInput{
			Deliverables: review.Deliverables{
				Note:              in.Note,
				Attachments:       atts,
				RemoveAttachments: in.RemoveAttachments,
				Checklist:         in.Checklist,
				ChecklistSet:      in.ChecklistSet,
			},
			HeadSHA: in.HeadSHA,
			BaseSHA: in.BaseSHA,
			Commits: in.Commits,
		}, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next
		pushedAct = act

		if err := touchAttachments(txCtx, in.UserID, hashes, now); err != nil {
			return err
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
			if stage, move := review.StageFor("ready", next.HasCode()); move {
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

	var deliveries []Delivery
	for _, rev := range updated.Reviewers {
		if rev.Kind != review.ActorAgent {
			continue
		}
		var text string
		if rev.Conversation != "" {
			text = review.NextRoundPrompt(review.NextRoundPromptInput{
				ReviewSyncID: updated.SyncID,
				Title:        updated.Title,
				Round:        updated.Round,
				Note:         pushedAct.Note,
				Attachments:  pushedAct.Attachments,
			})
		} else {
			text = review.ReviewerPrompt(review.ReviewerPromptInput{
				ReviewSyncID: updated.SyncID,
				Title:        updated.Title,
				Round:        updated.Round,
				SourceBranch: updated.SourceBranch,
				BaseBranch:   updated.BaseBranch,
				HeadSHA:      updated.HeadSHA,
				BaseSHA:      pushedAct.BaseSHA,
				Note:         pushedAct.Note,
				Attachments:  pushedAct.Attachments,
				Checklist:    pushedAct.Checklist,
			})
		}
		deliveries = append(deliveries, Delivery{
			Role:              DeliveryRoleReviewer,
			Conversation:      rev.Conversation,
			DeviceFingerprint: rev.DeviceFingerprint,
			AgentSyncID:       rev.AgentSyncID,
			ProjectSyncID:     updated.ProjectSyncID,
			Text:              text,
		})
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Deliveries: deliveries}, nil
}

func (s *reviewSvc) Submit(ctx context.Context, in SubmitInput) (*MutationResult, error) {
	var updated review.Review
	var maxVer int64
	var deliveries []Delivery

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		deliveries = nil

		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		atts, hashes, err := resolveAttachments(txCtx, in.UserID, in.Attachments)
		if err != nil {
			return err
		}

		auxRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{
			sync_entity.KindReviewActivity, sync_entity.KindReviewThread,
			sync_entity.KindReviewComment, sync_entity.KindReviewMark, sync_entity.KindAgent,
		})
		if err != nil {
			return err
		}

		agentNames := map[string]string{}
		var draftThreadRows []*sync_entity.SyncObject
		var allThreads []ThreadView
		var lastSentAt int64
		var roundChecklists []review.RoundChecklist
		var allMarks []review.Mark
		myDraftMarkRows := map[string]*sync_entity.SyncObject{}
		var myDraftEntries []draftMarkEntry
		myPublishedMarkByItem := map[string]*sync_entity.SyncObject{}
		commentsByThread := map[string][]rawComment{}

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
				if p.Kind == review.ActivityCreated || p.Kind == review.ActivityPushed {
					roundChecklists = append(roundChecklists, review.RoundChecklist{
						Round: p.Round,
						Items: fromChecklistPayloads(p.Checklist),
					})
				}
			case sync_entity.KindReviewThread:
				var p syncwire.ReviewThreadPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID {
					continue
				}
				if p.Draft {
					draftThreadRows = append(draftThreadRows, r)
				}
				allThreads = append(allThreads, ThreadView{
					SyncID: r.SyncID, ReviewSyncID: p.ReviewSyncID, Round: p.Round,
					Anchor: p.Anchor, Path: p.Path, AttachmentSHA256: p.AttachmentSHA256,
					Side: p.Side, StartLine: p.StartLine, EndLine: p.EndLine,
					X: p.X, Y: p.Y, ItemID: p.ItemID, Snippet: p.Snippet,
					Resolved: p.Resolved, Draft: p.Draft,
					Createtime: p.Createtime, Updatetime: p.Updatetime,
				})
			case sync_entity.KindReviewComment:
				var p syncwire.ReviewCommentPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID || p.ThreadSyncID == "" {
					continue
				}
				commentsByThread[p.ThreadSyncID] = append(commentsByThread[p.ThreadSyncID], rawComment{
					SyncID: r.SyncID, ReviewSyncID: p.ReviewSyncID, ThreadSyncID: p.ThreadSyncID,
					ActorKind: p.ActorKind, ActorAgentSyncID: p.ActorAgentSyncID,
					Body: p.Body, Attachments: fromAttachmentPayloads(p.Attachments),
					Createtime: p.Createtime,
				})
			case sync_entity.KindReviewMark:
				var p syncwire.ReviewMarkPayload
				if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != cur.SyncID {
					continue
				}
				if p.ActorKind == review.ActorUser && p.Draft {
					myDraftMarkRows[r.SyncID] = r
					myDraftEntries = append(myDraftEntries, draftMarkEntry{
						SyncID: r.SyncID,
						Round:  p.Round,
						ItemID: p.ItemID,
						Mark:   p.Mark,
					})
					continue
				}
				allMarks = append(allMarks, review.Mark{
					Round: p.Round, ItemID: p.ItemID,
					ActorKind: p.ActorKind, ActorAgentSyncID: p.ActorAgentSyncID,
					Mark: p.Mark, Draft: p.Draft,
				})
				if p.Round == cur.Round && p.ActorKind == review.ActorUser {
					myPublishedMarkByItem[p.ItemID] = r
				}
			}
		}

		if in.FixAgentSyncID != "" {
			if _, ok := agentNames[in.FixAgentSyncID]; !ok {
				return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
			}
		}

		draftDecisions := resolveDraftMarks(roundChecklists, cur.Round, myDraftEntries)
		draftActionByID := make(map[string]draftMarkAction, len(draftDecisions))
		for _, d := range draftDecisions {
			draftActionByID[d.SyncID] = d.Action
		}
		for _, entry := range myDraftEntries {
			act := draftActionByID[entry.SyncID]
			if act == draftMarkPublish || act == draftMarkCarry {
				allMarks = append(allMarks, review.Mark{
					Round:     cur.Round,
					ItemID:    entry.ItemID,
					ActorKind: review.ActorUser,
					Mark:      entry.Mark,
					Draft:     true,
				})
			}
		}

		checklistView := review.ChecklistView(roundChecklists, allMarks, consoleActor)
		marksChanges := 0
		itemTitles := map[string]string{}
		var msgChecklist []review.MessageChecklistItem
		for _, cv := range checklistView {
			itemTitles[cv.Item.ID] = cv.Item.Title
			if cv.Change == review.ChangeRemoved {
				continue
			}
			if cv.EffectiveMark == review.MarkChanges {
				marksChanges++
			}
			if cv.EffectiveMark != review.MarkNone {
				msgChecklist = append(msgChecklist, review.MessageChecklistItem{
					ID:    cv.Item.ID,
					Title: cv.Item.Title,
					Mark:  cv.EffectiveMark,
				})
			}
		}

		draftThreadIDs := make([]string, 0, len(draftThreadRows))
		for _, dr := range draftThreadRows {
			draftThreadIDs = append(draftThreadIDs, dr.SyncID)
		}

		now := reviewNow()
		next, submitAct, err := review.Submit(cur, consoleActor, review.SubmitInput{
			Verdict:      in.Verdict,
			Summary:      in.Summary,
			Attachments:  atts,
			Drafts:       len(draftThreadRows),
			Threads:      draftThreadIDs,
			MarksChanges: marksChanges,
			ViewedRound:  in.ViewedRound,
			FixAgent:     in.FixAgentSyncID,
		}, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}

		// 处理整体意见中 @ 的 agent：非修改人自动成为审阅者并记 requested 动态。
		// 指定了 fix_agent 时，修复人以 fix_agent 为准，否则沿用来源 agent。
		fixerAgentID := strings.TrimSpace(in.FixAgentSyncID)
		if fixerAgentID == "" {
			fixerAgentID = next.OriginAgentSyncID
		}
		var mentionAgents []string
		var requestActs []review.Activity
		for _, agID := range dedupNonEmpty(in.ToAgents) {
			if _, ok := agentNames[agID]; !ok {
				return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
			}
			if agID == fixerAgentID {
				continue
			}
			var reqAct review.Activity
			next, reqAct, err = review.AddReviewer(next, consoleActor, review.Reviewer{
				Kind:        review.ActorAgent,
				AgentSyncID: agID,
			}, now)
			if err != nil {
				return mapReviewError(txCtx, err)
			}
			requestActs = append(requestActs, reqAct)
			mentionAgents = append(mentionAgents, agID)
		}
		updated = next

		if err := touchAttachments(txCtx, in.UserID, hashes, now); err != nil {
			return err
		}

		// 逐条发布草稿对话串（只改 draft / updatetime，保留未知字段）。
		for _, dr := range draftThreadRows {
			v, err := mergeAndWriteRow(txCtx, in.UserID, dr, map[string]any{
				"draft":      false,
				"updatetime": now,
			})
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}

		// 同一事务内发布本人本轮及可沿用的旧轮草稿清单标记（每组至多一条已发布），失效的旧草稿墓碑清理。
		for _, d := range draftDecisions {
			dm := myDraftMarkRows[d.SyncID]
			if dm == nil {
				continue
			}
			if d.Action == draftMarkTombstone {
				v, err := tombstoneRow(txCtx, in.UserID, dm, now)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
				continue
			}
			var mp syncwire.ReviewMarkPayload
			if json.Unmarshal([]byte(dm.Payload), &mp) != nil {
				continue
			}
			pubRow := myPublishedMarkByItem[mp.ItemID]
			if mp.Mark == review.MarkNone {
				v, err := tombstoneRow(txCtx, in.UserID, dm, now)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
				if pubRow != nil {
					v, err := tombstoneRow(txCtx, in.UserID, pubRow, now)
					if err != nil {
						return err
					}
					maxVer = max(maxVer, v)
				}
				continue
			}
			if pubRow != nil {
				v, err := mergeAndWriteRow(txCtx, in.UserID, pubRow, map[string]any{
					"mark":       mp.Mark,
					"updatetime": now,
				})
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
				v, err = tombstoneRow(txCtx, in.UserID, dm, now)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
			} else {
				v, err := mergeAndWriteRow(txCtx, in.UserID, dm, map[string]any{
					"round":      cur.Round,
					"draft":      false,
					"updatetime": now,
				})
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
			}
		}

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, submitAct), now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		for _, ra := range requestActs {
			v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, ra), now)
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
		}

		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		if next.IssueSyncID != "" {
			if stage, move := review.StageFor(in.Verdict, next.HasCode()); move {
				iv, err := moveIssueStageInTx(txCtx, in.UserID, next.IssueSyncID, stage)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, iv)
			}
		}

		if in.Verdict == review.VerdictChanges {
			deliveries = append(deliveries, buildChangesDelivery(
				next, in.Summary, atts, in.FixAgentSyncID, allThreads, lastSentAt,
				commentsByThread, agentNames, itemTitles, msgChecklist,
			))
		} else if in.Verdict == review.VerdictApprove && !next.HasCode() && next.OriginConversation != "" {
			deliveries = append(deliveries, Delivery{
				Role:              DeliveryRoleOrigin,
				Conversation:      next.OriginConversation,
				DeviceFingerprint: next.OriginDeviceFingerprint,
				AgentSyncID:       next.OriginAgentSyncID,
				ProjectSyncID:     next.ProjectSyncID,
				Text: review.ApprovedMessage(review.ApprovedMessageInput{
					ReviewSyncID: next.SyncID,
					Title:        next.Title,
					Round:        next.Round,
					Summary:      in.Summary,
				}),
			})
		}

		for _, agID := range mentionAgents {
			rev := findAgentReviewer(next.Reviewers, agID)
			deliveries = append(deliveries, Delivery{
				Role:              DeliveryRoleReviewer,
				Conversation:      rev.Conversation,
				DeviceFingerprint: rev.DeviceFingerprint,
				AgentSyncID:       agID,
				ProjectSyncID:     next.ProjectSyncID,
				Text: review.MentionPrompt(review.MentionPromptInput{
					ReviewSyncID: next.SyncID,
					Title:        next.Title,
					Round:        next.Round,
					ActorKind:    review.ActorUser,
					Body:         in.Summary,
					Attachments:  atts,
				}),
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Deliveries: deliveries}, nil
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
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		idempotent = false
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
			if stage, move := review.StageFor(review.ActivityMerged, next.HasCode()); move {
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

	var deliveries []Delivery
	if !idempotent && updated.OriginConversation != "" {
		deliveries = append(deliveries, Delivery{
			Role:              DeliveryRoleOrigin,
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
		})
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Deliveries: deliveries}, nil
}

func (s *reviewSvc) Upstream(ctx context.Context, in UpstreamInput) (*MutationResult, error) {
	if len(in.Reason) > maxReasonLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	var reviewID string
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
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
	if err := review.ValidateThread(review.ThreadInput{
		Anchor:    in.Anchor,
		Path:      in.Path,
		Side:      in.Side,
		StartLine: in.StartLine,
		EndLine:   in.EndLine,
		X:         in.X,
		Y:         in.Y,
		ItemID:    in.ItemID,
	}); err != nil {
		return nil, mapReviewError(ctx, err)
	}
	if len(in.Path) > maxPathLen || strings.ContainsRune(in.Path, 0) || len(in.Snippet) > maxSnippetLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var threadID, commentID string
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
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

		atts, hashes, err := resolveAttachments(txCtx, in.UserID, in.Attachments)
		if err != nil {
			return err
		}
		if err := review.ValidateComment(in.Body, atts); err != nil {
			return mapReviewError(txCtx, err)
		}

		now := reviewNow()
		if err := touchAttachments(txCtx, in.UserID, hashes, now); err != nil {
			return err
		}

		threadID = orgwrite.NewSyncID(now)
		commentID = orgwrite.NewSyncID(now)

		thFields := map[string]any{
			"review_sync_id": cur.SyncID,
			"round":          round,
			"anchor":         in.Anchor,
			"resolved":       false,
			"draft":          true,
			"createtime":     now,
			"updatetime":     now,
		}
		if in.Path != "" {
			thFields["path"] = in.Path
		}
		if in.AttachmentSHA256 != "" {
			thFields["attachment_sha256"] = strings.ToLower(in.AttachmentSHA256)
		}
		if in.Side != "" {
			thFields["side"] = in.Side
		}
		if in.StartLine > 0 {
			thFields["start_line"] = in.StartLine
		}
		if in.EndLine > 0 {
			thFields["end_line"] = in.EndLine
		}
		if in.Anchor == review.AnchorImage {
			thFields["x"] = in.X
			thFields["y"] = in.Y
		}
		if in.ItemID != "" {
			thFields["item_id"] = in.ItemID
		}
		if in.Snippet != "" {
			thFields["snippet"] = in.Snippet
		}

		v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewThread, threadID, thFields, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		cmFields := map[string]any{
			"review_sync_id": cur.SyncID,
			"thread_sync_id": threadID,
			"actor_kind":     review.ActorUser,
			"body":           in.Body,
			"createtime":     now,
		}
		if len(atts) > 0 {
			cmFields["attachments"] = toAttachmentPayloads(atts)
		}
		v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewComment, commentID, cmFields, now)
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
	editDraft := in.Body != nil || in.Attachments != nil
	if editDraft == (in.Resolved != nil) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		// 仅编辑草稿需要审阅未结束；已合并或已关闭审阅上仍可解决/重开已发布对话串。
		if editDraft && !review.IsOpen(cur.Status) {
			return mapReviewError(txCtx, review.ErrNotOpen)
		}
		thRow, th, err := lockThreadRow(txCtx, in.UserID, cur.SyncID, in.ThreadSyncID)
		if err != nil {
			return err
		}

		now := reviewNow()
		if editDraft {
			if !th.Draft {
				return i18n.NewError(txCtx, code.ReviewThreadNotDraft)
			}
			commentRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewComment})
			if err != nil {
				return err
			}
			var firstRow *sync_entity.SyncObject
			var firstPayload syncwire.ReviewCommentPayload
			for _, cr := range commentRows {
				if cr == nil || cr.IsDeleted() {
					continue
				}
				var cp syncwire.ReviewCommentPayload
				if json.Unmarshal([]byte(cr.Payload), &cp) != nil || cp.ThreadSyncID != thRow.SyncID {
					continue
				}
				if firstRow == nil || cp.Createtime < firstPayload.Createtime ||
					(cp.Createtime == firstPayload.Createtime && cr.SyncID < firstRow.SyncID) {
					firstRow = cr
					firstPayload = cp
				}
			}
			if firstRow != nil {
				nextBody := firstPayload.Body
				if in.Body != nil {
					nextBody = *in.Body
				}
				nextAtts := fromAttachmentPayloads(firstPayload.Attachments)
				var touchHashes []string
				if in.Attachments != nil {
					nextAtts, touchHashes, err = resolveAttachments(txCtx, in.UserID, *in.Attachments)
					if err != nil {
						return err
					}
				}
				if err := review.ValidateComment(nextBody, nextAtts); err != nil {
					return mapReviewError(txCtx, err)
				}
				if err := touchAttachments(txCtx, in.UserID, touchHashes, now); err != nil {
					return err
				}
				patch := map[string]any{}
				if in.Body != nil {
					patch["body"] = nextBody
				}
				if in.Attachments != nil {
					patch["attachments"] = toAttachmentPayloads(nextAtts)
				}
				v, err := mergeAndWriteRow(txCtx, in.UserID, firstRow, patch)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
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
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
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
	var commentID string
	var maxVer int64
	var deliveries []Delivery

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		deliveries = nil

		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		atts, hashes, err := resolveAttachments(txCtx, in.UserID, in.Attachments)
		if err != nil {
			return err
		}
		if err := review.ValidateComment(in.Body, atts); err != nil {
			return mapReviewError(txCtx, err)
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
		}

		toAgents := dedupNonEmpty(in.ToAgents)
		var requestActs []review.Activity
		next := cur
		now := reviewNow()

		if len(toAgents) > 0 {
			agentRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindAgent})
			if err != nil {
				return err
			}
			liveAgents := map[string]bool{}
			for _, ar := range agentRows {
				if ar != nil && !ar.IsDeleted() {
					liveAgents[ar.SyncID] = true
				}
			}
			for _, agID := range toAgents {
				if !liveAgents[agID] {
					return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
				}
				if agID != cur.OriginAgentSyncID {
					var reqAct review.Activity
					next, reqAct, err = review.AddReviewer(next, consoleActor, review.Reviewer{
						Kind:        review.ActorAgent,
						AgentSyncID: agID,
					}, now)
					if err != nil {
						return mapReviewError(txCtx, err)
					}
					requestActs = append(requestActs, reqAct)
				}
			}
		}

		if err := touchAttachments(txCtx, in.UserID, hashes, now); err != nil {
			return err
		}

		commentID = orgwrite.NewSyncID(now)
		fields := map[string]any{
			"review_sync_id": cur.SyncID,
			"actor_kind":     review.ActorUser,
			"body":           in.Body,
			"createtime":     now,
		}
		if in.ThreadSyncID != "" {
			fields["thread_sync_id"] = in.ThreadSyncID
		}
		if len(atts) > 0 {
			fields["attachments"] = toAttachmentPayloads(atts)
		}
		if len(toAgents) > 0 {
			fields["to_agent_sync_ids"] = toAgents
		}

		v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewComment, commentID, fields, now)
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)

		if len(requestActs) > 0 {
			v, err = mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
			if err != nil {
				return err
			}
			maxVer = max(maxVer, v)
			for _, ra := range requestActs {
				v, err = createSyncRow(txCtx, in.UserID, sync_entity.KindReviewActivity, orgwrite.NewSyncID(now), activityFields(next.SyncID, ra), now)
				if err != nil {
					return err
				}
				maxVer = max(maxVer, v)
			}
		}

		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		var checklistItemTitle string
		if thPayload != nil && thPayload.Anchor == review.AnchorChecklist && thPayload.ItemID != "" {
			actRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewActivity})
			if err != nil {
				return err
			}
			latest := latestRoundActivity(cur.SyncID, actRows)
			for _, it := range latest.Checklist {
				if it.ID == thPayload.ItemID {
					checklistItemTitle = it.Title
					break
				}
			}
		}

		// 投递规则：未 @ 时发给来源会话；有 @ 时仅发给被 @ 的 agent（非交付人用 MentionPrompt）。
		buildCommentMsg := func() string {
			msgIn := review.CommentMessageInput{
				ReviewSyncID: cur.SyncID,
				Title:        cur.Title,
				ThreadSyncID: in.ThreadSyncID,
				ActorKind:    review.ActorUser,
				Body:         in.Body,
				Attachments:  atts,
			}
			if thPayload != nil {
				msgIn.Anchor = thPayload.Anchor
				msgIn.Path = thPayload.Path
				msgIn.Side = thPayload.Side
				msgIn.StartLine = thPayload.StartLine
				msgIn.EndLine = thPayload.EndLine
				msgIn.X = thPayload.X
				msgIn.Y = thPayload.Y
				msgIn.ItemID = thPayload.ItemID
				msgIn.ItemTitle = checklistItemTitle
			}
			return review.CommentMessage(msgIn)
		}

		if len(toAgents) == 0 {
			if cur.OriginConversation != "" {
				deliveries = append(deliveries, Delivery{
					Role:              DeliveryRoleOrigin,
					Conversation:      cur.OriginConversation,
					DeviceFingerprint: cur.OriginDeviceFingerprint,
					AgentSyncID:       cur.OriginAgentSyncID,
					ProjectSyncID:     cur.ProjectSyncID,
					Text:              buildCommentMsg(),
					CommentID:         commentID,
				})
			}
		} else {
			for _, agID := range toAgents {
				if cur.OriginAgentSyncID != "" && agID == cur.OriginAgentSyncID {
					deliveries = append(deliveries, Delivery{
						Role:              DeliveryRoleOrigin,
						Conversation:      cur.OriginConversation,
						DeviceFingerprint: cur.OriginDeviceFingerprint,
						AgentSyncID:       agID,
						ProjectSyncID:     cur.ProjectSyncID,
						Text:              buildCommentMsg(),
						CommentID:         commentID,
					})
					continue
				}
				rev := findAgentReviewer(next.Reviewers, agID)
				mpIn := review.MentionPromptInput{
					ReviewSyncID: next.SyncID,
					Title:        next.Title,
					Round:        next.Round,
					ThreadSyncID: in.ThreadSyncID,
					ActorKind:    review.ActorUser,
					Body:         in.Body,
					Attachments:  atts,
				}
				if thPayload != nil {
					mpIn.Anchor = thPayload.Anchor
					mpIn.Path = thPayload.Path
					mpIn.Side = thPayload.Side
					mpIn.StartLine = thPayload.StartLine
					mpIn.EndLine = thPayload.EndLine
					mpIn.X = thPayload.X
					mpIn.Y = thPayload.Y
					mpIn.ItemID = thPayload.ItemID
					mpIn.ItemTitle = checklistItemTitle
				}
				deliveries = append(deliveries, Delivery{
					Role:              DeliveryRoleReviewer,
					Conversation:      rev.Conversation,
					DeviceFingerprint: rev.DeviceFingerprint,
					AgentSyncID:       agID,
					ProjectSyncID:     next.ProjectSyncID,
					Text:              review.MentionPrompt(mpIn),
					CommentID:         commentID,
				})
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &CommentMutationResult{SyncID: commentID, Version: maxVer, Deliveries: deliveries}, nil
}

// UpdateComment 记录浏览器投递评论后得到的 delivered_conversation 与 delivered_queue_id。
func (s *reviewSvc) UpdateComment(ctx context.Context, in UpdateCommentInput) (*CommentMutationResult, error) {
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		cmRow, err := sync_repo.SyncObject().FindForUpdate(txCtx, in.UserID, in.CommentSyncID)
		if err != nil {
			return err
		}
		if cmRow == nil || cmRow.IsDeleted() || cmRow.Kind != sync_entity.KindReviewComment {
			return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
		}
		var cp syncwire.ReviewCommentPayload
		if json.Unmarshal([]byte(cmRow.Payload), &cp) != nil || cp.ReviewSyncID != cur.SyncID {
			return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
		}

		v, err := mergeAndWriteRow(txCtx, in.UserID, cmRow, map[string]any{
			"delivered_conversation": strings.TrimSpace(in.DeliveredConversation),
			"delivered_queue_id":     strings.TrimSpace(in.DeliveredQueueID),
		})
		if err != nil {
			return err
		}
		maxVer = v
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &CommentMutationResult{SyncID: in.CommentSyncID, Version: maxVer}, nil
}

// DeleteComment 撤回用户本人发出的评论。
// 拒绝撤回他人评论、已随提交发布的对话串首条评论，或对话串中已有后续回复的评论。
func (s *reviewSvc) DeleteComment(ctx context.Context, in DeleteCommentInput) (*CommentMutationResult, error) {
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		cmRow, err := sync_repo.SyncObject().FindForUpdate(txCtx, in.UserID, in.CommentSyncID)
		if err != nil {
			return err
		}
		if cmRow == nil || cmRow.IsDeleted() || cmRow.Kind != sync_entity.KindReviewComment {
			return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
		}
		var cp syncwire.ReviewCommentPayload
		if json.Unmarshal([]byte(cmRow.Payload), &cp) != nil || cp.ReviewSyncID != cur.SyncID {
			return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
		}
		if cp.ActorKind != review.ActorUser {
			return i18n.NewError(txCtx, code.ReviewCommentCannotWithdraw)
		}

		if cp.ThreadSyncID != "" {
			commentRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewComment})
			if err != nil {
				return err
			}
			type cmEntry struct {
				syncID     string
				createtime int64
			}
			var threadComments []cmEntry
			for _, cr := range commentRows {
				if cr == nil || cr.IsDeleted() {
					continue
				}
				var p syncwire.ReviewCommentPayload
				if json.Unmarshal([]byte(cr.Payload), &p) != nil || p.ThreadSyncID != cp.ThreadSyncID {
					continue
				}
				threadComments = append(threadComments, cmEntry{syncID: cr.SyncID, createtime: p.Createtime})
			}
			sort.Slice(threadComments, func(i, j int) bool {
				if threadComments[i].createtime != threadComments[j].createtime {
					return threadComments[i].createtime < threadComments[j].createtime
				}
				return threadComments[i].syncID < threadComments[j].syncID
			})
			if len(threadComments) > 0 {
				// 无论对话串是否草稿，都不允许撤回首条评论（草稿应走 DELETE /threads/:tid 整串删除）。
				if threadComments[0].syncID == cmRow.SyncID {
					return i18n.NewError(txCtx, code.ReviewCommentCannotWithdraw)
				}
				if threadComments[len(threadComments)-1].syncID != cmRow.SyncID {
					return i18n.NewError(txCtx, code.ReviewCommentCannotWithdraw)
				}
			}
		}

		v, err := tombstoneRow(txCtx, in.UserID, cmRow, reviewNow())
		if err != nil {
			return err
		}
		maxVer = v
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &CommentMutationResult{SyncID: in.CommentSyncID, Version: maxVer}, nil
}

// SetMark 设置或清除当前用户在本轮某条完成清单项上的草稿标记（"" 表示显式清除）。
func (s *reviewSvc) SetMark(ctx context.Context, in SetMarkInput) (*MutationResult, error) {
	if in.Mark != review.MarkNone && in.Mark != review.MarkApproved && in.Mark != review.MarkChanges {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	itemID := strings.TrimSpace(in.ItemID)
	if itemID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var markSyncID string
	var maxVer int64
	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		_, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		if !review.IsOpen(cur.Status) {
			return mapReviewError(txCtx, review.ErrNotOpen)
		}

		rows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{
			sync_entity.KindReviewActivity, sync_entity.KindReviewMark,
		})
		if err != nil {
			return err
		}
		latest := latestRoundState(cur.SyncID, rows)
		itemExists := false
		for _, it := range latest.Checklist {
			if it.ID == itemID {
				itemExists = true
				break
			}
		}
		if !itemExists {
			return i18n.NewNotFoundError(txCtx, code.ReviewNotFound)
		}

		var existingDraft *sync_entity.SyncObject
		for _, r := range rows {
			if r == nil || r.IsDeleted() || r.Kind != sync_entity.KindReviewMark {
				continue
			}
			var mp syncwire.ReviewMarkPayload
			if json.Unmarshal([]byte(r.Payload), &mp) != nil {
				continue
			}
			if mp.ReviewSyncID == cur.SyncID && mp.Round == cur.Round &&
				mp.ItemID == itemID && mp.ActorKind == review.ActorUser && mp.Draft {
				existingDraft = r
				break
			}
		}

		now := reviewNow()
		if existingDraft != nil {
			markSyncID = existingDraft.SyncID
			v, err := mergeAndWriteRow(txCtx, in.UserID, existingDraft, map[string]any{
				"mark":       in.Mark,
				"updatetime": now,
			})
			if err != nil {
				return err
			}
			maxVer = v
		} else {
			markSyncID = orgwrite.NewSyncID(now)
			v, err := createSyncRow(txCtx, in.UserID, sync_entity.KindReviewMark, markSyncID, map[string]any{
				"review_sync_id": cur.SyncID,
				"round":          cur.Round,
				"item_id":        itemID,
				"actor_kind":     review.ActorUser,
				"mark":           in.Mark,
				"draft":          true,
				"createtime":     now,
				"updatetime":     now,
			}, now)
			if err != nil {
				return err
			}
			maxVer = v
		}
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: markSyncID, Version: maxVer}, nil
}

// AddReviewer 添加一位 agent 审阅者并返回派发/续审投递消息。
func (s *reviewSvc) AddReviewer(ctx context.Context, in ReviewerActionInput) (*MutationResult, error) {
	agentID := strings.TrimSpace(in.AgentSyncID)
	if agentID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var updated review.Review
	var maxVer int64
	var deliveries []Delivery

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		deliveries = nil

		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		agentRow, err := sync_repo.SyncObject().Find(txCtx, in.UserID, agentID)
		if err != nil {
			return err
		}
		if agentRow == nil || agentRow.IsDeleted() || agentRow.Kind != sync_entity.KindAgent {
			return i18n.NewNotFoundError(txCtx, code.OrgObjectNotFound)
		}

		now := reviewNow()
		next, act, err := review.AddReviewer(cur, consoleActor, review.Reviewer{
			Kind:        review.ActorAgent,
			AgentSyncID: agentID,
		}, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next

		actRows, err := sync_repo.SyncObject().ListByKinds(txCtx, in.UserID, []string{sync_entity.KindReviewActivity})
		if err != nil {
			return err
		}
		latestAct := latestRoundActivity(cur.SyncID, actRows)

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

		rev := findAgentReviewer(next.Reviewers, agentID)
		var text string
		if rev.Conversation != "" {
			text = review.NextRoundPrompt(review.NextRoundPromptInput{
				ReviewSyncID: next.SyncID,
				Title:        next.Title,
				Round:        next.Round,
				Note:         latestAct.Note,
				Attachments:  latestAct.Attachments,
			})
		} else {
			text = review.ReviewerPrompt(review.ReviewerPromptInput{
				ReviewSyncID: next.SyncID,
				Title:        next.Title,
				Round:        next.Round,
				SourceBranch: next.SourceBranch,
				BaseBranch:   next.BaseBranch,
				HeadSHA:      next.HeadSHA,
				BaseSHA:      latestAct.BaseSHA,
				Note:         latestAct.Note,
				Attachments:  latestAct.Attachments,
				Checklist:    latestAct.Checklist,
			})
		}
		deliveries = append(deliveries, Delivery{
			Role:              DeliveryRoleReviewer,
			Conversation:      rev.Conversation,
			DeviceFingerprint: rev.DeviceFingerprint,
			AgentSyncID:       agentID,
			ProjectSyncID:     next.ProjectSyncID,
			Text:              text,
		})
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Deliveries: deliveries}, nil
}

// RemoveReviewer 移开一位尚未在本轮给结论的审阅者。
// 若移开后状态从待审变为已通过，执行与提交「通过」相同的后续动作（无代码时挪看板阶段 + ApprovedMessage）。
func (s *reviewSvc) RemoveReviewer(ctx context.Context, in ReviewerActionInput) (*MutationResult, error) {
	agentID := strings.TrimSpace(in.AgentSyncID)
	if agentID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	target := review.Actor{Kind: review.ActorAgent, AgentSyncID: agentID}
	if agentID == review.ActorUser {
		target = review.Actor{Kind: review.ActorUser}
	}

	var updated review.Review
	var maxVer int64
	var deliveries []Delivery

	if err := withReviewRetry(ctx, in.UserID, func(txCtx context.Context) error {
		maxVer = 0
		deliveries = nil

		row, cur, err := lockReviewRow(txCtx, in.UserID, in.ReviewRef)
		if err != nil {
			return err
		}
		now := reviewNow()
		next, err := review.RemoveReviewer(cur, consoleActor, target, now)
		if err != nil {
			return mapReviewError(txCtx, err)
		}
		updated = next

		v, err := mergeAndWriteRow(txCtx, in.UserID, row, reviewStateFields(next))
		if err != nil {
			return err
		}
		maxVer = max(maxVer, v)
		orgwrite.Broadcast(txCtx, in.UserID, maxVer)

		// 移开审阅者引起 pending → approved 时，与提交通过的后续动作保持一致。
		if cur.Status != review.StatusApproved && next.Status == review.StatusApproved {
			if next.IssueSyncID != "" {
				if stage, move := review.StageFor(review.VerdictApprove, next.HasCode()); move {
					iv, err := moveIssueStageInTx(txCtx, in.UserID, next.IssueSyncID, stage)
					if err != nil {
						return err
					}
					maxVer = max(maxVer, iv)
				}
			}
			if !next.HasCode() && next.OriginConversation != "" {
				deliveries = append(deliveries, Delivery{
					Role:              DeliveryRoleOrigin,
					Conversation:      next.OriginConversation,
					DeviceFingerprint: next.OriginDeviceFingerprint,
					AgentSyncID:       next.OriginAgentSyncID,
					ProjectSyncID:     next.ProjectSyncID,
					Text: review.ApprovedMessage(review.ApprovedMessageInput{
						ReviewSyncID: next.SyncID,
						Title:        next.Title,
						Round:        next.Round,
					}),
				})
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return &MutationResult{SyncID: updated.SyncID, Version: maxVer, Deliveries: deliveries}, nil
}

// Arrange 为控制台「整理成审阅」按钮生成发给会话的提示词，校验会话归属当前账号。
func (s *reviewSvc) Arrange(ctx context.Context, in ArrangeInput) (string, error) {
	convID := strings.TrimSpace(in.Conversation)
	if convID == "" {
		return "", i18n.NewError(ctx, code.InvalidParameter)
	}
	saved, err := agent_session_repo.Save().FindByIdentity(ctx, in.UserID, convID)
	if err != nil {
		return "", err
	}
	if saved == nil {
		return "", i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	return review.ArrangePrompt(review.ArrangePromptInput{HasCode: in.HasCode}), nil
}

// Resume 为停下的修复或审阅 agent 生成「让它继续」投递消息。
func (s *reviewSvc) Resume(ctx context.Context, in ResumeInput) (*MutationResult, error) {
	agentID := strings.TrimSpace(in.AgentSyncID)
	if agentID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	rows, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{sync_entity.KindReview})
	if err != nil {
		return nil, err
	}
	var ids []string
	byID := map[string]*sync_entity.SyncObject{}
	for _, r := range rows {
		if r == nil || r.IsDeleted() {
			continue
		}
		ids = append(ids, r.SyncID)
		byID[r.SyncID] = r
	}
	matchedID, err := review.MatchID(ids, in.ReviewRef)
	if err != nil {
		return nil, mapReviewError(ctx, err)
	}
	row := byID[matchedID]
	cur, ok := decodeReviewRow(row)
	if !ok {
		return nil, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	if !review.IsOpen(cur.Status) {
		return nil, mapReviewError(ctx, review.ErrNotOpen)
	}

	// 1. 处于「需修改」且匹配修改人：续跑修复会话。
	if cur.Status == review.StatusChanges && cur.OriginAgentSyncID == agentID {
		return &MutationResult{
			SyncID:  cur.SyncID,
			Version: row.Version,
			Deliveries: []Delivery{{
				Role:              DeliveryRoleOrigin,
				Conversation:      cur.OriginConversation,
				DeviceFingerprint: cur.OriginDeviceFingerprint,
				AgentSyncID:       cur.OriginAgentSyncID,
				ProjectSyncID:     cur.ProjectSyncID,
				Text: review.ResumePrompt(review.ResumePromptInput{
					ReviewSyncID: cur.SyncID,
					Title:        cur.Title,
					Round:        cur.Round,
					Role:         review.RoleFix,
				}),
			}},
		}, nil
	}

	// 2. 匹配某位尚未在本轮给出结论的审阅 agent：续跑审阅会话。
	for _, rev := range cur.Reviewers {
		if rev.Kind == review.ActorAgent && rev.AgentSyncID == agentID {
			if rev.VerdictRound == cur.Round && rev.Verdict != review.VerdictNone {
				return nil, mapReviewError(ctx, review.ErrWrongStatus)
			}
			return &MutationResult{
				SyncID:  cur.SyncID,
				Version: row.Version,
				Deliveries: []Delivery{{
					Role:              DeliveryRoleReviewer,
					Conversation:      rev.Conversation,
					DeviceFingerprint: rev.DeviceFingerprint,
					AgentSyncID:       rev.AgentSyncID,
					ProjectSyncID:     cur.ProjectSyncID,
					Text: review.ResumePrompt(review.ResumePromptInput{
						ReviewSyncID: cur.SyncID,
						Title:        cur.Title,
						Round:        cur.Round,
						Role:         review.RoleReview,
					}),
				}},
			}, nil
		}
	}

	if cur.OriginAgentSyncID == agentID {
		return nil, mapReviewError(ctx, review.ErrWrongStatus)
	}
	return nil, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
}

// ── 内部辅助 ────────────────────────────────────────────────────────────────

func (s *reviewSvc) simpleTransition(
	ctx context.Context, userID int64, ref string,
	fn func(review.Review, int64) (review.Review, review.Activity, error),
) (*MutationResult, error) {
	var reviewID string
	var maxVer int64
	if err := withReviewRetry(ctx, userID, func(txCtx context.Context) error {
		maxVer = 0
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

// resolveAttachments 校验每个附件哈希均已归属当前账号上传，并用服务端记录的 size 覆盖客户端值。
// 任意哈希不存在时返回 HTTP 422 且在错误文案中带上附件名。
func resolveAttachments(ctx context.Context, userID int64, refs []AttachmentRefInput) ([]review.Attachment, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	seen := make(map[string]struct{}, len(refs))
	hashes := make([]string, 0, len(refs))
	for _, ref := range refs {
		sha := strings.ToLower(strings.TrimSpace(ref.SHA256))
		if _, ok := seen[sha]; !ok {
			seen[sha] = struct{}{}
			hashes = append(hashes, sha)
		}
	}
	found, err := attachment_repo.Attachment().FindBatch(ctx, userID, hashes)
	if err != nil {
		return nil, nil, err
	}
	out := make([]review.Attachment, 0, len(refs))
	for _, ref := range refs {
		sha := strings.ToLower(strings.TrimSpace(ref.SHA256))
		row := found[sha]
		if row == nil {
			return nil, nil, i18n.NewErrorWithStatus(ctx, http.StatusUnprocessableEntity, code.ReviewAttachmentMissing, ref.Name)
		}
		out = append(out, review.Attachment{
			SHA256: sha,
			Name:   ref.Name,
			MIME:   ref.MIME,
			Size:   row.Size,
			Width:  ref.Width,
			Height: ref.Height,
		})
	}
	return out, hashes, nil
}

func touchAttachments(ctx context.Context, userID int64, hashes []string, now int64) error {
	if len(hashes) == 0 {
		return nil
	}
	return attachment_repo.Attachment().TouchReferencedBatch(ctx, userID, hashes, now)
}

func latestRoundActivity(reviewSyncID string, rows []*sync_entity.SyncObject) rawActivity {
	var latest rawActivity
	for _, r := range rows {
		if r == nil || r.IsDeleted() || r.Kind != sync_entity.KindReviewActivity {
			continue
		}
		var p syncwire.ReviewActivityPayload
		if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ReviewSyncID != reviewSyncID {
			continue
		}
		if p.Kind != review.ActivityCreated && p.Kind != review.ActivityPushed {
			continue
		}
		if p.Round >= latest.Round {
			latest = rawActivity{
				SyncID:           r.SyncID,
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
			}
		}
	}
	return latest
}

func latestRoundState(reviewSyncID string, rows []*sync_entity.SyncObject) review.RoundState {
	latest := latestRoundActivity(reviewSyncID, rows)
	return review.RoundState{
		Attachments: latest.Attachments,
		Checklist:   latest.Checklist,
	}
}

func findAgentReviewer(list []review.Reviewer, agentSyncID string) review.Reviewer {
	for _, r := range list {
		if r.Kind == review.ActorAgent && r.AgentSyncID == agentSyncID {
			return r
		}
	}
	return review.Reviewer{Kind: review.ActorAgent, AgentSyncID: agentSyncID}
}

func dedupNonEmpty(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// lockReviewRow 在写入事务里定位并加锁读取目标审阅（先精确 FindForUpdate，未命中再按短标识匹配）。
func lockReviewRow(ctx context.Context, userID int64, ref string) (*sync_entity.SyncObject, review.Review, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, ref)
	if err != nil {
		return nil, review.Review{}, err
	}
	if row == nil {
		rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindReview})
		if err != nil {
			return nil, review.Review{}, err
		}
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			if r != nil && !r.IsDeleted() {
				ids = append(ids, r.SyncID)
			}
		}
		matched, err := review.MatchID(ids, ref)
		if err != nil {
			return nil, review.Review{}, mapReviewError(ctx, err)
		}
		row, err = sync_repo.SyncObject().FindForUpdate(ctx, userID, matched)
		if err != nil {
			return nil, review.Review{}, err
		}
	}
	if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindReview {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	cur, ok := decodeReviewRow(row)
	if !ok {
		return nil, review.Review{}, i18n.NewNotFoundError(ctx, code.ReviewNotFound)
	}
	return row, cur, nil
}

func lockThreadRow(ctx context.Context, userID int64, reviewSyncID, threadSyncID string) (*sync_entity.SyncObject, syncwire.ReviewThreadPayload, error) {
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
	row := &sync_entity.SyncObject{
		UserID:     userID,
		Kind:       kind,
		SyncID:     syncID,
		Payload:    payload,
		Createtime: now,
	}
	if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
		return 0, err
	}
	return row.Version, nil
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
	version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
	if err != nil {
		return 0, err
	}
	if _, err := sync_repo.SyncObject().Tombstone(ctx, row.ID, version, now); err != nil {
		return 0, err
	}
	return version, nil
}

// moveIssueStageInTx 在本次事务内通过既有 issue_svc 移动关联任务阶段。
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
		len(in.Title) > maxTitleLen || len(in.HostPath) > maxPathLen {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	hasCode := strings.TrimSpace(in.SourceBranch) != "" || strings.TrimSpace(in.BaseBranch) != ""
	if hasCode {
		if !validBranch(in.SourceBranch) || !validBranch(in.BaseBranch) ||
			!validSHA(in.HeadSHA) || (in.BaseSHA != "" && !validSHA(in.BaseSHA)) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		return validateCommits(ctx, in.Commits)
	}
	return nil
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
	for _, rev := range in.Reviewers {
		if rev.Kind == review.ActorAgent && rev.AgentSyncID != "" && !live[sync_entity.KindAgent][rev.AgentSyncID] {
			return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
		}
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
		"origin_kind":         r.OriginKind,
		"reviewers":           toReviewerPayloads(r.Reviewers),
		"status":              r.Status,
		"round":               r.Round,
		"human_verdict":       r.HumanVerdict,
		"human_verdict_round": r.HumanVerdictRound,
		"createtime":          r.Createtime,
		"updatetime":          r.Updatetime,
	}
	if r.SourceBranch != "" {
		m["source_branch"] = r.SourceBranch
	}
	if r.BaseBranch != "" {
		m["base_branch"] = r.BaseBranch
	}
	if r.HostKind != "" {
		m["host_kind"] = r.HostKind
	}
	if r.HeadSHA != "" {
		m["head_sha"] = r.HeadSHA
	}
	if r.OriginAgentSyncID != "" {
		m["origin_agent_sync_id"] = r.OriginAgentSyncID
	}
	if r.OriginConversation != "" {
		m["origin_conversation"] = r.OriginConversation
	}
	if r.OriginTitle != "" {
		m["origin_title"] = r.OriginTitle
	}
	if r.OriginDeviceFingerprint != "" {
		m["origin_device_fingerprint"] = r.OriginDeviceFingerprint
	}
	if r.HostDeviceFingerprint != "" {
		m["host_device_fingerprint"] = r.HostDeviceFingerprint
	}
	if r.HostPath != "" {
		m["host_path"] = r.HostPath
	}
	if r.IssueSyncID != "" {
		m["issue_sync_id"] = r.IssueSyncID
	}
	return m
}

func reviewStateFields(r review.Review) map[string]any {
	return map[string]any{
		"reviewers":           toReviewerPayloads(r.Reviewers),
		"status":              r.Status,
		"round":               r.Round,
		"head_sha":            r.HeadSHA,
		"approved_head":       r.ApprovedHead,
		"merged_sha":          r.MergedSHA,
		"merge_method":        r.MergeMethod,
		"upstream_state":      r.UpstreamState,
		"upstream_error":      r.UpstreamError,
		"human_verdict":       r.HumanVerdict,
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
	if act.ActorAgentSyncID != "" {
		m["actor_agent_sync_id"] = act.ActorAgentSyncID
	}
	if act.Note != "" {
		m["note"] = act.Note
	}
	if len(act.Attachments) > 0 {
		m["attachments"] = toAttachmentPayloads(act.Attachments)
	}
	if len(act.Checklist) > 0 {
		m["checklist"] = toChecklistPayloads(act.Checklist)
	}
	if act.HeadSHA != "" {
		m["head_sha"] = act.HeadSHA
	}
	if act.BaseSHA != "" {
		m["base_sha"] = act.BaseSHA
	}
	if len(act.Commits) > 0 {
		m["commits"] = toCommitPayloads(act.Commits)
	}
	if act.Verdict != "" {
		m["verdict"] = act.Verdict
	}
	if act.CommentCount > 0 {
		m["comment_count"] = act.CommentCount
	}
	if len(act.ThreadSyncIDs) > 0 {
		m["thread_sync_ids"] = act.ThreadSyncIDs
	}
	if act.Summary != "" {
		m["summary"] = act.Summary
	}
	if act.FixAgentSyncID != "" {
		m["fix_agent_sync_id"] = act.FixAgentSyncID
	}
	if act.ToAgentSyncID != "" {
		m["to_agent_sync_id"] = act.ToAgentSyncID
	}
	if act.MergeMethod != "" {
		m["merge_method"] = act.MergeMethod
	}
	if act.MergedSHA != "" {
		m["merged_sha"] = act.MergedSHA
	}
	if act.Reason != "" {
		m["reason"] = act.Reason
	}
	return m
}

func buildChangesDelivery(
	r review.Review, summary string, summaryAtts []review.Attachment, fixAgent string,
	allThreads []ThreadView, lastSentAt int64,
	commentsByThread map[string][]rawComment, agentNames map[string]string,
	itemTitles map[string]string, checklist []review.MessageChecklistItem,
) Delivery {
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
			SyncID: th.SyncID, Round: th.Round, Draft: th.Draft,
			Resolved: th.Resolved, Createtime: th.Createtime,
		}
		byID[th.SyncID] = th
	}
	picked := review.SelectMessageThreads(states, r.Round, lastSentAt)
	msgThreads := make([]review.MessageThread, 0, len(picked))
	for _, tid := range picked {
		th := byID[tid]
		cms := commentsByThread[tid]
		sort.Slice(cms, func(i, j int) bool {
			if cms[i].Createtime != cms[j].Createtime {
				return cms[i].Createtime < cms[j].Createtime
			}
			return cms[i].SyncID < cms[j].SyncID
		})
		msgComments := make([]review.MessageComment, 0, len(cms))
		for _, cm := range cms {
			msgComments = append(msgComments, review.MessageComment{
				ActorLabel:  agentNames[cm.ActorAgentSyncID],
				ActorKind:   cm.ActorKind,
				Body:        cm.Body,
				Attachments: cm.Attachments,
			})
		}
		msgThreads = append(msgThreads, review.MessageThread{
			SyncID:    th.SyncID,
			Anchor:    th.Anchor,
			Path:      th.Path,
			Side:      th.Side,
			StartLine: th.StartLine,
			EndLine:   th.EndLine,
			X:         th.X,
			Y:         th.Y,
			ItemID:    th.ItemID,
			ItemTitle: itemTitles[th.ItemID],
			Snippet:   th.Snippet,
			Comments:  msgComments,
		})
	}

	// 显式指定了修复 agent 时始终由该 agent 新开会话（不复用已有 origin_conversation / origin_agent）。
	targetConv := r.OriginConversation
	targetFP := r.OriginDeviceFingerprint
	targetAgent := r.OriginAgentSyncID
	if fa := strings.TrimSpace(fixAgent); fa != "" {
		targetConv = ""
		targetFP = ""
		targetAgent = fa
	}
	return Delivery{
		Role:              DeliveryRoleOrigin,
		Conversation:      targetConv,
		DeviceFingerprint: targetFP,
		AgentSyncID:       targetAgent,
		ProjectSyncID:     r.ProjectSyncID,
		Text: review.ChangesMessage(review.ChangesMessageInput{
			ReviewSyncID: r.SyncID,
			Title:        r.Title,
			Round:        r.Round,
			HasCode:      r.HasCode(),
			Summary:      summary,
			Attachments:  summaryAtts,
			Checklist:    checklist,
			Threads:      msgThreads,
		}),
	}
}

type draftMarkAction int

const (
	draftMarkPublish draftMarkAction = iota
	draftMarkCarry
	draftMarkTombstone
)

type draftMarkEntry struct {
	SyncID string
	Round  int
	ItemID string
	Mark   string
}

type draftMarkDecision struct {
	SyncID string
	Action draftMarkAction
}

// resolveDraftMarks 决定当前用户每条草稿清单标记在提交时的去向：
//   - 当前轮草稿且条目存在于当前轮 → draftMarkPublish；
//   - 更早轮次的草稿且未被更新轮次的草稿覆盖，同时该条目在当前轮仍存在且内容未变 → draftMarkCarry；
//   - 其余情况（条目已修改/已删除、被更新轮次草稿覆盖、或轮次无效） → draftMarkTombstone。
func resolveDraftMarks(rounds []review.RoundChecklist, curRound int, drafts []draftMarkEntry) []draftMarkDecision {
	if len(drafts) == 0 {
		return nil
	}
	byRound := make(map[int]map[string]review.ChecklistItem, len(rounds))
	for _, rc := range rounds {
		m := make(map[string]review.ChecklistItem, len(rc.Items))
		for _, it := range rc.Items {
			m[it.ID] = it
		}
		byRound[rc.Round] = m
	}
	curItems := byRound[curRound]

	// 每个条目仅保留轮次最新的有效草稿（<= curRound），更早轮次的草稿一律被覆盖。
	newestRoundByItem := make(map[string]int, len(drafts))
	for _, d := range drafts {
		if d.Round <= curRound && d.Round > newestRoundByItem[d.ItemID] {
			newestRoundByItem[d.ItemID] = d.Round
		}
	}

	out := make([]draftMarkDecision, len(drafts))
	for i, d := range drafts {
		action := draftMarkTombstone
		curItem, existsInCur := curItems[d.ItemID]
		switch {
		case d.Round == curRound && existsInCur:
			action = draftMarkPublish
		case d.Round > 0 && d.Round < curRound && existsInCur && d.Round == newestRoundByItem[d.ItemID]:
			if oldItem, ok := byRound[d.Round][d.ItemID]; ok && checklistItemContentEqual(oldItem, curItem) {
				action = draftMarkCarry
			}
		}
		out[i] = draftMarkDecision{SyncID: d.SyncID, Action: action}
	}
	return out
}

func checklistItemContentEqual(a, b review.ChecklistItem) bool {
	if a.Title != b.Title || a.Note != b.Note || a.State != b.State || a.Reason != b.Reason {
		return false
	}
	return slices.Equal(a.Evidence, b.Evidence)
}
