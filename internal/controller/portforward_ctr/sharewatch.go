package portforward_ctr

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
)

// 新请求在进门时判一次能不能访问；这个文件管已经进了门的——WebSocket、事件流、还在传的下载与
// 上传：分享变得不可用（关闭、换地址、到期、应用不再允许分享……）之后它们也要断。

const (
	// shareCheckInterval 是复查的间隔，也就是分享不可用之后最迟多久断开。
	shareCheckInterval = 15 * time.Second
	// shareCheckTimeout 是一次复查最久等多久，超过就算这一次没查成。
	shareCheckTimeout = 5 * time.Second
	// maxShareCheckFailures 是连续几次没查成才断开（约一分钟）。偶尔一次查不成不该把访客
	// 全部踢掉；一直查不成也不能无限期放行。
	maxShareCheckFailures = 4
)

// shareWatch 按分享复查：同一个分享有多少条请求开着都只查一次，没有请求开着就不查。
type shareWatch struct {
	check        func(ctx context.Context, prefix string) error
	interval     time.Duration
	checkTimeout time.Duration

	mu     sync.Mutex
	shares map[string]*watchedShare
}

type watchedShare struct {
	requests map[*shareCut]struct{}
	timer    *time.Timer
	failures int
}

func newShareWatch(check func(ctx context.Context, prefix string) error) *shareWatch {
	return &shareWatch{
		check:        check,
		interval:     shareCheckInterval,
		checkTimeout: shareCheckTimeout,
		shares:       make(map[string]*watchedShare),
	}
}

// add 把一条已经放行的请求记在它的分享名下，返回的函数在请求结束时调用。
func (w *shareWatch) add(ctx context.Context, prefix string, request *shareCut) (remove func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	share := w.shares[prefix]
	if share == nil {
		share = &watchedShare{requests: make(map[*shareCut]struct{})}
		w.shares[prefix] = share
		// 复查活得比这一次请求久：只留它的日志上下文。
		background := context.WithoutCancel(ctx)
		share.timer = time.AfterFunc(w.interval, func() { w.recheck(background, prefix, share) })
	}
	share.requests[request] = struct{}{}
	return func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(share.requests, request)
		if len(share.requests) == 0 && w.shares[prefix] == share {
			share.timer.Stop()
			delete(w.shares, prefix)
		}
	}
}

func (w *shareWatch) recheck(ctx context.Context, prefix string, share *watchedShare) {
	started := time.Now()
	checkCtx, cancel := context.WithTimeout(ctx, w.checkTimeout)
	err := w.check(checkCtx, prefix)
	cancel()

	w.mu.Lock()
	if w.shares[prefix] != share {
		w.mu.Unlock()
		return
	}
	switch {
	case err == nil:
		share.failures = 0
	case errors.Is(err, app_share_svc.ErrPublicUnavailable):
		share.failures = maxShareCheckFailures
	default:
		share.failures++
	}
	if share.failures < maxShareCheckFailures {
		share.timer.Reset(max(w.interval-time.Since(started), 0))
		w.mu.Unlock()
		return
	}
	delete(w.shares, prefix)
	requests := share.requests
	share.requests = make(map[*shareCut]struct{})
	w.mu.Unlock()

	logger.Ctx(ctx).Info("app share no longer available, closing open requests",
		zap.Int("requests", len(requests)), zap.Error(err))
	for request := range requests {
		request.cut()
	}
}

// shareCut 断开一条已经放行的请求。cut 由复查调用，其余方法都在处理请求的 goroutine 上。
type shareCut struct {
	cancel context.CancelFunc
	w      http.ResponseWriter

	mu   sync.Mutex
	done bool
	// over 之后这条 TCP 连接可能已经在服务下一个请求，不能再碰。
	over bool
	conn net.Conn
}

func (c *shareCut) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.over {
		return
	}
	c.done = true
	if c.conn != nil {
		_ = c.conn.Close()
	} else {
		// 访客不再读的时候写会一直卡着，取消 ctx 叫不醒它。
		_ = http.NewResponseController(c.w).SetWriteDeadline(time.Now())
	}
	c.cancel()
}

// hijacked 记下升级之后交出去的连接；已经断过的当场关掉。
func (c *shareCut) hijacked(conn net.Conn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.conn = conn
	if c.done {
		_ = conn.Close()
	}
}

// finish 在转发返回之后收尾，交回这条请求是不是被断开的。断开时响应头还没发出去的，答链接
// 不可用那一页；已经开始答的只能掐断连接——照常返回会写出收尾，访客会把半截内容当成完整的。
func (c *shareCut) finish(rw *shareResponseWriter, r *http.Request) (cut bool) {
	c.mu.Lock()
	c.over = true
	cut, upgraded := c.done, c.conn != nil
	c.mu.Unlock()
	if !cut || upgraded {
		return cut
	}
	if !rw.wroteHeader && r.ContentLength == 0 {
		_ = http.NewResponseController(c.w).SetWriteDeadline(time.Time{})
		writeShareUnavailablePage(c.w, r)
		return true
	}
	dropConnection(c.w)
	return true
}

// dropConnection 断开访客的连接，不写响应的收尾。不能只 panic(http.ErrAbortHandler)：gin 的
// Recovery 会吞掉它再正常收尾。gin 自己的 Hijack 在写过正文之后一律拒绝，所以从外往里逐层试。
func dropConnection(w http.ResponseWriter) {
	for w != nil {
		if hijacker, ok := w.(http.Hijacker); ok {
			conn, _, err := hijacker.Hijack()
			if err == nil {
				_ = conn.Close()
				return
			}
			if errors.Is(err, http.ErrHijacked) {
				return // 转发那一层已经断开过
			}
		}
		wrapped, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		w = wrapped.Unwrap()
	}
	panic(http.ErrAbortHandler)
}
