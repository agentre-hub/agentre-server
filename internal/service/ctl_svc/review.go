package ctl_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/pkg/utils/httputils"

	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
)

// 审阅是 ctl 的一类资源（list / get）与一组动作（CtlReviewAction）。执行者只做两件事：
// 把宿主上的数据读齐（托管仓库归 server 读，机器宿主由 agrctl 经中继读好后带上来），
// 再把 review_svc 的视图与返回翻成 Ctl* 消息。状态流转、拒绝条件、轮次演进全部由
// review_svc / pkg/syncwire/review 决定，这里一条规则都不重复。
//
// 调用方始终是账号本人（账号 token 或 agrctl 登录），所以写入一律是用户身份；结果里的
// deliveries 由浏览器/agrctl 负责投递，server 从不自己发消息。

// refusalNeedsHost 是「执行者读不到宿主」的稳定拒绝码（契约 C4）。
const refusalNeedsHost = "needs_host"

// reviewNameKinds 是 CtlReview 里需要显示名字的关联行：项目、Agent 与关联任务。
var reviewNameKinds = []string{sync_entity.KindProject, sync_entity.KindAgent, sync_entity.KindIssue}

// reviewRefusalCodes 把 server 的业务错误码翻回 pkg/syncwire/review 的稳定拒绝码。这些码
// 与桌面端、agrctl 共用，agrctl 据此打印一致的拒绝原因（code.go 里审阅段与之一一对应）。
var reviewRefusalCodes = map[int]string{
	code.ReviewNothingToReview:       review.ErrNothingToReview.Code,
	code.ReviewNothingNew:            review.ErrNothingNew.Code,
	code.ReviewNeedsContent:          review.ErrNeedsContent.Code,
	code.ReviewNeedsFixer:            review.ErrNeedsFixer.Code,
	code.ReviewNotOpen:               review.ErrNotOpen.Code,
	code.ReviewNotReviewer:           review.ErrNotReviewer.Code,
	code.ReviewNotApproved:           review.ErrNotApproved.Code,
	code.ReviewSourceMoved:           review.ErrSourceMoved.Code,
	code.ReviewWrongStatus:           review.ErrWrongStatus.Code,
	code.ReviewAmbiguousID:           review.ErrAmbiguousID.Code,
	code.ReviewNotFound:              review.ErrNotFound.Code,
	code.ReviewThreadNotDraft:        "thread_not_draft",
	code.ReviewThreadIsDraft:         "thread_is_draft",
	code.ReviewNeedsReason:           review.ErrNeedsReason.Code,
	code.ReviewTooMany:               review.ErrTooMany.Code,
	code.ReviewTooLarge:              review.ErrTooLarge.Code,
	code.ReviewMarksNotApproved:      review.ErrMarksNotApproved.Code,
	code.ReviewStaleRound:            review.ErrStaleRound.Code,
	code.ReviewHasVerdict:            review.ErrHasVerdict.Code,
	code.ReviewLastReviewer:          review.ErrLastReviewer.Code,
	code.ReviewNoCode:                review.ErrNoCode.Code,
	code.ReviewAttachmentMissing:     "attachment_missing",
	code.ReviewCommentCannotWithdraw: "comment_cannot_withdraw",
	code.NotFound:                    review.ErrNotFound.Code,
	code.InvalidParameter:            review.ErrInvalidInput.Code,
	code.Forbidden:                   "forbidden",
}

// ── 读路径 ──────────────────────────────────────────────────────────────────

// listReviews 处理 kind=review 的 list：项目与状态筛选直接交给 review_svc。
func (s *ctlSvc) listReviews(
	ctx context.Context, caller Caller, req *agentrewire.CtlListRequest,
) (*agentrewire.CtlResponse, error) {
	res, err := s.reviewWriter().List(ctx, review_svc.ListQuery{
		UserID:        caller.UserID,
		Status:        req.GetStatus(),
		ProjectSyncID: req.GetProject(),
	})
	if err != nil {
		return nil, err
	}
	names, err := loadReviewNames(ctx, caller.UserID)
	if err != nil {
		return nil, err
	}
	items := make([]*agentrewire.CtlResource, 0, len(res.Items))
	for _, v := range res.Items {
		items = append(items, &agentrewire.CtlResource{
			Doc: &agentrewire.CtlResource_Review{Review: toCtlReview(v, names)},
		})
	}
	return &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_List{
		List: &agentrewire.CtlListResponse{Items: items},
	}}, nil
}

// getReview 处理 kind=review 的 get：ref 是跨端稳定的审阅标识（或它的短标识）。
func (s *ctlSvc) getReview(
	ctx context.Context, caller Caller, req *agentrewire.CtlGetRequest,
) (*agentrewire.CtlResponse, error) {
	ref := strings.TrimSpace(req.GetRef())
	if ref == "" {
		return nil, badRequest("get review needs ref: the review id or its short id")
	}
	view, err := s.reviewView(ctx, caller.UserID, ref)
	if err != nil {
		return nil, err
	}
	return &agentrewire.CtlResponse{Result: &agentrewire.CtlResponse_Get{
		Get: &agentrewire.CtlGetResponse{Resource: &agentrewire.CtlResource{
			Doc: &agentrewire.CtlResource_Review{Review: view},
		}},
	}}, nil
}

// reviewView 取一次详情视图并翻成 CtlReview。
func (s *ctlSvc) reviewView(ctx context.Context, userID int64, ref string) (*agentrewire.CtlReview, error) {
	detail, err := s.reviewWriter().Get(ctx, userID, ref)
	if err != nil {
		return nil, err
	}
	names, err := loadReviewNames(ctx, userID)
	if err != nil {
		return nil, err
	}
	return toCtlReviewDetail(detail, names), nil
}

// ── 动作 ────────────────────────────────────────────────────────────────────

