package workspace_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

func (w *Workspace) ListWebApps(
	c *gin.Context, _ *api.ListWebAppsRequest,
) (*api.ListWebAppsResponse, error) {
	rows, err := workspace_svc.Default().ListWebApps(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	items := make([]api.WebAppItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, api.WebAppItem{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.UpdatedAt,
			Payload:   row.Payload,
		})
	}
	return &api.ListWebAppsResponse{WebApps: items}, nil
}

func (w *Workspace) DeleteWebApp(
	c *gin.Context, req *api.DeleteWebAppRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().DeleteWebApp(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}
