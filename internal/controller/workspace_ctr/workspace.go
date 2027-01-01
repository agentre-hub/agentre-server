// Package workspace_ctr 是 web 控制台两屏只读端点的控制器层：取调用方账号、转成
// service 入参、把视图对象转回响应结构，不做任何判定。
package workspace_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/workspace"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

type Workspace struct{}

func New() *Workspace { return &Workspace{} }

func (w *Workspace) ListAgents(c *gin.Context, req *api.ListAgentsRequest) (*api.ListAgentsResponse, error) {
	agents, err := workspace_svc.Default().ListAccountAgents(
		c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	resp := &api.ListAgentsResponse{Agents: make([]api.AgentItem, 0, len(agents))}
	for _, a := range agents {
		item := api.AgentItem{
			SyncID: a.SyncID, Name: a.Name, AvatarColor: a.AvatarColor,
			AvatarIcon: a.AvatarIcon, ProjectSyncIDs: a.ProjectSyncIDs,
			DepartmentName: a.DepartmentName, Engine: engineItem(a.Engine),
			EngineFollows: a.EngineFollows, Runnable: a.Runnable,
			EffectiveModel: api.OrgAgentEffectiveModelItem{
				ProviderKey: a.EffectiveModel.ProviderKey, ModelKey: a.EffectiveModel.ModelKey,
				ModelName: a.EffectiveModel.ModelName, CLIModel: a.EffectiveModel.CLIModel,
			},
			EffectiveReasoningEffort: a.EffectiveReasoningEffort,
		}
		resp.Agents = append(resp.Agents, item)
	}
	return resp, nil
}

func (w *Workspace) DispatchTarget(c *gin.Context, req *api.DispatchTargetRequest) (*api.DispatchTargetResponse, error) {
	plan, err := workspace_svc.Default().WebDispatchPlan(
		c.Request.Context(), workspace_svc.WebDispatchPlanInput{
			UserID: ginctx.UserID(c), AgentSyncID: req.AgentSyncID, ProjectSyncID: req.ProjectSyncID,
			Device: req.Device, EngineSyncID: req.EngineSyncID,
		})
	if err != nil {
		return nil, err
	}
	resp := &api.DispatchTargetResponse{
		AgentSyncID: plan.AgentSyncID, Found: plan.Found, ChosenBy: plan.ChosenBy,
		Engine:   engineItem(plan.Engine),
		Devices:  make([]api.DispatchDeviceItem, 0, len(plan.Devices)),
		Projects: make([]api.ProjectItem, 0, len(plan.Projects)),
		EffectiveModel: api.OrgAgentEffectiveModelItem{
			ProviderKey: plan.EffectiveModel.ProviderKey, ModelKey: plan.EffectiveModel.ModelKey,
			ModelName: plan.EffectiveModel.ModelName, CLIModel: plan.EffectiveModel.CLIModel,
		},
		EffectiveReasoningEffort: plan.EffectiveReasoningEffort,
	}
	for _, d := range plan.Devices {
		resp.Devices = append(resp.Devices, dispatchDeviceItem(d))
	}
	if ch := plan.Chosen; ch != nil {
		resp.Chosen = &api.DispatchChoiceItem{
			DeviceFingerprint: ch.DeviceFingerprint, DeviceID: ch.DeviceID, DeviceName: ch.DeviceName,
			Kind: ch.Kind, Cwd: ch.Cwd, EngineSyncID: ch.EngineSyncID, Runtime: ch.Runtime,
		}
	}
	for _, p := range plan.Projects {
		resp.Projects = append(resp.Projects,
			api.ProjectItem{SyncID: p.SyncID, Name: p.Name, Configured: p.Configured})
	}
	return resp, nil
}

// dispatchDeviceItem 把一台设备的派发判定换成应答项；派发计划与引擎配置「各设备上」共用。
func dispatchDeviceItem(d workspace_svc.DispatchDeviceView) api.DispatchDeviceItem {
	r := d.Reason
	// labels 恒为数组：通过的设备与没缺标签的原因给 []，不给 null。
	labels := r.Labels
	if labels == nil {
		labels = []string{}
	}
	return api.DispatchDeviceItem{
		DeviceID: d.DeviceID, DeviceFingerprint: d.Fingerprint, DeviceName: d.Name, Kind: d.Kind,
		Eligible: d.Eligible, Chosen: d.Chosen,
		Reason: api.DispatchReasonItem{
			Code: r.Code, LastSeen: r.LastSeen, Runtime: r.Runtime, Labels: labels,
			Project: r.Project, Provider: r.Provider, Engine: r.Engine,
		},
	}
}

// EngineProfileAvailability 是引擎配置编辑框「各设备上」：这份配置在每台参与派发的设备上能不能跑。
func (w *Workspace) EngineProfileAvailability(
	c *gin.Context, req *api.EngineProfileAvailabilityRequest,
) (*api.EngineProfileAvailabilityResponse, error) {
	devices, err := workspace_svc.Default().EngineProfileAvailability(
		c.Request.Context(), ginctx.UserID(c), req.EngineSyncID)
	if err != nil {
		return nil, err
	}
	resp := &api.EngineProfileAvailabilityResponse{
		Devices: make([]api.EngineProfileDeviceItem, 0, len(devices)),
	}
	for _, d := range devices {
		resp.Devices = append(resp.Devices, api.EngineProfileDeviceItem{
			DispatchDeviceItem: dispatchDeviceItem(d.DispatchDeviceView), Version: d.Version,
		})
	}
	return resp, nil
}

func (w *Workspace) DeviceDetail(c *gin.Context, req *api.DeviceDetailRequest) (*api.DeviceDetailResponse, error) {
	detail, err := workspace_svc.Default().DeviceDetail(c.Request.Context(), ginctx.UserID(c), req.DeviceID)
	if err != nil {
		return nil, err
	}
	resp := &api.DeviceDetailResponse{
		DeviceID: detail.DeviceID, Kind: detail.Kind,
		Projects: make([]api.ProjectItem, 0, len(detail.Projects)),
	}
	for _, ra := range detail.RunnableAgents {
		resp.RunnableAgents = append(resp.RunnableAgents,
			api.RunnableAgentItem{SyncID: ra.SyncID, Name: ra.Name, Rank: ra.Rank})
	}
	for _, p := range detail.Projects {
		resp.Projects = append(resp.Projects, api.ProjectItem{SyncID: p.SyncID, Name: p.Name, Configured: p.Configured})
	}
	return resp, nil
}

// ListProjectMachines 回「这个项目在每台机器上落在哪」（项目设置的「机器与路径」）。
// **agentred 逐条带路径正文**——「路径不下发」唯一收窄的一处，见 api 那一侧的注释；
// 桌面端只回布尔。
func (w *Workspace) ListProjectMachines(
	c *gin.Context, req *api.ProjectMachinesRequest,
) (*api.ProjectMachinesResponse, error) {
	machines, err := workspace_svc.Default().ProjectMachines(
		c.Request.Context(), ginctx.UserID(c), req.ProjectSyncID)
	if err != nil {
		return nil, err
	}
	resp := &api.ProjectMachinesResponse{Machines: make([]api.ProjectMachineItem, 0, len(machines))}
	for _, m := range machines {
		resp.Machines = append(resp.Machines, api.ProjectMachineItem{
			DeviceID: m.DeviceID, DeviceName: m.DeviceName, Kind: m.Kind,
			Fingerprint: m.Fingerprint, Online: m.Online, Configured: m.Configured,
			Path: m.Path, LocationSyncID: m.LocationSyncID, IsDefault: m.IsDefault,
		})
	}
	return resp, nil
}

// ListProjects 回账号的项目树（会话索引的项目轴组头）。
func (w *Workspace) ListProjects(c *gin.Context, req *api.AccountProjectsRequest) (*api.AccountProjectsResponse, error) {
	projects, err := workspace_svc.Default().AccountProjects(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	resp := &api.AccountProjectsResponse{Projects: make([]api.ProjectNodeItem, 0, len(projects))}
	for _, p := range projects {
		item := api.ProjectNodeItem{
			SyncID: p.SyncID, Name: p.Name, Icon: p.Icon, Color: p.Color,
			Description: p.Description, ParentSyncID: p.ParentSyncID, SortOrder: p.SortOrder,
			Configured: p.Configured, DefaultDeviceFingerprint: p.DefaultDeviceFingerprint,
		}
		for _, m := range p.Members {
			item.Members = append(item.Members,
				api.ProjectMemberItem{SyncID: m.SyncID, AgentSyncID: m.AgentSyncID})
		}
		resp.Projects = append(resp.Projects, item)
	}
	return resp, nil
}

func engineItem(e workspace_svc.DispatchEngineView) api.DispatchEngineItem {
	return api.DispatchEngineItem{SyncID: e.SyncID, Name: e.Name, Runtime: e.Runtime}
}
