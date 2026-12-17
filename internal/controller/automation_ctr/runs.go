// Package automation_ctr 是自动化那几个端点的控制器：运行记录的上报与读取，以及触发收件箱的
// 立即运行 / 认领 / 确认。取调用方的账号、设备与形态，转成服务入参，把服务层的明确拒绝译成
// 带状态码的错误。判定全在 automation_svc。
package automation_ctr

import (
	"bytes"
	"errors"
	"io"
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/automation"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

type Automation struct{}

func New() *Automation { return &Automation{} }

// ReportRuns 收下执行设备上报的一批运行记录。
//
// 上报的是哪台设备只由凭据决定：账号、设备号与形态取自鉴权中间件放进上下文的身份，请求体
// 里夹带的一切身份字段都不起作用（契约里根本没有这些字段）。路由组已经拒掉 cli 设备与
// 个人 token；形态再由服务层判一次。
func (a *Automation) ReportRuns(c *gin.Context, req *api.ReportRunsRequest) (*api.ReportRunsResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	result, err := automation_svc.Runs().Report(c.Request.Context(), automation_svc.ReportRunsInput{
		UserID: userID, DeviceID: ginctx.DeviceID(c), Kind: ginctx.DeviceKind(c), Runs: req.Runs,
	})
	if err != nil {
		return nil, serviceError(err)
	}
	return result, nil
}

// ListRuns 读一条自动化的运行记录。账号只取自凭据；这条自动化归不归这个账号、还在不在
// 由服务层判（不在与已删除同一个 404）。
func (a *Automation) ListRuns(c *gin.Context, req *api.ListRunsRequest) (*api.ListRunsResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return automation_svc.Runs().List(c.Request.Context(), automation_svc.ListRunsInput{
		UserID: userID, AutomationSyncID: req.AutomationSyncID, Limit: req.Limit,
	})
}

// LastRuns 读账号下每条自动化最近一次运行的状态与触发时刻。
func (a *Automation) LastRuns(c *gin.Context, _ *api.LastRunsRequest) (*api.LastRunsResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return automation_svc.Runs().LastRuns(c.Request.Context(), userID)
}

// serviceError 把服务层的明确拒绝译成带状态码的错误；其余原样交回（由 httputils 分类）。
//
// 拒绝的文案由服务层给出（只点名 run_uid），这里只补一个与状态码相称的业务码：桌面端按
// 4xx 分流，不读文案。
func serviceError(err error) error {
	var rejected *automation_svc.RejectedError
	if !errors.As(err, &rejected) {
		return err
	}
	bizCode := code.InvalidParameter
	if rejected.Status == http.StatusForbidden {
		bizCode = code.Forbidden
	}
	return &httputils.Error{Status: rejected.Status, Code: bizCode, Msg: rejected.Msg}
}

// RunsReportBodyLimit 把上报端点的请求体挡在 syncwire.AutomationReportRequestLimit 以内，
// 挂在鉴权之后、请求体绑定之前。
//
// 与设备情况上报那道闸门同一形状、同一个理由：不能只靠 http.MaxBytesReader——mux 的 JSON
// 绑定把一切解码错误都答成 500，超限会被读成一次服务器故障。这里自己读到上限加一字节为止
// （声明了长度的请求按长度当场拒，分块传输的读满上限就停），超限答 413，否则把读到的字节
// 原样放回请求体交给绑定。
func RunsReportBodyLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		tooLarge := func() {
			httputils.HandleResp(c, i18n.NewErrorWithStatus(c.Request.Context(),
				http.StatusRequestEntityTooLarge, code.InvalidParameter))
			c.Abort()
		}
		limit := int64(syncwire.AutomationReportRequestLimit)
		if c.Request.ContentLength > limit {
			tooLarge()
			return
		}
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, limit+1))
		if err != nil {
			httputils.HandleResp(c, i18n.NewError(c.Request.Context(), code.InvalidParameter))
			c.Abort()
			return
		}
		if int64(len(body)) > limit {
			tooLarge()
			return
		}
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Next()
	}
}
