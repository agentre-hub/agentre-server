package agent_session_svc

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// ── 一条会话与别的会话的关系（规格 2026-12-22-app-panels「关联」）──
//
// 派发记录由桌面端写进同步对象，这里只读；「同一份代码」按承载机器与会话目录就地算，目录只参与
// 比较（R19），不进视图、错误或日志。

// RelatedSession 是关系另一头的那条会话。零值 = 它没有保存在当前账号里：标识与标题都不给。
type RelatedSession struct {
	ConversationID string
	// Title 为空 = 那条会话还没有标题。
	Title     string
	AgentName string
}

// DispatchView 是一条派发记录，Peer 是对方。
type DispatchView struct {
	SyncID string
	Peer   RelatedSession
	Method string
	Status string
	// StartedAt 是派发的时刻（Unix 毫秒）；DurationMs 到结束为止，还没结束的算到现在。
	StartedAt  int64
	DurationMs int64
}

// SharingView 是同一台机器、同一个会话目录里正在跑的另一条会话。
type SharingView struct {
	RelatedSession
	// Status 取 running / waiting（等用户答复）。
	Status string
}

type SessionRelationsView struct {
	DispatchedBy []DispatchView
	Dispatched   []DispatchView
	Sharing      []SharingView
}

// SessionRelationsSvc 读一条会话的派发记录与「同一份代码」；userID 一律来自鉴权上下文。
type SessionRelationsSvc interface {
	// SessionRelations：这条会话没有保存在当前账号里时三组都为空。没有目录可比与没有别的会话在
	// 跑，交回的都是空的 Sharing，调用方分不出是哪一种。
	SessionRelations(ctx context.Context, userID int64, conversationID string) (SessionRelationsView, error)
}

var defaultRelations SessionRelationsSvc = New()

func Relations() SessionRelationsSvc     { return defaultRelations }
func SetRelations(s SessionRelationsSvc) { defaultRelations = s }

func (s *sessionReadSvc) SessionRelations(
	ctx context.Context, userID int64, conversationID string,
) (SessionRelationsView, error) {
	out := SessionRelationsView{DispatchedBy: []DispatchView{}, Dispatched: []DispatchView{}, Sharing: []SharingView{}}
	rows, err := sync_repo.SyncObject().ListSessionDispatches(ctx, userID, conversationID)
	if err != nil {
		return out, err
	}
	type dispatch struct {
		syncID string
		syncwire.SessionDispatchPayload
	}
	var dispatches []dispatch
	ids := []string{conversationID}
	for _, row := range rows {
		d := dispatch{syncID: row.SyncID}
		if json.Unmarshal([]byte(row.Payload), &d.SessionDispatchPayload) != nil {
			continue
		}
		dispatches = append(dispatches, d)
		for _, id := range []string{d.DispatcherConversationID, d.DispatchedConversationID} {
			if id != "" && id != conversationID {
				ids = append(ids, id)
			}
		}
	}
	summaries, err := agent_session_repo.Cleanup().ListSavedByConversationIDs(ctx, userID, ids)
	if err != nil {
		return out, err
	}
	saved := make(map[string]*agent_session_entity.SessionSummary, len(summaries))
	for _, row := range summaries {
		saved[row.ConversationID] = row
	}
	self := saved[conversationID]
	if self == nil {
		return out, nil
	}
	sharing, err := sharingDirectory(ctx, userID, self)
	if err != nil {
		return out, err
	}
	names, err := agentNames(ctx, userID, append(summaries, sharing...))
	if err != nil {
		return out, err
	}
	related := func(row *agent_session_entity.SessionSummary) RelatedSession {
		if row == nil {
			return RelatedSession{}
		}
		return RelatedSession{ConversationID: row.ConversationID, Title: row.Title, AgentName: names[row.AgentSyncID]}
	}

	now := time.Now().UnixMilli()
	for _, d := range dispatches {
		view := DispatchView{
			SyncID: d.syncID, Method: d.Method, Status: d.Status,
			StartedAt: d.StartedAt, DurationMs: dispatchDuration(d.SessionDispatchPayload, now),
		}
		if d.DispatchedConversationID == conversationID {
			view.Peer = related(saved[d.DispatcherConversationID])
			out.DispatchedBy = append(out.DispatchedBy, view)
			continue
		}
		view.Peer = related(saved[d.DispatchedConversationID])
		out.Dispatched = append(out.Dispatched, view)
	}
	for _, row := range sharing {
		status := "running"
		if row.WaitingForInput {
			status = "waiting"
		}
		out.Sharing = append(out.Sharing, SharingView{RelatedSession: related(row), Status: status})
	}
	return out, nil
}

// sharingDirectory 取与 self 同一台机器、同一个目录里正在跑的其他会话。「正在跑」与索引的「运行中」
// 是同一个判据；机器或目录不知道时没有可比的，不拿项目之类的去猜。
func sharingDirectory(
	ctx context.Context, userID int64, self *agent_session_entity.SessionSummary,
) ([]*agent_session_entity.SessionSummary, error) {
	if self.MachineFingerprint == "" || self.Cwd == "" {
		return nil, nil
	}
	running, err := agent_session_repo.Summary().ListSummariesPage(ctx, agent_session_repo.SummaryPageQuery{
		SummaryQuery: agent_session_repo.SummaryQuery{
			UserID: userID, Attention: agent_session_repo.AttentionRunning, MachineFingerprint: &self.MachineFingerprint,
		},
	})
	if err != nil {
		return nil, err
	}
	var out []*agent_session_entity.SessionSummary
	for _, row := range running {
		if row.ConversationID != self.ConversationID && row.Cwd == self.Cwd {
			out = append(out, row)
		}
	}
	return out, nil
}

// agentNames 取这些会话的 Agent 名字；已删除的 Agent 不在结果里。
func agentNames(
	ctx context.Context, userID int64, sessions []*agent_session_entity.SessionSummary,
) (map[string]string, error) {
	var ids []string
	seen := map[string]bool{"": true}
	for _, row := range sessions {
		if !seen[row.AgentSyncID] {
			seen[row.AgentSyncID] = true
			ids = append(ids, row.AgentSyncID)
		}
	}
	names := map[string]string{}
	if len(ids) == 0 {
		return names, nil
	}
	rows, err := sync_repo.SyncObject().FindMany(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	for id, row := range rows {
		var agent syncwire.AgentPayload
		if row.Kind == sync_entity.KindAgent && !row.IsDeleted() && json.Unmarshal([]byte(row.Payload), &agent) == nil {
			names[id] = agent.Name
		}
	}
	return names, nil
}

func dispatchDuration(p syncwire.SessionDispatchPayload, now int64) int64 {
	if p.StartedAt <= 0 {
		return 0
	}
	end := p.FinishedAt
	if end <= 0 {
		end = now
	}
	return max(end-p.StartedAt, 0)
}
