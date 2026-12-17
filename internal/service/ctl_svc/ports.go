package ctl_svc

import (
	"context"
	"io"

	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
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

// ReviewWriter 是审阅的全部读写路径（review_svc 结构性满足它）。ctl 只做传输与视图映射，
// 状态机、轮次演进、审阅者裁决与拒绝条件都在 review_svc / pkg/syncwire/review 里。
type ReviewWriter interface {
	List(ctx context.Context, q review_svc.ListQuery) (*review_svc.ListResult, error)
	Get(ctx context.Context, userID int64, ref string) (*review_svc.DetailResult, error)
	Create(ctx context.Context, in review_svc.CreateInput) (*review_svc.MutationResult, error)
	Patch(ctx context.Context, in review_svc.PatchInput) (*review_svc.MutationResult, error)
	Ready(ctx context.Context, in review_svc.ReadyInput) (*review_svc.MutationResult, error)
	Submit(ctx context.Context, in review_svc.SubmitInput) (*review_svc.MutationResult, error)
	Close(ctx context.Context, userID int64, ref string) (*review_svc.MutationResult, error)
	Reopen(ctx context.Context, userID int64, ref string) (*review_svc.MutationResult, error)
	Merged(ctx context.Context, in review_svc.MergedInput) (*review_svc.MutationResult, error)
	Upstream(ctx context.Context, in review_svc.UpstreamInput) (*review_svc.MutationResult, error)
	CreateThread(ctx context.Context, in review_svc.CreateThreadInput) (*review_svc.ThreadMutationResult, error)
	UpdateThread(ctx context.Context, in review_svc.UpdateThreadInput) (*review_svc.ThreadMutationResult, error)
	CreateComment(ctx context.Context, in review_svc.CreateCommentInput) (*review_svc.CommentMutationResult, error)
	SetMark(ctx context.Context, in review_svc.SetMarkInput) (*review_svc.MutationResult, error)
}

// AttachmentStore 是审阅附件的内容存储（attachment_svc 结构性满足它）。
type AttachmentStore interface {
	Upload(ctx context.Context, accountID int64, sha256Hex string, contentLength int64, body io.Reader) (*attachment_svc.UploadResult, error)
	Open(ctx context.Context, accountID int64, sha256Hex string) (*attachment_svc.OpenedAttachment, error)
	Resolve(ctx context.Context, accountID int64, ref string) (string, error)
	StagingDir(accountID int64) string
}

// GitHost 是托管仓库的读与合并路径（git_repo_svc 结构性满足它）。机器宿主不在这里：
// 那台机器上的 diff 与合并由 agrctl 经中继完成，server 只收结论。
type GitHost interface {
	List(ctx context.Context, userID int64) ([]git_repo_svc.RepoView, error)
	Heads(ctx context.Context, userID int64, projectSyncID string) (*git_repo_svc.HeadsResult, error)
	Range(ctx context.Context, userID int64, projectSyncID, base, head string, direct bool) (*git_repo_svc.RangeResult, error)
	Merge(ctx context.Context, userID int64, projectSyncID string, in git_repo_svc.MergeInput) (*git_repo_svc.MergeResult, error)
}

// AutomationWriter 是自动化定义的写路径（automation_svc.Definitions() 结构性满足它）。
// server 执行器不写脚本、不跑自动化，只把定义落进 sync_objects。
type AutomationWriter interface {
	Create(ctx context.Context, userID int64, fields map[string]any) (*automation_svc.AutomationWriteResult, error)
	Update(ctx context.Context, userID int64, syncID string, fields map[string]any) (*automation_svc.AutomationWriteResult, error)
	Delete(ctx context.Context, userID int64, syncID string) (*automation_svc.AutomationWriteResult, error)
}
