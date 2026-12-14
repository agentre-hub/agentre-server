package middleware

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/limit"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
)

// quotaFunc 每次请求取一次当前配额。限流配额是后台可改的运行设置（规格 2026-12-03
// 决策 9），因此它不能和中间件一样建一次就定死。
type quotaFunc func() int64

// perKeyLimit 是本文件全部限流中间件的**唯一**实现。
//
// 每个端点之间只有两处不同：Redis 里的计数前缀，以及「这一次算在谁头上」。把这
// 二十行按端点抄一遍的代价不是行数——是六份各自会漂移的 429 应答：某一份忘了
// Retry-After、某一份把 fail-open 写成 fail-closed，而这些差异不会有任何东西报错。
//
// 前缀必须各不相同：共用一个计数器时，一个端点被刷会把另外几个一起锁死，而它们的
// 发起方完全不同。
//
// keyOf 返回的第二个值是「这次请求受不受这道限流管辖」——按账号那道在取不到
// user_id 时不限流（交给后面的 handler 去回 401），按 IP 那道则一律管辖。
func perKeyLimit(prefix string, quota quotaFunc, keyOf func(*gin.Context) (string, bool)) gin.HandlerFunc {
	return perKeyLimitWith(func(q int64) periodTaker {
		// cago 的限流器把配额当构造参数，所以每请求造一个。它只是三个字段的不可变
		// 结构体，一次分配而已。
		return limit.NewPeriodLimit(windowSeconds, q, redis.Default(), prefix)
	}, quota, keyOf)
}

// windowSeconds 是所有端点共用的计数窗口，也是 429 里 Retry-After 的取值来源。
const windowSeconds = 60

// periodTaker 是 perKeyLimitWith 对限流器的全部需求。抽出来是为了让判定逻辑
// 能脱开 Redis 单独测——尤其是下面那条 fail-open。
type periodTaker interface {
	Take(ctx context.Context, key string) (func() error, error)
}

func perKeyLimitWith(takerOf func(int64) periodTaker, quota quotaFunc,
	keyOf func(*gin.Context) (string, bool)) gin.HandlerFunc {
	return func(c *gin.Context) {
		key, subject := keyOf(c)
		if !subject {
			c.Next()
			return
		}
		// 配额在这里读，不是构造时：改了运行设置，同一套路由的下一次请求就按新值算。
		// Take 返回的 cancel 用来「撤销这次计数」，这里不需要：请求已经发生了，
		// 就该算数。
		_, err := takerOf(quota()).Take(c.Request.Context(), key)
		if err == nil {
			c.Next()
			return
		}
		// PeriodLimit 把「被限流」和「Redis 故障」都从同一个 error 返回，只差
		// *httputils.Error 的 Status。必须按类型和状态码分开判，判错一次 Redis
		// 断线就会把整条限流路径从 fail-open 翻成全站 429。
		var httpErr *httputils.Error
		if errors.As(err, &httpErr) && httpErr.Status == http.StatusTooManyRequests {
			c.Header("Retry-After", strconv.Itoa(windowSeconds))
			apierr.Abort(c, http.StatusTooManyRequests, code.OperationFailed)
			return
		}
		// 判不出来就放行（fail-open）：限流是防滥用，不是鉴权判定，一次 Redis
		// 抖动不该把正常用户挡在门外。account_gate 的 fail-closed 与此刻意相反。
		c.Next()
	}
}

// byIP 按来源 IP 归集，一律受管辖。
func byIP(c *gin.Context) (string, bool) { return ginctx.ClientIP(c), true }

// byAccount 按账号归集。账号 id 由 SessionAuth 放进上下文，因此挂了这道限流的
// 分组必须排在它后面；取不到就不限流，让后面的 handler 去回 401。
func byAccount(c *gin.Context) (string, bool) {
	userID := ginctx.UserID(c)
	if userID == 0 {
		return "", false
	}
	return strconv.FormatInt(userID, 10), true
}

// AuthorizePerIPLimit：每 IP 每分钟最多 quota() 次（设备流）。
func AuthorizePerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:authz", quota, byIP)
}

// GithubAuthorizePerIPLimit：GitHub OAuth authorize 端点的 IP 限流。与设备流 Authorize 用独立计数前缀。
func GithubAuthorizePerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:github_authz", quota, byIP)
}

