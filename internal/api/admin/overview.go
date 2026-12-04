// 后台概览的契约（规格 2026-12-03「概览」）。
package admin

import "github.com/cago-frame/cago/server/mux"

const (
	// OverviewStatsPath 是概览四个统计的路径。
	OverviewStatsPath = "/v1/admin/overview/stats"
	// OverviewVersionsPath 是概览客户端版本分布的路径。
	OverviewVersionsPath = "/v1/admin/overview/versions"
	// OverviewServicePath 是概览服务状态的路径。
	OverviewServicePath = "/v1/admin/overview/service"
)

// OverviewStatsRequest 读概览的四个统计。
type OverviewStatsRequest struct {
	mux.Meta `path:"/v1/admin/overview/stats" method:"GET"`
}

// OverviewAccountCounts 是「账号」一格：总数与 7 天新增。
type OverviewAccountCounts struct {
	Total int64 `json:"total"`
	New7d int64 `json:"new_7d"`
}

// OverviewDeviceCounts 是「在线设备」一格：在线与总数（只数机器设备）。
type OverviewDeviceCounts struct {
	Online int64 `json:"online"`
	Total  int64 `json:"total"`
}

// OverviewStatsResponse 是概览第一块：账号、在线设备、端口转发链接数与已封禁账号数。
type OverviewStatsResponse struct {
	Accounts OverviewAccountCounts `json:"accounts"`
	Devices  OverviewDeviceCounts  `json:"devices"`
	Forwards int64                 `json:"forwards"`
	Banned   int64                 `json:"banned"`
}

// OverviewVersionsRequest 读概览的客户端版本分布。
type OverviewVersionsRequest struct {
	mux.Meta `path:"/v1/admin/overview/versions" method:"GET"`
}

// OverviewVersionsResponse 是版本检查开关、最新发布与按设备类型分组的版本台数。
// groups 一律是切片而不是 nil；没开版本检查时 latest.known=false（不标旧版本）。
type OverviewVersionsResponse struct {
	ReleaseCheck bool                 `json:"release_check"`
	Latest       LatestRelease        `json:"latest"`
	Groups       []DeviceVersionCount `json:"groups"`
}

// OverviewServiceRequest 读概览的服务状态。
type OverviewServiceRequest struct {
	mux.Meta `path:"/v1/admin/overview/service" method:"GET"`
}

// OverviewKeyStatus 是加密密钥的状态：配没配、来源（config|file）与后者在磁盘上的路径。
// 密钥与校验值都不在这里，也永不进响应。
type OverviewKeyStatus struct {
	Configured bool   `json:"configured"`
	Source     string `json:"source"`
	File       string `json:"file"`
}

// OverviewServiceResponse 是概览「服务」一块：服务端版本、最新发布、数据库与 Redis
// 状态、公开地址、加密密钥状态、旧密钥把数与 GitHub 登录是否配好。只有状态，没有
// 任何密钥、校验值或 OAuth 凭据（规格「隐私与安全」）。
type OverviewServiceResponse struct {
	Version      string            `json:"version"`
	ReleaseCheck bool              `json:"release_check"`
	Latest       LatestRelease     `json:"latest"`
	DB           string            `json:"db"`
	Redis        string            `json:"redis"`
	PublicURL    string            `json:"public_url"`
	Key          OverviewKeyStatus `json:"key"`
	OldKeys      int               `json:"old_keys"`
	Github       bool              `json:"github"`
}
