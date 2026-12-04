package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// Devices 交出后台设备清单的一页（规格 2026-12-03「设备」）：搜索、类型/状态/版本
// 筛选、分页，外加版本分布与最新发布（页面据此标旧版本）。
func (a *Admin) Devices(c *gin.Context, req *api.DevicesRequest) (*api.DevicesResponse, error) {
	page, err := a.svc.Devices(c.Request.Context(), admin_svc.DeviceQuery{
		Q:       req.Q,
		Kind:    req.Kind,
		Status:  req.Status,
		Version: req.Version,
		Page:    req.Page,
		Size:    req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.DevicesResponse{
		Items:    make([]api.AdminDeviceItem, 0, len(page.Items)),
		Total:    page.Total,
		Versions: make([]api.DeviceVersionCount, 0, len(page.Versions)),
		Latest:   api.LatestRelease{Known: page.Latest.Known, Version: page.Latest.Version},
	}
	for _, item := range page.Items {
		resp.Items = append(resp.Items, api.AdminDeviceItem{
			ID:       item.ID,
			Name:     item.Name,
			Kind:     item.Kind,
			Platform: item.Platform,
			Version:  item.Version,
			Owner: api.DeviceOwner{
				ID: item.Owner.ID, Name: item.Owner.Name, Email: item.Owner.Email,
			},
			Online:     item.Online,
			LastSeenAt: item.LastSeenAt,
			CreatedAt:  item.CreatedAt,
		})
	}
	for _, v := range page.Versions {
		resp.Versions = append(resp.Versions, api.DeviceVersionCount{
			Kind: v.Kind, Version: v.Version, Count: v.Count,
		})
	}
	return resp, nil
}