// reviewAction 执行一个审阅动作。全部动作都是写入，因此一律要 resources:write；merge 在
// 托管宿主上还要 git:write（个人 token 才有范围，设备调用方不看范围）。
//
// 拒绝走 CtlReviewActionResult.refusal（契约 C4）：审阅规则拒绝、git 宿主的合并拒绝与业务
// 错误都翻成稳定的 code + detail，让 agrctl 在每个执行端打印同一句原因。
func (s *ctlSvc) reviewAction(
	ctx context.Context, caller Caller, action *agentrewire.CtlReviewAction, preview bool,
) (*agentrewire.CtlReviewActionResult, error) {
	if preview {
		return nil, badRequest("review actions cannot be previewed: they change state")
	}
	if err := caller.requireScope(personal_token_entity.ScopeResourcesWrite); err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(action.GetRef())

	switch act := action.GetAction().(type) {
	case *agentrewire.CtlReviewAction_Create:
		return s.createReview(ctx, caller, act.Create)
	case *agentrewire.CtlReviewAction_Ready:
		return s.readyReview(ctx, caller, ref, act.Ready)
	case *agentrewire.CtlReviewAction_Submit:
		in := act.Submit
		res, err := s.reviewWriter().Submit(ctx, review_svc.SubmitInput{
			UserID:         caller.UserID,
			ReviewRef:      ref,
			Verdict:        in.GetVerdict(),
			Summary:        in.GetSummary(),
			Attachments:    fromCtlAttachments(in.GetAttachments()),
			ViewedRound:    int(in.GetViewedRound()),
			FixAgentSyncID: in.GetFixAgent(),
		})
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
	case *agentrewire.CtlReviewAction_Close:
		res, err := s.reviewWriter().Close(ctx, caller.UserID, ref)
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
	case *agentrewire.CtlReviewAction_Reopen:
		res, err := s.reviewWriter().Reopen(ctx, caller.UserID, ref)
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
	case *agentrewire.CtlReviewAction_Merge:
		return s.mergeReview(ctx, caller, ref, act.Merge)
	case *agentrewire.CtlReviewAction_OpenThread:
		return s.openReviewThread(ctx, caller, ref, act.OpenThread)
	case *agentrewire.CtlReviewAction_Reply:
		in := act.Reply
		threadRef, err := s.resolveReviewThreadRef(ctx, caller.UserID, ref, in.GetThread())
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		res, err := s.reviewWriter().CreateComment(ctx, review_svc.CreateCommentInput{
			UserID:       caller.UserID,
			ReviewRef:    ref,
			ThreadSyncID: threadRef,
			Body:         in.GetBody(),
			Attachments:  fromCtlAttachments(in.GetAttachments()),
		})
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, ref, res.Deliveries)
	case *agentrewire.CtlReviewAction_Comment:
		in := act.Comment
		res, err := s.reviewWriter().CreateComment(ctx, review_svc.CreateCommentInput{
			UserID:      caller.UserID,
			ReviewRef:   ref,
			Body:        in.GetBody(),
			Attachments: fromCtlAttachments(in.GetAttachments()),
		})
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, ref, res.Deliveries)
	case *agentrewire.CtlReviewAction_Resolve:
		in := act.Resolve
		threadRef, err := s.resolveReviewThreadRef(ctx, caller.UserID, ref, in.GetThread())
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		resolved := in.GetResolved()
		if _, err := s.reviewWriter().UpdateThread(ctx, review_svc.UpdateThreadInput{
			UserID:       caller.UserID,
			ReviewRef:    ref,
			ThreadSyncID: threadRef,
			Resolved:     &resolved,
		}); err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, ref, nil)
	case *agentrewire.CtlReviewAction_Mark:
		in := act.Mark
		if _, err := s.reviewWriter().SetMark(ctx, review_svc.SetMarkInput{
			UserID:    caller.UserID,
			ReviewRef: ref,
			ItemID:    in.GetItem(),
			Mark:      in.GetMark(),
		}); err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, ref, nil)
	case *agentrewire.CtlReviewAction_LinkConversation:
		in := act.LinkConversation
		if _, err := s.reviewWriter().Patch(ctx, review_svc.PatchInput{
			UserID:            caller.UserID,
			ReviewRef:         ref,
			Role:              in.GetRole(),
			AgentSyncID:       in.GetAgentSyncId(),
			Conversation:      in.GetConversation(),
			DeviceFingerprint: in.GetDeviceFingerprint(),
		}); err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		return s.actionResult(ctx, caller.UserID, ref, nil)
	default:
		return nil, badRequest("review action is required: create, ready, submit, close, reopen, merge, open_thread, reply, comment, resolve, mark or link_conversation")
	}
}

