package safefetch

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// ErrTooLarge 表示下载量超过上限。
var ErrTooLarge = errors.New("download exceeds the size limit")

const proxyHeaderTimeout = 10 * time.Second

// Proxy 是只在一次取回期间存在、只在本机监听的 HTTP CONNECT 代理，给 git 这类自己建立
// 连接的外部程序用：它们的每一次连接（含跳转后的）都由 Dialer 解析、核对并连接，下载量
// 也在这里边收边计。
type Proxy struct {
	dialer *Dialer
	ln     net.Listener
	ctx    context.Context
	cancel context.CancelFunc
	fail   context.CancelCauseFunc
	remain atomic.Int64
	wg     sync.WaitGroup
}

// StartProxy 启动代理，ctx 结束时切断全部连接。地址被拒或下载量超过 maxBytes 时，以对应的错误调用 fail 并切断
// 全部连接；普通的连接失败只影响那一次连接。用完必须 Close。
func (d *Dialer) StartProxy(ctx context.Context, maxBytes int64, fail context.CancelCauseFunc) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &Proxy{dialer: d, ln: ln, fail: fail}
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.remain.Store(maxBytes)
	p.wg.Go(p.serve)
	return p, nil
}

// URL 是交给外部程序的代理地址。
func (p *Proxy) URL() string { return "http://" + p.ln.Addr().String() }

// Close 停止监听、切断全部连接并等它们收尾。
func (p *Proxy) Close() {
	p.cancel()
	_ = p.ln.Close()
	p.wg.Wait()
}

func (p *Proxy) serve() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.wg.Go(func() { p.handle(conn) })
	}
}

func (p *Proxy) refuse(cause error) {
	p.fail(cause)
	p.cancel()
}

func (p *Proxy) handle(client net.Conn) {
	defer func() { _ = client.Close() }()
	stop := context.AfterFunc(p.ctx, func() { _ = client.Close() })
	defer stop()

	_ = client.SetReadDeadline(time.Now().Add(proxyHeaderTimeout))
	br := bufio.NewReader(client)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	if req.Method != http.MethodConnect {
		// 只有明文 HTTP 会不经 CONNECT 过来。先记下原因再答复：对方收到答复就可能退出。
		p.fail(ErrInvalidURL)
		_, _ = io.WriteString(client, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		p.cancel()
		return
	}

	upstream, err := p.dialer.DialContext(p.ctx, "tcp", req.Host)
	if err != nil {
		if errors.Is(err, ErrAddressBlocked) || errors.Is(err, ErrInvalidURL) {
			p.refuse(err)
			return
		}
		_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		return
	}
	defer func() { _ = upstream.Close() }()
	stopUpstream := context.AfterFunc(p.ctx, func() { _ = upstream.Close() })
	defer stopUpstream()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}

	// 任一方向结束就收掉整条隧道：TLS 会自己说明是否正常结束，半关闭没有用处。
	p.wg.Go(func() {
		_, _ = io.Copy(upstream, br)
		_ = upstream.Close()
	})
	_, err = io.Copy(&countingWriter{w: client, remain: &p.remain}, upstream)
	if errors.Is(err, ErrTooLarge) {
		p.refuse(err)
	}
}

// countingWriter 从各连接共用的余额里扣减，余额用完时不再写出。
type countingWriter struct {
	w      io.Writer
	remain *atomic.Int64
}

func (c *countingWriter) Write(b []byte) (int, error) {
	if c.remain.Add(-int64(len(b))) < 0 {
		return 0, ErrTooLarge
	}
	return c.w.Write(b)
}
