package middleware

import (
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
)

// RequireDesktopOrSession 只放行浏览器会话与桌面端设备：cli 设备、个人 token 与 agentred
// 一律 403。
//
// 它与 RequireDesktop 的差别只在会话那一支：会话没有设备形态（ginctx.DeviceKind 是空串），
// 而「人在控制台上点一下」正是这些端点的主要用户。会话分支的 CSRF 与来源校验由外层的
// SessionOrDeviceAuth / SessionOrAccountAuth 负责，本中间件不重复判。
//
// 必须挂在鉴权之后、绑定层之前：被拒的请求才不会被读正文，也到不了 service。
func RequireDesktopOrSession() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch ginctx.DeviceKind(c) {
		case "", device_entity.KindDesktop:
			c.Next()
		default:
			abortForbidden(c)
		}
	}
}