// openReviewThread 在账号端打开对话串。附件类锚点（file / image / file_line）在协议里只带
// 附件名、不带 sha256，这里与桌面端同口径按轮次解析并校验附件存在性（image 另校验图片类型），
// 把解析到的 AttachmentSHA256 写入对话串，避免后续轮次替换附件后锚点漂移或落出悬空对话串。
func (s *ctlSvc) openReviewThread(
	ctx context.Context, caller Caller, ref string, in *agentrewire.CtlReviewOpenThreadAction,
) (*agentrewire.CtlReviewActionResult, error) {
	anchor := strings.TrimSpace(in.GetAnchor())
	path := strings.TrimSpace(in.GetPath())
	side := strings.TrimSpace(in.GetSide())

	var attachmentSHA string
	switch anchor {
	case review.AnchorFile, review.AnchorImage, review.AnchorFileLine:
		detail, err := s.reviewWriter().Get(ctx, caller.UserID, ref)
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, ref, err)
		}
		targetRound := detail.Review.Round
		if anchor == review.AnchorFileLine && side == review.SideBase {
			targetRound--
			if targetRound < 1 {
				return s.reviewFailure(ctx, caller.UserID, detail.Review.SyncID, &review.Error{
					Code:   review.ErrInvalidInput.Code,
					Detail: "no previous round for --side base",
				})
			}
		}
		att := findRoundAttachmentView(detail, targetRound, path)
		if att == nil {
			return s.reviewFailure(ctx, caller.UserID, detail.Review.SyncID, &review.Error{
				Code:   review.ErrNotFound.Code,
				Detail: fmt.Sprintf("attachment %q not found in round %d", path, targetRound),
			})
		}
		if anchor == review.AnchorImage && att.Width <= 0 && !strings.HasPrefix(strings.ToLower(att.MIME), "image/") {
			return s.reviewFailure(ctx, caller.UserID, detail.Review.SyncID, &review.Error{
				Code:   review.ErrInvalidInput.Code,
				Detail: fmt.Sprintf("attachment %q is not an image", path),
			})
		}
		attachmentSHA = att.SHA256
	}

	if _, err := s.reviewWriter().CreateThread(ctx, review_svc.CreateThreadInput{
		UserID:           caller.UserID,
		ReviewRef:        ref,
		Anchor:           anchor,
		Path:             path,
		AttachmentSHA256: attachmentSHA,
		Side:             side,
		StartLine:        int(in.GetStartLine()),
		EndLine:          int(in.GetEndLine()),
		X:                in.GetX(),
		Y:                in.GetY(),
		ItemID:           in.GetItem(),
		Snippet:          in.GetSnippet(),
		Body:             in.GetBody(),
		Attachments:      fromCtlAttachments(in.GetAttachments()),
	}); err != nil {
		return s.reviewFailure(ctx, caller.UserID, ref, err)
	}
	return s.actionResult(ctx, caller.UserID, ref, nil)
}

func findRoundAttachmentView(detail *review_svc.DetailResult, round int, name string) *review_svc.AttachmentView {
	if detail == nil || name == "" {
		return nil
	}
	for i := range detail.Rounds {
		if detail.Rounds[i].Round != round {
			continue
		}
		for j := range detail.Rounds[i].Attachments {
			if detail.Rounds[i].Attachments[j].Name == name {
				return &detail.Rounds[i].Attachments[j]
			}
		}
	}
	return nil
}

// resolveReviewThreadRef 把本审阅内对话串的短标识（同步标识末 8 位等唯一后缀）解析成完整
// 同步标识。未知引用原样交给 review_svc 按既有「不存在」拒绝，不在这里另造文案。
func (s *ctlSvc) resolveReviewThreadRef(ctx context.Context, userID int64, reviewRef, threadRef string) (string, error) {
	threadRef = strings.TrimSpace(threadRef)
	if threadRef == "" {
		return threadRef, nil
	}
	detail, err := s.reviewWriter().Get(ctx, userID, reviewRef)
	if err != nil {
		return "", err
	}
	if detail == nil {
		return threadRef, nil
	}
	ids := make([]string, 0, len(detail.Threads))
	for _, th := range detail.Threads {
		if th.SyncID != "" {
			ids = append(ids, th.SyncID)
		}
	}
	matched, err := review.MatchThreadID(ids, threadRef)
	if err != nil {
		if errors.Is(err, review.ErrNotFound) {
			return threadRef, nil
		}
		return "", err
	}
	return matched, nil
}

// createReview 发起一份审阅。宿主由项目决定：启用了 Agentre 托管时 head / 基线 / 提交由
// server 自己从托管仓库读；机器宿主时这些必须由请求带上（agrctl 经中继读），缺了就是
// needs_host 拒绝，而不是拿空数据发起一份没有代码的审阅。
func (s *ctlSvc) createReview(
	ctx context.Context, caller Caller, act *agentrewire.CtlReviewCreateAction,
) (*agentrewire.CtlReviewActionResult, error) {
	in := act.GetReview()
	if in == nil {
		return nil, badRequest("create review requires review")
	}
	project := strings.TrimSpace(in.GetProject().GetId())
	if project == "" {
		return nil, badRequest("create review requires review.project.id")
	}
	// 第 1 轮的交付物在 rounds[0]；没给就按空交付物交给 review_svc 判。
	round := &agentrewire.CtlReviewRound{}
	if rounds := in.GetRounds(); len(rounds) > 0 && rounds[0] != nil {
		round = rounds[0]
	}

	create := review_svc.CreateInput{
		UserID:                  caller.UserID,
		ProjectSyncID:           project,
		Title:                   strings.TrimSpace(in.GetTitle()),
		SourceBranch:            strings.TrimSpace(in.GetSourceBranch()),
		BaseBranch:              strings.TrimSpace(in.GetBaseBranch()),
		OriginKind:              in.GetOrigin().GetKind(),
		OriginAgentSyncID:       in.GetOrigin().GetAgentSyncId(),
		OriginConversation:      in.GetOrigin().GetConversation(),
		OriginTitle:             in.GetOrigin().GetTitle(),
		OriginDeviceFingerprint: in.GetOrigin().GetDeviceFingerprint(),
		Reviewers:               fromCtlReviewers(in.GetReviewers()),
		IssueSyncID:             in.GetIssue().GetId(),
		Note:                    round.GetNote(),
		Attachments:             fromCtlAttachments(round.GetAttachments()),
		Checklist:               fromCtlChecklist(round.GetChecklist()),
	}
	// 带代码看源分支：托管项目上基线可以留空（用仓库默认分支），机器宿主上缺基线是坏请求，
	// 交给 review_svc 判 invalid_input。
	hasCode := create.SourceBranch != ""

	hosted, err := s.isHostedProject(ctx, caller.UserID, project)
	if err != nil {
		return nil, err
	}
	switch {
	case hosted && hasCode:
		create.HostKind = review.HostServer
		head, baseSHA, baseBranch, commits, err := s.hostedRound(
			ctx, caller.UserID, project, create.SourceBranch, create.BaseBranch)
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, "", err)
		}
		create.HeadSHA, create.BaseSHA, create.Commits = head, baseSHA, commits
		create.BaseBranch = baseBranch
	case !hosted && hasCode:
		create.HostKind = review.HostMachine
		create.HostDeviceFingerprint = in.GetHost().GetDeviceFingerprint()
		create.HostPath = in.GetHost().GetPath()
		if missing := missingHostData(in.GetHeadSha(), round.GetBaseSha(), len(round.GetCommits())); len(missing) > 0 {
			return s.reviewFailure(ctx, caller.UserID, "", &hostDataRefusal{
				detail:          "machine host: " + strings.Join(missing, ", ") + " are required (read them on the host and retry)",
				hostFingerprint: create.HostDeviceFingerprint,
				hostPath:        create.HostPath,
			})
		}
		create.HeadSHA = in.GetHeadSha()
		create.BaseSHA = round.GetBaseSha()
		create.Commits = fromCtlCommits(round.GetCommits())
	}

	res, err := s.reviewWriter().Create(ctx, create)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, "", err)
	}
	return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
}

