package admin_ctr

import (
	"encoding/json"
	"net/http"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
)

// maxSettingsBody 是一次保存的正文上限：最大的分节是八个限流配额，几 KB 绰绰有余。
const maxSettingsBody = 64 << 10

// Settings 交出全部运行设置的当前值、缺省值与这次请求的来源（规格 2026-12-03「设置」）。
// remote 用 c.RemoteIP() 而不是 ginctx.ClientIP：这一栏是给管理员填「可信代理」用的，
// 要的是实际连上来的那一端，不是转发头里那个由请求方自己填的地址。
func (a *Admin) Settings(c *gin.Context, _ *api.SettingsRequest) (*api.SettingsResponse, error) {
	view := a.svc.Settings(c.Request.Context())
	return &api.SettingsResponse{
		Values:   view.Values,
		Defaults: view.Defaults,
		Request: api.SettingsRequestSource{
			Remote: c.RemoteIP(),
			XFF:    c.GetHeader("X-Forwarded-For"),
		},
	}, nil
}

// SaveSettings 保存一个分节（规格 2026-12-03「设置」）。
//
// 它是一条自己写信封的裸 gin 处理器：校验失败要回 400 并在 data.errors 里逐字段给原因，
// 而 mux 的错误信封没有 data（详见 internal/api/admin 的 SettingsPath）。成功与 5xx 仍然
// 是同一个 {code,msg,data} 信封。
func (a *Admin) SaveSettings(c *gin.Context) {
	actor, ok := middleware.AdminActor(c.Request.Context())
	if !ok {
		// 路由组保证走到这里的请求都有操作者；没有就是装配错了，不能猜一个去写审计。
		logger.Ctx(c.Request.Context()).Error("admin_ctr.SaveSettings: 请求上下文里没有管理员操作者")
		apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
		return
	}
	req, fieldErrs := decodeSettingsSave(c)
	if len(fieldErrs) > 0 {
		settingsInvalid(c, fieldErrs)
		return
	}
	out, err := a.svc.SaveSettings(c.Request.Context(), setting_svc.Actor{
		ID: actor.ID, Name: actor.Name, Email: actor.Email, IP: actor.IP,
	}, req.Section, req.Values)
	if err != nil {
		logger.Ctx(c.Request.Context()).Error("保存运行设置失败",
			zap.Int64("adminId", actor.ID), zap.String("section", req.Section), zap.Error(err))
		apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
		return
	}
	if len(out.Errors) > 0 {
		settingsInvalid(c, fieldErrors(out.Errors))
		return
	}
	httputils.HandleResp(c, &api.SettingsSaveResponse{Values: out.Values})
}

// decodeSettingsSave 解出保存正文。缺分节、缺 values 或正文整体不是 JSON 时当场交出
// 一个点名字段的错误：不拿一次注定失败的保存去打设置服务。
func decodeSettingsSave(c *gin.Context) (api.SettingsSaveRequest, []api.SettingsFieldError) {
	var req api.SettingsSaveRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxSettingsBody))
	if err := dec.Decode(&req); err != nil {
		// 正文整体解不开：没有哪个字段可以点名。
		return req, []api.SettingsFieldError{{Code: runtimesettings.CodeInvalid}}
	}
	if req.Section == "" {
		return req, []api.SettingsFieldError{{Field: "section", Code: runtimesettings.CodeInvalid}}
	}
	if len(req.Values) == 0 {
		return req, []api.SettingsFieldError{{Field: "values", Code: runtimesettings.CodeInvalid}}
	}
	return req, nil
}

func settingsInvalid(c *gin.Context, errs []api.SettingsFieldError) {
	apierr.AbortWithData(c, http.StatusBadRequest, code.AdminSettingsInvalid,
		api.SettingsErrorsData{Errors: errs})
}

// fieldErrors 把服务层的字段错误原样换成契约类型：字段名与原因码都不改。
func fieldErrors(in []runtimesettings.FieldError) []api.SettingsFieldError {
	out := make([]api.SettingsFieldError, 0, len(in))
	for _, e := range in {
		out = append(out, api.SettingsFieldError{Field: e.Field, Code: e.Code})
	}
	return out
}
