package relay_svc

import (
	"slices"
	"sync"
)

// maxStreamsPerLane 是一条通道上同时记着的转发流数上限，只防对端拿不同的流号把表撑大；
// 浏览器打开一个页面的并发远小于它。超出的流连响应头都不投，对端只会当它没有答复，不会得到
// 一份缺了一段的正文。
const maxStreamsPerLane = 1024

// transferLane 是一条普通通道上端口转发那几类帧的积压，与会话帧分开排。
//
// 桌面端的一条连接上同时跑着会话、终端与转发。断开它代价太大：设备那边这条连接上的终端会
// 全部关掉，在飞的调用（包括发起一轮对话）会失败。所以积压放不下时断的是**一条流**：扔掉它
// 排着的帧，换成一条「没送完」的收尾，浏览器看到那次下载失败，别的都不受影响。
type transferLane struct {
	limit  int
	holder *backlogHolder
	ready  chan struct{}

	mu      sync.Mutex
	frames  []transferFrame
	bytes   int
	streams map[string]*transferStream
}

type transferFrame struct {
	streamID string
	data     []byte
	// notice 为真时是中继自己写的那条收尾：它必须送到，不会再被断掉。
	notice bool
}

// transferStream 从一条流的第一帧记到它的收尾送出去为止。
type transferStream struct {
	queued int
	// ended：设备的收尾已经排进来了。
	ended bool
	// cut：这条流已经被断掉，后面的帧一律不收。它要留到设备自己的收尾到来、中继那条收尾也
	// 送出去之后：早忘了，迟到的帧就会接在缺口后面送到。
	cut bool
	// noticeQueued：中继那条收尾还在排队。
	noticeQueued bool
}

func newTransferLane(budget *backlogBudget, accountID int64, limit int) *transferLane {
	l := &transferLane{limit: limit, ready: make(chan struct{}, 1), streams: map[string]*transferStream{}}
	l.holder = &backlogHolder{budget: budget, accountID: accountID, shed: l.shed}
	return l
}

// push 排一帧，永不阻塞。返回 false 表示为它断掉了某条流（不一定是它自己的）。
func (l *transferLane) push(kind transferKind, streamID string, data []byte) bool {
	cost := backlogCost(data)
	reserved := l.holder.reserve(cost)
	l.mu.Lock()
	intact, freed := l.pushLocked(kind, streamID, data, cost, reserved)
	l.mu.Unlock()
	l.holder.release(freed)
	select {
	case l.ready <- struct{}{}:
	default:
	}
	return intact
}

// pushLocked 的第二个返回值是要还给总账的字节数。
func (l *transferLane) pushLocked(
	kind transferKind, streamID string, data []byte, cost int, reserved bool,
) (intact bool, freed int) {
	refused := 0
	if reserved {
		refused = cost
	}
	var stream *transferStream
	if kind != transferRevoked {
		stream = l.streams[streamID]
		if stream == nil {
			if len(l.streams) >= maxStreamsPerLane {
				l.forgetDrainedLocked()
			}
			if len(l.streams) >= maxStreamsPerLane {
				return false, refused
			}
			stream = &transferStream{}
			l.streams[streamID] = stream
		}
		if stream.cut {
			l.endLocked(kind, streamID, stream)
			return true, refused
		}
	}
	if !reserved {
		freed = l.cutLocked(streamID, false)
		l.endLocked(kind, streamID, stream)
		return false, freed
	}
	intact = true
	for l.bytes+cost > l.limit {
		intact = false
		heaviest, ok := l.heaviestLocked()
		if !ok || (stream != nil && l.streams[heaviest].queued <= stream.queued+cost) {
			heaviest = streamID
		}
		freed += l.cutLocked(heaviest, false)
		if heaviest == streamID {
			l.endLocked(kind, streamID, stream)
			return false, freed + refused
		}
	}
	l.frames = append(l.frames, transferFrame{streamID: streamID, data: data})
	l.bytes += cost
	if stream != nil {
		stream.queued += cost
		stream.ended = stream.ended || kind == transferClosed
	}
	return intact, freed
}

// endLocked 记下设备自己的收尾已经来过；中继的收尾也送出去之后就不必再记着这条流。
func (l *transferLane) endLocked(kind transferKind, streamID string, stream *transferStream) {
	if kind != transferClosed || stream == nil {
		return
	}
	stream.ended = true
	if stream.queued == 0 && !stream.noticeQueued {
		delete(l.streams, streamID)
	}
}

// forgetDrainedLocked 忘掉已经投空、也没被断掉的流：它们的记录与没记过是一样的。设备的上行
// 确认可能排在收尾之后，那条流会重新记上，却再也等不到第二次收尾。
func (l *transferLane) forgetDrainedLocked() {
	for id, stream := range l.streams {
		if stream.queued == 0 && !stream.cut {
			delete(l.streams, id)
		}
	}
}

