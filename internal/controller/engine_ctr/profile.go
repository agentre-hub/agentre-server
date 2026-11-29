package engine_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/engine"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
)

// 引擎配置与每设备 CLI 路径的浏览器端点：账号一律取自会话，控制器只做形状搬运。

func (e *Engine) ListEngineProfiles(c *gin.Context, _ *api.ListEngineProfilesRequest) (*api.ListEngineProfilesResponse, error) {
	items, err := engine_svc.Profiles().ListEngineProfiles(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	out := make([]api.EngineProfile, 0, len(items))
	for _, p := range items {
		out = append(out, engineProfile(p))
	}
	return &api.ListEngineProfilesResponse{Profiles: out}, nil
}

func (e *Engine) GetEngineProfile(c *gin.Context, req *api.GetEngineProfileRequest) (*api.EngineProfile, error) {
	item, err := engine_svc.Profiles().GetEngineProfile(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	return engineProfileOrErr(item, err)
}

func (e *Engine) CreateEngineProfile(c *gin.Context, req *api.CreateEngineProfileRequest) (*api.EngineProfile, error) {
	item, err := engine_svc.Profiles().CreateEngineProfile(c.Request.Context(), engine_svc.EngineProfileWriteInput{
		UserID: ginctx.UserID(c), Type: req.Type, Name: req.Name, ProviderKey: req.ProviderKey, ModelKey: req.ModelKey,
		Config: req.Config, EnvJSON: req.EnvJSON, ReasoningEffort: req.ReasoningEffort,
	})
	return engineProfileOrErr(item, err)
}

// UpdateEngineProfile 不带类型：类型不可改，修改请求里就没有这个字段。
func (e *Engine) UpdateEngineProfile(c *gin.Context, req *api.UpdateEngineProfileRequest) (*api.EngineProfile, error) {
	item, err := engine_svc.Profiles().UpdateEngineProfile(c.Request.Context(), engine_svc.EngineProfileWriteInput{
		UserID: ginctx.UserID(c), SyncID: req.SyncID, Name: req.Name, ProviderKey: req.ProviderKey, ModelKey: req.ModelKey,
		Config: req.Config, EnvJSON: req.EnvJSON, ReasoningEffort: req.ReasoningEffort,
	})
	return engineProfileOrErr(item, err)
}

func (e *Engine) DeleteEngineProfile(c *gin.Context, req *api.DeleteEngineProfileRequest) (*api.DeleteEngineProfileResponse, error) {
	refs, err := engine_svc.Profiles().DeleteEngineProfile(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	return &api.DeleteEngineProfileResponse{References: engineProfileRefs(refs)}, nil
}

func (e *Engine) EngineProfileReferences(c *gin.Context, req *api.EngineProfileReferencesRequest) (*api.EngineProfileReferences, error) {
	refs, err := engine_svc.Profiles().EngineProfileReferences(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	if err != nil {
		return nil, err
	}
	out := engineProfileRefs(refs)
	return &out, nil
}

func (e *Engine) SetAccountDefaultEngineProfile(c *gin.Context, req *api.SetAccountDefaultEngineProfileRequest) (*api.EngineProfile, error) {
	item, err := engine_svc.Profiles().SetAccountDefaultEngineProfile(c.Request.Context(), ginctx.UserID(c), req.SyncID)
	return engineProfileOrErr(item, err)
}

func (e *Engine) ListDeviceCLIPaths(c *gin.Context, _ *api.ListDeviceCLIPathsRequest) (*api.ListDeviceCLIPathsResponse, error) {
	items, err := engine_svc.Profiles().ListDeviceCLIPaths(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	out := make([]api.DeviceCLIPath, 0, len(items))
	for _, p := range items {
		out = append(out, api.DeviceCLIPath{Runtime: p.Runtime, Fingerprint: p.Fingerprint, CLIPath: p.CLIPath})
	}
	return &api.ListDeviceCLIPathsResponse{CLIPaths: out}, nil
}

func (e *Engine) SetDeviceCLIPath(c *gin.Context, req *api.SetDeviceCLIPathRequest) (*api.DeviceCLIPath, error) {
	item, err := engine_svc.Profiles().SetDeviceCLIPath(c.Request.Context(), engine_svc.DeviceCLIPathWriteInput{
		UserID: ginctx.UserID(c), Runtime: req.Runtime, Fingerprint: req.Fingerprint, CLIPath: req.CLIPath,
	})
	if err != nil {
		return nil, err
	}
	return &api.DeviceCLIPath{Runtime: item.Runtime, Fingerprint: item.Fingerprint, CLIPath: item.CLIPath}, nil
}

func (e *Engine) ListDevicePrefs(c *gin.Context, _ *api.ListDevicePrefsRequest) (*api.DevicePrefsResponse, error) {
	return devicePrefsOrErr(engine_svc.Profiles().ListDevicePrefs(c.Request.Context(), ginctx.UserID(c)))
}

func (e *Engine) ReorderDevices(c *gin.Context, req *api.ReorderDevicesRequest) (*api.DevicePrefsResponse, error) {
	return devicePrefsOrErr(engine_svc.Profiles().ReorderDevices(c.Request.Context(), ginctx.UserID(c), req.Fingerprints))
}

func (e *Engine) SetDeviceLabels(c *gin.Context, req *api.SetDeviceLabelsRequest) (*api.DevicePrefsResponse, error) {
	return devicePrefsOrErr(engine_svc.Profiles().SetDeviceLabels(c.Request.Context(), ginctx.UserID(c), req.Fingerprint, req.Labels))
}

func devicePrefsOrErr(items []engine_svc.DevicePrefView, err error) (*api.DevicePrefsResponse, error) {
	if err != nil {
		return nil, err
	}
	out := &api.DevicePrefsResponse{Devices: make([]api.DevicePref, 0, len(items))}
	for _, d := range items {
		labels := d.Labels
		if labels == nil {
			labels = []string{}
		}
		out.Devices = append(out.Devices, api.DevicePref{
			DeviceID: d.DeviceID, Fingerprint: d.Fingerprint, Name: d.Name, Kind: d.Kind, Labels: labels,
		})
	}
	return out, nil
}

func engineProfileOrErr(item *engine_svc.EngineProfileView, err error) (*api.EngineProfile, error) {
	if err != nil {
		return nil, err
	}
	out := engineProfile(*item)
	return &out, nil
}

func engineProfile(p engine_svc.EngineProfileView) api.EngineProfile {
	return api.EngineProfile{
		SyncID: p.SyncID, Name: p.Name, Type: p.Type, ProviderKey: p.ProviderKey, ModelKey: p.ModelKey,
		EnvJSON: p.EnvJSON, ReasoningEffort: p.ReasoningEffort, Config: p.Config,
		AccountDefault: p.AccountDefault, AgentCount: p.AgentCount,
	}
}

func engineProfileRefs(refs *engine_svc.EngineProfileReferences) api.EngineProfileReferences {
	out := api.EngineProfileReferences{
		Agents:      make([]api.EngineProfileRef, 0, len(refs.Agents)),
		Departments: make([]api.EngineProfileRef, 0, len(refs.Departments)),
	}
	for _, r := range refs.Agents {
		out.Agents = append(out.Agents, api.EngineProfileRef{SyncID: r.SyncID, Name: r.Name})
	}
	for _, r := range refs.Departments {
		out.Departments = append(out.Departments, api.EngineProfileRef{SyncID: r.SyncID, Name: r.Name})
	}
	return out
}
