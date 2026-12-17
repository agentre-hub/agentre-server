// Package appshare 定义应用分享管理端点的请求与响应契约。
// 浏览器控制台（SessionAuth + CSRF）与桌面端（设备 access token）共用同一组端点。
package appshare

import "github.com/cago-frame/cago/server/mux"

// Share 是一条应用分享对外可见的全部状态，不含密码摘要与网页正文。
type Share struct {
	ID                int64  `json:"id"`
	Kind              string `json:"kind"`
	Ref               string `json:"ref"`
	DeviceFingerprint string `json:"device_fingerprint,omitempty"`
	MappingID         int64  `json:"mapping_id,omitempty"`
	Prefix            string `json:"prefix"`
	URL               string `json:"url"`
	Status            string `json:"status"`
	HasPassword       bool   `json:"has_password"`
	ExpiresAt         int64  `json:"expires_at"`
	OpenCount         int64  `json:"open_count"`
	VisitorAware      bool   `json:"visitor_aware"`
	UsesAgents        bool   `json:"uses_agents"`
	AgentAck          bool   `json:"agent_ack"`
	Title             string `json:"title"`
	ContentSHA256     string `json:"content_sha256"`
	CreatedAt         int64  `json:"created_at"`
	UpdatedAt         int64  `json:"updated_at"`
}

// ListRequest 列出当前账号的全部应用分享。
type ListRequest struct {
	mux.Meta `path:"/v1/app-shares" method:"GET"`
}

type ListResponse struct {
	Shares []Share `json:"shares"`
}

// GetByRefRequest 按 (kind, ref, device_fingerprint) 查询一条分享。
type GetByRefRequest struct {
	mux.Meta          `path:"/v1/app-shares/by-ref" method:"GET"`
	Kind              string `form:"kind" binding:"required"`
	Ref               string `form:"ref" binding:"required"`
	DeviceFingerprint string `form:"device_fingerprint"`
}

type GetByRefResponse struct {
	Share Share `json:"share"`
}

// OpenRequest 创建或重新打开一条分享（已存在且关闭时沿用原地址）。
type OpenRequest struct {
	mux.Meta          `path:"/v1/app-shares" method:"POST"`
	Kind              string `json:"kind" binding:"required"`
	Ref               string `json:"ref" binding:"required"`
	DeviceFingerprint string `json:"device_fingerprint"`
	MappingID         int64  `json:"mapping_id"`
	Title             string `json:"title"`
	Password          string `json:"password"`
	Expiry            string `json:"expiry"`
	VisitorAware      bool   `json:"visitor_aware"`
	UsesAgents        bool   `json:"uses_agents"`
	AgentAck          bool   `json:"agent_ack"`
	HTML              string `json:"html"`
}

type OpenResponse struct {
	Share Share `json:"share"`
}

// UpdateRequest 更新分享配置：开/关、换地址、设/清密码、改有效期、更新标题/映射/确认项或网页内容。
type UpdateRequest struct {
	mux.Meta     `path:"/v1/app-shares/:id" method:"PATCH"`
	ID           int64   `uri:"id" binding:"required"`
	Status       *string `json:"status"`
	RotatePrefix bool    `json:"rotate_prefix"`
	Password     *string `json:"password"`
	Expiry       *string `json:"expiry"`
	Title        *string `json:"title"`
	MappingID    *int64  `json:"mapping_id"`
	VisitorAware *bool   `json:"visitor_aware"`
	UsesAgents   *bool   `json:"uses_agents"`
	AgentAck     *bool   `json:"agent_ack"`
	HTML         *string `json:"html"`
}

type UpdateResponse struct {
	Share Share `json:"share"`
}

// UpdateContentRequest 更新网页应用分享的内容快照（<= 1 MiB），地址不变。
type UpdateContentRequest struct {
	mux.Meta `path:"/v1/app-shares/:id/content" method:"PUT"`
	ID       int64  `uri:"id" binding:"required"`
	HTML     string `json:"html" binding:"required"`
}

type UpdateContentResponse struct {
	Share Share `json:"share"`
}

// DeleteRequest 永久删除一条分享（含网页内容快照）。
type DeleteRequest struct {
	mux.Meta `path:"/v1/app-shares/:id" method:"DELETE"`
	ID       int64 `uri:"id" binding:"required"`
}

type DeleteResponse struct{}
