package portforward_svc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"

	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// ── 测试用的拨号面 ──────────────────────────────────────────────────────

// stubDial 是一次拨号的产物：两端各一条 protorpc.Conn，以及本端那条连接被收掉没有。
type stubDial struct {
	userID      int64
	fingerprint string
	timeout     time.Duration
	ctx         context.Context

	conn      *protorpc.Conn
	transport *testutils.MemFrameConn
	// device 只用来往本端推通知（撤销）；它不跑 Serve，于是发过去的帧留在缓冲里可数。
	device          *protorpc.Conn
	deviceTransport *testutils.MemFrameConn

	mu     sync.Mutex
	closed bool
}

func (d *stubDial) isClosed() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.closed
}

type stubDialer struct {
	mu    sync.Mutex
	dials []*stubDial
	err   error
	// delay 让并发的取用真的重叠在同一次拨号上。
	delay time.Duration
	// gate 非 nil 时这次拨号一直卡在里面，直到它被关掉。「收工时还有一次拨号没落定」
	// 只有这样才造得出来——delay 是个定数，等出来的是同一件事的一个特例。
	gate chan struct{}
	// entered 在拨号真的进到里面时收到一下，于是用例不必靠 sleep 去猜它开始了没有。
	entered chan struct{}
	// callTimeout 压掉引擎的兜底预算，免得一次没人应答的调用把用例拖住。
	callTimeout time.Duration
}

func (d *stubDialer) DialPortForward(
	ctx context.Context, userID int64, fingerprint string, timeout time.Duration,
) (*protorpc.Conn, func(), error) {
	d.mu.Lock()
	failure, delay, callTimeout := d.err, d.delay, d.callTimeout
	gate, entered := d.gate, d.entered
	d.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if gate != nil {
		<-gate
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	if failure != nil {
		return nil, nil, failure
	}
	if callTimeout <= 0 {
		callTimeout = 50 * time.Millisecond
	}
	clientTransport, deviceTransport := testutils.NewFramePipe()
	conn := protorpc.NewConn(clientTransport, protorpc.NewRegistry(), protorpc.WithCallTimeout(callTimeout))
	go conn.Serve(context.Background())
	dial := &stubDial{
		userID: userID, fingerprint: fingerprint, timeout: timeout, ctx: ctx,
		conn: conn, transport: clientTransport,
		device:          protorpc.NewConn(deviceTransport, protorpc.NewRegistry()),
		deviceTransport: deviceTransport,
	}
	d.mu.Lock()
	d.dials = append(d.dials, dial)
	d.mu.Unlock()
	return conn, func() {
		dial.mu.Lock()
		dial.closed = true
		dial.mu.Unlock()
		_ = conn.Close()
	}, nil
}

func (d *stubDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.dials)
}

func (d *stubDialer) at(i int) *stubDial {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials[i]
}

const (
	testUserID = int64(7)
	testFP     = "fp-machine"
)

func newTestPool(t *testing.T, dialer MachineDialer, idle time.Duration) *Pool {
	t.Helper()
	pool := New(Config{IdleTimeout: idle}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })
	return pool
}

// ── 目标一：同一账号对同一台设备的并发请求共用一条已握手的连接 ─────────────

func TestPool_ConcurrentAcquire_SharesOneConnection(t *testing.T) {
	dialer := &stubDialer{delay: 20 * time.Millisecond}
	pool := newTestPool(t, dialer, time.Minute)

	const callers = 8
	handlers := make([]http.Handler, callers)
	releases := make([]func(), callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			handler, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
			require.NoError(t, err)
			handlers[i], releases[i] = handler, release
		}()
	}
	wg.Wait()

	require.Equal(t, 1, dialer.count(), "同一台设备上的并发取用只该拨一次")
	for i := 1; i < callers; i++ {
		require.Equal(t, handlers[0], handlers[i], "同一条映射上的并发取用共用同一个 Proxy")
	}
	for _, release := range releases {
		release()
	}
}

