// Package plugin_ui_ctr 是带界面插件端点的 HTTP 入口。
package plugin_ui_ctr

import (
	"errors"
	"net/http"

	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/plugin"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

type PluginUI struct{}

func New() *PluginUI { return &PluginUI{} }

// Preview 预览一次安装或更新。自己写应答：清单不合法时要在 data 里指出是哪一项，而 mux
// 的错误信封没有 data。
func (p *PluginUI) Preview(c *gin.Context, req *api.PreviewRequest) error {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return err
	}
	preview, err := plugin_ui_svc.Default().Preview(c.Request.Context(), userID, req.PluginPreviewRequest)
	if err != nil {
		var manifest *plugin_ui_svc.ManifestError
		if errors.As(err, &manifest) {
			apierr.AbortWithData(c, http.StatusBadRequest, code.PluginManifestInvalid, manifest.Problem)
			return nil
		}
		return err
	}
	httputils.HandleResp(c, preview)
	return nil
}
