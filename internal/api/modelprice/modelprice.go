// Package modelprice 是控制台读写账号自定义单价（规格 2026-12-22-token-usage「单价」）的
// HTTP 契约。形状对应共享界面包的 PricePort；匹配与取价都已在服务端算好。单价单位是美元 /
// 百万 token。
package modelprice

import "github.com/cago-frame/cago/server/mux"

// 路由路径。Save 要在拒收时带上 data，走裸 gin 处理器。
const (
	Path        = "/v1/model-prices"
	PreviewPath = "/v1/model-prices/preview"
)

// ListRequest 读「单价」视图。
type ListRequest struct {
	mux.Meta `path:"/v1/model-prices" method:"GET"`
}

// ListResponse 按供应商分组。
type ListResponse struct {
	Groups []Group `json:"groups"`
}

// Group 是一家供应商：自定义的系列在前，其后是模型。
type Group struct {
	Provider Provider `json:"provider"`
	Rows     []Row    `json:"rows"`
}

// Provider 的 Kind：空 = 现存的供应商，none = 未绑定（Key 为空），deleted = 已删除。
type Provider struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Row 是一个模型，或一条自定义的系列价。
type Row struct {
	Name   string `json:"name"`
	Series bool   `json:"series"`
	// Covers 是系列行在本组管到的模型数。
	Covers int `json:"covers"`
	// Source 是 custom / official / unpriced。
	Source   string `json:"source"`
	PricedBy string `json:"priced_by"`
	// Price 是今天生效的单价，未定价时为 null。
	Price     *Price `json:"price"`
	Clearable bool   `json:"clearable"`
	// AfterClear 是可清除的模型行清除之后的来源。
	AfterClear string `json:"after_clear"`
}

// Price 的缓存三格为 null 表示按输入价计。
type Price struct {
	Input        float64  `json:"input"`
	Output       float64  `json:"output"`
	CacheRead    *float64 `json:"cache_read"`
	CacheWrite5m *float64 `json:"cache_write_5m"`
	CacheWrite1h *float64 `json:"cache_write_1h"`
}

// PreviewRequest 问一个还没保存的系列写法会管到谁。
type PreviewRequest struct {
	mux.Meta    `path:"/v1/model-prices/preview" method:"GET"`
	ProviderKey string `form:"provider_key"`
	Pattern     string `form:"pattern"`
	// Model 是正在编辑的那个模型。
	Model string `form:"model"`
}

// PreviewResponse 的 Problem 非空时不能保存。
type PreviewResponse struct {
	Problem     string   `json:"problem"`
	Applies     []string `json:"applies"`
	OwnPriced   []string `json:"own_priced"`
	OtherSeries []string `json:"other_series"`
}

// SaveRequest 是 PUT 的正文。Name 是完整模型名或带 * 的系列；Add 表示新写的系列，已有相同
// 的一条时拒绝。
type SaveRequest struct {
	ProviderKey  string   `json:"provider_key"`
	Name         string   `json:"name"`
	Add          bool     `json:"add"`
	Input        *float64 `json:"input"`
	Output       *float64 `json:"output"`
	CacheRead    *float64 `json:"cache_read"`
	CacheWrite5m *float64 `json:"cache_write_5m"`
	CacheWrite1h *float64 `json:"cache_write_1h"`
}

// ErrorsData 是拒收时信封里的 data。
type ErrorsData struct {
	Errors []FieldError `json:"errors"`
}

// FieldError 的 Field 是 SaveRequest 的键名（整个正文解不开时为空），Code 是原因。
type FieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// ClearRequest 恢复官方价；本来就没有自定义单价时照样成功。
type ClearRequest struct {
	mux.Meta    `path:"/v1/model-prices" method:"DELETE"`
	ProviderKey string `form:"provider_key"`
	Name        string `form:"name"`
}

// ClearResponse 为空。
type ClearResponse struct{}
