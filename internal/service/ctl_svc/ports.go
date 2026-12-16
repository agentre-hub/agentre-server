package ctl_svc

import (
	"context"

	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

//go:generate mockgen -source ports.go -destination mock_ctl_svc/mock_ports.go

// OrgWriter 是组织面与项目的写路径（workspace_svc 结构性满足它）。
type OrgWriter interface {
	CreateOrgObject(ctx context.Context, in workspace_svc.OrgWriteInput) (*workspace_svc.OrgWriteResult, error)
	UpdateOrgObject(ctx context.Context, in workspace_svc.OrgWriteInput) (*workspace_svc.OrgWriteResult, error)
	DeleteOrgObject(ctx context.Context, in workspace_svc.OrgWriteInput) (*workspace_svc.OrgWriteResult, error)
	SetProjectLocation(ctx context.Context, in workspace_svc.SetProjectLocationInput) (*workspace_svc.OrgWriteResult, error)
}

// EngineWriter 是提供方与模型的写路径（engine_svc 结构性满足它）。
type EngineWriter interface {
	CreateProvider(ctx context.Context, in engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error)
	UpdateProvider(ctx context.Context, in engine_svc.ProviderWriteInput) (*engine_svc.ProviderView, error)
	DeleteProvider(ctx context.Context, userID int64, key string) error
	CreateProviderModel(ctx context.Context, in engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error)
	UpdateProviderModel(ctx context.Context, in engine_svc.ModelWriteInput) (*engine_svc.ProviderView, error)
	DeleteProviderModel(ctx context.Context, userID int64, providerKey, modelKey string) (*engine_svc.ProviderView, error)
}

// ProfileWriter 是引擎配置（ctl 的 engine 资源）的写路径（engine_svc.Profiles() 结构性满足它）。
type ProfileWriter interface {
	CreateEngineProfile(ctx context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error)
	UpdateEngineProfile(ctx context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error)
	DeleteEngineProfile(ctx context.Context, userID int64, syncID string) (*engine_svc.EngineProfileReferences, error)
}

// AutomationWriter 是自动化定义的写路径（automation_svc.Definitions() 结构性满足它）。
// server 执行器不写脚本、不跑自动化，只把定义落进 sync_objects。
type AutomationWriter interface {
	Create(ctx context.Context, userID int64, fields map[string]any) (*automation_svc.AutomationWriteResult, error)
	Update(ctx context.Context, userID int64, syncID string, fields map[string]any) (*automation_svc.AutomationWriteResult, error)
	Delete(ctx context.Context, userID int64, syncID string) (*automation_svc.AutomationWriteResult, error)
}
