package device

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 设备写回账号插件定义的两个端点。请求体与路径常量归 pkg/syncwire 所有，
// 路由匹配由 plugin_write_test.go 守住；响应不含插件定义。

// PluginToolAllowRequest 把指定插件的单个工具档位设为 allow（「以后都允许」）。
type PluginToolAllowRequest struct {
	mux.Meta `path:"/v1/devices/self/plugins/:sync_id/tool-allow" method:"POST"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
	syncwire.PluginToolAllowRequest
}

// PluginToolAllowResponse 刻意为空：设备通过既有同步与快照刷新拿到新修订。
type PluginToolAllowResponse struct{}

// PluginBindPersonRequest 绑定确认后向固定在本设备的插件追加或更新外部人员。
type PluginBindPersonRequest struct {
	mux.Meta `path:"/v1/devices/self/plugins/:sync_id/people" method:"POST"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
	syncwire.PluginBindPersonRequest
}

// PluginBindPersonResponse 刻意为空：设备通过既有同步与快照刷新拿到新修订。
type PluginBindPersonResponse struct{}
