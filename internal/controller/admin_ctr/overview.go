package admin_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
)

// OverviewStats 交出概览的四个统计（规格 2026-12-03「概览」）。
func (a *Admin) OverviewStats(c *gin.Context, _ *api.OverviewStatsRequest) (*api.OverviewStatsResponse, error) {
	view, err := a.svc.Stats(c.Request.Context())
	if err != nil {
		return nil, err
	}
	return &api.OverviewStatsResponse{
		Accounts: api.OverviewAccountCounts{Total: view.Accounts.Total, New7d: view.Accounts.New7d},
		Devices:  api.OverviewDeviceCounts{Online: view.Devices.Online, Total: view.Devices.Total},
		Forwards: view.Forwards,
		Banned:   view.Banned,
	}, nil
}

// OverviewVersions 交出客户端版本分布与最新发布。
func (a *Admin) OverviewVersions(
	c *gin.Context, _ *api.OverviewVersionsRequest,
) (*api.OverviewVersionsResponse, error) {
	view, err := a.svc.Versions(c.Request.Context())
	if err != nil {
		return nil, err
	}
	resp := &api.OverviewVersionsResponse{
		ReleaseCheck: view.ReleaseCheck,
		Latest:       api.LatestRelease{Known: view.Latest.Known, Version: view.Latest.Version},
		Groups:       make([]api.DeviceVersionCount, 0, len(view.Groups)),
	}
	for _, g := range view.Groups {
		resp.Groups = append(resp.Groups, api.DeviceVersionCount{
			Kind: g.Kind, Version: g.Version, Count: g.Count,
		})
	}
	return resp, nil
}

// OverviewService 交出服务状态。公开地址与「GitHub 是否配好」是部署期事实，由路由
// 装配时交进控制器（见 SetServiceEnv）；OAuth 凭据与密钥本身不经过这一层。
func (a *Admin) OverviewService(
	c *gin.Context, _ *api.OverviewServiceRequest,
) (*api.OverviewServiceResponse, error) {
	view := a.svc.Service(c.Request.Context(), a.serviceEnv)
	return &api.OverviewServiceResponse{
		Version:      view.Version,
		ReleaseCheck: view.ReleaseCheck,
		Latest:       api.LatestRelease{Known: view.Latest.Known, Version: view.Latest.Version},
		DB:           view.DB,
		Redis:        view.Redis,
		PublicURL:    view.PublicURL,
		Key: api.OverviewKeyStatus{
			Configured: view.Key.Configured, Source: view.Key.Source, File: view.Key.File,
		},
		OldKeys: view.OldKeys,
		Github:  view.Github,
	}, nil
}
