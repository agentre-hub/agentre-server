// 后台「用量」的契约（规格 2026-12-03「用量」）。
package admin

import "github.com/cago-frame/cago/server/mux"

// UsagePath 是用量页的路径。
const UsagePath = "/v1/admin/usage"

// UsageRequest 读全站用量。没有参数：数字按需计算，缓存最多 10 分钟。
type UsageRequest struct {
	mux.Meta `path:"/v1/admin/usage" method:"GET"`
}

// UsageAccount 是排行里账号的三格身份事实。
type UsageAccount struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// UsageTopItem 是「占用最多的账号」的一行：账号、三类字节（同步、保存的对话、托管
// 仓库）与保存的对话条数。数字口径与账号清单相同。
type UsageTopItem struct {
	Account           UsageAccount `json:"account"`
	SyncBytes         int64        `json:"sync_bytes"`
	SavedSessions     int64        `json:"saved_sessions"`
	SavedSessionBytes int64        `json:"saved_session_bytes"`
	GitBytes          int64        `json:"git_bytes"`
	TotalBytes        int64        `json:"total_bytes"`
}

// UsageResponse 是全站用量：合计、保存的对话条数与大小、合计字节、统计时间，以及
// 按合计降序的前 20 个账号。top 一律是切片而不是 nil。
type UsageResponse struct {
	ComputedAt        int64          `json:"computed_at"`
	SyncBytes         int64          `json:"sync_bytes"`
	SavedSessions     int64          `json:"saved_sessions"`
	SavedSessionBytes int64          `json:"saved_session_bytes"`
	GitBytes          int64          `json:"git_bytes"`
	TotalBytes        int64          `json:"total_bytes"`
	Top               []UsageTopItem `json:"top"`
}