func TestPool_DifferentMachines_DoNotShareAConnection(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)

	_, releaseA, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer releaseA()
	// 同一台机器、另一个账号：池的键是（账号, 设备），跨账号不共用连接。
	_, releaseB, err := pool.Acquire(context.Background(), testUserID+1, testFP, 3000)
	require.NoError(t, err)
	defer releaseB()

	require.Equal(t, 2, dialer.count())
}

// ── 目标二：引用计数归零并静置一段时间后连接被关掉 ─────────────────────────

func TestPool_IdleAfterLastRelease_ClosesTheConnection(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, 40*time.Millisecond)

	_, releaseOne, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	_, releaseTwo, err := pool.Acquire(context.Background(), testUserID, testFP, 4000)
	require.NoError(t, err)
	require.Equal(t, 1, dialer.count())

	releaseOne()
	// 还有一位借着：静置期根本没开始，连接必须还在。
	time.Sleep(80 * time.Millisecond)
	require.False(t, dialer.at(0).isClosed(), "还有引用时不该回收")

	releaseTwo()
	require.Eventually(t, dialer.at(0).isClosed, time.Second, 5*time.Millisecond,
		"引用归零并静置之后连接该被关掉")

	// 关掉之后再来请求就重拨。
	_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	require.Equal(t, 2, dialer.count())
}

func TestPool_ReacquireWithinIdleWindow_ReusesTheConnection(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)

	handler, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	release()

	again, releaseAgain, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer releaseAgain()

	require.Equal(t, 1, dialer.count(), "静置期内又来请求就复用，不重拨")
	require.Equal(t, handler, again)
	require.False(t, dialer.at(0).isClosed())
}

// ── 目标三：连接断了之后下一次请求重新拨 ───────────────────────────────────

func TestPool_ConnectionDied_NextAcquireRedials(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)

	first, releaseFirst, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	reused, releaseReused, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	require.Equal(t, 1, dialer.count())
	require.Equal(t, first, reused, "断线之前是同一条连接上的同一个 Proxy")
	releaseFirst()
	releaseReused()

	// 中继那一跳没了：底下的帧传输关掉，protorpc.Conn.Done 随之触发。
	require.NoError(t, dialer.at(0).transport.Close())

	require.Eventually(t, func() bool {
		handler, release, acquireErr := pool.Acquire(context.Background(), testUserID, testFP, 3000)
		if acquireErr != nil {
			return false
		}
		release()
		return dialer.count() == 2 && handler != first
	}, time.Second, 5*time.Millisecond, "连接断了之后下一次请求该重新拨")
}

// ── 目标四：onRevoked 只关掉该映射的 Proxy ────────────────────────────────

func TestPool_Revoked_ClosesOnlyThatMappingsProxy(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)

	revoked, releaseRevoked, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer releaseRevoked()
	kept, releaseKept, err := pool.Acquire(context.Background(), testUserID, testFP, 4000)
	require.NoError(t, err)
	defer releaseKept()
	require.Equal(t, 1, dialer.count())

	dial := dialer.at(0)
	require.NoError(t, dial.device.Notify(&agentrewire.RpcNotification{
		Payload: &agentrewire.RpcNotification_PortForwardRevoked{
			PortForwardRevoked: &agentrewire.PortForwardRevokedNotification{
				MappingId: 3000, Reason: "mapping_removed",
			},
		},
	}))

	// 被撤销的那条映射换了一个 Proxy……
	var fresh http.Handler
	require.Eventually(t, func() bool {
		handler, release, acquireErr := pool.Acquire(context.Background(), testUserID, testFP, 3000)
		if acquireErr != nil {
			return false
		}
		release()
		fresh = handler
		return handler != revoked
	}, time.Second, 5*time.Millisecond, "撤销之后这条映射该换一个新的 Proxy")
	require.NotNil(t, fresh)

	// ……而连接本身与别的映射一点都没动。
	require.Equal(t, 1, dialer.count(), "撤销一条映射不该重拨连接")
	require.False(t, dial.isClosed(), "撤销一条映射不该关掉连接")
	sameKept, releaseSameKept, err := pool.Acquire(context.Background(), testUserID, testFP, 4000)
	require.NoError(t, err)
	defer releaseSameKept()
	require.Equal(t, kept, sameKept, "同一条连接上别的映射的 Proxy 原样留着")

	// 被撤销的那个 Proxy 确实**关了**，不只是从表里摘掉：关掉的 Proxy 一个字节都不再
	// 往设备上发，而还活着的那个会真的发出一次 open。
	before := dial.deviceTransport.Pending()
	revoked.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, before, dial.deviceTransport.Pending(), "关掉的 Proxy 不该再往设备上发东西")
	kept.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	require.Greater(t, dial.deviceTransport.Pending(), before, "还活着的 Proxy 照常发 open")
}

