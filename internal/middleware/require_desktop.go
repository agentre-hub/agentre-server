package middleware

import (
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
)

// RequireDesktop 只放行桌面端设备。判定用鉴权中间件从库内设备解析出的类型
// （ginctx.DeviceKind），不看请求里的任何字段；类型缺失或未知一律 403。
//
// 必须挂在鉴权之后、绑定层之前，被拒的请求才不会读请求体，也到不了 service。
func RequireDesktop() gin.HandlerFunc {
	return func(c *gin.Context) {
		if ginctx.DeviceKind(c) != device_entity.KindDesktop {
			abortForbidden(c)
			return
		}
		c.Next()
	}
}
