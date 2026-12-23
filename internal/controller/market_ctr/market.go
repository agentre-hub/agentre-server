// Package market_ctr 将 market_svc 的官方目录缓存与账号自定义来源目录暴露为控制台只读端点。
package market_ctr

import (
	"context"

	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/market"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
)

type Market struct{}

func New() *Market { return &Market{} }

func (m *Market) OfficialCatalog(ctx context.Context, _ *api.OfficialCatalogRequest) (*api.OfficialCatalogResponse, error) {
	svc := market_svc.Default()
	if svc == nil {
		return &api.OfficialCatalogResponse{Error: market_svc.ErrorNotConfigured}, nil
	}
	snap, err := svc.OfficialCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return &api.OfficialCatalogResponse{
		Catalog:   snap.Catalog,
		FetchedAt: snap.FetchedAt,
		Error:     snap.Error,
	}, nil
}

func (m *Market) SourceCatalog(c *gin.Context, req *api.SourceCatalogRequest) (*api.SourceCatalogResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc := market_svc.Default()
	if svc == nil {
		return &api.SourceCatalogResponse{Error: market_svc.ErrorNotConfigured}, nil
	}
	snap, err := svc.SourceCatalog(c.Request.Context(), userID, req.SyncID, req.Refresh)
	if err != nil {
		return nil, err
	}
	return &api.SourceCatalogResponse{
		Catalog:   snap.Catalog,
		FetchedAt: snap.FetchedAt,
		Error:     snap.Error,
	}, nil
}