// readyReview 请求重审（新一轮）。带代码时同样的宿主规则：托管仓库由 server 读，机器宿主
// 的 head、基线与提交必须由请求带上（agrctl 经中继读），缺了就是 needs_host 拒绝。
func (s *ctlSvc) readyReview(
	ctx context.Context, caller Caller, ref string, act *agentrewire.CtlReviewReadyAction,
) (*agentrewire.CtlReviewActionResult, error) {
	detail, err := s.reviewWriter().Get(ctx, caller.UserID, ref)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, ref, err)
	}
	v := detail.Review

	in := review_svc.ReadyInput{
		UserID:            caller.UserID,
		ReviewRef:         v.SyncID,
		Note:              act.GetNote(),
		Attachments:       fromCtlAttachments(act.GetAttachments()),
		RemoveAttachments: act.GetRemoveAttachments(),
		Checklist:         fromCtlChecklist(act.GetChecklist()),
		ChecklistSet:      act.GetChecklistSet(),
	}
	if v.HasCode {
		switch v.HostKind {
		case review.HostServer:
			head, baseSHA, _, commits, err := s.hostedRound(
				ctx, caller.UserID, v.ProjectSyncID, v.SourceBranch, v.BaseBranch)
			if err != nil {
				return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
			}
			in.HeadSHA, in.BaseSHA, in.Commits = head, baseSHA, commits
		default:
			// 机器宿主：新一轮的 head、基线与提交只能由调用方去那台机器上读；缺了就让它去读，
			// 不能当成「只改了交付物」——那样源分支上的新提交会悄悄漏掉。
			if missing := missingHostData(act.GetHeadSha(), act.GetBaseSha(), len(act.GetCommits())); len(missing) > 0 {
				return s.reviewFailure(ctx, caller.UserID, v.SyncID, &hostDataRefusal{
					detail:          "machine host: " + strings.Join(missing, ", ") + " are required (read them on the host and retry)",
					hostFingerprint: v.HostDeviceFingerprint,
					hostPath:        v.HostPath,
				})
			}
			in.HeadSHA = act.GetHeadSha()
			in.BaseSHA = act.GetBaseSha()
			in.Commits = fromCtlCommits(act.GetCommits())
		}
	}

	res, err := s.reviewWriter().Ready(ctx, in)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
}

// mergeReview 合并。托管宿主上 server 自己合并并顺手推上游；机器宿主上 server 读不到那台
// 机器的仓库，返回 needs_host 与宿主指纹/路径，由 agrctl 经中继合并后用 merged_sha 回填。
func (s *ctlSvc) mergeReview(
	ctx context.Context, caller Caller, ref string, act *agentrewire.CtlReviewMergeAction,
) (*agentrewire.CtlReviewActionResult, error) {
	detail, err := s.reviewWriter().Get(ctx, caller.UserID, ref)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, ref, err)
	}
	v := detail.Review
	method := strings.TrimSpace(act.GetMethod())
	if method == "" {
		method = review.MergeSquash
	}

	if !v.HasCode {
		// 没有代码的审阅没有合并：这条规则同样由共享规则给出（no_code），不在这里重写。
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, review.CanMerge(review.Review{
			SourceBranch: v.SourceBranch, Status: v.Status, ApprovedHead: v.ApprovedHead,
		}, v.HeadSHA))
	}

	if v.HostKind != review.HostServer {
		// 机器宿主：merged_sha 非空表示调用方已经在机器上合并完，回填结果。
		if strings.TrimSpace(act.GetMergedSha()) == "" {
			// 先判规则再让调用方去合并：没通过的审阅不能先在机器上合了才被拒。
			if err := review.CanMerge(review.Review{
				SourceBranch: v.SourceBranch, Status: v.Status, ApprovedHead: v.ApprovedHead,
			}, v.HeadSHA); err != nil {
				return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
			}
			return s.reviewFailure(ctx, caller.UserID, v.SyncID, &hostDataRefusal{
				detail:          "review is hosted by a machine: merge it there and report merged_sha back",
				hostFingerprint: v.HostDeviceFingerprint,
				hostPath:        v.HostPath,
			})
		}
		res, err := s.reviewWriter().Merged(ctx, review_svc.MergedInput{
			UserID:    caller.UserID,
			ReviewRef: v.SyncID,
			HeadSHA:   v.HeadSHA,
			Method:    method,
			MergedSHA: act.GetMergedSha(),
		})
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
		}
		return s.actionResult(ctx, caller.UserID, res.SyncID, res.Deliveries)
	}

	// 托管宿主：合并会改写托管仓库的基线分支，个人 token 还要 git:write。
	if err := caller.requireScope(personal_token_entity.ScopeGitWrite); err != nil {
		return nil, err
	}
	head, _, baseBranch, err := s.hostedHead(ctx, caller.UserID, v.ProjectSyncID, v.SourceBranch, v.BaseBranch)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	// 先用共享规则判能不能合并：不通过 / 通过后源分支又动了时，绝不能已经把分支合了才拒绝。
	if err := review.CanMerge(review.Review{
		SourceBranch: v.SourceBranch, Status: v.Status, ApprovedHead: v.ApprovedHead,
	}, head); err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	commits, err := s.hostedCommits(ctx, caller.UserID, v.ProjectSyncID, baseBranch, head)
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	title, body := review.MergeMessage(v.Title, method, commits)
	res, err := s.gitHost().Merge(ctx, caller.UserID, v.ProjectSyncID, git_repo_svc.MergeInput{
		Review:         v.SyncID,
		Base:           baseBranch,
		Source:         v.SourceBranch,
		ExpectedSource: head,
		Method:         method,
		Title:          title,
		Body:           body,
	})
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	// 分支已经合并，之后的记录不再跟随调用方：它断开时也要记下来，否则审阅停在「已通过」。
	ctx = context.WithoutCancel(ctx)
	merged, err := s.reviewWriter().Merged(ctx, review_svc.MergedInput{
		UserID:    caller.UserID,
		ReviewRef: v.SyncID,
		HeadSHA:   head,
		Method:    method,
		MergedSHA: res.MergedSHA,
	})
	if err != nil {
		return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
	}
	deliveries := merged.Deliveries
	if res.Upstream.State != "" && res.Upstream.State != git_repo_svc.UpstreamResultNone {
		up, err := s.reviewWriter().Upstream(ctx, review_svc.UpstreamInput{
			UserID:    caller.UserID,
			ReviewRef: v.SyncID,
			OK:        res.Upstream.State == git_repo_svc.UpstreamResultOK,
			Reason:    review.UpstreamReason(res.Upstream.Code, res.Upstream.Detail),
		})
		if err != nil {
			return s.reviewFailure(ctx, caller.UserID, v.SyncID, err)
		}
		deliveries = append(deliveries, up.Deliveries...)
	}
	return s.actionResult(ctx, caller.UserID, v.SyncID, deliveries)
}

