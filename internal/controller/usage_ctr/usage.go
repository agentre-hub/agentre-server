// Package usage_ctr 把账号用量与账单接到 HTTP。谁能读由路由组决定，账号只取自凭据。
package usage_ctr

import (
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/usage"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/usage_svc"
)

// Usage 的服务每次请求才取默认单例，测试因此可以随时换掉它。
type Usage struct{}

func New() *Usage { return &Usage{} }

func (*Usage) Overview(c *gin.Context, req *api.OverviewRequest) (*api.OverviewResponse, error) {
	return usage_svc.Usage().Overview(c.Request.Context(), ginctx.UserID(c), req.Range)
}

func (*Usage) Bill(c *gin.Context, req *api.BillRequest) (*api.BillResponse, error) {
	return usage_svc.Usage().Bill(c.Request.Context(), ginctx.UserID(c), req.Month)
}
