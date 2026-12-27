package portforward_ctr

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/redirectpath"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
)

const (
	// shareAuthPath 是分享子域上提交访问密码的保留路径。
	shareAuthPath = reservedPrefix + "share-auth"
	// webShareCSP 是网页应用匿名分享的严格沙箱策略：禁用外网连接，去掉 allow-same-origin，
	// 仅允许内联脚本/样式、表单交互以及 window.ui.openLink 所需的 allow-popups，且只允许被自身嵌入。
	webShareCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data: blob:; font-src data:; media-src data: blob:; " +
		"connect-src 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-scripts allow-forms allow-popups"
)

// ShareAccess 是匿名分享分支对服务层的全部需要（ISP），实现是 *app_share_svc.Shares。
type ShareAccess interface {
	ResolvePublic(ctx context.Context, prefix string) (*app_share_svc.PublicShare, error)
	// CheckAvailable 复查一条已经放行的分享：确实不可用返回 app_share_svc.ErrPublicUnavailable，
	// 这一次没查成返回别的错误。
	CheckAvailable(ctx context.Context, prefix string) error
	CheckRateLimit(ctx context.Context, shareID int64, clientIP string) (retryAfterSec int, allowed bool)
	VerifyAuthToken(ctx context.Context, share *app_share_entity.AppShare, token string) (bool, error)
	AuthenticatePassword(
		ctx context.Context, share *app_share_entity.AppShare, clientIP, password string,
	) (token string, ttl time.Duration, retryAfterSec int, err error)
	RecordOpen(ctx context.Context, shareID int64) error
}

// ShareHost 处理分享子域（s-<随机串>.<base_domain>）上的全部匿名访问。
// 与端口转发登录路径完全独立，不读取也不设置控制台或端口转发 cookie。
type ShareHost struct {
	fwd             *PortForward
	access          ShareAccess
	insecureCookies bool
	watch           *shareWatch
}

// NewShareHost 构造匿名分享子域处理器。
func NewShareHost(fwd *PortForward, access ShareAccess, insecureCookies bool) *ShareHost {
	host := &ShareHost{
		fwd:             fwd,
		access:          access,
		insecureCookies: insecureCookies,
	}
	if access != nil {
		host.watch = newShareWatch(access.CheckAvailable)
	}
	return host
}

func (s *ShareHost) authCookieName() string { return session.ShareCookieName(!s.insecureCookies) }
func (s *ShareHost) seenCookieName() string { return session.ShareSeenCookieName(!s.insecureCookies) }

// Dispatch 接管匹配分享前缀格式的子域请求。
func (s *ShareHost) Dispatch(c *gin.Context, prefix string) {
	if s.access == nil {
		writeShareUnavailablePage(c.Writer, c.Request)
		return
	}
	path := c.Request.URL.Path
	switch {
	case path == shareAuthPath && c.Request.Method == http.MethodPost:
		s.handlePasswordSubmit(c, prefix)
	case strings.HasPrefix(path, reservedPrefix):
		// 保留路径（含 /__agentre/callback）在分享子域上不开放，统一答失效页。
		writeShareUnavailablePage(c.Writer, c.Request)
	default:
		s.handleVisit(c, prefix)
	}
}

func (s *ShareHost) handlePasswordSubmit(c *gin.Context, prefix string) {
	ctx := c.Request.Context()
	pub, err := s.access.ResolvePublic(ctx, prefix)
	if err != nil || pub == nil || pub.Share == nil {
		writeShareUnavailablePage(c.Writer, c.Request)
		return
	}
	clientIP := ginctx.ClientIP(c)
	if retryAfter, ok := s.access.CheckRateLimit(ctx, pub.Share.ID, clientIP); !ok {
		writeShareRateLimited(c, retryAfter)
		return
	}
	returnTo := redirectpath.Local(c.PostForm("return"))
	if !pub.Share.HasPassword() {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Robots-Tag", "noindex")
		c.Redirect(http.StatusSeeOther, returnTo)
		return
	}

	password := c.PostForm("password")
	token, ttl, retryAfter, err := s.access.AuthenticatePassword(ctx, pub.Share, clientIP, password)
	if err != nil {
		switch {
		case errors.Is(err, app_share_svc.ErrPasswordLocked):
			c.Header("Retry-After", strconv.Itoa(retryAfter))
			writeSharePasswordPage(c.Writer, c.Request, http.StatusTooManyRequests, returnTo, sharePasswordNoticeLocked)
		case errors.Is(err, app_share_svc.ErrPasswordInvalid):
			writeSharePasswordPage(c.Writer, c.Request, http.StatusUnauthorized, returnTo, sharePasswordNoticeInvalid)
		default:
			logger.Ctx(ctx).Warn("app share password auth failed", zap.Int64("shareId", pub.Share.ID), zap.Error(err))
			writeShareUnavailablePage(c.Writer, c.Request)
		}
		return
	}

	session.SetCookie(c, s.authCookieName(), token, ttl, s.insecureCookies)
	c.Header("Cache-Control", "no-store")
	c.Header("X-Robots-Tag", "noindex")
	c.Redirect(http.StatusSeeOther, returnTo)
}

