package middleware

import (
	"context"
	"net/http"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// Actor 是这次管理操作的执行者：写审计时用的就是这里的名字与邮箱（当时的取值，
// 账号之后改名或被删除都不回写历史），IP 是本次请求的来源。
type Actor struct {
	ID    int64
	Name  string
	Email string
	IP    string
}

// adminActorKey 是操作者在请求上下文里的键。用私有类型而不是字符串，别处塞不进一份
// 冒充的。
type adminActorKey struct{}

// RequireAdmin 要求浏览器会话属于一个管理员（规格 2026-12-03「管理员与入口」、
// 决策 7）。必须挂在 SessionAuth 之后：会话本身与账号闸门已由它判过，这里只回答
// 「是不是管理员」，并把操作者放进上下文供写审计。
//
// 判定失败不是「不是管理员」：查库出错答 500，不能把一次库抖动说成权限不足。
// 设备令牌与个人令牌根本到不了这里——它们没有会话 cookie，SessionAuth 先答 401。
func RequireAdmin() gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		userID := ginctx.UserID(c)
		if userID == 0 {
			abortUnauthorized(c)
			return
		}
		isAdmin, err := user_svc.User().IsAdmin(ctx, userID)
		if err != nil {
			logger.Ctx(ctx).Error("判断管理员身份失败", zap.Int64("userId", userID), zap.Error(err))
			apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
			return
		}
		if !isAdmin {
			abortForbidden(c)
			return
		}
		u, err := user_svc.User().Find(ctx, userID)
		if err != nil || u == nil {
			logger.Ctx(ctx).Error("读取管理员账号失败", zap.Int64("userId", userID), zap.Error(err))
			apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
			return
		}
		actor := Actor{
			ID:    u.ID,
			Name:  u.DisplayName,
			Email: u.Email,
			IP:    ginctx.ClientIP(c),
		}
		c.Request = c.Request.WithContext(context.WithValue(ctx, adminActorKey{}, actor))
		c.Next()
	}
}

// AdminActor 取出 RequireAdmin 放进上下文的操作者；不在那组路由里时 ok 为 false。
func AdminActor(ctx context.Context) (Actor, bool) {
	actor, ok := ctx.Value(adminActorKey{}).(Actor)
	return actor, ok
}
