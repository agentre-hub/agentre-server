// Package plugin_ui_ctr 是带界面插件端点的 HTTP 入口。
package plugin_ui_ctr

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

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

// Install 确认安装或更新一个插件。清单不合法时同样在 data 里指出具体问题。
func (p *PluginUI) Install(c *gin.Context, req *api.InstallRequest) error {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return err
	}
	result, err := plugin_ui_svc.Default().Install(c.Request.Context(), userID, req.PluginInstallRequest)
	if err != nil {
		var manifest *plugin_ui_svc.ManifestError
		if errors.As(err, &manifest) {
			apierr.AbortWithData(c, http.StatusBadRequest, code.PluginManifestInvalid, manifest.Problem)
			return nil
		}
		return err
	}
	httputils.HandleResp(c, result)
	return nil
}

// Enable 启用一个带界面的插件；接管内容被占用时应答列出占用者，没有启用。
func (p *PluginUI) Enable(c *gin.Context, req *api.EnableRequest) (*syncwire.PluginEnableResult, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return plugin_ui_svc.Default().Enable(c.Request.Context(), userID, req.PluginEnableRequest)
}

// ListUI 列出当前账号下启用中的界面插件及其接管声明与文件哈希。
func (p *PluginUI) ListUI(c *gin.Context, _ *api.ListUIRequest) error {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return err
	}
	list, err := plugin_ui_svc.Default().ListEnabledUI(c.Request.Context(), userID)
	if err != nil {
		return err
	}
	httputils.HandleResp(c, list)
	return nil
}

// GetFile 处理 GET /v1/plugins/files/:sha256：按内容哈希读取当前账号的界面文件原文。
// 响应头强制下载且禁用嗅探与脚本执行，确保在浏览器中直接打开地址永不会在控制台源下执行。
func (p *PluginUI) GetFile(c *gin.Context) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		apierr.Abort(c, http.StatusUnauthorized, code.Unauthorized)
		return
	}
	hash := c.Param("sha256")
	opened, err := plugin_ui_svc.Default().OpenFile(ctx, userID, hash)
	if err != nil {
		switch {
		case errors.Is(err, plugin_ui_svc.ErrInvalidHash):
			apierr.Abort(c, http.StatusBadRequest, code.InvalidParameter)
		case errors.Is(err, plugin_ui_svc.ErrFileNotFound):
			apierr.Abort(c, http.StatusNotFound, code.NotFound)
		default:
			logger.Ctx(ctx).Error("plugin_ui_ctr: open UI file failed",
				zap.Int64("userId", userID), zap.String("sha256", hash), zap.Error(err))
			apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
		}
		return
	}
	defer func() { _ = opened.File.Close() }()

	c.Header("Content-Type", "application/octet-stream")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, opened.SHA256))
	c.Header("Content-Security-Policy", "sandbox; default-src 'none'")
	c.Header("Cache-Control", "private, max-age=31536000, immutable")
	c.Header("ETag", `"`+opened.SHA256+`"`)

	// name 传空串避免 http.ServeContent 按后缀覆盖上面已设定的 Content-Type。
	http.ServeContent(c.Writer, c.Request, "", opened.ModTime, opened.File)
}
