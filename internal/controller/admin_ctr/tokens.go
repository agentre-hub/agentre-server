package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// Tokens 交出后台个人令牌清单的一页（规格 2026-12-03「连接 · 个人令牌」）。
func (a *Admin) Tokens(c *gin.Context, req *api.TokensRequest) (*api.TokensResponse, error) {
	page, err := a.svc.Tokens(c.Request.Context(), admin_svc.TokenQuery{
		Page: req.Page,
		Size: req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.TokensResponse{
		Items: make([]api.AdminTokenItem, 0, len(page.Items)),
		Total: page.Total,
	}
	for _, item := range page.Items {
		resp.Items = append(resp.Items, api.AdminTokenItem{
			ID:   item.ID,
			Name: item.Name,
			Account: api.TokenAccount{
				ID: item.Account.ID, Name: item.Account.Name, Email: item.Account.Email,
			},
			CreatedAt:  item.CreatedAt,
			LastUsedAt: item.LastUsedAt,
			ExpiresAt:  item.ExpiresAt,
		})
	}
	return resp, nil
}

// RevokeToken 吊销一枚个人令牌（规格 2026-12-03「连接」）：效果与所有者在控制台吊销
// 相同，token 立即不再解析成调用方身份。审计由服务层在同一个事务里写入。
func (a *Admin) RevokeToken(c *gin.Context, req *api.RevokeTokenRequest) (
	*api.RevokeTokenResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.RevokeToken(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.RevokeTokenResponse{Revoked: true}, nil
}
