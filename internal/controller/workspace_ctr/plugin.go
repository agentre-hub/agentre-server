package workspace_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

func (w *Workspace) ListPlugins(
	c *gin.Context, _ *api.ListPluginsRequest,
) (*api.ListPluginsResponse, error) {
	list, err := workspace_svc.Default().ListPlugins(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	items := make([]api.PluginItem, 0, len(list.Plugins))
	for _, row := range list.Plugins {
		items = append(items, api.PluginItem{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.UpdatedAt,
			Payload:   row.Payload,
		})
	}
	owners := make([]api.PluginUIOwnerItem, 0, len(list.UIOwners))
	for _, o := range list.UIOwners {
		owners = append(owners, api.PluginUIOwnerItem{Placement: o.Claim.Placement, Name: o.Claim.Name, SyncID: o.SyncID})
	}
	return &api.ListPluginsResponse{Plugins: items, UIOwners: owners}, nil
}

func (w *Workspace) CreatePlugin(
	c *gin.Context, req *api.CreatePluginRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().CreatePlugin(c.Request.Context(), workspace_svc.PluginCreateInput{
		UserID:  ginctx.UserID(c),
		Payload: req.Payload,
	})
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}

func (w *Workspace) UpdatePlugin(
	c *gin.Context, req *api.UpdatePluginRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().UpdatePlugin(c.Request.Context(), workspace_svc.PluginUpdateInput{
		UserID:                 ginctx.UserID(c),
		SyncID:                 req.SyncID,
		ExpectedVersion:        req.ExpectedVersion,
		Name:                   req.Name,
		Version:                req.Version,
		Description:            req.Description,
		Icon:                   req.Icon,
		Enabled:                req.Enabled,
		Source:                 req.Source,
		Manifest:               req.Manifest,
		Config:                 req.Config,
		Placement:              req.Placement,
		ToolModes:              req.ToolModes,
		AgentSyncIDs:           req.AgentSyncIDs,
		AutoGrant:              req.AutoGrant,
		ExcludedAgentSyncIDs:   req.ExcludedAgentSyncIDs,
		Link:                   req.Link,
		RemovePersonExternalID: req.RemovePersonExternalID,
	})
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}

func (w *Workspace) DeletePlugin(
	c *gin.Context, req *api.DeletePluginRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().DeletePlugin(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}

func (w *Workspace) ListPluginSources(
	c *gin.Context, _ *api.ListPluginSourcesRequest,
) (*api.ListPluginSourcesResponse, error) {
	rows, err := workspace_svc.Default().ListPluginSources(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	items := make([]api.PluginSourceItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, api.PluginSourceItem{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.UpdatedAt,
			Payload:   row.Payload,
		})
	}
	return &api.ListPluginSourcesResponse{Sources: items}, nil
}

func (w *Workspace) CreatePluginSource(
	c *gin.Context, req *api.CreatePluginSourceRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().CreatePluginSource(c.Request.Context(), workspace_svc.PluginSourceCreateInput{
		UserID: ginctx.UserID(c),
		Name:   req.Name,
		URL:    req.URL,
		Ref:    req.Ref,
	})
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}

func (w *Workspace) DeletePluginSource(
	c *gin.Context, req *api.DeletePluginSourceRequest,
) (*api.OrgWriteResponse, error) {
	res, err := workspace_svc.Default().DeletePluginSource(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	return &api.OrgWriteResponse{SyncID: res.SyncID, Version: res.Version}, nil
}
