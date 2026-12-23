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
