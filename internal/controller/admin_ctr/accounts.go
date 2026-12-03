package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// Accounts 交出后台账号清单的一页（规格 2026-12-03「账号」）。self 由服务层按
// 当前管理员判定，这里只把操作者 id 传下去。
func (a *Admin) Accounts(c *gin.Context, req *api.AccountsRequest) (*api.AccountsResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	page, err := a.svc.Accounts(c.Request.Context(), actor.ID, admin_svc.AccountQuery{
		Q:      req.Q,
		Status: req.Status,
		Role:   req.Role,
		Page:   req.Page,
		Size:   req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.AccountsResponse{
		Items: make([]api.AccountItem, 0, len(page.Items)),
		Total: page.Total,
	}
	for _, item := range page.Items {
		resp.Items = append(resp.Items, api.AccountItem{
			ID:           item.ID,
			Name:         item.Name,
			Email:        item.Email,
			AvatarURL:    item.AvatarURL,
			Status:       item.Status,
			IsAdmin:      item.IsAdmin,
			Self:         item.Self,
			DeviceCount:  item.DeviceCount,
			StorageBytes: item.StorageBytes,
			LastOnline: api.AccountLastOnline{
				Online: item.LastOnline.Online,
				At:     item.LastOnline.At,
			},
			CreatedAt: item.CreatedAt,
		})
	}
	return resp, nil
}
