package relay_svc

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"
)

// 一条 daemon 链路上的转发**不能**跑在读循环上。
//
// 读循环（relay_ctr 的 Relay.Daemon）要是「读一帧 → 同步转发 → 才读下一帧」，而转发在
// 跨副本时要等一次 Redis 投递回执，一台机器上**所有会话的每一个 token**就都排在同一
// 条队里：A 会话慢一下，B 会话跟着停。这就是它按虚拟通道分派的全部理由。
//
// 通道**之内**仍然是单 goroutine，所以保序 —— 分派解的是通道之间的队头阻塞，不是
// 把一条会话的帧打乱。客户端的 seq 闸门依赖这一点。
//
// 同一条纪律在这个产品里已经有两处实现：daemon 侧 connRegistry 的 asyncNotifier
// （每订阅者一条队列），以及桌面端 chat_svc 的 deliverPeerPending。这是第三处。

const (
	// channelQueueDepth 是每条虚拟通道的投递缓冲深度。
	//
	// 队列只在目的地**慢**的时候才会涨：目的地死了的话，熔断
	// （unreachableTTL）会让每一帧立刻失败，队列反而排空得飞快。
	channelQueueDepth = 256

	// sessionBurst 是有转发数据在等的时候，一次最多先投多少会话帧，见 serve。
	sessionBurst = 16

	// channelIdleTimeout 之后没有新帧，这条通道的 worker 就收工。
	//
	// 通道是短命的（一条对应一个客户端连接），而这一侧看不到通道关闭事件：
	// channelID 是**别的副本**上的 AttachClient 生成的，它断开时没有任何东西通知
	// 得到这里。所以只能靠闲置回收，否则一条长跑的 daemon 链路会攒下一堆再也用不到
	// 的 worker。下一帧到来时照常重建，代价只是一个 goroutine。
	channelIdleTimeout = time.Minute
)

// daemonFanout 是一条 daemon 连接上「按虚拟通道分派转发」的那一层。
// 生命周期跟着 AttachDaemon 的租约走。
type daemonFanout struct {
	forward func(ctx context.Context, channelID string, frame []byte) error
	target  Route

	mu       sync.Mutex
	queues   map[string]*channelQueue
	lossless map[string]*losslessQueue
	closed   bool

	// 下面几个只有用例会改，取值见各自的缺省。losslessLimit 对无损通道与普通通道上的转发
	// 数据是同一个数。
	budget          *backlogBudget
	losslessLimit   int
	closeRetryDelay time.Duration
	idleTimeout     time.Duration
}

// channelQueue 是一条普通通道的积压，会话帧与端口转发分开排：转发数据量大、有自己的上限，
// 混在一起它会把会话帧挤到溢出。
type channelQueue struct {
	frames chan []byte
	// session 是 frames 在副本总账上的那一格。
	session   *backlogHolder
	transfers *transferLane
	stop      chan struct{}
}

func (f *daemonFanout) newChannelQueue() *channelQueue {
	queue := &channelQueue{
		frames:    make(chan []byte, channelQueueDepth),
		transfers: newTransferLane(f.budget, f.target.AccountID, f.losslessLimit),
		stop:      make(chan struct{}),
	}
	queue.session = &backlogHolder{
		budget: f.budget, accountID: f.target.AccountID, session: true,
		shed: func(int, bool) { queue.dropSession() },
	}
	return queue
}

// pushSession 排一帧会话帧；放不下时丢掉整段积压连同这一帧，返回 false。
func (q *channelQueue) pushSession(frame []byte) bool {
	if q.session.reserve(backlogCost(frame)) {
		select {
		case q.frames <- frame:
			return true
		default:
		}
		q.session.release(backlogCost(frame))
	}
	q.dropSession()
	return false
}

func (q *channelQueue) popSession() ([]byte, bool) {
	select {
	case frame := <-q.frames:
		q.session.release(backlogCost(frame))
		return frame, true
	default:
		return nil, false
	}
}

func (q *channelQueue) dropSession() {
	for {
		if _, ok := q.popSession(); !ok {
			return
		}
	}
}

func newDaemonFanout(
	target Route,
	forward func(ctx context.Context, channelID string, frame []byte) error,
) *daemonFanout {
	return &daemonFanout{
		forward: forward, target: target,
		queues: map[string]*channelQueue{}, lossless: map[string]*losslessQueue{},
		budget: replicaBacklog, losslessLimit: LosslessBacklogBytes, closeRetryDelay: closeNoticeRetryDelay, idleTimeout: channelIdleTimeout,
	}
}

