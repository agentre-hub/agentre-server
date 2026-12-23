// Package usage 是账号用量与账单的 HTTP 契约（规格 2026-12-22-token-usage「读取」）。形状归
// 共享 module syncwire 所有，桌面端、控制台与本仓同一份。
package usage

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// OverviewRequest 读账号的 token 用量。取值由服务判，缺席或认不出都是同一个业务码。
type OverviewRequest struct {
	mux.Meta `path:"/v1/usage/overview" method:"GET"`
	Range    string `form:"range"`
}

// OverviewResponse 是用量，或者「没开启活跃统计」。
type OverviewResponse = syncwire.UsageOverviewAnswer

// BillRequest 读账号某个自然月的账单；不带 month = 本月。
type BillRequest struct {
	mux.Meta `path:"/v1/usage/bill" method:"GET"`
	Month    string `form:"month"`
}

// BillResponse 是账单，或者「没开启活跃统计」。
type BillResponse = syncwire.UsageBillAnswer
