package automation

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 触发收件箱的三个端点：远程立即运行（任意一台桌面端 / 浏览器）、执行设备认领与确认
// （spec 2026-12-10-automation「触发收件箱」）。线上结构归共享 module pkg/syncwire 所有
// （桌面端与 server 消费同一份），这里只留带 mux.Meta 的路由信封；路径与 syncwire 的常量
// 逐字对上（inbox_test.go 守着）。

// RunRequest 是在执行设备上立即运行：server 把它写成一条 remote 收件箱事件。
//
// 它服务网页端与「不是执行设备」的那台桌面端（agrctl 账号模式走 /v1/ctl 那条）。调用方
// 是浏览器会话或任一桌面端设备；哪台执行、什么时候执行由收件箱与执行设备决定。
type RunRequest struct {
	mux.Meta `path:"/v1/automations/run" method:"POST"`
	syncwire.AutomationRunRequest
}

// RunResponse 交回事件标识与接收它的执行设备（名字与在线态，界面据此提示「已发送给
// <设备名>」或「设备离线，上线后执行（24 小时内）」）。
type RunResponse = syncwire.AutomationRunResult

// InboxClaimRequest 是执行设备认领收件箱事件：只交回调用设备是其执行设备的那些自动化的事件。
type InboxClaimRequest struct {
	mux.Meta `path:"/v1/automations/inbox/claim" method:"POST"`
	syncwire.AutomationInboxClaimRequest
}

// InboxClaimResponse 是一次认领的结果（最老的在前，至多 50 条）。
type InboxClaimResponse = syncwire.AutomationInboxClaim

// InboxAckRequest 确认一批已经**持久处理**的事件：确认之后 server 不再交回它们。
type InboxAckRequest struct {
	mux.Meta `path:"/v1/automations/inbox/ack" method:"POST"`
	syncwire.AutomationInboxAckRequest
}

// InboxAckResponse 只表示确认完成（空 data）。未知 / 别人的 / 已处理过的 id 同样回成功，
// 客户端不必围着一条已删掉的事件重试。
type InboxAckResponse struct{}
