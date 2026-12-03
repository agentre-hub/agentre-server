package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// PortForwards 交出后台端口转发清单的一页（规格 2026-12-03「连接 · 端口转发」）。
func (a *Admin) PortForwards(c *gin.Context, req *api.PortForwardsRequest) (
	*api.PortForwardsResponse, error) {
	page, err := a.svc.PortForwards(c.Request.Context(), admin_svc.PortForwardQuery{
		Page: req.Page,
		Size: req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.PortForwardsResponse{
		Enabled:    page.Enabled,
		BaseDomain: page.BaseDomain,
		Items:      make([]api.AdminPortForwardItem, 0, len(page.Items)),
		Total:      page.Total,
	}
	for _, item := range page.Items {
		resp.Items = append(resp.Items, api.AdminPortForwardItem{
			ID:     item.ID,
			Prefix: item.Prefix,
			Account: api.ForwardAccount{
				ID: item.Account.ID, Name: item.Account.Name, Email: item.Account.Email,
			},
			Device:    api.ForwardDevice{ID: item.Device.ID, Name: item.Device.Name},
			CreatedAt: item.CreatedAt,
		})
	}
	return resp, nil
}

// ClosePortForward 关闭一条端口转发链接（规格 2026-12-03「连接」）：删掉那一行，已经
// 打开的转发页在下一个请求上就失效。审计由服务层在同一个事务里写入。
func (a *Admin) ClosePortForward(c *gin.Context, req *api.ClosePortForwardRequest) (
	*api.ClosePortForwardResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.ClosePortForward(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.ClosePortForwardResponse{Closed: true}, nil
}
