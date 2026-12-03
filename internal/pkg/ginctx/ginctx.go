// Package ginctx 集中定义鉴权中间件与控制器共享的 gin 上下文键和访问器。
// 本包只搬运已验证的值，不执行鉴权判定，也不依赖业务层。
package ginctx

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

const (
	KeyUserID           = "user_id"
	KeyDeviceID         = "device_id"
	KeyDeviceKind       = "device_kind"
	KeyCredentialHandle = "credential_handle"
	KeyCSRFToken        = "csrf_token"
	KeyScopes           = "scopes"
)

// SetUserID 记下这条请求属于哪个账号。会话与设备两种鉴权都要落这一个键。
func SetUserID(c *gin.Context, userID int64) { c.Set(KeyUserID, userID) }

// SetDevice 记下调用方是哪台设备、什么形态。仅设备 JWT 分支有值。
func SetDevice(c *gin.Context, deviceID int64, kind string) {
	c.Set(KeyDeviceID, deviceID)
	c.Set(KeyDeviceKind, kind)
}

// SetCredentialHandle 转交已校验凭据的非机密句柄。中继类长连接只在 upgrade 时过一次
// 中间件，之后要靠它自己反复复查撤销，因此下游必须拿得到。
func SetCredentialHandle(c *gin.Context, handle string) { c.Set(KeyCredentialHandle, handle) }

// SetScopes 记下调用方被授予的范围。只有个人 token 分支有值。
func SetScopes(c *gin.Context, scopes []string) { c.Set(KeyScopes, scopes) }

// SetCSRFToken 记下会话侧的 CSRF token，供 CSRF 判据比对。仅 cookie 分支有值。
func SetCSRFToken(c *gin.Context, token string) { c.Set(KeyCSRFToken, token) }

// UserID 取调用方账号；键不存在或类型不符一律 0，由调用方按各自的 401 判据处理。
func UserID(c *gin.Context) int64 { return valueOf[int64](c, KeyUserID) }

// RequireUserID 取调用方账号；键不在（0）时交出 401 而非继续往下跑。
//
// 中间件已经保证它在，这里只是不让一次装配错误静默地变成「操作别人的账号」。
func RequireUserID(c *gin.Context) (int64, error) {
	userID := UserID(c)
	if userID == 0 {
		return 0, i18n.NewErrorWithStatus(c.Request.Context(), http.StatusUnauthorized, code.Unauthorized)
	}
	return userID, nil
}

// DeviceID 取调用方设备；会话分支没有这个键，读出来是 0。
func DeviceID(c *gin.Context) int64 { return valueOf[int64](c, KeyDeviceID) }

// DeviceKind 取设备形态；会话分支没有这个键，读出来是空串。
func DeviceKind(c *gin.Context) string { return valueOf[string](c, KeyDeviceKind) }

// CredentialHandle 取本次请求所用凭据的句柄；会话分支为空串。
func CredentialHandle(c *gin.Context) string { return valueOf[string](c, KeyCredentialHandle) }

// Scopes 取个人 token 被授予的范围；其余调用方为空（它们的能力由形态决定，不按范围裁）。
func Scopes(c *gin.Context) []string { return valueOf[[]string](c, KeyScopes) }

// CSRFToken 取会话的 CSRF token；非会话分支为空串，正好是 csrfOK 的失败判据。
func CSRFToken(c *gin.Context) string { return valueOf[string](c, KeyCSRFToken) }

// ClientIP 交回这次请求的来源地址：按 IP 的限流、审计记录与会话清单共用这一个判定。
//
// X-Forwarded-For 只在请求确实来自运行设置里的可信代理时才作数（名单空 = 谁都不信）。
// 采信时从右往左走并跳过可信的那几跳：最右边是最近一跳填的，左边那些它只是照抄请求方
// 给的内容，所以第一个不可信的合法地址才是客户端。写坏的格子跳过；整条头都不可用就
// 退回对端地址。
//
// 名单每次请求重算：它至多 50 项，比缓存一致性便宜，而且后台改完的下一次请求就生效。
func ClientIP(c *gin.Context) string {
	peer := c.RemoteIP()
	peerAddr, err := netip.ParseAddr(peer)
	if err != nil {
		return peer
	}
	peerAddr = peerAddr.Unmap()
	trusted := trustedPrefixes(runtimesettings.Current().TrustedProxies)
	if !inPrefixes(trusted, peerAddr) {
		return peer
	}
	for _, entry := range forwardedFor(c) {
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if inPrefixes(trusted, addr) {
			continue
		}
		// 交出规范化后的地址：它同时是 Redis 里的限流键，同一个地址的两种写法
		// 不该分成两个桶。
		return addr.String()
	}
	return peer
}

// forwardedFor 把 X-Forwarded-For 的全部行按从右到左摊平。反代可能追加新的一行而不是
// 扩写原行，两种写法的语义相同，最右边的格子最近。
func forwardedFor(c *gin.Context) []string {
	lines := c.Request.Header.Values("X-Forwarded-For")
	entries := make([]string, 0, len(lines))
	for i := len(lines) - 1; i >= 0; i-- {
		items := strings.Split(lines[i], ",")
		for j := len(items) - 1; j >= 0; j-- {
			if item := strings.TrimSpace(items[j]); item != "" {
				entries = append(entries, item)
			}
		}
	}
	return entries
}

// trustedPrefixes 把名单摊成前缀表；不像 IP 也不像 CIDR 的项在这里没有意义（设置保存时
// 已经校验过），直接丢掉。
func trustedPrefixes(list []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(list))
	for _, item := range list {
		item = strings.TrimSpace(item)
		if prefix, err := netip.ParsePrefix(item); err == nil {
			out = append(out, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
}

func inPrefixes(prefixes []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range prefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func valueOf[T any](c *gin.Context, key string) T {
	v, _ := c.Get(key)
	typed, _ := v.(T)
	return typed
}
