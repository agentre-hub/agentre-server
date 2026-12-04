// 后台「连接 · 端口转发」的契约（规格 2026-12-03「连接」）。
package admin

import "github.com/cago-frame/cago/server/mux"

// 端口转发清单与关闭的路径。
const (
	PortForwardsPath = "/v1/admin/port-forwards"
	PortForwardPath  = "/v1/admin/port-forwards/:id"
)

// PortForwardsRequest 读一页端口转发链接。分页缺省值由服务层补齐。
type PortForwardsRequest struct {
	mux.Meta `path:"/v1/admin/port-forwards" method:"GET"`
	Page     int `form:"page" binding:"omitempty,min=1"`
	PageSize int `form:"page_size" binding:"omitempty,min=1"`
}

// ForwardAccount 是链接所属账号的三格身份事实。
type ForwardAccount struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ForwardDevice 是链接所在的设备；name 是生效的显示名（备注名 → 自报名 → 指纹缩写）。
type ForwardDevice struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// AdminPortForwardItem 是端口转发清单的一行。地址由 prefix 与 base_domain 拼成
// <前缀>.<转发域>；转发域未设置时页面整页显示「端口转发未开启」。
type AdminPortForwardItem struct {
	ID        int64          `json:"id"`
	Prefix    string         `json:"prefix"`
	Account   ForwardAccount `json:"account"`
	Device    ForwardDevice  `json:"device"`
	CreatedAt int64          `json:"created_at"`
}

// PortForwardsResponse 是一页端口转发链接与整张表的条数。enabled 为假表示这个部署没
// 有设置端口转发域名（base_domain 是空串）；items 一律是切片而不是 nil。
type PortForwardsResponse struct {
	Enabled    bool                   `json:"enabled"`
	BaseDomain string                 `json:"base_domain"`
	Items      []AdminPortForwardItem `json:"items"`
	Total      int64                  `json:"total"`
}

// ClosePortForwardRequest 关闭一条端口转发链接。
type ClosePortForwardRequest struct {
	mux.Meta `path:"/v1/admin/port-forwards/:id" method:"DELETE"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// ClosePortForwardResponse 是关闭成功后的答复。
type ClosePortForwardResponse struct {
	Closed bool `json:"closed"`
}