// enqueue 把一帧排给某条虚拟通道，**永不阻塞**。
//
// 队列满说明这条通道的目的地已经落后这么多了。封顶是必须的：中继是网络入口，无上限缓冲
// 等于让对面猛灌就能撑爆本副本。满了之后怎么办，两类帧不同：
//
//   - 会话帧与 RPC：丢掉整段积压。这是可恢复的，而且是自愈的——会话通知带 seq，客户端的
//     闸门看到跳号会从游标发起一次补齐；在飞的 RPC 会超时，调用方重试。
//   - 端口转发：分片没有 seq，谁也看不出缺了一段，所以断掉占用最多的那条流，让它以错误结束
//     （transfer_lane.go）。控制台的转发另有专用连接，整条走无损通道（fanout_lossless.go）。
func (f *daemonFanout) enqueue(ctx context.Context, channelID string, frame []byte) error {
	if isLosslessChannel(channelID) {
		return f.enqueueLossless(ctx, channelID, frame)
	}
	kind, streamID := classifyTransfer(frame)

	// 入队全程握着这把锁：下线（retireIfIdle / close）也在它下面判，刚排进去的帧因此不会
	// 落在一条没有 worker 的队列里。这里没有一步会等。
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return errors.New("relay daemon fanout is closed")
	}
	queue, ok := f.queues[channelID]
	if !ok {
		queue = f.newChannelQueue()
		f.queues[channelID] = queue
		go f.serve(context.WithoutCancel(ctx), channelID, queue)
	}
	message := ""
	if kind != transferNone {
		if !queue.transfers.push(kind, streamID, frame) {
			message = "relay fanout: port forward backlog overflowed, interrupted a stream"
		}
	} else if !queue.pushSession(frame) {
		message = "relay fanout: channel queue overflowed, dropped its backlog"
	}
	f.mu.Unlock()
	if message != "" {
		f.warnLossless(ctx, channelID, message, nil)
	}
	return nil
}

// serve 是一条通道的投递循环。ctx 刻意不是请求的 ctx（那个在 handler 返回时就取消
// 了，而收尾要靠 stop）：这里只借它携带的日志上下文。
//
// 会话帧优先：每一圈先投至多 sessionBurst 帧会话帧、再投一帧转发数据。一次大下载排得再长，
// 会话也只等一帧；会话再忙，下载也不会停住。两类之间不保序，也不需要——转发的应答与通知各
// 按流号认，先后都收得下。
func (f *daemonFanout) serve(ctx context.Context, channelID string, queue *channelQueue) {
	transfers := &transferPump{fanout: f, channelID: channelID, lane: queue.transfers}
	for {
		select {
		case <-queue.stop:
			queue.dropSession()
			// 链路没了，还没送完的流不会再有下文：告诉对端它们没送完。
			queue.transfers.interruptAll()
			transfers.finish(ctx)
			return
		default:
		}
		sent := false
		for range sessionBurst {
			frame, ok := queue.popSession()
			if !ok {
				break
			}
			f.forwardSession(ctx, channelID, frame)
			sent = true
		}
		if transfers.step(ctx) || sent {
			continue
		}
		wait := time.NewTimer(transfers.nextWait(f.idleTimeout))
		select {
		case <-queue.stop:
		case frame := <-queue.frames:
			queue.session.release(backlogCost(frame))
			f.forwardSession(ctx, channelID, frame)
		case <-queue.transfers.ready:
		case <-wait.C:
			if f.retireIfIdle(channelID, queue) {
				return
			}
		}
		wait.Stop()
	}
}

func (f *daemonFanout) forwardSession(ctx context.Context, channelID string, frame []byte) {
	if err := f.forward(ctx, channelID, frame); err != nil {
		// 转发失败**不**拆掉这条链路：daemon 的 websocket 由所有通道共享，
		// 一个客户端断开或写失败不该连坐其它会话。
		logger.Ctx(ctx).Debug("relay fanout: frame dropped",
			zap.String("channel", channelID), zap.Error(err))
	}
}

// transferPump 投一条通道上的转发数据。它与会话帧同在一个 goroutine 里，自己记着「投不出去
// 之后等到什么时候再试」：等的这段时间会话帧照投。
type transferPump struct {
	fanout    *daemonFanout
	channelID string
	lane      *transferLane

	delay     time.Duration
	retryAt   time.Time
	goneSince time.Time
}