// ── 连接的寿命不跟着建它的那次请求走 ──────────────────────────────────────

func TestPool_RequestContextCanceled_PooledConnectionSurvives(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)

	ctx, cancel := context.WithCancel(context.Background())
	handler, release, err := pool.Acquire(ctx, testUserID, testFP, 3000)
	require.NoError(t, err)
	release()
	cancel()

	dial := dialer.at(0)
	// 拨号 ctx 是连接的基座（protorpc.Serve 与中继那一跳的 WriteFrame 都挂在它上面）。
	// 直接把请求 ctx 递下去，第一个请求一结束整条池化连接就死了。
	require.NoError(t, dial.ctx.Err(), "拨号 ctx 不该跟着请求一起被取消")
	_, hasDeadline := dial.ctx.Deadline()
	require.False(t, hasDeadline, "拨号 ctx 不该带期限")

	again, releaseAgain, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer releaseAgain()
	require.Equal(t, 1, dialer.count())
	require.Equal(t, handler, again)
}

// ── 拨号失败原样上交 ────────────────────────────────────────────────────

func TestPool_DialFailure_IsReturnedAsIs(t *testing.T) {
	sentinel := errors.New("machine is offline")
	dialer := &stubDialer{err: sentinel}
	pool := newTestPool(t, dialer, time.Minute)

	_, _, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.ErrorIs(t, err, sentinel)

	// 失败不留痕：下一次请求重新拨，而不是一直拿着那个失败答案。
	dialer.mu.Lock()
	dialer.err = nil
	dialer.mu.Unlock()
	_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
}

// ── 收工 ───────────────────────────────────────────────────────────────

func TestPool_Stop_ClosesEveryConnection(t *testing.T) {
	dialer := &stubDialer{}
	pool := New(Config{IdleTimeout: time.Minute}, dialer)

	_, releaseA, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	_, releaseB, err := pool.Acquire(context.Background(), testUserID+1, testFP, 3000)
	require.NoError(t, err)

	pool.Stop(context.Background())

	require.True(t, dialer.at(0).isClosed())
	require.True(t, dialer.at(1).isClosed())
	// 归还在收工之后仍然安全（在飞的请求收尾时才归还）。
	releaseA()
	releaseB()

	_, _, err = pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.ErrorIs(t, err, ErrStopped)
	require.Equal(t, 2, dialer.count())
}

// Given 收工的时候还有一次拨号卡在半路（真链路上它可以卡到整个调用预算，缺省 60 秒）；
// When 调用方给了一份预算就来收工；Then 预算用完就放手，不把整个进程的退出拖在那一次
// 拨号上——而那条连接落地之后自己发现池已经收工，当场把自己收掉，不留一条悬着的中继订阅。
//
// 少了这一条，internal/task 那份 5 秒收工预算就是一句空话：Stop 拿到的 ctx 只用来记日志。
func TestPool_Stop_GivenAnUnsettledDial_ThenGivesUpWhenTheBudgetRunsOut(t *testing.T) {
	gate := make(chan struct{})
	dialer := &stubDialer{gate: gate, entered: make(chan struct{}, 1)}
	pool := New(Config{IdleTimeout: time.Minute}, dialer)

	acquired := make(chan struct{})
	go func() {
		defer close(acquired)
		_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
		if err == nil {
			release()
		}
	}()
	select {
	case <-dialer.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("拨号没有开始，这条用例造不出「收工时还卡在拨号上」")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		pool.Stop(ctx)
	}()

	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("收工卡在一次还没落定的拨号上：那份预算根本没人看")
	}

	// 放开那次拨号：它落地时池已经收工，这条连接与它的中继订阅必须当场收掉，
	// 否则「不等」就变成了「泄漏」。
	close(gate)
	<-acquired
	require.Eventually(t, func() bool { return dialer.count() == 1 && dialer.at(0).isClosed() },
		2*time.Second, 5*time.Millisecond, "收工之后才落定的那条连接该自己收掉")
}

