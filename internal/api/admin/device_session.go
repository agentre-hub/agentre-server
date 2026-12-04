// 设备与单条网页登录的写操作契约（规格 2026-12-03「账号」「设备」）。
package admin

import "github.com/cago-frame/cago/server/mux"

// 后台单条撤销的路径。撤销设备的效果与所有者在控制台里撤销相同；结束网页登录按
// 句柄指明目标，sid 本身不出现在任何答复里。
const (
	RevokeDevicePath = "/v1/admin/devices/:id/revoke"
	EndSessionPath   = "/v1/admin/accounts/:id/sessions/:handle/end"
)

// RevokeDeviceRequest 撤销一台设备。
type RevokeDeviceRequest struct {
	mux.Meta `path:"/v1/admin/devices/:id/revoke" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// RevokeDeviceResponse 是撤销成功后的答复。
type RevokeDeviceResponse struct {
	Revoked bool `json:"revoked"`
}

// EndSessionRequest 结束一个账号的一条网页登录。Handle 是 session.Handle(sid)，不是
// sid 本身。
type EndSessionRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/sessions/:handle/end" method:"POST"`
	ID       int64  `uri:"id" binding:"required,min=1"`
	Handle   string `uri:"handle" binding:"required"`
}

// EndSessionResponse 是结束成功后的答复。
type EndSessionResponse struct {
	Ended bool `json:"ended"`
}