// GithubCallbackPerIPLimit：GitHub OAuth callback 端点的 IP 限流。与设备流 Authorize 用独立计数前缀。
func GithubCallbackPerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:github_callback", quota, byIP)
}

// PasskeyRegisterBeginPerIPLimit：通行密钥注册 begin 端点的 IP 限流。与设备流
// Authorize、GitHub OAuth 各用独立计数前缀——一个端点被刷不该把另外几个一起锁死。
func PasskeyRegisterBeginPerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:passkey_reg_begin_ip", quota, byIP)
}

// PasskeyRegisterBeginPerAccountLimit：通行密钥注册 begin 端点的**账号**限流。
//
// 按 IP 限流挡不住这一路：注册要求已登录，一个账号完全可以从任意多个出口发起，
// 每次都在 Redis 上留一条 challenge。它必须跑在 SessionAuth 之后。
func PasskeyRegisterBeginPerAccountLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:passkey_reg_begin_acct", quota, byAccount)
}

// PasskeyLoginBeginPerIPLimit：通行密钥**登录** begin 端点的 IP 限流。
//
// 只有按 IP 这一道：登录不要求任何标识（决策 10），此刻还没有账号可以按。计数前缀
// 与注册那道分开——共用一个计数器，一次登录洪水就会把注册一起锁死，而这两件事的
// 发起方完全不同。
func PasskeyLoginBeginPerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:passkey_login_begin_ip", quota, byIP)
}

// CredentialsIntrospectPerAccountLimit：/v1/credentials/introspect 按调用方账号限流。
// 必须排在 DeviceJWT 之后——byAccount 读的是它放进上下文的账号。
func CredentialsIntrospectPerAccountLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:credentials_introspect", quota, byAccount)
}

// EngineLeasePerDeviceLimit：/v1/engine/leases 按**已认证的设备**限流。
//
// 按 IP 会让同一出口后面的几台设备共用一份，按账号会让同账号的几台设备共用一份：一台
// 被刷，其余的都拿不到租约。所以键只取鉴权放进上下文的设备 id：换供应商、用途或
// access token 都不重开一桶。
// 必须排在鉴权与 DenyCLIAndTokens 之后：前者给出设备 id，后者拒绝的请求根本不算数。
func EngineLeasePerDeviceLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:engine_lease_device", quota, byDevice)
}

// AutomationHookPerIPLimit：公开 Webhook 入口按来源 IP 限流。
//
// 它挡住的是**未知 token**：地址里的 token 每一串都是随机的，按 token 限流对扫描毫无
// 用处，只有一个出口的洪水只能靠这一道。配额比按 token 那道宽（同一个出口后面可能是
// 一个组织的很多条地址）。
func AutomationHookPerIPLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:automation_hook_ip", quota, byIP)
}

// AutomationHookPerTokenLimit：公开 Webhook 入口按 token 的**摘要**限流。
//
// 键是摘要而不是 token：Redis 里因此永远不会出现地址里的那串凭证（它本身就是凭证）。
// 入口没有账号可以按，同一枚 token 可以来自很多出口，所以这一道才是「一条地址被刷爆」
// 的判据。必须排在按 IP 那道之后、路由绑定之前。
func AutomationHookPerTokenLimit(quota quotaFunc) gin.HandlerFunc {
	return perKeyLimit("rl:automation_hook_token", quota, byHookTokenDigest)
}

// byHookTokenDigest 按路径里的 token 摘要归集；拿不到或形状不对时不限流，交给入口按那个
// 唯一的 404 答（形状都不对的 token 根本不必计数）。
func byHookTokenDigest(c *gin.Context) (string, bool) {
	token := c.Param("token")
	if !automation_entity.ValidWebhookToken(token) {
		return "", false
	}
	return automation_entity.WebhookTokenDigest(token), true
}

// byDevice 按已认证的设备归集；没有设备（理论上不会走到这里）就不限流，交给后面的
// handler 按既有规则拒绝。
func byDevice(c *gin.Context) (string, bool) {
	deviceID := ginctx.DeviceID(c)
	if deviceID == 0 {
		return "", false
	}
	return strconv.FormatInt(deviceID, 10), true
}
