// Package engine_ctr 把已鉴权调用方的账号与设备身份接到引擎设置服务。
package engine_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/engine"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
)

type Engine struct{}

func New() *Engine { return &Engine{} }
func (e *Engine) ListProviders(c *gin.Context, _ *api.ListProvidersRequest) (*api.ListProvidersResponse, error) {
	items, err := engine_svc.Default().ListProviders(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	out := make([]api.Provider, 0, len(items))
	for _, p := range items {
		out = append(out, provider(p))
	}
	return &api.ListProvidersResponse{Providers: out}, nil
}
func (e *Engine) ContextWindows(c *gin.Context, req *api.ContextWindowsRequest) (*api.ContextWindowsResponse, error) {
	lengths, err := engine_svc.ContextWindows(c.Request.Context(), req.Models)
	if err != nil {
		return nil, err
	}
	return &api.ContextWindowsResponse{ContextWindows: lengths}, nil
}
func (e *Engine) CreateProvider(c *gin.Context, req *api.CreateProviderRequest) (*api.Provider, error) {
	item, err := engine_svc.Default().CreateProvider(c.Request.Context(), engine_svc.ProviderWriteInput{
		UserID:          ginctx.UserID(c),
		ProviderKey:     "",
		Name:            req.Name,
		Type:            req.Type,
		BaseURL:         req.BaseURL,
		APIKey:          req.APIKey,
		DefaultModelKey: req.DefaultModelKey,
		Models:          providerModels(req.Models),
		Enabled:         req.Enabled,
		Reach:           req.Reach,
	})
	if err != nil {
		return nil, err
	}
	out := provider(*item)
	return &out, nil
}
func (e *Engine) UpdateProvider(c *gin.Context, req *api.UpdateProviderRequest) (*api.Provider, error) {
	item, err := engine_svc.Default().UpdateProvider(c.Request.Context(), engine_svc.ProviderWriteInput{
		UserID:          ginctx.UserID(c),
		ProviderKey:     req.ProviderKey,
		Name:            req.Name,
		Type:            req.Type,
		BaseURL:         req.BaseURL,
		APIKey:          req.APIKey,
		DefaultModelKey: req.DefaultModelKey,
		Models:          providerModels(req.Models),
		Enabled:         req.Enabled,
		Reach:           req.Reach,
	})
	if err != nil {
		return nil, err
	}
	out := provider(*item)
	return &out, nil
}
func (e *Engine) DeleteProvider(c *gin.Context, req *api.DeleteProviderRequest) (*struct{}, error) {
	if err := engine_svc.Default().DeleteProvider(c.Request.Context(), ginctx.UserID(c), req.ProviderKey); err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}
func (e *Engine) CreateProviderModel(c *gin.Context, req *api.CreateProviderModelRequest) (*api.Provider, error) {
	item, err := engine_svc.Default().CreateProviderModel(c.Request.Context(), engine_svc.ModelWriteInput{
		UserID: ginctx.UserID(c), ProviderKey: req.ProviderKey, ModelKey: req.ModelKey,
		ModelID: req.ModelID, Name: req.Name, Enabled: req.Enabled,
		ContextWindow: req.ContextWindow, MaxOutput: req.MaxOutput, TextOnly: req.TextOnly,
	})
	if err != nil {
		return nil, err
	}
	out := provider(*item)
	return &out, nil
}
func (e *Engine) UpdateProviderModel(c *gin.Context, req *api.UpdateProviderModelRequest) (*api.Provider, error) {
	item, err := engine_svc.Default().UpdateProviderModel(c.Request.Context(), engine_svc.ModelWriteInput{
		UserID: ginctx.UserID(c), ProviderKey: req.ProviderKey, ModelKey: req.ModelKey,
		ModelID: req.ModelID, Name: req.Name, Enabled: req.Enabled,
		ContextWindow: req.ContextWindow, MaxOutput: req.MaxOutput, TextOnly: req.TextOnly,
	})
	if err != nil {
		return nil, err
	}
	out := provider(*item)
	return &out, nil
}
func (e *Engine) DeleteProviderModel(c *gin.Context, req *api.DeleteProviderModelRequest) (*api.Provider, error) {
	item, err := engine_svc.Default().DeleteProviderModel(c.Request.Context(), ginctx.UserID(c), req.ProviderKey, req.ModelKey)
	if err != nil {
		return nil, err
	}
	out := provider(*item)
	return &out, nil
}

// providerModels 把请求里的模型档搬成服务层入参；nil 原样保持 nil（「不改这一列」）。
func providerModels(models *[]api.Model) *[]engine_svc.Model {
	if models == nil {
		return nil
	}
	mapped := make([]engine_svc.Model, len(*models))
	for i, m := range *models {
		mapped[i] = engine_svc.Model{ModelKey: m.ModelKey, ModelID: m.ModelID, Name: m.Name, Enabled: m.Enabled, ContextWindow: m.ContextWindow, MaxOutput: m.MaxOutput, TextOnly: m.TextOnly}
	}
	return &mapped
}
func provider(p engine_svc.ProviderView) api.Provider {
	models := make([]api.Model, len(p.Models))
	for i, m := range p.Models {
		models[i] = api.Model{CatalogContextWindow: m.CatalogContextWindow, ModelKey: m.ModelKey, ModelID: m.ModelID, Name: m.Name, Enabled: m.Enabled, ContextWindow: m.ContextWindow, MaxOutput: m.MaxOutput, TextOnly: m.TextOnly}
	}
	return api.Provider{ProviderKey: p.ProviderKey, Name: p.Name, Type: p.Type, BaseURL: p.BaseURL, MaskedTail: p.MaskedTail, DefaultModelKey: p.DefaultModelKey, Enabled: p.Enabled, Models: models, Reach: p.Reach}
}

// Snapshot 先确认「这台设备归调用方且还能用」，再交出这台设备的引擎快照（共享契约
// syncwire.EngineSnapshot，不含 key）。
func (e *Engine) Snapshot(c *gin.Context, _ *api.SnapshotRequest) (*api.SnapshotResponse, error) {
	ctx := c.Request.Context()
	d, err := device_svc.Default().OwnedDevice(ctx, ginctx.UserID(c), ginctx.DeviceID(c))
	if err != nil {
		return nil, err
	}
	return engine_svc.Default().Snapshot(ctx, ginctx.UserID(c), d.Fingerprint)
}

// Lease 向调用方这台设备发一份供应商租约（规格 2026-11-25「凭据 › agentred：按需租用」）。
// 账号与设备只取自凭据；路由组已经挡掉 cli 设备与个人 token，设备类型、归属、「谁能连到」
// 由租约服务判。
func (e *Engine) Lease(c *gin.Context, req *api.LeaseRequest) (*api.LeaseResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return engine_svc.Leases().Issue(c.Request.Context(), engine_svc.LeaseInput{
		UserID: userID, DeviceID: ginctx.DeviceID(c), ProviderKey: req.ProviderKey, Purpose: req.Purpose,
	})
}