// actionResult 用一次写入的返回组装结果：重新取一次详情视图（写入后的状态），带上待投递消息。
func (s *ctlSvc) actionResult(
	ctx context.Context, userID int64, ref string, deliveries []review_svc.Delivery,
) (*agentrewire.CtlReviewActionResult, error) {
	view, err := s.reviewView(ctx, userID, ref)
	if err != nil {
		return nil, err
	}
	return &agentrewire.CtlReviewActionResult{
		Review:     view,
		Deliveries: toCtlDeliveries(deliveries),
	}, nil
}

// reviewFailure 把一次动作失败翻成结果：认得出的拒绝（审阅规则、git 宿主、业务错误）装进
// CtlReviewActionResult.refusal，并尽量带上当前视图；认不出的（存储故障等）原样上抛，让传输
// 层回 500，而不是把内部故障说成一次业务拒绝。
func (s *ctlSvc) reviewFailure(
	ctx context.Context, userID int64, ref string, err error,
) (*agentrewire.CtlReviewActionResult, error) {
	refusal := refusalFromError(err)
	if refusal == nil {
		return nil, err
	}
	out := &agentrewire.CtlReviewActionResult{Refusal: refusal}
	if ref != "" {
		if view, viewErr := s.reviewView(ctx, userID, ref); viewErr == nil {
			out.Review = view
		}
	}
	return out, nil
}

// hostDataRefusal 是「执行者读不到宿主」的拒绝：带上宿主的指纹与路径，agrctl 据此去那台
// 机器上（经中继）读写，而不是让用户猜。
type hostDataRefusal struct {
	detail          string
	hostFingerprint string
	hostPath        string
}

func (h *hostDataRefusal) Error() string { return h.detail }

// refusalFromError 把共享规则错误、git 宿主错误与业务错误翻成结构化拒绝；认不出的返回 nil。
func refusalFromError(err error) *agentrewire.CtlReviewActionRefusal {
	var host *hostDataRefusal
	if errors.As(err, &host) {
		return &agentrewire.CtlReviewActionRefusal{
			Code:            refusalNeedsHost,
			Detail:          host.detail,
			HostFingerprint: host.hostFingerprint,
			HostPath:        host.hostPath,
		}
	}
	var re *review.Error
	if errors.As(err, &re) {
		return &agentrewire.CtlReviewActionRefusal{Code: re.Code, Detail: re.Detail}
	}
	var ge *gitkit.Error
	if errors.As(err, &ge) {
		return &agentrewire.CtlReviewActionRefusal{Code: ge.Code, Detail: ge.Detail, Files: ge.Files}
	}
	var he *httputils.Error
	if errors.As(err, &he) {
		if c, ok := reviewRefusalCodes[he.Code]; ok {
			return &agentrewire.CtlReviewActionRefusal{Code: c, Detail: he.Msg}
		}
	}
	return nil
}

// ── 宿主 ────────────────────────────────────────────────────────────────────

// isHostedProject 报告项目在 server 上有没有启用的托管仓库：有就是 server 当宿主，否则由
// 项目目录所在的机器当宿主（规格「宿主与通路」）。
func (s *ctlSvc) isHostedProject(ctx context.Context, userID int64, projectSyncID string) (bool, error) {
	repos, err := s.gitHost().List(ctx, userID)
	if err != nil {
		return false, err
	}
	for _, r := range repos {
		if r.ProjectSyncID == projectSyncID && r.Enabled {
			return true, nil
		}
	}
	return false, nil
}

// hostedRound 从托管仓库读出这一轮的源分支头、基线头与提交列表。
func (s *ctlSvc) hostedRound(
	ctx context.Context, userID int64, projectSyncID, source, base string,
) (head, baseSHA, baseBranch string, commits []review.CommitInfo, err error) {
	head, baseSHA, baseBranch, err = s.hostedHead(ctx, userID, projectSyncID, source, base)
	if err != nil {
		return "", "", "", nil, err
	}
	commits, err = s.hostedCommits(ctx, userID, projectSyncID, baseBranch, head)
	if err != nil {
		return "", "", "", nil, err
	}
	return head, baseSHA, baseBranch, commits, nil
}

