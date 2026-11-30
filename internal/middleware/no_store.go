package middleware

import "github.com/gin-gonic/gin"

// NoStore 给这条路由的**所有**应答加上 Cache-Control: no-store。它必须装在鉴权之前：
// 401/403 同样是这条端点拒绝过一枚凭据的痕迹，不能被浏览器或中间代理缓存；放在 c.Next
// 之前写头，后面处理器 panic 时由全局 recover 写出的 500 也带着它。
//
// 只给确实可能带凭据或 key 的端点用，不要装到整组路由上：同组的拉取、头像读取没有这个
// 要求，头的变化也不该顺手扩到它们身上。
func NoStore() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Next()
	}
}
