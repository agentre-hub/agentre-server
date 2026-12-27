package issue_svc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/agent_session_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// ── 会话 ↔ 任务的关联（规格 2026-12-22-app-panels「关联」）──
//
// 关联是一种同步对象（kind=session_issue_link），桌面端与控制台都能增删，走看板同一条写通道。
// 账号内自然键是（会话, 任务）：写之前在账号序列锁里按键查一次，同一对只留一行。它从不改变
// 任务的阶段。
//
// 只有保存在当前账号里的会话有关联：没保存的读到空、写入当「不存在」拒掉。会话保存与否在写入
// 事务里判，删除会话也在同一把锁里撤名单（saved_session_svc），两者不会交错出一条指向已删会话
// 的关联。

// SessionIssueView 是一条会话关联的一个任务。
type SessionIssueView struct {
	SyncID string
	Title  string
	Stage  string
	// OtherSessionCount 是另外还有几条已保存的会话关联了它。
	OtherSessionCount int
}

// SessionIssueCandidate 是「关联任务」弹层里的一项。
type SessionIssueCandidate struct {
	SyncID string
	Title  string
	Stage  string
	Linked bool
}

// SessionLinkSvc 是会话与任务关联的服务面；userID 一律来自鉴权上下文。
type SessionLinkSvc interface {
	// ListSessionIssues 列出这条会话关联的任务，先关联的在前；已删除的任务不列。
	ListSessionIssues(ctx context.Context, userID int64, conversationID string) ([]SessionIssueView, error)
	// SearchSessionIssues 按关键词找可关联的任务：范围是会话所属项目及其子项目，会话不属于
	// 任何项目时是全部任务。
	SearchSessionIssues(ctx context.Context, userID int64, conversationID, keyword string) ([]SessionIssueCandidate, error)
	// LinkSessionIssue 关联一个已有任务，交回这条关联；已经关联着时交回现有那条、什么都不写。
	LinkSessionIssue(ctx context.Context, userID int64, conversationID, issueSyncID string) (*workspace_svc.OrgWriteResult, error)
	// CreateSessionIssue 在「待办」新建一个任务并关联，交回新任务。title 为空时用会话的标题；
	// 任务归会话所属的项目。
	CreateSessionIssue(ctx context.Context, userID int64, conversationID, title string) (*workspace_svc.OrgWriteResult, error)
	// UnlinkSessionIssue 取消关联；本来就没有时不是错误。
	UnlinkSessionIssue(ctx context.Context, userID int64, conversationID, issueSyncID string) error
}

var defaultSessionLinks SessionLinkSvc = New()

func SessionLinks() SessionLinkSvc     { return defaultSessionLinks }
func SetSessionLinks(s SessionLinkSvc) { defaultSessionLinks = s }

// sessionLinkKinds 是列出关联那一次取数的类型。
var sessionLinkKinds = []string{sync_entity.KindIssue, syncwire.KindSessionIssueLink}

func (s *issueBoardSvc) ListSessionIssues(
	ctx context.Context, userID int64, conversationID string,
) ([]SessionIssueView, error) {
	out := []SessionIssueView{}
	saved, err := sessionSaved(ctx, userID, conversationID)
	if err != nil || !saved {
		return out, err
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, sessionLinkKinds)
	if err != nil {
		return nil, err
	}
	issues := map[string]IssueCardView{}
	linkedAt := map[string]int64{}
	others := map[string][]string{} // 任务 → 关联了它的别的会话
	for _, row := range rows {
		switch row.Kind {
		case sync_entity.KindIssue:
			issues[row.SyncID] = toIssueCardView(row, nil)
		case syncwire.KindSessionIssueLink:
			var p syncwire.SessionIssueLinkPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			if p.ConversationID == conversationID {
				linkedAt[p.IssueSyncID] = row.Createtime
			} else {
				others[p.IssueSyncID] = append(others[p.IssueSyncID], p.ConversationID)
			}
		}
	}
	var asked []string
	for issueSyncID := range linkedAt {
		if card, ok := issues[issueSyncID]; ok {
			out = append(out, SessionIssueView{SyncID: card.SyncID, Title: card.Title, Stage: card.Stage})
			asked = append(asked, others[issueSyncID]...)
		}
	}
	stillSaved, err := agent_session_repo.Cleanup().ListSavedByConversationIDs(ctx, userID, asked)
	if err != nil {
		return nil, err
	}
	savedIDs := make(map[string]bool, len(stillSaved))
	for _, sess := range stillSaved {
		savedIDs[sess.ConversationID] = true
	}
	for i := range out {
		for _, id := range others[out[i].SyncID] {
			if savedIDs[id] {
				out[i].OtherSessionCount++
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].SyncID, out[j].SyncID
		if linkedAt[a] != linkedAt[b] {
			return linkedAt[a] < linkedAt[b]
		}
		return a < b
	})
	return out, nil
}

