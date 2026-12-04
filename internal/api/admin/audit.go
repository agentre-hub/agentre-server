// Package admin 是管理后台的 HTTP 契约（`/v1/admin/*`，规格 2026-12-03「管理员与
// 入口」「审计日志」）。后台只认浏览器会话 + 管理员身份，这一组路由由
// internal/api/router_admin.go 统一挂载。
package admin

import (
	"encoding/json"

	"github.com/cago-frame/cago/server/mux"
)

// AuditRequest 读一页审计记录。筛选与分页都走查询参数，缺省值由服务层补齐。
type AuditRequest struct {
	mux.Meta `path:"/v1/admin/audit" method:"GET"`
	ActorID  int64  `form:"actor_id" binding:"omitempty,min=1"`
	Action   string `form:"action"`
	// SinceMs 是时间范围的下界（unix 毫秒）。
	SinceMs  int64  `form:"since_ms" binding:"omitempty,min=1"`
	Q        string `form:"q"`
	Page     int    `form:"page" binding:"omitempty,min=1"`
	PageSize int    `form:"page_size" binding:"omitempty,min=1"`
}

// AuditActorRef 是一条记录里的操作者，名字与邮箱是**当时**的取值。
type AuditActorRef struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// AuditObject 是这次操作的对象：类型、ID 与当时的名称。
type AuditObject struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AuditItem 是一条审计记录。Detail 是存下来的 JSON 原样，没有补充信息时是显式的
// null（不是空对象，也不是缺字段）。
type AuditItem struct {
	ID        int64           `json:"id"`
	CreatedAt int64           `json:"created_at"`
	Actor     AuditActorRef   `json:"actor"`
	Action    string          `json:"action"`
	Object    AuditObject     `json:"object"`
	IP        string          `json:"ip"`
	Detail    json.RawMessage `json:"detail"`
}

// AuditActorOption 是筛选下拉里的一个操作者。
type AuditActorOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// AuditResponse 是一页审计记录、过滤后的总数与可筛选的操作者。两个列表一律是切片
// 而不是 nil：前端对它们是直接 map 的。
type AuditResponse struct {
	Items  []AuditItem        `json:"items"`
	Total  int64              `json:"total"`
	Actors []AuditActorOption `json:"actors"`
}
