package device_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/device"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
)

// AllowPluginTool 把指定插件的单个工具档位设为 allow（「以后都允许」）。
// 账号、设备与形态全部取自凭据，响应不含插件定义。
func (d *Device) AllowPluginTool(c *gin.Context, req *api.PluginToolAllowRequest) (*api.PluginToolAllowResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := device_svc.PluginWrites().AllowTool(c.Request.Context(), device_svc.PluginToolAllowInput{
		UserID:   userID,
		DeviceID: ginctx.DeviceID(c),
		Kind:     ginctx.DeviceKind(c),
		SyncID:   req.SyncID,
		Tool:     req.Tool,
	}); err != nil {
		return nil, err
	}
	return &api.PluginToolAllowResponse{}, nil
}

// BindPluginPerson 绑定确认后追加或更新固定在调用设备上的插件外部人员。
// 账号、设备与形态全部取自凭据，响应不含插件定义。
func (d *Device) BindPluginPerson(c *gin.Context, req *api.PluginBindPersonRequest) (*api.PluginBindPersonResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := device_svc.PluginWrites().BindPerson(c.Request.Context(), device_svc.PluginBindPersonInput{
		UserID:     userID,
		DeviceID:   ginctx.DeviceID(c),
		Kind:       ginctx.DeviceKind(c),
		SyncID:     req.SyncID,
		ExternalID: req.ExternalID,
		Name:       req.Name,
		BoundAt:    req.BoundAt,
	}); err != nil {
		return nil, err
	}
	return &api.PluginBindPersonResponse{}, nil
}
