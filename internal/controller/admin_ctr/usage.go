package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
)

// Usage 交出全站存储合计与占用最多的账号（规格 2026-12-03「用量」）。数字由服务层
// 按需计算并缓存，这里只把结果映射成契约。
func (a *Admin) Usage(c *gin.Context, _ *api.UsageRequest) (*api.UsageResponse, error) {
	view, err := a.svc.Usage(c.Request.Context())
	if err != nil {
		return nil, err
	}
	resp := &api.UsageResponse{
		ComputedAt:        view.ComputedAt,
		SyncBytes:         view.SyncBytes,
		SavedSessions:     view.SavedSessions,
		SavedSessionBytes: view.SavedSessionBytes,
		GitBytes:          view.GitBytes,
		TotalBytes:        view.TotalBytes,
		Top:               make([]api.UsageTopItem, 0, len(view.Top)),
	}
	for _, item := range view.Top {
		resp.Top = append(resp.Top, api.UsageTopItem{
			Account: api.UsageAccount{
				ID: item.Account.ID, Name: item.Account.Name, Email: item.Account.Email,
			},
			SyncBytes:         item.SyncBytes,
			SavedSessions:     item.SavedSessions,
			SavedSessionBytes: item.SavedSessionBytes,
			GitBytes:          item.GitBytes,
			TotalBytes:        item.TotalBytes,
		})
	}
	return resp, nil
}
