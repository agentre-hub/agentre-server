package workspace

import "github.com/cago-frame/cago/server/mux"

// ---------- 会话之间的关系（规格 2026-12-22-app-panels「关联」）----------
//
// 只读：派发记录只由桌面端写。对方会话没有保存在当前账号里时，那一项不带 conversation_id 与
// title。会话目录只在服务端参与比较，不进响应。

// SessionRelationsRequest 取一条会话的派发记录，以及同一份代码上正在跑的其他会话。
type SessionRelationsRequest struct {
	mux.Meta       `path:"/v1/workspace/session-relations" method:"GET"`
	ConversationID string `form:"conversation_id" binding:"required,uuid"`
}

type SessionDispatchItem struct {
	SyncID         string `json:"sync_id"`
	ConversationID string `json:"conversation_id,omitempty"`
	Title          string `json:"title,omitempty"`
	AgentName      string `json:"agent_name,omitempty"`
	// Method / Status 取 syncwire 的 DispatchMethod* / DispatchStatus*。
	Method    string `json:"method"`
	Status    string `json:"status"`
	StartedAt int64  `json:"started_at"`
	// DurationMs 到结束为止；还没结束的算到现在。
	DurationMs int64 `json:"duration_ms"`
}

// SharingSessionItem 是同一台设备、同一个会话目录里正在跑的另一条会话。Status 取 running / waiting。
type SharingSessionItem struct {
	ConversationID string `json:"conversation_id"`
	Title          string `json:"title,omitempty"`
	AgentName      string `json:"agent_name,omitempty"`
	Status         string `json:"status"`
}

type SessionRelationsResponse struct {
	DispatchedBy []SessionDispatchItem `json:"dispatched_by"`
	Dispatched   []SessionDispatchItem `json:"dispatched"`
	Sharing      []SharingSessionItem  `json:"sharing"`
}