// ── 渲染钩子交到每一个 Proxy 手里 ────────────────────────────────────────

// 代理自有的失败要用宿主自己的话说（规格 2026-09-09-console-forward-failure-pages
// 决策 3）。本包不认识 HTML，钩子由装配处交进来，本包只负责让每一个 Proxy 都拿到它。
//
// 这里让 open 真的失败（设备侧不应答，调用预算到点）——给一个贴好类别的假失败就等于
// 把「共享包判类别」这一段绕过去了。
func TestPool_ConfiguredFailureRenderer_IsHandedToEveryProxy(t *testing.T) {
	var seen []portforwardhost.Failure
	dialer := &stubDialer{}
	pool := New(Config{
		IdleTimeout: time.Minute,
		RenderFailure: func(w http.ResponseWriter, _ *http.Request, f portforwardhost.Failure) {
			seen = append(seen, f)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusTeapot)
			_, _ = io.WriteString(w, "宿主自己的那张页")
		},
	}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	handler, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	require.Len(t, seen, 1, "代理自己的失败必须走宿主的钩子")
	assert.Equal(t, int64(3000), seen[0].MappingID, "钩子要说得出是哪条映射")
	assert.NotEqual(t, portforwardhost.FailureKind(0), seen[0].Kind, "交出来的必须是一种失败")
	assert.Equal(t, http.StatusTeapot, rec.Code, "状态码由宿主定")
	assert.Equal(t, "宿主自己的那张页", rec.Body.String())
}

// ── 账号不能再用时，它已经打开的转发当场断开 ───────────────────────────────

// recheckChan 是账号通道的替身：每一次订阅都交到用例手里，用例往里塞信号。
type recheckChan struct {
	accountchan_svc.AccountChanSvc
	subscribed chan *recheckSub
}

func newRecheckChan() *recheckChan { return &recheckChan{subscribed: make(chan *recheckSub, 8)} }

func (c *recheckChan) Subscribe(_ context.Context, accountID int64) (accountchan_svc.Subscription, error) {
	sub := &recheckSub{accountID: accountID, ch: make(chan accountchan_svc.Frame, 8)}
	c.subscribed <- sub
	return sub, nil
}

// await 等到某个账号的连接订上信号为止。
func (c *recheckChan) await(t *testing.T, accountID int64) *recheckSub {
	t.Helper()
	for {
		select {
		case sub := <-c.subscribed:
			if sub.accountID == accountID {
				return sub
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("账号 %d 的转发连接没有订阅账号信号", accountID)
			return nil
		}
	}
}

type recheckSub struct {
	accountID int64
	ch        chan accountchan_svc.Frame
	mu        sync.Mutex
	closed    bool
}

func (s *recheckSub) Signals() <-chan accountchan_svc.Frame { return s.ch }

func (s *recheckSub) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.ch)
	}
}

// recheck 发一条「复查连接」。连接已经收掉（订阅已关）时什么都不发：信号本来就可以落空，
// 用例由「闸门被问到几次」来判。
func (s *recheckSub) recheck() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeConnectionRecheck}
	}
}

