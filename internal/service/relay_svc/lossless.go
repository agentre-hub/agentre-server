package relay_svc

import (
	"strings"
	"sync"
)

// 中继上的帧分两种，区别只在积压太多时怎么办。
//
// 会话帧与普通 RPC 可以丢：通知带 seq，跳号由客户端补齐；在飞的调用超时，调用方重试。
//
// 端口转发的帧不能丢：分片不带序号，少一片谁也看不出来，浏览器拿到的就是一份中间缺了一段、
// 却正常结束的文件。所以它要么一帧不少，要么那条流以错误结束。两种通道的失败单位不同：
//
//   - 桌面端的通道上转发与会话共用一条连接，只断那一条流（transfer_lane.go）；
//   - 控制台的转发另有专用连接，叫**无损通道**，整条断开。

// LosslessWriter 是无损通道的接收端。它的 WriteMessage 同样不得阻塞；收不下时返回错误，
// 收到空载荷（「这条通道没了」）就要关掉自己。
type LosslessWriter interface {
	FrameWriter
	Lossless()
}

// losslessChannelPrefix 写在通道 ID 上，因为分派器常在**另一个副本**上，只看得到 ID。
// 「.」不在 randomID 的字母表里，普通通道的 ID 不会碰巧以它开头。
const losslessChannelPrefix = "fw."

func isLosslessChannel(channelID string) bool {
	return strings.HasPrefix(channelID, losslessChannelPrefix)
}

// LosslessBacklogBytes 是一条通道上转发数据积压的上限。它必须容得下守规矩的对端合法在途的
// 全部数据：一条流至多一个下行窗口（wirelimits.PortForwardWindowBytes，4 MiB），控制台一条
// 连接至多 portforward_svc 的 maxStreamsPerConn（16）条流，合 64 MiB；余下 32 MiB 给每帧的
// 开销，平均每片 400 字节以上都放得下。两边的关系由 portforward_svc 的用例钉住。桌面端一条
// 连接上的流数不封顶，超出时断占用最多的那条流。
//
// 到了上限就是失败而不是丢帧，见 LosslessBacklog.Push。
const LosslessBacklogBytes = 96 << 20

// LosslessBacklog 是无损通道上的一处积压：先进先出，按字节封顶，也记在副本的总账上
// （ReplicaBacklogBytes）。多个写者、一个读者。
type LosslessBacklog struct {
	limit  int
	holder *backlogHolder
	ready  chan struct{}
	failed chan struct{}

	mu        sync.Mutex
	frames    [][]byte
	bytes     int
	hasFailed bool
}

// NewLosslessBacklog 为这个账号建一处上限为 limit 字节的积压。
func NewLosslessBacklog(accountID int64, limit int) *LosslessBacklog {
	return newLosslessBacklog(replicaBacklog, accountID, limit)
}

func newLosslessBacklog(budget *backlogBudget, accountID int64, limit int) *LosslessBacklog {
	b := &LosslessBacklog{limit: limit, ready: make(chan struct{}, 1), failed: make(chan struct{})}
	b.holder = &backlogHolder{budget: budget, accountID: accountID, shed: func(int, bool) { b.Fail() }}
	return b
}

// Push 收下一帧，永不阻塞。返回 false 表示这处积压已经失败（超过自己的上限，或副本到顶时
// 被断掉）：调用方必须让整条通道失败，继续投后面的帧就是静默缺一段。
func (b *LosslessBacklog) Push(frame []byte) bool {
	cost := backlogCost(frame)
	if !b.holder.reserve(cost) {
		b.Fail()
		return false
	}
	b.mu.Lock()
	if b.hasFailed || b.bytes+cost > b.limit {
		b.mu.Unlock()
		b.holder.release(cost)
		b.Fail()
		return false
	}
	b.frames = append(b.frames, frame)
	b.bytes += cost
	b.mu.Unlock()
	select {
	case b.ready <- struct{}{}:
	default:
	}
	return true
}

// Pop 取出最早的一帧；没有积压时第二个返回值是 false。
func (b *LosslessBacklog) Pop() ([]byte, bool) {
	b.mu.Lock()
	if len(b.frames) == 0 {
		b.mu.Unlock()
		return nil, false
	}
	frame := b.frames[0]
	b.frames[0] = nil
	b.frames = b.frames[1:]
	b.bytes -= backlogCost(frame)
	b.mu.Unlock()
	b.holder.release(backlogCost(frame))
	return frame, true
}

// Ready 在有新帧之后可读。它只是提醒：醒来后要一直 Pop 到空。
func (b *LosslessBacklog) Ready() <-chan struct{} { return b.ready }

// Failed 在这处积压失败之后关闭。
func (b *LosslessBacklog) Failed() <-chan struct{} { return b.failed }

// Fail 判这处积压失败：扔掉已有的，之后的一律不收。可重复调用。不再使用一处积压时也要调
// 它，否则占用留在副本的总账上。
func (b *LosslessBacklog) Fail() {
	b.mu.Lock()
	freed := b.bytes
	b.frames, b.bytes = nil, 0
	if !b.hasFailed {
		b.hasFailed = true
		close(b.failed)
	}
	b.mu.Unlock()
	b.holder.release(freed)
}

func (b *LosslessBacklog) empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.frames) == 0
}