// pop 取出最早的一帧。
func (l *transferLane) pop() (transferFrame, bool) {
	l.mu.Lock()
	if len(l.frames) == 0 {
		l.mu.Unlock()
		return transferFrame{}, false
	}
	frame := l.frames[0]
	l.frames[0] = transferFrame{}
	l.frames = l.frames[1:]
	cost := backlogCost(frame.data)
	l.bytes -= cost
	if stream := l.streams[frame.streamID]; stream != nil {
		if frame.notice {
			stream.noticeQueued = false
		} else {
			stream.queued -= cost
		}
		if stream.ended && stream.queued == 0 && !stream.noticeQueued {
			delete(l.streams, frame.streamID)
		}
	}
	l.mu.Unlock()
	l.holder.release(cost)
	return frame, true
}

// undelivered 处理没投出去的一帧：它那条流已经缺了帧，断掉。收尾排到最前面——目的地恢复之后
// 它第一个去试，别的流的数据不必拿来探路。
func (l *transferLane) undelivered(frame transferFrame) {
	l.mu.Lock()
	freed := 0
	stream := l.streams[frame.streamID]
	switch {
	case frame.notice:
		l.noticeLocked(frame.streamID, true)
	case frame.streamID == "":
		// 撤销没送到：设备那一侧已经停止转发，后面的请求会得到「已停用」的答复。
	case stream != nil:
		freed = l.cutLocked(frame.streamID, true)
	default:
		// 没投出去的正是它的收尾，或这条流刚被忘掉（forgetDrainedLocked）。
		l.noticeLocked(frame.streamID, true)
	}
	l.mu.Unlock()
	l.holder.release(freed)
}

// cutLocked 断掉一条流：扔掉它排着的帧，排一条中继自己写的收尾。返回要还给总账的字节数。
func (l *transferLane) cutLocked(streamID string, first bool) int {
	stream := l.streams[streamID]
	if stream == nil || stream.cut {
		return 0
	}
	stream.cut = true
	freed := l.dropQueuedLocked(streamID)
	l.noticeLocked(streamID, first)
	return freed
}

func (l *transferLane) noticeLocked(streamID string, first bool) {
	notice := transferFrame{streamID: streamID, data: interruptedFrame(streamID), notice: true}
	at := len(l.frames)
	if first {
		at = 0
	}
	l.frames = slices.Insert(l.frames, at, notice)
	l.bytes += backlogCost(notice.data)
	l.holder.force(backlogCost(notice.data))
	if stream := l.streams[streamID]; stream != nil {
		stream.noticeQueued = true
	}
}

func (l *transferLane) dropQueuedLocked(streamID string) (freed int) {
	l.frames = slices.DeleteFunc(l.frames, func(frame transferFrame) bool {
		if frame.notice || frame.streamID != streamID {
			return false
		}
		freed += backlogCost(frame.data)
		return true
	})
	l.bytes -= freed
	if stream := l.streams[streamID]; stream != nil {
		stream.queued = 0
	}
	return freed
}

func (l *transferLane) heaviestLocked() (string, bool) {
	heaviest, most := "", 0
	for id, stream := range l.streams {
		if stream.queued > most {
			heaviest, most = id, stream.queued
		}
	}
	return heaviest, most > 0
}

// shed 从占用最多的流断起，腾出至少 need 字节。只剩收尾通知还不够时，last 决定留不留它们：
// 到那一步，这个账号已经是在用断掉的流本身撑大占用。
func (l *transferLane) shed(need int, last bool) {
	l.mu.Lock()
	freed := 0
	for freed < need {
		heaviest, ok := l.heaviestLocked()
		if !ok {
			break
		}
		freed += l.cutLocked(heaviest, false)
	}
	if last && freed < need {
		freed += l.bytes
		l.frames, l.bytes = nil, 0
		for _, stream := range l.streams {
			stream.noticeQueued = false
		}
	}
	l.mu.Unlock()
	l.holder.release(freed)
	select {
	case l.ready <- struct{}{}:
	default:
	}
}

// interruptAll 断掉还没收尾的每一条流：那条 daemon 链路没了，剩下的数据不会再来。
func (l *transferLane) interruptAll() {
	l.mu.Lock()
	freed := 0
	for id := range l.streams {
		freed += l.cutLocked(id, false)
	}
	l.mu.Unlock()
	l.holder.release(freed)
}

// drop 扔掉全部积压，包括没送到的收尾。
func (l *transferLane) drop() {
	l.mu.Lock()
	freed := l.bytes
	l.frames, l.bytes = nil, 0
	l.streams = map[string]*transferStream{}
	l.mu.Unlock()
	l.holder.release(freed)
}

func (l *transferLane) empty() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.frames) == 0
}