// hostedHead 读托管仓库的分支头并取出源分支头与基线头。base 为空时用仓库默认分支；任一
// 分支不在托管仓库上时返回 gitkit 的 ref_not_found（与 HTTP 合并接口同一个拒绝码）。
func (s *ctlSvc) hostedHead(
	ctx context.Context, userID int64, projectSyncID, source, base string,
) (head, baseSHA, baseBranch string, err error) {
	heads, err := s.gitHost().Heads(ctx, userID, projectSyncID)
	if err != nil {
		return "", "", "", err
	}
	baseBranch = strings.TrimSpace(base)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(heads.DefaultBase)
	}
	head = headOf(heads.Heads, source)
	if head == "" {
		return "", "", "", &gitkit.Error{
			Code: gitkit.ErrCodeRefNotFound, Detail: "source branch " + source + " not found on the host",
		}
	}
	baseSHA = headOf(heads.Heads, baseBranch)
	if baseSHA == "" {
		return "", "", "", &gitkit.Error{
			Code: gitkit.ErrCodeRefNotFound, Detail: "base branch " + baseBranch + " not found on the host",
		}
	}
	return head, baseSHA, baseBranch, nil
}

// hostedCommits 列出基线到源分支头之间的提交（合并提交的正文用它）。
func (s *ctlSvc) hostedCommits(
	ctx context.Context, userID int64, projectSyncID, base, head string,
) ([]review.CommitInfo, error) {
	rng, err := s.gitHost().Range(ctx, userID, projectSyncID, base, head, false)
	if err != nil {
		return nil, err
	}
	commits := make([]review.CommitInfo, 0, len(rng.Commits))
	for _, c := range rng.Commits {
		commits = append(commits, review.CommitInfo{SHA: c.SHA, Subject: c.Subject})
	}
	return commits, nil
}

// headOf 在分支头列表里取一条分支的提交；没有这条分支返回空串。
func headOf(heads []gitkit.Head, branch string) string {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return ""
	}
	for _, h := range heads {
		if h.Name == branch {
			return h.SHA
		}
	}
	return ""
}

// missingHostData 列出机器宿主这一轮缺的宿主数据字段名（create / ready 用同一套名字）。
func missingHostData(head, baseSHA string, commits int) []string {
	var missing []string
	if strings.TrimSpace(head) == "" {
		missing = append(missing, "head_sha")
	}
	if strings.TrimSpace(baseSHA) == "" {
		missing = append(missing, "base_sha")
	}
	if commits == 0 {
		missing = append(missing, "commits")
	}
	return missing
}

// ── 视图映射 ────────────────────────────────────────────────────────────────

// reviewNames 是 CtlReview 里显示用的名字索引（一次查询取回项目、Agent 与任务）。
type reviewNames struct {
	agents   map[string]string
	projects map[string]string
	issues   map[string]reviewIssueRef
}

type reviewIssueRef struct {
	title string
	stage string
}

func (n *reviewNames) agent(id string) string {
	if n == nil || id == "" {
		return ""
	}
	return n.agents[id]
}

func (n *reviewNames) project(id string) string {
	if n == nil || id == "" {
		return ""
	}
	return n.projects[id]
}

func (n *reviewNames) issue(id string) reviewIssueRef {
	if n == nil || id == "" {
		return reviewIssueRef{}
	}
	return n.issues[id]
}

// loadReviewNames 读一次关联行（项目 / Agent / 任务），供 CtlReview 里的名字字段使用。
func loadReviewNames(ctx context.Context, userID int64) (*reviewNames, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, reviewNameKinds)
	if err != nil {
		return nil, err
	}
	names := &reviewNames{
		agents:   map[string]string{},
		projects: map[string]string{},
		issues:   map[string]reviewIssueRef{},
	}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindAgent:
			var p syncwire.AgentPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				names.agents[row.SyncID] = p.Name
			}
		case sync_entity.KindProject:
			var p syncwire.ProjectPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				names.projects[row.SyncID] = p.Name
			}
		case sync_entity.KindIssue:
			var p syncwire.IssuePayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				names.issues[row.SyncID] = reviewIssueRef{title: p.Title, stage: p.Stage}
			}
		}
	}
	return names, nil
}

// toCtlReviewDetail 在主体视图上补齐详情才有的轮次、动态、对话串与普通评论。
func toCtlReviewDetail(d *review_svc.DetailResult, names *reviewNames) *agentrewire.CtlReview {
	out := toCtlReview(d.Review, names)

	out.Rounds = make([]*agentrewire.CtlReviewRound, 0, len(d.Rounds))
	for _, rd := range d.Rounds {
		out.Rounds = append(out.Rounds, toCtlRound(rd, d, names))
	}
	out.Activities = make([]*agentrewire.CtlReviewActivity, 0, len(d.Activities))
	for _, a := range d.Activities {
		out.Activities = append(out.Activities, toCtlActivity(a, names))
	}
	out.Threads = make([]*agentrewire.CtlReviewThread, 0, len(d.Threads))
	for _, t := range d.Threads {
		out.Threads = append(out.Threads, toCtlThread(t, names))
	}
	out.Comments = toCtlComments(d.PlainComments, names)
	return out
}

