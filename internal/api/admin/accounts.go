// 账号清单契约（规格 2026-12-03「账号」、决策 16）。
package admin

import "github.com/cago-frame/cago/server/mux"

// AccountsPath 是后台账号清单的路径。
const AccountsPath = "/v1/admin/accounts"

// AccountsRequest 读一页账号。q 按名字或邮箱搜索；status / role 是固定取值，空串
// 表示全部；分页缺省值由服务层补齐。
type AccountsRequest struct {
	mux.Meta `path:"/v1/admin/accounts" method:"GET"`
	Q        string `form:"q"`
	Status   string `form:"status" binding:"omitempty,oneof=active banned"`
	Role     string `form:"role" binding:"omitempty,oneof=admin"`
	Page     int    `form:"page" binding:"omitempty,min=1"`
	PageSize int    `form:"page_size" binding:"omitempty,min=1"`
}

// AccountLastOnline 是账号的「设备最后在线」（决策 16）。在线时 at 是显式的 null：
// 在线期间 last_seen_at 不刷新，拿它当在线时间会一直是旧值。
type AccountLastOnline struct {
	Online bool   `json:"online"`
	At     *int64 `json:"at"`
}

// AccountItem 是账号清单的一行。
type AccountItem struct {
	ID           int64             `json:"id"`
	Name         string            `json:"name"`
	Email        string            `json:"email"`
	AvatarURL    string            `json:"avatar_url"`
	Status       string            `json:"status"`
	IsAdmin      bool              `json:"is_admin"`
	Self         bool              `json:"self"`
	DeviceCount  int64             `json:"device_count"`
	StorageBytes int64             `json:"storage_bytes"`
	LastOnline   AccountLastOnline `json:"last_online"`
	CreatedAt    int64             `json:"created_at"`
}

// AccountsResponse 是一页账号与过滤后的总数。Items 一律是切片而不是 nil。
type AccountsResponse struct {
	Items []AccountItem `json:"items"`
	Total int64         `json:"total"`
}
