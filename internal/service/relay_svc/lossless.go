package relay_svc

import (
	"strings"
	"sync"
)

// 中继上的通道分两种，区别只在积压太多时怎么办。
//
// 普通通道（会话、镜像、其余 RPC）丢帧：通知带 seq，跳号由客户端补齐；在飞的调用超时，
// 调用方重试。
//
// **无损通道**（控制台的端口转发）不能丢：下行分片不带序号，少一片谁也看不出来，浏览器
// 拿到的就是一份中间缺了一段、却正常结束的文件。所以它要么一帧不少，要么整条通道失败，
// 上面的流跟着全部以错误结束。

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

const (
	// LosslessBacklogBytes 是一条无损通道上一处积压的上限。它必须容得下守规矩的对端合法
	// 在途的全部数据：一条流至多一个下行窗口（wirelimits.PortForwardWindowBytes，4 MiB），
	// 一条连接至多 portforward_svc 的 maxStreamsPerConn（16）条流，合 64 MiB；余下 32 MiB
	// 给每帧的开销，平均每片 400 字节以上都放得下。两边的关系由 portforward_svc 的用例钉住。
	//
	// 到了上限就是失败而不是丢帧，见 LosslessBacklog.Push。
	LosslessBacklogBytes = 96 << 20

	// losslessFrameOverhead 按帧记的固定开销（切片头与分配余量）：不记它，一字节一片的
	// 对端能让真实内存远超上限。
	losslessFrameOverhead = 64
)

// LosslessBacklog 是无损通道上的一处积压：先进先出、按字节封顶。多个写者、一个读者。
type LosslessBacklog struct {
	limit int
	ready chan struct{}

	mu     sync.Mutex
	frames [][]byte
	bytes  int
}

// NewLosslessBacklog 建一处上限为 limit 字节的积压。
func NewLosslessBacklog(limit int) *LosslessBacklog {
	return &LosslessBacklog{limit: limit, ready: make(chan struct{}, 1)}
}

// Push 收下一帧，永不阻塞。返回 false 表示超过上限、这一帧没有收下：调用方必须让整条通道
// 失败，继续投后面的帧就是静默缺一段。
func (b *LosslessBacklog) Push(frame []byte) bool {
	b.mu.Lock()
	cost := len(frame) + losslessFrameOverhead
	if b.bytes+cost > b.limit {
		b.mu.Unlock()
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
	defer b.mu.Unlock()
	if len(b.frames) == 0 {
		return nil, false
	}
	frame := b.frames[0]
	b.frames[0] = nil
	b.frames = b.frames[1:]
	b.bytes -= len(frame) + losslessFrameOverhead
	return frame, true
}

// Ready 在有新帧之后可读。它只是提醒：醒来后要一直 Pop 到空。
func (b *LosslessBacklog) Ready() <-chan struct{} { return b.ready }

// Drop 扔掉全部积压：通道已经失败，这些帧不会再有人要。
func (b *LosslessBacklog) Drop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.frames, b.bytes = nil, 0
}

func (b *LosslessBacklog) empty() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.frames) == 0
}
