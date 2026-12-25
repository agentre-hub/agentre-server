package relay_svc

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

const (
	// closeNoticeRetryDelay 是关闭通知第一次重试前的等待，之后逐次翻倍到 closeNoticeRetryMax。
	closeNoticeRetryDelay = 200 * time.Millisecond
	// closeNoticeRetryMax 短于总线的熔断窗口（unreachableTTL）：目的地一恢复就该尽快送到，
	// 在那之前浏览器只看得到下载停住。
	closeNoticeRetryMax = 5 * time.Second
)

// losslessQueue 是一条无损通道在这条 daemon 链路上的积压与它的 worker。除 backlog 自己
// 带锁外，其余字段由 daemonFanout.mu 守着。
type losslessQueue struct {
	backlog *LosslessBacklog
	// failed 关掉即这条通道已经缺了帧：不再投任何数据，只剩「告诉客户端通道没了」。
	failed    chan struct{}
	hasFailed bool
	// stop 在整条 daemon 链路收工时关掉。
	stop      chan struct{}
	lastFrame time.Time
}

// enqueueLossless 把一帧排给一条无损通道，同样永不阻塞。
//
// 放不下时不丢这一帧接着收下一帧，而是判整条通道失败：之后的帧一律不投，由 worker 去告诉
// 客户端「这条通道没了」。失败的记号要留到这条通道不再来帧为止——提早忘掉它，迟到的帧就会
// 被当成一条新通道投过去，正好接在缺口后面。
func (f *daemonFanout) enqueueLossless(ctx context.Context, channelID string, frame []byte) error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return errors.New("relay daemon fanout is closed")
	}
	queue, ok := f.lossless[channelID]
	if !ok {
		queue = &losslessQueue{
			backlog: NewLosslessBacklog(f.losslessLimit),
			failed:  make(chan struct{}),
			stop:    make(chan struct{}),
		}
		f.lossless[channelID] = queue
		go f.serveLossless(context.WithoutCancel(ctx), channelID, queue)
	}
	queue.lastFrame = time.Now()
	overflowed := !queue.hasFailed && !queue.backlog.Push(frame)
	if overflowed {
		queue.failLocked()
	}
	f.mu.Unlock()
	if overflowed {
		f.warnLossless(ctx, channelID, "relay fanout: lossless channel exceeded its backlog, closing it", nil)
	}
	return nil
}

func (q *losslessQueue) failLocked() {
	if !q.hasFailed {
		q.hasFailed = true
		q.backlog.Drop()
		close(q.failed)
	}
}

func (f *daemonFanout) serveLossless(ctx context.Context, channelID string, queue *losslessQueue) {
	if f.pumpLossless(ctx, channelID, queue) {
		return
	}
	f.announceClosed(ctx, channelID, queue)
	f.forgetWhenQuiet(channelID, queue)
}

// pumpLossless 按序投递，直到通道闲置收工（true），或再也不能保证不缺帧（false）。
func (f *daemonFanout) pumpLossless(ctx context.Context, channelID string, queue *losslessQueue) bool {
	for {
		select {
		case <-queue.stop:
			return false
		case <-queue.failed:
			return false
		default:
		}
		if frame, ok := queue.backlog.Pop(); ok {
			if err := f.forward(ctx, channelID, frame); err != nil {
				f.mu.Lock()
				queue.failLocked()
				f.mu.Unlock()
				f.warnLossless(ctx, channelID, "relay fanout: lossless frame could not be delivered, closing the channel", err)
				return false
			}
			continue
		}
		idle := time.NewTimer(f.idleTimeout)
		select {
		case <-queue.stop:
		case <-queue.failed:
		case <-queue.backlog.Ready():
		case <-idle.C:
			if f.retireLosslessIfQuiet(channelID, queue) {
				return true
			}
		}
		idle.Stop()
	}
}

// announceClosed 把「这条通道没了」（空载荷）送到客户端，送不到就一直重试：客户端不知道
// 缺了帧，下载会永远停在那里。只有两种情形放弃：客户端的登记一直不在，或这条 daemon 链路
// 已经没了且过了同样久。
func (f *daemonFanout) announceClosed(ctx context.Context, channelID string, queue *losslessQueue) {
	started := time.Now()
	var goneSince time.Time
	for delay := f.closeRetryDelay; ; delay = min(2*delay, closeNoticeRetryMax) {
		err := f.forward(ctx, channelID, nil)
		if err == nil {
			return
		}
		if !errors.Is(err, errClientChannelGone) {
			goneSince = time.Time{}
		} else if goneSince.IsZero() {
			goneSince = time.Now()
		}
		if !goneSince.IsZero() && time.Since(goneSince) >= f.idleTimeout {
			return
		}
		select {
		case <-queue.stop:
			if time.Since(started) >= f.idleTimeout {
				return
			}
		default:
		}
		time.Sleep(delay)
	}
}

// forgetWhenQuiet 留着失败的记号，直到这条通道有一阵没来帧，或链路收工。
func (f *daemonFanout) forgetWhenQuiet(channelID string, queue *losslessQueue) {
	ticker := time.NewTicker(f.idleTimeout)
	defer ticker.Stop()
	for {
		select {
		case <-queue.stop:
			return
		case <-ticker.C:
			if f.retireLosslessIfQuiet(channelID, queue) {
				return
			}
		}
	}
}

// retireLosslessIfQuiet 在确实没有积压、也有一阵没来帧时下线这条通道。判定与摘除在同一把
// 锁下做完，刚入队的帧不会落在一条没有 worker 的队列里。
func (f *daemonFanout) retireLosslessIfQuiet(channelID string, queue *losslessQueue) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !queue.backlog.empty() || time.Since(queue.lastFrame) < f.idleTimeout {
		return false
	}
	if f.lossless[channelID] == queue {
		delete(f.lossless, channelID)
	}
	return true
}

func (f *daemonFanout) warnLossless(ctx context.Context, channelID, message string, err error) {
	logger.Ctx(ctx).Warn(message,
		zap.Int64("userId", f.target.AccountID),
		zap.String("fingerprint", f.target.Fingerprint),
		zap.String("channel", channelID), zap.Error(err))
}