func (s *ShareHost) handleVisit(c *gin.Context, prefix string) {
	ctx := c.Request.Context()
	pub, err := s.access.ResolvePublic(ctx, prefix)
	if err != nil || pub == nil || pub.Share == nil {
		writeShareUnavailablePage(c.Writer, c.Request)
		return
	}
	if retryAfter, ok := s.access.CheckRateLimit(ctx, pub.Share.ID, ginctx.ClientIP(c)); !ok {
		writeShareRateLimited(c, retryAfter)
		return
	}

	if pub.Share.HasPassword() {
		token, _ := c.Cookie(s.authCookieName())
		ok, err := s.access.VerifyAuthToken(ctx, pub.Share, token)
		if err != nil {
			logger.Ctx(ctx).Warn("app share auth token verify failed", zap.Int64("shareId", pub.Share.ID), zap.Error(err))
			ok = false
		}
		if !ok {
			if isTopLevelNavigation(c.Request) {
				writeSharePasswordPage(c.Writer, c.Request, http.StatusUnauthorized,
					redirectpath.Local(c.Request.URL.RequestURI()), sharePasswordNoticeNone)
			} else {
				writeShareText(c.Writer, http.StatusUnauthorized, "password required")
			}
			return
		}
	}

	switch pub.Share.Kind {
	case app_share_entity.KindWeb:
		s.serveWeb(c, pub)
	case app_share_entity.KindProgram:
		s.serveProgram(c, pub.Share)
	default:
		writeShareUnavailablePage(c.Writer, c.Request)
	}
}

func (s *ShareHost) serveWeb(c *gin.Context, pub *app_share_svc.PublicShare) {
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		writeShareText(c.Writer, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if c.Request.URL.Path != "/" && c.Request.URL.Path != "" {
		writeShareText(c.Writer, http.StatusNotFound, "not found")
		return
	}

	s.recordOpenIfNewSession(c, pub.Share)

	h := c.Writer.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", webShareCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Cache-Control", "no-store")
	h.Del("Content-Length")
	c.Writer.WriteHeader(http.StatusOK)
	if c.Request.Method != http.MethodHead {
		rendered := renderSharedWebHTML(pub.HTML, pub.Share.Title, c.Request.Header.Get("Accept-Language"))
		_, _ = io.WriteString(c.Writer, rendered)
	}
}

func (s *ShareHost) serveProgram(c *gin.Context, share *app_share_entity.AppShare) {
	ctx := c.Request.Context()
	if s.fwd == nil {
		writeShareAppUnavailablePage(c.Writer, c.Request)
		return
	}
	online, err := s.fwd.presence.IsDaemonOnline(ctx, share.UserID, share.DeviceFingerprint)
	if err != nil {
		logger.Ctx(ctx).Warn("app share presence lookup failed", zap.Int64("shareId", share.ID), zap.Error(err))
		writeShareAppUnavailablePage(c.Writer, c.Request)
		return
	}
	if !online {
		writeShareAppUnavailablePage(c.Writer, c.Request)
		return
	}

	handler, release, err := s.fwd.acquire(ctx, share.UserID, share.DeviceFingerprint, share.MappingID)
	if err != nil {
		logger.Ctx(ctx).Warn("app share forward acquire failed", zap.Int64("shareId", share.ID), zap.Error(err))
		writeShareAppUnavailablePage(c.Writer, c.Request)
		return
	}
	defer release()

	seenCookie := s.buildOpenCookie(c)
	stripShareForwardHeaders(c.Request)
	state := &shareRequestState{}
	forwardCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.Request = c.Request.WithContext(withShareRequest(forwardCtx, state))
	c.Writer.Header().Set("X-Robots-Tag", "noindex")
	c.Status(http.StatusOK)
	cut := &shareCut{cancel: cancel, w: c.Writer}
	rw := newShareResponseWriter(c.Writer, seenCookie, state)
	rw.cut = cut
	defer s.watch.add(ctx, share.Prefix, cut)()
	handler.ServeHTTP(rw, c.Request)
	wasCut := cut.finish(rw, c.Request)
	if seenCookie != "" && !state.proxyFailed && !wasCut {
		s.incrementOpenCount(ctx, share.ID)
	}
}