// step 投一帧，返回是否真的投了。投不出去的那条流就地断掉，它的收尾留在最前面重试；客户端
// 的登记一直不在就放弃。
func (p *transferPump) step(ctx context.Context) bool {
	if time.Now().Before(p.retryAt) {
		return false
	}
	frame, ok := p.lane.pop()
	if !ok {
		return false
	}
	err := p.fanout.forward(withStrictDelivery(ctx), p.channelID, frame.data)
	if err == nil {
		p.delay, p.retryAt, p.goneSince = 0, time.Time{}, time.Time{}
		return true
	}
	p.lane.undelivered(frame)
	if p.delay == 0 {
		p.fanout.warnLossless(ctx, p.channelID, "relay fanout: port forward frame could not be delivered, interrupted its stream", err)
		p.delay = p.fanout.closeRetryDelay
	} else {
		p.delay = min(2*p.delay, closeNoticeRetryMax)
	}
	now := time.Now()
	p.retryAt = now.Add(p.delay)
	if !errors.Is(err, errClientChannelGone) {
		p.goneSince = time.Time{}
	} else if p.goneSince.IsZero() {
		p.goneSince = now
	} else if now.Sub(p.goneSince) >= p.fanout.idleTimeout {
		p.lane.drop()
	}
	return true
}

// nextWait 是没有东西可投时最多等多久。
func (p *transferPump) nextWait(idle time.Duration) time.Duration {
	if p.lane.empty() {
		return idle
	}
	return min(idle, max(time.Until(p.retryAt), 0))
}

// finish 在链路收工之后把剩下的收尾送完，最多再试 idleTimeout 这么久。
func (p *transferPump) finish(ctx context.Context) {
	defer p.lane.drop()
	for deadline := time.Now().Add(p.fanout.idleTimeout); !p.lane.empty() && time.Now().Before(deadline); {
		if !p.step(ctx) {
			time.Sleep(p.nextWait(p.fanout.idleTimeout))
		}
	}
}

// retireIfIdle 在确实没有积压时下线这条通道。加锁重检是必要的：判定与入队可能同时
// 发生，漏了这一步会把一条刚收到帧的队列扔掉。
func (f *daemonFanout) retireIfIdle(channelID string, queue *channelQueue) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(queue.frames) > 0 || !queue.transfers.empty() {
		return false
	}
	if f.queues[channelID] == queue {
		delete(f.queues, channelID)
	}
	return true
}

// close 收掉这条 daemon 链路上的全部通道。之后 enqueue 一律拒收 —— 链路都没了，
// 再排队就是在给一条不存在的连接攒帧。
func (f *daemonFanout) close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	queues := make([]*channelQueue, 0, len(f.queues))
	for _, queue := range f.queues {
		queues = append(queues, queue)
	}
	f.queues = map[string]*channelQueue{}
	for _, queue := range f.lossless {
		close(queue.stop)
	}
	f.lossless = map[string]*losslessQueue{}
	f.mu.Unlock()
	for _, queue := range queues {
		close(queue.stop)
	}
}

// fanoutFor 取这条 daemon 链路的分派器。
//
// 按 Route 索引：一个 (账号, 指纹, 实例) 上只可能有一条当前 daemon websocket
// （帧总线的 Attach 明确保证了这一点），所以 Route 就是它的身份。
func (s *relaySvc) fanoutFor(target Route) (*daemonFanout, bool) {
	s.fanoutMu.Lock()
	defer s.fanoutMu.Unlock()
	fanout, ok := s.fanouts[target]
	return fanout, ok
}

// registerFanout 建一条链路的分派器，并交回收尾函数。
//
// 收尾按**指针**判等：重连期间旧 handler 的 detach 可能迟到，而那时新连接的分派器
// 已经登记进来了 —— 按 Route 盲删会把新连接的分派器摘掉，那台机器上所有会话当场
// 停止收帧。同一个坑帧总线的 Attach 也踩过，注释在那边。
func (s *relaySvc) registerFanout(target Route) func() {
	fanout := newDaemonFanout(target, func(ctx context.Context, channelID string, frame []byte) error {
		return s.forward(ctx, target, PeerDaemon, channelID, websocket.BinaryMessage, frame)
	})
	s.fanoutMu.Lock()
	s.fanouts[target] = fanout
	s.fanoutMu.Unlock()
	return func() {
		s.fanoutMu.Lock()
		if s.fanouts[target] == fanout {
			delete(s.fanouts, target)
		}
		s.fanoutMu.Unlock()
		fanout.close()
	}
}
