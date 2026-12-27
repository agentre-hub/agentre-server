package workspace

import "github.com/cago-frame/cago/server/mux"

// ---------- 会话 ↔ 任务的关联（规格 2026-12-22-app-panels「关联」）----------
//
// 关联是同步对象，桌面端与控制台都能增删。会话用 conversation_id 认；没有保存在当前账号里的
// 会话，读到空、写入当「不存在」拒掉。响应只有任务自己的标识、标题与阶段。

// SessionIssuesRequest 列出一条会话关联的任务，先关联的在前。
type SessionIssuesRequest struct {
	mux.Meta       `path:"/v1/workspace/session-issues" method:"GET"`
	ConversationID string `form:"conversation_id" binding:"required,uuid"`
}

type SessionIssueItem struct {
	SyncID string `json:"sync_id"`
	Title  string `json:"title"`
	Stage  string `json:"stage"`
	// OtherSessionCount 是另外还有几条已保存的会话关联了它。
	OtherSessionCount int `json:"other_session_count"`
}

type SessionIssuesResponse struct {
	Issues []SessionIssueItem `json:"issues"`
}

// SessionIssueCandidatesRequest 找可以关联的任务：范围是会话所属项目及其子项目，会话不属于任何
// 项目时是全部任务。
type SessionIssueCandidatesRequest struct {
	mux.Meta       `path:"/v1/workspace/session-issues/candidates" method:"GET"`
	ConversationID string `form:"conversation_id" binding:"required,uuid"`
	Keyword        string `form:"keyword" binding:"omitempty,max=200"`
}

type SessionIssueCandidateItem struct {
	SyncID string `json:"sync_id"`
	Title  string `json:"title"`
	Stage  string `json:"stage"`
	Linked bool   `json:"linked"`
}

type SessionIssueCandidatesResponse struct {
	Issues []SessionIssueCandidateItem `json:"issues"`
}

// LinkSessionIssueRequest 关联一个已有任务，回执是这条关联；已经关联着时回现有那条。
type LinkSessionIssueRequest struct {
	mux.Meta       `path:"/v1/workspace/session-issues" method:"POST"`
	ConversationID string `json:"conversation_id" binding:"required,uuid"`
	IssueSyncID    string `json:"issue_sync_id" binding:"required,max=255"`
}

// CreateSessionIssueRequest 在「待办」新建一个任务并关联，回执是新任务。Title 为空时用会话的
// 标题。
type CreateSessionIssueRequest struct {
	mux.Meta       `path:"/v1/workspace/session-issues/create" method:"POST"`
	ConversationID string `json:"conversation_id" binding:"required,uuid"`
	Title          string `json:"title" binding:"omitempty,max=500"`
}

// UnlinkSessionIssueRequest 取消关联；本来就没有时同样成功。
type UnlinkSessionIssueRequest struct {
	mux.Meta       `path:"/v1/workspace/session-issues/delete" method:"POST"`
	ConversationID string `json:"conversation_id" binding:"required,uuid"`
	IssueSyncID    string `json:"issue_sync_id" binding:"required,max=255"`
}

type UnlinkSessionIssueResponse struct{}
