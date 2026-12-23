// Package market 定义市场目录只读端点的 HTTP 契约。
// 官方目录由 server 定时缓存；自定义来源按当前账号的同步标识查询对应记录并由 server 安全读取，
// 客户端从不直接传入来源 URL。
package market

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
)

// OfficialCatalogRequest 只读，无入参。
type OfficialCatalogRequest struct {
	mux.Meta `path:"/v1/market/official" method:"GET"`
}

// OfficialCatalogResponse 返回官方目录缓存、最近成功拉取时间（unix 毫秒）及稳定错误码。
// Error 仅取稳定错误码（"fetch_failed" | "invalid_index" | "not_configured"），不含原始服务端错误文本。
type OfficialCatalogResponse struct {
	Catalog   *market_svc.Catalog `json:"catalog,omitempty"`
	FetchedAt int64               `json:"fetchedAt"`
	Error     string              `json:"error,omitempty"`
}

// SourceCatalogRequest 按同步标识读取当前账号的单个自定义市场来源目录；不接受客户端传入 URL。
type SourceCatalogRequest struct {
	mux.Meta `path:"/v1/market/sources/:sync_id" method:"GET"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
	Refresh  bool   `form:"refresh"`
}

// SourceCatalogResponse 返回单个自定义市场来源的目录、拉取时间（unix 毫秒）及稳定错误码。
// Error 仅取稳定错误码（"unreachable" | "refused" | "invalid_index" | "too_large" | "not_configured"），不含原始服务端错误文本或解析地址。
type SourceCatalogResponse struct {
	Catalog   *market_svc.Catalog `json:"catalog,omitempty"`
	FetchedAt int64               `json:"fetchedAt"`
	Error     string              `json:"error,omitempty"`
}
