package portforward_svc

import (
	"net/http"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
)

// ServeHTTP 把这次请求交给这条映射的转发代理，并保证一份没送完的响应不会看起来像送完了。
//
// 连接或映射中途没了时，代理只是从 ServeHTTP 正常返回；不带 Content-Length 的响应于是照样
// 写出收尾分片，浏览器把一份缺了后半截的文件当成下载完成。这里在那种情形下直接断开浏览器
// 的连接，它看到的就是下载失败。
func (s *proxySlot) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.proxy.ServeHTTP(w, r)
	// 浏览器自己走了，或代理答的是它自己那张完整的失败页：没有半截的响应要掐断。
	if r.Context().Err() != nil || w.Header().Get(portforwardhost.FailureKindHeader) != "" {
		return
	}
	if !s.interrupted() {
		return
	}
	logger.Ctx(r.Context()).Warn("port forward response interrupted, dropping the browser connection",
		zap.Int64("userId", s.entry.key.userID), zap.String("machineFingerprint", s.entry.key.fingerprint),
		zap.Int64("mappingId", s.mappingID))
	dropConnection(w)
}

// interrupted 回答「这条映射的连接或它自己是不是已经没了」。刚好在响应送完之后才没的也算：
// 多报一次失败，好过漏掉一份残缺的文件。
func (s *proxySlot) interrupted() bool {
	select {
	case <-s.entry.conn.Done():
		return true
	default:
	}
	s.pool.mu.Lock()
	defer s.pool.mu.Unlock()
	return s.entry.dead || s.entry.proxies[s.mappingID] != s
}

// dropConnection 关掉浏览器那条连接，不写收尾。它要拿到最里层的 ResponseWriter：gin 那层
// 在写过正文之后拒绝 Hijack。已经升级（被代理拿走）的连接由代理自己关，这里拿不到，不必管。
func dropConnection(w http.ResponseWriter) {
	for {
		wrapped, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = wrapped.Unwrap()
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		return
	}
	if conn, _, err := hijacker.Hijack(); err == nil {
		_ = conn.Close()
	}
}