func (s *issueBoardSvc) SearchSessionIssues(
	ctx context.Context, userID int64, conversationID, keyword string,
) ([]SessionIssueCandidate, error) {
	out := []SessionIssueCandidate{}
	sess, err := savedSession(ctx, userID, conversationID)
	if err != nil || sess == nil {
		return out, err
	}
	query := IssueBoardQuery{UserID: userID, Keyword: strings.TrimSpace(keyword)}
	if sess.ProjectSyncID != "" {
		query.Scope, query.ProjectSyncID = IssueScopeProject, sess.ProjectSyncID
	}
	board, err := s.Board(ctx, query)
	if err != nil {
		return nil, err
	}
	links, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{syncwire.KindSessionIssueLink})
	if err != nil {
		return nil, err
	}
	linked := map[string]bool{}
	for _, row := range links {
		var p syncwire.SessionIssueLinkPayload
		if json.Unmarshal([]byte(row.Payload), &p) == nil && p.ConversationID == conversationID {
			linked[p.IssueSyncID] = true
		}
	}
	for _, card := range board.Issues {
		out = append(out, SessionIssueCandidate{
			SyncID: card.SyncID, Title: card.Title, Stage: card.Stage, Linked: linked[card.SyncID],
		})
	}
	return out, nil
}

func (s *issueBoardSvc) LinkSessionIssue(
	ctx context.Context, userID int64, conversationID, issueSyncID string,
) (*workspace_svc.OrgWriteResult, error) {
	var res *workspace_svc.OrgWriteResult
	err := boardWrite(ctx, userID, func(ctx context.Context) (int64, error) {
		saved, err := sessionSaved(ctx, userID, conversationID)
		if err != nil {
			return 0, err
		}
		if !saved {
			return 0, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
		}
		if _, err := lockBoardRow(ctx, userID, sync_entity.KindIssue, issueSyncID); err != nil {
			return 0, err
		}
		existing, err := liveSessionLink(ctx, userID, conversationID, issueSyncID)
		if err != nil {
			return 0, err
		}
		if existing != nil {
			res = &workspace_svc.OrgWriteResult{SyncID: existing.SyncID, Version: existing.Version}
			return 0, nil
		}
		payload, err := json.Marshal(syncwire.SessionIssueLinkPayload{
			ConversationID: conversationID, IssueSyncID: issueSyncID,
		})
		if err != nil {
			return 0, err
		}
		now := boardNow()
		row := &sync_entity.SyncObject{
			UserID: userID, Kind: syncwire.KindSessionIssueLink, SyncID: orgwrite.NewSyncID(now),
			ScopeSyncID: syncwire.SessionIssueLinkKey(conversationID, issueSyncID),
			Payload:     string(payload), Createtime: now,
		}
		if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
			return 0, err
		}
		res = &workspace_svc.OrgWriteResult{SyncID: row.SyncID, Version: row.Version}
		return row.Version, nil
	})
	if err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info("issue_svc.LinkSessionIssue: session linked to an issue from web",
		zap.Int64("userId", userID), zap.String("conversationId", conversationID),
		zap.String("issueSyncId", issueSyncID), zap.String("syncId", res.SyncID))
	return res, nil
}

func (s *issueBoardSvc) CreateSessionIssue(
	ctx context.Context, userID int64, conversationID, title string,
) (*workspace_svc.OrgWriteResult, error) {
	sess, err := savedSession(ctx, userID, conversationID)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = sess.Title
	}
	var res *workspace_svc.OrgWriteResult
	// 建任务与关联是一次用户操作：并成一个事务，不留下建好了却没关联上的任务。
	err = orgwrite.WithBatch(ctx, userID, func(ctx context.Context) error {
		var err error
		if res, err = s.CreateIssue(ctx, IssueWriteInput{UserID: userID, Fields: map[string]any{
			"title": title, "stage": issueStageTodo, "project_sync_id": sess.ProjectSyncID,
		}}); err != nil {
			return err
		}
		_, err = s.LinkSessionIssue(ctx, userID, conversationID, res.SyncID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (s *issueBoardSvc) UnlinkSessionIssue(
	ctx context.Context, userID int64, conversationID, issueSyncID string,
) error {
	return boardWrite(ctx, userID, func(ctx context.Context) (int64, error) {
		row, err := liveSessionLink(ctx, userID, conversationID, issueSyncID)
		if err != nil || row == nil {
			return 0, err
		}
		version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
		if err != nil {
			return 0, err
		}
		_, err = sync_repo.SyncObject().Tombstone(ctx, row.ID, version, boardNow())
		return version, err
	})
}

// liveSessionLink 按自然键取这一对存活的关联，没有时为 nil。
func liveSessionLink(
	ctx context.Context, userID int64, conversationID, issueSyncID string,
) (*sync_entity.SyncObject, error) {
	key := sync_repo.NaturalKey{
		Kind: syncwire.KindSessionIssueLink, ScopeSyncID: syncwire.SessionIssueLinkKey(conversationID, issueSyncID),
	}
	live, err := sync_repo.SyncObject().FindLiveByNaturalKeys(ctx, userID, []sync_repo.NaturalKey{key})
	if err != nil {
		return nil, err
	}
	return live[key], nil
}

func sessionSaved(ctx context.Context, userID int64, conversationID string) (bool, error) {
	row, err := agent_session_repo.Save().FindByIdentity(ctx, userID, conversationID)
	return row != nil, err
}

// savedSession 取这条已保存会话的标题与项目，没保存时为 nil。
func savedSession(
	ctx context.Context, userID int64, conversationID string,
) (*agent_session_svc.SavedSessionSummaryView, error) {
	views, err := agent_session_svc.SessionRead().LookupSaved(ctx, userID, []string{conversationID})
	if err != nil || len(views) == 0 {
		return nil, err
	}
	return &views[0], nil
}