// buildOpenCookie 在尚未计数的顶层导航上构造会话计数 cookie（maxAge=0）的 Set-Cookie 串；
// 无需计数时返回空串。与上游 Set-Cookie 分开追加，避免被响应过滤器当成上游伪造 cookie 丢弃。
func (s *ShareHost) buildOpenCookie(c *gin.Context) string {
	if !isTopLevelNavigation(c.Request) {
		return ""
	}
	seenName := s.seenCookieName()
	if v, err := c.Cookie(seenName); err == nil && v == "1" {
		return ""
	}
	return (&http.Cookie{
		Name:     seenName,
		Value:    "1",
		Path:     "/",
		HttpOnly: true,
		Secure:   !s.insecureCookies,
		SameSite: http.SameSiteLaxMode,
	}).String()
}

// prepareOpenCookie 在尚未计数的顶层导航上预置会话计数 cookie（maxAge=0），返回本次是否需要计数。
func (s *ShareHost) prepareOpenCookie(c *gin.Context) bool {
	ck := s.buildOpenCookie(c)
	if ck == "" {
		return false
	}
	c.Writer.Header().Add("Set-Cookie", ck)
	return true
}

func (s *ShareHost) incrementOpenCount(ctx context.Context, shareID int64) {
	if err := s.access.RecordOpen(ctx, shareID); err != nil {
		logger.Ctx(ctx).Warn("app share open count increment failed",
			zap.Int64("shareId", shareID), zap.Error(err))
	}
}

// recordOpenIfNewSession 仅在没有计数会话 cookie 的顶层导航上递增一次打开次数。
// 计数 cookie 使用会话寿命（maxAge=0），不跨浏览器会话持久化；子资源与刷新不会重复计数。
func (s *ShareHost) recordOpenIfNewSession(c *gin.Context, share *app_share_entity.AppShare) {
	if s.prepareOpenCookie(c) {
		s.incrementOpenCount(c.Request.Context(), share.ID)
	}
}

func writeShareRateLimited(c *gin.Context, retryAfterSec int) {
	if retryAfterSec <= 0 {
		retryAfterSec = 60
	}
	c.Header("Retry-After", strconv.Itoa(retryAfterSec))
	if preferEnglish(c.Request.Header.Get("Accept-Language")) {
		writeShareText(c.Writer, http.StatusTooManyRequests, "Too many requests. Please try again later.")
		return
	}
	writeShareText(c.Writer, http.StatusTooManyRequests, "请求过于频繁，请稍后再试。")
}

// isOurCookieName 判断 cookie 名是否属于本系统（控制台会话、端口转发票、分享密码票、分享计数票）。
func isOurCookieName(name string) bool {
	switch strings.TrimSpace(name) {
	case session.ShareCookieName(true),
		session.ShareCookieName(false),
		session.ShareSeenCookieName(true),
		session.ShareSeenCookieName(false),
		session.ForwardCookieName(true),
		session.ForwardCookieName(false),
		session.HostCookieName,
		session.CookieName:
		return true
	default:
		return false
	}
}

// sanitizeShareSetCookie 清洗程序应用分享响应里的单条 Set-Cookie：
//   - 若使用了本系统的任何 cookie 名则整条丢弃，防止应用覆盖或伪造系统凭据；
//   - 剥离所有 Domain 属性，使 cookie 始终为 host-only，不能跨到其它分享或端口转发子域。
func sanitizeShareSetCookie(raw string) (string, bool) {
	parts := strings.Split(raw, ";")
	if len(parts) == 0 {
		return "", false
	}
	first := strings.TrimSpace(parts[0])
	name, _, hasEq := strings.Cut(first, "=")
	name = strings.TrimSpace(name)
	if !hasEq || name == "" || isOurCookieName(name) {
		return "", false
	}
	kept := make([]string, 0, len(parts))
	kept = append(kept, first)
	for _, attr := range parts[1:] {
		attr = strings.TrimSpace(attr)
		if attr == "" {
			continue
		}
		attrName, _, _ := strings.Cut(attr, "=")
		if strings.EqualFold(strings.TrimSpace(attrName), "Domain") {
			continue
		}
		kept = append(kept, attr)
	}
	return strings.Join(kept, "; "), true
}

