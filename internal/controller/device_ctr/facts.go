package device_ctr

import (
	"bytes"
	"io"
	"net/http"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/device"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
)

// ReportFacts 收下调用方设备的整份情况上报（规格 2026-11-25「设备情况上报」）。
//
// 上报的是哪台设备只由凭据决定：账号、设备号与形态取自鉴权中间件放进上下文的身份，
// 请求体就是那份情况本身。路由组已经拒掉 cli 设备与个人 token；形态再由服务层判一次。
func (d *Device) ReportFacts(c *gin.Context, req *api.ReportDeviceFactsRequest) (*api.ReportDeviceFactsResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := device_svc.Facts().Report(c.Request.Context(), device_svc.ReportFactsInput{
		UserID: userID, DeviceID: ginctx.DeviceID(c), Kind: ginctx.DeviceKind(c), Report: &req.DeviceFactsReport,
	}); err != nil {
		return nil, err
	}
	return &api.ReportDeviceFactsResponse{}, nil
}

// ListFacts 读账号下全部会跑会话的设备的最后一次上报。桌面端（设备 access token）与
// 控制台（浏览器会话）读同一份；账号只取自凭据。
func (d *Device) ListFacts(c *gin.Context, _ *api.ListDeviceFactsRequest) (*api.ListDeviceFactsResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return device_svc.Facts().List(c.Request.Context(), userID)
}

// FactsOf 读账号下一台设备的最后一次上报；归属由服务层判（不归他与不存在同一个 404）。
func (d *Device) FactsOf(c *gin.Context, req *api.DeviceFactsOfRequest) (*api.DeviceFactsOfResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return device_svc.Facts().Of(c.Request.Context(), userID, req.DeviceID)
}

// FactsReportBodyLimit 把上报端点的请求体挡在 device_facts_entity.MaxReportBytes 以内，
// 挂在鉴权之后、请求体绑定之前。
//
// 不能只靠 http.MaxBytesReader：mux 的 JSON 绑定把一切解码错误都答成 500，超限会被
// 读成一次服务器故障。这里自己读到上限加一字节为止——声明了长度的请求按长度当场拒，
// 分块传输的读满上限就停——超限答 413，否则把读到的字节原样放回请求体交给绑定。
func FactsReportBodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		tooLarge := func() {
			httputils.HandleResp(c, i18n.NewErrorWithStatus(c.Request.Context(),
				http.StatusRequestEntityTooLarge, code.InvalidParameter))
			c.Abort()
		}
		if c.Request.ContentLength > device_facts_entity.MaxReportBytes {
			tooLarge()
			return
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, device_facts_entity.MaxReportBytes+1))
		if err != nil {
			httputils.HandleResp(c, i18n.NewError(c.Request.Context(), code.InvalidParameter))
			c.Abort()
			return
		}
		if len(body) > device_facts_entity.MaxReportBytes {
			tooLarge()
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}
