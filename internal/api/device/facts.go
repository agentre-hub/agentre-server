package device

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 设备情况上报(规格 2026-11-25「设备情况上报」)的三个端点。线上结构归共享 module
// pkg/syncwire 所有,本包只留带 mux.Meta 的路由信封;路径与 syncwire 的常量逐字对上
// (facts_test.go 守着)。

// ReportDeviceFactsRequest 是设备上报自身情况:请求体就是一份 syncwire.DeviceFactsReport,
// 整份替换这台设备的上一份。上报的是哪台设备由凭据决定,请求体里没有身份字段。
type ReportDeviceFactsRequest struct {
	mux.Meta `path:"/v1/devices/facts" method:"POST"`
	syncwire.DeviceFactsReport
}

type ReportDeviceFactsResponse struct{}

// ListDeviceFactsRequest 读账号下全部会跑会话的设备的最后一次上报。
type ListDeviceFactsRequest struct {
	mux.Meta `path:"/v1/devices/facts" method:"GET"`
}

type ListDeviceFactsResponse = syncwire.DeviceFactsList

// DeviceFactsOfRequest 读账号下一台设备的最后一次上报。
type DeviceFactsOfRequest struct {
	mux.Meta `path:"/v1/devices/:id/facts" method:"GET"`
	DeviceID int64 `uri:"id" binding:"required"`
}

type DeviceFactsOfResponse = syncwire.DeviceFactsResponse
