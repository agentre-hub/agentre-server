package middleware

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// RedactPathToken 把 prefix 之后那一段（路径里的凭证）换成 `<redacted>`。
//
// 它只服务一件事：**请求日志**。cago 的日志中间件在进入处理链的第一时间就把
// `ctx.Request.URL.Path` 记进了 `path` 字段——那时还没轮到任何业务中间件，所以
// 「在处理器里小心不打印」解决不了这件事。装上它之后，日志里看到的是
// `/v1/automations/hook/<redacted>`，而路由参数（gin 在匹配阶段就解出来的 :token）
// 照旧是原值，处理器拿得到真 token。
//
// 路径与 token 的比较是整段替换：token 的字母表里没有斜杠，但一个畸形的路径也不该
// 因为多一段斜杠就把后半截漏进日志。
func RedactPathToken(prefix string) gin.HandlerFunc {
	redacted := prefix + "<redacted>"
	return func(c *gin.Context) {
		if path := c.Request.URL.Path; strings.HasPrefix(path, prefix) && path != redacted {
			c.Request.URL.Path = redacted
			c.Request.URL.RawPath = ""
		}
		c.Next()
	}
}

// InstallBeforeRequestLog 把 handlers 插到引擎处理链的**最前面**，于是在 cago 的请求
// 日志（它在自己的回调之前就 Use 上了）之前运行。
//
// 只有「必须在日志之前生效」的中间件（目前是路径凭证脱敏）需要它；普通中间件一律用
// Use 追加在后面。插在第一位对已注册的路由没有影响：gin 在注册那一刻就把处理链拷贝
// 进每条路由，所以在注册路由之前调用它，之后注册的每条路由都带上。
func InstallBeforeRequestLog(engine *gin.Engine, handlers ...gin.HandlerFunc) {
	if len(handlers) == 0 {
		return
	}
	engine.Handlers = append(append([]gin.HandlerFunc{}, handlers...), engine.Handlers...)
}