// toCtlReview 把审阅主体翻成 CtlReview（列表与详情共用；详情再补轮次等）。
func toCtlReview(v review_svc.ReviewView, names *reviewNames) *agentrewire.CtlReview {
	// Number（桌面端的本机编号）在这里恒为空：server 没有这个编号，由桌面端按自己的序列填。
	out := &agentrewire.CtlReview{
		Id:            v.SyncID,
		ShortId:       v.ShortID,
		Project:       &agentrewire.CtlReviewProject{Id: v.ProjectSyncID, Name: names.project(v.ProjectSyncID)},
		Title:         v.Title,
		SourceBranch:  v.SourceBranch,
		BaseBranch:    v.BaseBranch,
		Status:        v.Status,
		Round:         int32(v.Round),
		HeadSha:       v.HeadSHA,
		ApprovedHead:  v.ApprovedHead,
		MergedSha:     v.MergedSHA,
		MergeMethod:   v.MergeMethod,
		UpstreamState: v.UpstreamState,
		UpstreamError: v.UpstreamError,
		Origin:        toCtlOrigin(v, names),
		Reviewers:     toCtlReviewers(v.Reviewers, names),
		CreatedAt:     v.Createtime,
		UpdatedAt:     v.Updatetime,
	}
	// 宿主只在带代码时存在；没有代码的审阅没有宿主、分支与合并。
	if v.HostKind != review.HostNone {
		out.Host = &agentrewire.CtlReviewHost{
			Kind:              v.HostKind,
			DeviceFingerprint: v.HostDeviceFingerprint,
			Path:              v.HostPath,
		}
	}
	if v.IssueSyncID != "" {
		ref := names.issue(v.IssueSyncID)
		out.Issue = &agentrewire.CtlReviewIssue{Id: v.IssueSyncID, Title: ref.title, Stage: ref.stage}
	}
	return out
}

// toCtlOrigin 翻发起方。来源会话非空时按契约 C5 的 UI 规则显示为 session（桌面端与网页端
// 同一口径，agrctl 的输出也是同一个视图）。
func toCtlOrigin(v review_svc.ReviewView, names *reviewNames) *agentrewire.CtlReviewOrigin {
	kind := v.OriginKind
	if v.OriginConversation != "" {
		kind = review.OriginSession
	}
	return &agentrewire.CtlReviewOrigin{
		Kind:              kind,
		AgentSyncId:       v.OriginAgentSyncID,
		AgentName:         names.agent(v.OriginAgentSyncID),
		Conversation:      v.OriginConversation,
		Title:             v.OriginTitle,
		DeviceFingerprint: v.OriginDeviceFingerprint,
	}
}

func toCtlReviewers(in []review.Reviewer, names *reviewNames) []*agentrewire.CtlReviewReviewer {
	out := make([]*agentrewire.CtlReviewReviewer, 0, len(in))
	for _, r := range in {
		out = append(out, &agentrewire.CtlReviewReviewer{
			Kind:              r.Kind,
			AgentSyncId:       r.AgentSyncID,
			AgentName:         names.agent(r.AgentSyncID),
			Conversation:      r.Conversation,
			DeviceFingerprint: r.DeviceFingerprint,
			Verdict:           r.Verdict,
			VerdictRound:      int32(r.VerdictRound),
		})
	}
	return out
}

// toCtlRound 翻一轮交付。当前轮用详情里的完成清单视图（带本轮的变化与标记），更早的轮次
// 只有当轮的原始条目——标记与变化只对眼前这一轮有意义。
func toCtlRound(rd review_svc.RoundView, d *review_svc.DetailResult, names *reviewNames) *agentrewire.CtlReviewRound {
	commits := make([]*agentrewire.CtlReviewCommit, 0, len(rd.Commits))
	for _, c := range rd.Commits {
		commits = append(commits, &agentrewire.CtlReviewCommit{Sha: c.SHA, Subject: c.Subject})
	}
	var checklist []*agentrewire.CtlReviewChecklistItem
	if rd.Round == d.Review.Round {
		checklist = toCtlChecklistViews(d.Checklist, names)
	} else {
		checklist = toCtlChecklistItems(rd.Checklist, names)
	}
	return &agentrewire.CtlReviewRound{
		Round:       int32(rd.Round),
		HeadSha:     rd.HeadSHA,
		BaseSha:     rd.BaseSHA,
		Commits:     commits,
		At:          rd.At,
		Note:        rd.Note,
		Attachments: toCtlAttachments(rd.Attachments),
		Checklist:   checklist,
	}
}

func toCtlChecklistViews(in []review.ChecklistItemView, names *reviewNames) []*agentrewire.CtlReviewChecklistItem {
	out := make([]*agentrewire.CtlReviewChecklistItem, 0, len(in))
	for _, v := range in {
		item := toCtlChecklistItem(v.Item, names)
		item.Change = v.Change
		item.Mark = v.EffectiveMark
		item.KeptApproved = v.KeptApproved
		out = append(out, item)
	}
	return out
}

func toCtlChecklistItems(in []review.ChecklistItem, names *reviewNames) []*agentrewire.CtlReviewChecklistItem {
	out := make([]*agentrewire.CtlReviewChecklistItem, 0, len(in))
	for _, it := range in {
		out = append(out, toCtlChecklistItem(it, names))
	}
	return out
}

func toCtlChecklistItem(it review.ChecklistItem, names *reviewNames) *agentrewire.CtlReviewChecklistItem {
	var evidence []*agentrewire.CtlReviewChecklistEvidence
	if len(it.Evidence) > 0 {
		evidence = make([]*agentrewire.CtlReviewChecklistEvidence, 0, len(it.Evidence))
		for _, e := range it.Evidence {
			evidence = append(evidence, &agentrewire.CtlReviewChecklistEvidence{Kind: e.Kind, Ref: e.Ref, Label: e.Label})
		}
	}
	return &agentrewire.CtlReviewChecklistItem{
		Id:       it.ID,
		Title:    it.Title,
		Note:     it.Note,
		State:    it.State,
		Reason:   it.Reason,
		Evidence: evidence,
	}
}

