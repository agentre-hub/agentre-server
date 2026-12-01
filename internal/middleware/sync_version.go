package middleware

import (
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// SyncVersion 在读取请求体与任何账号数据之前核对同步契约版本。头缺失、为空或与
// server 不同都答 426 + 专用业务码，data 写明两端版本；不做 trim、前缀或 semver
// 匹配。必须挂在鉴权与权限闸门之后、绑定层之前。
func SyncVersion() gin.HandlerFunc {
	return func(c *gin.Context) {
		client := c.GetHeader(syncwire.HeaderContractVersion)
		if syncwire.CheckVersion(syncwire.ContractVersion, client) != nil {
			apierr.AbortWithData(c, http.StatusUpgradeRequired, code.SyncVersionMismatch, syncwire.VersionMismatch{
				ServerVersion: syncwire.ContractVersion,
				ClientVersion: client,
			})
			return
		}
		c.Next()
	}
}