// shareResponseWriter 在程序应用分享写响应头前清洗上游 Set-Cookie，并按需附带服务端计数 cookie。
// 转发 Flush / Hijack / Unwrap 以保持流式响应与 WebSocket 升级不受影响。
type shareResponseWriter struct {
	w           http.ResponseWriter
	seenCookie  string
	state       *shareRequestState
	cut         *shareCut
	wroteHeader bool
}

func newShareResponseWriter(w http.ResponseWriter, seenCookie string, state *shareRequestState) *shareResponseWriter {
	return &shareResponseWriter{w: w, seenCookie: seenCookie, state: state}
}

func (rw *shareResponseWriter) Header() http.Header { return rw.w.Header() }

func (rw *shareResponseWriter) Unwrap() http.ResponseWriter { return rw.w }

func (rw *shareResponseWriter) sanitizeOnce() {
	if rw.wroteHeader {
		return
	}
	rw.wroteHeader = true
	h := rw.w.Header()
	raw := h.Values("Set-Cookie")
	h.Del("Set-Cookie")
	for _, v := range raw {
		if cleaned, ok := sanitizeShareSetCookie(v); ok {
			h.Add("Set-Cookie", cleaned)
		}
	}
	if rw.seenCookie != "" && (rw.state == nil || !rw.state.proxyFailed) {
		h.Add("Set-Cookie", rw.seenCookie)
	}
}

func (rw *shareResponseWriter) WriteHeader(code int) {
	rw.sanitizeOnce()
	rw.w.WriteHeader(code)
}

func (rw *shareResponseWriter) Write(p []byte) (int, error) {
	rw.sanitizeOnce()
	return rw.w.Write(p)
}

func (rw *shareResponseWriter) Flush() {
	rw.sanitizeOnce()
	if f, ok := rw.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (rw *shareResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := rw.w.(http.Hijacker)
	if !ok {
		return nil, nil, http.ErrNotSupported
	}
	conn, buffered, err := hj.Hijack()
	if err == nil && rw.cut != nil {
		rw.cut.hijacked(conn)
	}
	return conn, buffered, err
}

// stripShareForwardHeaders 转发到程序应用前剥离本系统的凭据与 cookie，去掉访客伪造的
// 所有 X-Agentre-* 头，再显式写入 X-Agentre-Visitor: 1。被转发应用自己的 cookie 原样保留。
// 应用访问凭据由设备在交给应用之前写入，不经过 server。
func stripShareForwardHeaders(r *http.Request) {
	r.Header.Del("Authorization")
	var kept []string
	for _, line := range r.Header.Values("Cookie") {
		for _, part := range strings.Split(line, ";") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			name, _, _ := strings.Cut(part, "=")
			if isOurCookieName(name) {
				continue
			}
			kept = append(kept, part)
		}
	}
	r.Header.Del("Cookie")
	if len(kept) > 0 {
		r.Header.Set("Cookie", strings.Join(kept, "; "))
	}

	for name := range r.Header {
		if isAgentreHeader(name) {
			delete(r.Header, name)
		}
	}
	// 在 Connection 里点名会让应用前面的代理把我们写的那个头删掉。
	connection := r.Header.Values("Connection")
	r.Header.Del("Connection")
	for _, line := range connection {
		var names []string
		for _, name := range strings.Split(line, ",") {
			if name = strings.TrimSpace(name); name != "" && !isAgentreHeader(name) {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			r.Header.Add("Connection", strings.Join(names, ", "))
		}
	}
	r.Header.Set("X-Agentre-Visitor", "1")
}

// isAgentreHeader 按应用读到的样子认：不少框架把头名换成环境变量，字母数字以外的字符都成了
// 下划线，X_Agentre_Visitor 与 X-Agentre-Visitor 因此是同一个。
func isAgentreHeader(name string) bool {
	normalized := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, name)
	return strings.HasPrefix(normalized, "x-agentre-")
}
