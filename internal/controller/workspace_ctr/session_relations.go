package workspace_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/agent_session_svc"
)

// SessionRelations 取一条会话的派发记录与同一份代码上在跑的其他会话。
func (w *Workspace) SessionRelations(
	c *gin.Context, req *api.SessionRelationsRequest,
) (*api.SessionRelationsResponse, error) {
	view, err := agent_session_svc.Relations().SessionRelations(c.Request.Context(), ginctx.UserID(c), req.ConversationID)
	if err != nil {
		return nil, err
	}
	resp := &api.SessionRelationsResponse{
		DispatchedBy: dispatchItems(view.DispatchedBy),
		Dispatched:   dispatchItems(view.Dispatched),
		Sharing:      make([]api.SharingSessionItem, 0, len(view.Sharing)),
	}
	for _, v := range view.Sharing {
		resp.Sharing = append(resp.Sharing, api.SharingSessionItem{
			ConversationID: v.ConversationID, Title: v.Title, AgentName: v.AgentName, Status: v.Status,
		})
	}
	return resp, nil
}

func dispatchItems(views []agent_session_svc.DispatchView) []api.SessionDispatchItem {
	out := make([]api.SessionDispatchItem, 0, len(views))
	for _, v := range views {
		out = append(out, api.SessionDispatchItem{
			SyncID: v.SyncID, ConversationID: v.Peer.ConversationID, Title: v.Peer.Title, AgentName: v.Peer.AgentName,
			Method: v.Method, Status: v.Status, StartedAt: v.StartedAt, DurationMs: v.DurationMs,
		})
	}
	return out
}
