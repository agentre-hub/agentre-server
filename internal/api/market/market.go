// Package market 定义官方市场目录只读端点的 HTTP 契约。
// server 只返回定时缓存的官方目录，不接受任何用户提供的来源地址。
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
