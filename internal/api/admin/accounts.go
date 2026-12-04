// 账号清单契约（规格 2026-12-03「账号」、决策 16）。
package admin

import "github.com/cago-frame/cago/server/mux"

// AccountsPath 是后台账号清单的路径。
const AccountsPath = "/v1/admin/accounts"

// AccountPath 是单个账号的路径：GET 是详情，DELETE 是永久删除。
//
// 删除是一条自己写信封的裸 gin 处理器（见 router_admin.go）：mux 的绑定对 DELETE
// 只读查询串、不读正文，而删除的确认邮箱按契约在 JSON 正文里。
const AccountPath = "/v1/admin/accounts/:id"

// 账号操作的路径。它们写在 Meta 里，控制器测试也要按同一份常量发请求。
const (
	BanAccountPath        = "/v1/admin/accounts/:id/ban"
	UnbanAccountPath      = "/v1/admin/accounts/:id/unban"
	SignOutAllAccountPath = "/v1/admin/accounts/:id/sign-out-all"
	GrantAdminPath        = "/v1/admin/accounts/:id/grant-admin"
	RevokeAdminPath       = "/v1/admin/accounts/:id/revoke-admin"
)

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

// AccountDetailRequest 读一个账号的详情。
type AccountDetailRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id" method:"GET"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// DeleteAccountRequest 永久删除一个账号（规格 2026-12-03「账号」删除账号）。
//
// ConfirmEmail 必须等于这个账号的邮箱（不区分大小写、两侧空白裁掉）：删除不可撤销，
// 所以要管理员亲手抄一遍。它是正文而不是查询参数，比较与拒绝都在服务层。
type DeleteAccountRequest struct {
	ConfirmEmail string `json:"confirm_email"`
}

// DeleteAccountResponse 是删除成功后的答复。
type DeleteAccountResponse struct {
	Deleted bool `json:"deleted"`
}

// AccountProfile 是详情头部的账号字段：与清单同一组身份事实，没有计数与存储
// （它们在下方的 data 里，口径不同）。
type AccountProfile struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
	Status    string `json:"status"`
	IsAdmin   bool   `json:"is_admin"`
	Self      bool   `json:"self"`
	CreatedAt int64  `json:"created_at"`
}

// AccountDevice 是详情里的一台设备。name 是生效的显示名（备注名 → 自报名 → 指纹缩写），
// 与设备页同一回落。
type AccountDevice struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Version    string `json:"version"`
	Online     bool   `json:"online"`
	LastSeenAt int64  `json:"last_seen_at"`
}

// AccountSession 是一条网页登录。
//
// 只有 handle——它是 sid 的摘要（session.Handle），稳定且不可反推。sid 本身是 cookie
// 里那枚凭据，同控制台的会话清单一样永不外发：拿到它的 XSS 能接管该账号全部登录。
// current 只说明「这一条就是正在看后台的这次登录」。
type AccountSession struct {
	Handle       string `json:"handle"`
	UserAgent    string `json:"user_agent"`
	IP           string `json:"ip"`
	CreatedAt    int64  `json:"created_at"`
	LastActiveAt int64  `json:"last_active_at"`
	Current      bool   `json:"current"`
}

// AccountToken 是一枚个人令牌的元数据。没有密钥、没有摘要、没有对端指纹。
type AccountToken struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedAt  int64  `json:"created_at"`
	LastUsedAt int64  `json:"last_used_at"`
	ExpiresAt  int64  `json:"expires_at"`
}

// AccountData 是账号占用的数据量：同步数据大小、保存的对话条数与大小、供应商个数。
// 全是数字，没有正文、标题、供应商名称与地址（规格 2026-12-03 Hard invariant）。
type AccountData struct {
	SyncBytes         int64 `json:"sync_bytes"`
	SavedSessions     int64 `json:"saved_sessions"`
	SavedSessionBytes int64 `json:"saved_session_bytes"`
	Providers         int64 `json:"providers"`
}

// AccountDetailResponse 是账号详情的答复。四个清单一律是切片而不是 nil。
type AccountDetailResponse struct {
	Account      AccountProfile   `json:"account"`
	AdminCount   int64            `json:"admin_count"`
	GithubLogin  string           `json:"github_login"`
	PasskeyCount int64            `json:"passkey_count"`
	Devices      []AccountDevice  `json:"devices"`
	Sessions     []AccountSession `json:"sessions"`
	Tokens       []AccountToken   `json:"tokens"`
	Data         AccountData      `json:"data"`
}

// BanAccountRequest 封禁一个账号。reason 只进审计（规格 2026-12-03「账号」），
// 省略或空白都表示没有原因。
type BanAccountRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/ban" method:"POST"`
	ID       int64  `uri:"id" binding:"required,min=1"`
	Reason   string `json:"reason"`
}

// UnbanAccountRequest 解封一个账号。
type UnbanAccountRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/unban" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// AccountStatusResponse 是封禁/解封之后该账号的状态。
type AccountStatusResponse struct {
	Status string `json:"status"`
}

// SignOutAllAccountRequest 让一个账号退出所有登录（规格 2026-12-03「账号」）。
type SignOutAllAccountRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/sign-out-all" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// SignOutAllAccountResponse 是实际结束的网页登录条数（对自己的账号只算别的登录）。
type SignOutAllAccountResponse struct {
	EndedSessions int `json:"ended_sessions"`
}

// GrantAdminAccountRequest 授予管理员身份（规格 2026-12-03「账号」、决策 5）。
type GrantAdminAccountRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/grant-admin" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// RevokeAdminAccountRequest 撤销管理员身份；最后一位管理员会被拒。
type RevokeAdminAccountRequest struct {
	mux.Meta `path:"/v1/admin/accounts/:id/revoke-admin" method:"POST"`
	ID       int64 `uri:"id" binding:"required,min=1"`
}

// AccountRoleResponse 是授予/撤销管理员之后该账号的角色。
type AccountRoleResponse struct {
	IsAdmin bool `json:"is_admin"`
}