func toCtlActivity(a review_svc.ActivityView, names *reviewNames) *agentrewire.CtlReviewActivity {
	commits := make([]*agentrewire.CtlReviewCommit, 0, len(a.Commits))
	for _, c := range a.Commits {
		commits = append(commits, &agentrewire.CtlReviewCommit{Sha: c.SHA, Subject: c.Subject})
	}
	return &agentrewire.CtlReviewActivity{
		Id:               a.SyncID,
		Kind:             a.Kind,
		ActorKind:        a.ActorKind,
		ActorAgentSyncId: a.ActorAgentSyncID,
		ActorName:        names.agent(a.ActorAgentSyncID),
		At:               a.At,
		Round:            int32(a.Round),
		HeadSha:          a.HeadSHA,
		BaseSha:          a.BaseSHA,
		Commits:          commits,
		Verdict:          a.Verdict,
		CommentCount:     int32(a.CommentCount),
		Summary:          a.Summary,
		FixAgentSyncId:   a.FixAgentSyncID,
		MergeMethod:      a.MergeMethod,
		MergedSha:        a.MergedSHA,
		Ok:               a.OK,
		Reason:           a.Reason,
		Attachments:      toCtlAttachments(a.Attachments),
		ToAgentSyncId:    a.ToAgentSyncID,
		ToAgentName:      names.agent(a.ToAgentSyncID),
	}
}

func toCtlThread(t review_svc.ThreadView, names *reviewNames) *agentrewire.CtlReviewThread {
	return &agentrewire.CtlReviewThread{
		Id:               t.SyncID,
		Round:            int32(t.Round),
		Anchor:           t.Anchor,
		Path:             t.Path,
		Side:             t.Side,
		StartLine:        int32(t.StartLine),
		EndLine:          int32(t.EndLine),
		Snippet:          t.Snippet,
		Resolved:         t.Resolved,
		Draft:            t.Draft,
		Comments:         toCtlComments(t.Comments, names),
		CreatedAt:        t.Createtime,
		UpdatedAt:        t.Updatetime,
		AttachmentSha256: t.AttachmentSHA256,
		X:                t.X,
		Y:                t.Y,
		ItemId:           t.ItemID,
	}
}

func toCtlComments(in []review_svc.CommentView, names *reviewNames) []*agentrewire.CtlReviewComment {
	out := make([]*agentrewire.CtlReviewComment, 0, len(in))
	for _, c := range in {
		out = append(out, &agentrewire.CtlReviewComment{
			Id:               c.SyncID,
			ThreadId:         c.ThreadSyncID,
			ActorKind:        c.ActorKind,
			ActorAgentSyncId: c.ActorAgentSyncID,
			ActorName:        names.agent(c.ActorAgentSyncID),
			Body:             c.Body,
			Attachments:      toCtlAttachments(c.Attachments),
			CreatedAt:        c.Createtime,
		})
	}
	return out
}

func toCtlAttachment(a review_svc.AttachmentView) *agentrewire.CtlAttachment {
	return &agentrewire.CtlAttachment{
		Id:     a.ID,
		Sha256: a.SHA256,
		Name:   a.Name,
		Mime:   a.MIME,
		Size:   a.Size,
		Width:  int32(a.Width),
		Height: int32(a.Height),
	}
}

func toCtlAttachments(in []review_svc.AttachmentView) []*agentrewire.CtlAttachment {
	out := make([]*agentrewire.CtlAttachment, 0, len(in))
	for _, a := range in {
		out = append(out, toCtlAttachment(a))
	}
	return out
}

func toCtlDeliveries(in []review_svc.Delivery) []*agentrewire.CtlReviewDelivery {
	out := make([]*agentrewire.CtlReviewDelivery, 0, len(in))
	for _, d := range in {
		out = append(out, &agentrewire.CtlReviewDelivery{
			Role:              d.Role,
			Conversation:      d.Conversation,
			DeviceFingerprint: d.DeviceFingerprint,
			AgentSyncId:       d.AgentSyncID,
			ProjectSyncId:     d.ProjectSyncID,
			Text:              d.Text,
			CommentId:         d.CommentID,
		})
	}
	return out
}

// ── 请求 → 服务输入 ──────────────────────────────────────────────────────────

func fromCtlReviewers(in []*agentrewire.CtlReviewReviewer) []review.Reviewer {
	out := make([]review.Reviewer, 0, len(in))
	for _, r := range in {
		out = append(out, review.Reviewer{
			Kind:              r.GetKind(),
			AgentSyncID:       r.GetAgentSyncId(),
			Conversation:      r.GetConversation(),
			DeviceFingerprint: r.GetDeviceFingerprint(),
		})
	}
	return out
}

func fromCtlAttachments(in []*agentrewire.CtlAttachment) []review_svc.AttachmentRefInput {
	out := make([]review_svc.AttachmentRefInput, 0, len(in))
	for _, a := range in {
		out = append(out, review_svc.AttachmentRefInput{
			SHA256: a.GetSha256(),
			Name:   a.GetName(),
			MIME:   a.GetMime(),
			Width:  int(a.GetWidth()),
			Height: int(a.GetHeight()),
		})
	}
	return out
}

func fromCtlChecklist(in []*agentrewire.CtlReviewChecklistItem) []review.ChecklistItem {
	out := make([]review.ChecklistItem, 0, len(in))
	for _, it := range in {
		item := review.ChecklistItem{
			ID:     it.GetId(),
			Title:  it.GetTitle(),
			Note:   it.GetNote(),
			State:  it.GetState(),
			Reason: it.GetReason(),
		}
		for _, e := range it.GetEvidence() {
			item.Evidence = append(item.Evidence, review.Evidence{Kind: e.GetKind(), Ref: e.GetRef(), Label: e.GetLabel()})
		}
		out = append(out, item)
	}
	return out
}

func fromCtlCommits(in []*agentrewire.CtlReviewCommit) []review.CommitInfo {
	out := make([]review.CommitInfo, 0, len(in))
	for _, c := range in {
		out = append(out, review.CommitInfo{SHA: c.GetSha(), Subject: c.GetSubject()})
	}
	return out
}
