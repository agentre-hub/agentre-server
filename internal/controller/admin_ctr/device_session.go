package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
)

// RevokeDevice 撤销一台设备（规格 2026-12-03「设备」）：效果与所有者在控制台撤销
// 相同。审计由服务层在撤销之前写入。
func (a *Admin) RevokeDevice(c *gin.Context, req *api.RevokeDeviceRequest) (
	*api.RevokeDeviceResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.RevokeDevice(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.RevokeDeviceResponse{Revoked: true}, nil
}

// EndSession 结束一个账号的一条网页登录（规格 2026-12-03「账号」）。这次请求自己的
// sid 从 cookie 取：服务层靠它拒绝「结束自己正在用的这一条」，答复里没有 sid。
func (a *Admin) EndSession(c *gin.Context, req *api.EndSessionRequest) (
	*api.EndSessionResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	current, _ := c.Cookie(auth_svc.Default().CookieName())
	if err := a.svc.EndSession(
		c.Request.Context(), adminActor(actor), current, req.ID, req.Handle); err != nil {
		return nil, err
	}
	return &api.EndSessionResponse{Ended: true}, nil
}
