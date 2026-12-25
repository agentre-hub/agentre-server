// Package plugin 定义带界面插件的端点。请求体、应答与路径常量归 pkg/syncwire 所有，
// 桌面端与控制台共用；账号取自鉴权上下文。
package plugin

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/server/mux"
)

// PreviewRequest 预览一次安装或更新，应答 syncwire.PluginPreview；只下载与核对，不落库。
// 清单不合法时错误信封的 data 是 syncwire.PluginManifestProblem。
type PreviewRequest struct {
	mux.Meta `path:"/v1/plugins/preview" method:"POST"`
	syncwire.PluginPreviewRequest
}

// InstallRequest 确认安装或更新，应答 syncwire.PluginInstallResult。
// 清单不合法时错误信封的 data 是 syncwire.PluginManifestProblem。
type InstallRequest struct {
	mux.Meta `path:"/v1/plugins/install" method:"POST"`
	syncwire.PluginInstallRequest
}

// EnableRequest 启用一个带界面的插件，应答 syncwire.PluginEnableResult。停用与卸载不需要确认，
// 仍走同步上行与 /v1/workspace/plugins/*。
type EnableRequest struct {
	mux.Meta `path:"/v1/plugins/enable" method:"POST"`
	syncwire.PluginEnableRequest
}

// ListUIRequest 列出当前账号下启用中的界面插件，应答 syncwire.PluginUIList。
type ListUIRequest struct {
	mux.Meta `path:"/v1/plugins/ui" method:"GET"`
}
