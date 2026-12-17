// Package automation 定义「自动化」在账号侧的 HTTP 端点：运行记录的上报与读取，以及触发
// 收件箱的立即运行 / 认领 / 确认（规格 2026-12-10-automation「运行记录上报与查看」
// 「触发收件箱」）。
//
// 线上结构归共享 module pkg/syncwire 所有（桌面端与 server 消费同一份），本包只留带
// mux.Meta 的路由信封；路径与 syncwire 的常量逐字对上（runs_test.go / inbox_test.go 守着）。
package automation

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ReportRunsRequest 是执行设备上报一批运行记录。哪台设备、哪个账号由凭据决定，请求体里
// 没有身份字段；一批至多 syncwire.AutomationReportMaxRuns 条、正文至多
// AutomationReportRequestLimit 字节（超出由 RunsReportBodyLimit 答 413）。
type ReportRunsRequest struct {
	mux.Meta `path:"/v1/automations/runs" method:"POST"`
	syncwire.AutomationRunsRequest
}

// ReportRunsResponse 交回这次落库的 run_uid 与「server 上已经没有那条自动化」的 run_uid。
type ReportRunsResponse = syncwire.AutomationRunsResult

// ListRunsRequest 读一条自动化的运行记录（新的在前）。
type ListRunsRequest struct {
	mux.Meta `path:"/v1/automations/runs" method:"GET"`
	// AutomationSyncID 是那条自动化的同步标识；它在 server 上不存在（或已删除）时 404。
	AutomationSyncID string `form:"automation_sync_id" binding:"required,max=255"`
	// Limit 是一页的条数，缺省 50、上限 200（超上限服务端就地夹住）。
	Limit int `form:"limit"`
}

type ListRunsResponse = syncwire.AutomationRunsList

// LastRunsRequest 读账号下每条自动化最近一次运行的状态与触发时刻。
//
// 列表页要按「最近一次运行」着色，逐条各查一次会变成 N+1；这条端点用一条语句取回全部。
type LastRunsRequest struct {
	mux.Meta `path:"/v1/automations/last-runs" method:"GET"`
}

type LastRunsResponse = syncwire.AutomationLastRunsList
