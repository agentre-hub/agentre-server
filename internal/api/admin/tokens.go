// 后台「连接 · 个人令牌」的契约（规格 2026-12-03「连接」）。
package admin

import "github.com/cago-frame/cago/server/mux"

// 个人令牌清单与吊销的路径。
const (
	TokensPath      = "/v1/admin/tokens"
	TokenRevokePath = "/v1/admin/tokens/:id/revoke"
)

// TokensRequest 读一页个人令牌。分页缺省值由服务层补齐。
type TokensRequest struct {
	mux.Meta `path:"/v1/admin/tokens" method:"GET"`
	Page     int `form:"page" binding:"omitempty,min=1"`
	PageSize int `form:"page_size" binding:"omitempty,min=1"`
}

// TokenAccount 是令牌所属账号的三格身份事实。
type TokenAccount struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// AdminTokenItem 是个人令牌清单的一行：名称、所属账号、创建、最后使用、到期。密钥摘要
// 与范围不在契约里（Hard invariant）。
type AdminTokenItem struct {
	ID         int64        `json:"id"`
	Name       string       `json:"name"`
	Account    TokenAccount `json:"account"`
	CreatedAt  int64        `json:"created_at"`
	LastUsedAt int64        `json:"last_used_at"`
	ExpiresAt  int64        `json:"expires_at"`
}

// TokensResponse 是一页个人令牌与整张表的条数。items 一律是切片而不是 nil。
type TokensResponse struct {
	Items []AdminTokenItem `json:"items"`
	Total int64            `json:"total"`
}

// RevokeTokenRequest 吊销一枚个人令牌。
type RevokeTokenRequest struct {
	mux.Meta `path:"/v1/admin/tokens/:id/revoke" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// RevokeTokenResponse 是吊销成功后的答复。
type RevokeTokenResponse struct {
	Revoked bool `json:"revoked"`
}
