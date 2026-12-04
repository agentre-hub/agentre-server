// 全站设备清单契约（规格 2026-12-03「设备」「概览 · 客户端版本」）。
package admin

import "github.com/cago-frame/cago/server/mux"

// DevicesPath 是后台设备清单的路径。
const DevicesPath = "/v1/admin/devices"

// DevicesRequest 读一页设备。q 按设备名或所属账号邮箱搜索；kind / status 是固定取值，
// 空串表示全部；version 精确匹配；分页缺省值由服务层补齐。
type DevicesRequest struct {
	mux.Meta `path:"/v1/admin/devices" method:"GET"`
	Q        string `form:"q"`
	Kind     string `form:"kind" binding:"omitempty,oneof=desktop agentred"`
	Status   string `form:"status" binding:"omitempty,oneof=online offline"`
	Version  string `form:"version"`
	Page     int    `form:"page" binding:"omitempty,min=1"`
	PageSize int    `form:"page_size" binding:"omitempty,min=1"`
}

// DeviceOwner 是设备所属账号的三格身份事实。
type DeviceOwner struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// AdminDeviceItem 是设备清单的一行。name 是生效的显示名（备注名 → 自报名 → 指纹缩写），
// online 是那台机器此刻在中继上的在线态（与账号详情同一判定）。
type AdminDeviceItem struct {
	ID         int64       `json:"id"`
	Name       string      `json:"name"`
	Kind       string      `json:"kind"`
	Platform   string      `json:"platform"`
	Version    string      `json:"version"`
	Owner      DeviceOwner `json:"owner"`
	Online     bool        `json:"online"`
	LastSeenAt int64       `json:"last_seen_at"`
	CreatedAt  int64       `json:"created_at"`
}

// DeviceVersionCount 是一种设备类型下一个版本的台数。
type DeviceVersionCount struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	Count   int64  `json:"count"`
}

// LatestRelease 是最新发布版本；known=false 时页面上不标旧版本。
type LatestRelease struct {
	Known   bool   `json:"known"`
	Version string `json:"version"`
}

// DevicesResponse 是一页设备、筛选后的总数、版本分布与最新发布。items 与 versions
// 一律是切片而不是 nil。
type DevicesResponse struct {
	Items    []AdminDeviceItem    `json:"items"`
	Total    int64                `json:"total"`
	Versions []DeviceVersionCount `json:"versions"`
	Latest   LatestRelease        `json:"latest"`
}