// blockableGate 是账号闸门的替身：封了的账号判不过；ctx 已经结束时也判不过——真闸门
// 读缓存、查库都带着 ctx，ctx 一死两样都失败，而它是 fail-closed。
type blockableGate struct {
	mu     sync.Mutex
	banned map[int64]bool
	checks int
}

func (g *blockableGate) Check(ctx context.Context, userID int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.checks++
	if err := ctx.Err(); err != nil {
		return err
	}
	if g.banned[userID] {
		return errors.New("account is banned")
	}
	return nil
}

func (g *blockableGate) ban(userID int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.banned == nil {
		g.banned = map[int64]bool{}
	}
	g.banned[userID] = true
}

func (g *blockableGate) checked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.checks
}

// awaitChecks 等到闸门至少被问过 n 次。守望 goroutine 逐条处理，判死就退出：第 n 次
// 能来，说明前面每一次都判过而且没有收掉连接。
func (g *blockableGate) awaitChecks(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return g.checked() >= n }, 2*time.Second, 5*time.Millisecond,
		"账号闸门没有被问到第 %d 次", n)
}

// Given 一个账号经由本副本打开着一条转发（请求还在飞）；When 它被封禁、各副本收到
// 「复查连接」信号；Then 本副本用账号闸门判一次，判不过就把这条设备连接整条收掉——
// 在飞的请求随之结束（升级过的 WebSocket 同理：它们都搬在这条连接上），不等任何一次
// 新请求来过闸门（规格 2026-12-03 决策 15）。
func TestPool_GivenTheAccountIsBannedAndARecheckArrives_ThenItsOpenConnectionCloses(t *testing.T) {
	signals := newRecheckChan()
	gate := &blockableGate{}
	dialer := &stubDialer{callTimeout: 10 * time.Second}
	pool := New(Config{IdleTimeout: time.Minute, Signals: signals, Gate: gate}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	handler, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	sub := signals.await(t, testUserID)
	dial := dialer.at(0)

	served := make(chan struct{})
	go func() {
		defer close(served)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	}()
	require.Eventually(t, func() bool { return dial.deviceTransport.Pending() > 0 },
		2*time.Second, 5*time.Millisecond, "请求没有发到设备上，造不出「在飞」")
	// 订上之后那一次自查先判完，封禁才落下：断开只能来自信号，而不是那次自查。
	gate.awaitChecks(t, 1)

	gate.ban(testUserID)
	sub.recheck()

	require.Eventually(t, dial.isClosed, 2*time.Second, 5*time.Millisecond,
		"封禁之后这个账号的转发连接必须随信号断开")
	select {
	case <-served:
	case <-time.After(2 * time.Second):
		t.Fatal("连接断开之后在飞的请求必须结束")
	}
}

// 判据仍然放行时，信号什么都不断：它只是叫各副本「现在判一次」。别的账号的连接也不受
// 这个账号的信号牵连。
func TestPool_GivenARecheckWhileTheAccountIsStillAllowed_ThenTheConnectionStays(t *testing.T) {
	signals := newRecheckChan()
	gate := &blockableGate{}
	dialer := &stubDialer{}
	pool := New(Config{IdleTimeout: time.Minute, Signals: signals, Gate: gate}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	handler, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	sub := signals.await(t, testUserID)
	// 订上之后那一次自查（第 1 次）跑在订阅返回之后，不先等它，下面那次「多判了一次」
	// 可能就是它，信号根本没被处理过。
	gate.awaitChecks(t, 1)

	sub.recheck()
	gate.awaitChecks(t, 2)
	// 再来一次：第 3 次能被问到，说明第 2 次判过之后连接没有被收掉。
	sub.recheck()
	gate.awaitChecks(t, 3)

	require.False(t, dialer.at(0).isClosed(), "闸门仍放行时不该断开")
	again, releaseAgain, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer releaseAgain()
	require.Equal(t, handler, again, "连接与 Proxy 原样留着")
	require.Equal(t, 1, dialer.count())
}

// 订阅确认之前发出的信号收不到。封禁若恰好落在「转发域上的那次闸门判定」与「这条连接
// 订上信号」之间，连接订上之后自己判一次，才不会留下一条再也没人来断的转发。
func TestPool_GivenTheAccountIsBlockedBeforeTheConnectionSubscribes_ThenItClosesWithoutASignal(t *testing.T) {
	signals := newRecheckChan()
	gate := &blockableGate{}
	gate.ban(testUserID)
	dialer := &stubDialer{}
	pool := New(Config{IdleTimeout: time.Minute, Signals: signals, Gate: gate}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	if err == nil {
		defer release()
	}
	signals.await(t, testUserID)

	require.Eventually(t, func() bool { return dialer.count() == 1 && dialer.at(0).isClosed() },
		2*time.Second, 5*time.Millisecond, "订上信号之后判出账号已不能用，必须当场断开")
}

// 拨号是第一位请求发起的，但这条连接活得比它久（池的全部意义）。那位请求在拨号落定
// 之前就走了：连接照样留在池里给后来的请求用，守着它的那次自查与之后每一次复查都不能
// 拿那位请求已经结束的 ctx 去问闸门——否则判不出来就按拒绝收掉，一条账号完好的连接被
// 白白拆掉，同批等着它的请求全部拿到 ErrConnectionGone。
func TestPool_GivenTheDialingRequestLeftEarly_ThenTheAccountChecksDoNotTearTheConnectionDown(t *testing.T) {
	signals := newRecheckChan()
	gate := &blockableGate{}
	dialer := &stubDialer{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	pool := New(Config{IdleTimeout: time.Minute, Signals: signals, Gate: gate}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	ctx, cancel := context.WithCancel(context.Background())
	acquired := make(chan struct{})
	go func() {
		defer close(acquired)
		// 拨号跑在发起它的 Acquire 里：它落定时请求已经走了，交回的是取消还是那条
		// 连接取决于调度，两样都不影响这里要钉的事。
		if _, release, err := pool.Acquire(ctx, testUserID, testFP, 3000); err == nil {
			release()
		}
	}()
	<-dialer.entered
	cancel()
	close(dialer.gate)
	<-acquired

	sub := signals.await(t, testUserID)
	gate.awaitChecks(t, 1)
	sub.recheck()
	gate.awaitChecks(t, 2)
	sub.recheck()
	gate.awaitChecks(t, 3)

	require.False(t, dialer.at(0).isClosed(), "账号仍可用，连接不该因为拨它的那位请求走了而被收掉")
	_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	require.Equal(t, 1, dialer.count(), "后来的请求接着用同一条连接")
}

// 信号可以丢（发布失败、订阅建不起来、订阅中途断了）。那时已经打开的转发——尤其是一条
// 引用永不归零、也就永远等不到静置回收的升级 WebSocket——仍要在一个复查周期内随封禁
// 断开，与中继连接的心跳复查同一个兜底。
func TestPool_GivenNoRecheckSignalCanArrive_ThenThePeriodicRecheckClosesABannedAccountsConnection(t *testing.T) {
	gate := &blockableGate{}
	dialer := &stubDialer{}
	pool := New(Config{
		IdleTimeout: time.Minute, Signals: unavailableSignals{}, Gate: gate,
		RecheckInterval: 20 * time.Millisecond,
	}, dialer)
	t.Cleanup(func() { pool.Stop(context.Background()) })

	_, release, err := pool.Acquire(context.Background(), testUserID, testFP, 3000)
	require.NoError(t, err)
	defer release()
	gate.awaitChecks(t, 2)
	require.False(t, dialer.at(0).isClosed(), "账号可用时周期复查不该断开")

	gate.ban(testUserID)

	require.Eventually(t, dialer.at(0).isClosed, 2*time.Second, 5*time.Millisecond,
		"收不到信号时，封禁之后周期复查必须断开这条连接")
}

// unavailableSignals 是订不上的账号通道（Redis 不可用）。
type unavailableSignals struct{ accountchan_svc.AccountChanSvc }

func (unavailableSignals) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("redis is unavailable")
}
