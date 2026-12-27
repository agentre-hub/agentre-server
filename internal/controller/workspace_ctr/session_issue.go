package workspace_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/issue_svc"
)

// SessionIssues 列出一条会话关联的任务。
func (w *Workspace) SessionIssues(c *gin.Context, req *api.SessionIssuesRequest) (*api.SessionIssuesResponse, error) {
	views, err := issue_svc.SessionLinks().ListSessionIssues(c.Request.Context(), ginctx.UserID(c), req.ConversationID)
	if err != nil {
		return nil, err
	}
	resp := &api.SessionIssuesResponse{Issues: make([]api.SessionIssueItem, 0, len(views))}
	for _, v := range views {
		resp.Issues = append(resp.Issues, api.SessionIssueItem{
			SyncID: v.SyncID, Title: v.Title, Stage: v.Stage, OtherSessionCount: v.OtherSessionCount,
		})
	}
	return resp, nil
}

// SessionIssueCandidates 找可以关联到这条会话的任务。
func (w *Workspace) SessionIssueCandidates(
	c *gin.Context, req *api.SessionIssueCandidatesRequest,
) (*api.SessionIssueCandidatesResponse, error) {
	views, err := issue_svc.SessionLinks().SearchSessionIssues(
		c.Request.Context(), ginctx.UserID(c), req.ConversationID, req.Keyword)
	if err != nil {
		return nil, err
	}
	resp := &api.SessionIssueCandidatesResponse{Issues: make([]api.SessionIssueCandidateItem, 0, len(views))}
	for _, v := range views {
		resp.Issues = append(resp.Issues, api.SessionIssueCandidateItem{
			SyncID: v.SyncID, Title: v.Title, Stage: v.Stage, Linked: v.Linked,
		})
	}
	return resp, nil
}

// LinkSessionIssue 关联一个已有任务。
func (w *Workspace) LinkSessionIssue(c *gin.Context, req *api.LinkSessionIssueRequest) (*api.OrgWriteResponse, error) {
	return issueWriteResponse(issue_svc.SessionLinks().LinkSessionIssue(
		c.Request.Context(), ginctx.UserID(c), req.ConversationID, req.IssueSyncID))
}

// CreateSessionIssue 新建一个任务并关联。
func (w *Workspace) CreateSessionIssue(c *gin.Context, req *api.CreateSessionIssueRequest) (*api.OrgWriteResponse, error) {
	return issueWriteResponse(issue_svc.SessionLinks().CreateSessionIssue(
		c.Request.Context(), ginctx.UserID(c), req.ConversationID, req.Title))
}

// UnlinkSessionIssue 取消关联。
func (w *Workspace) UnlinkSessionIssue(
	c *gin.Context, req *api.UnlinkSessionIssueRequest,
) (*api.UnlinkSessionIssueResponse, error) {
	if err := issue_svc.SessionLinks().UnlinkSessionIssue(
		c.Request.Context(), ginctx.UserID(c), req.ConversationID, req.IssueSyncID); err != nil {
		return nil, err
	}
	return &api.UnlinkSessionIssueResponse{}, nil
}
