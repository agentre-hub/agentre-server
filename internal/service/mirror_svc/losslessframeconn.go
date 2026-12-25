package mirror_svc

import (
	"io"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// losslessFrameConn 是端口转发那条专用连接的帧传输：与 relayFrameConn 只差在读侧落后时
// 怎么办。下行分片不带序号，丢一片谁也看不出来，所以这里不丢帧——放得下就全部留着，放不下
// 就关掉整条连接，上面的流都以错误结束（relay_svc/lossless.go）。
type losslessFrameConn struct {
	*relayFrameConn
	backlog *relay_svc.LosslessBacklog
}

func newLosslessFrameConn(conn *relayFrameConn) *losslessFrameConn {
	return &losslessFrameConn{
		relayFrameConn: conn,
		backlog:        relay_svc.NewLosslessBacklog(conn.route.AccountID, relay_svc.LosslessBacklogBytes),
	}
}

// Lossless 实现 relay_svc.LosslessWriter：中继据此在分派那一侧也不丢这条通道的帧。
func (c *losslessFrameConn) Lossless() {}

func (c *losslessFrameConn) ReadFrame() ([]byte, error) {
	for {
		select {
		case <-c.done:
			// 没读完的积压不会再有人要，把它从副本的总账上还清。
			c.backlog.Fail()
			return nil, io.EOF
		default:
		}
		if frame, ok := c.backlog.Pop(); ok {
			return frame, nil
		}
		select {
		case <-c.backlog.Ready():
		case <-c.backlog.Failed():
			// 副本的积压到顶时，断掉的可能是这一处而不是正在写的那一处。
			c.closeWithoutWaiting()
		case <-c.done:
		}
	}
}

// WriteMessage 收中继交进来的一帧，永不阻塞。空载荷是中继说「这条通道没了」：前面已经缺了
// 帧，或那台机器的链路断了，两种都只能收掉连接。
func (c *losslessFrameConn) WriteMessage(_ int, data []byte) error {
	select {
	case <-c.done:
		return ErrConnClosed
	default:
	}
	if len(data) == 0 {
		c.closeWithoutWaiting()
		return nil
	}
	if c.backlog.Push(data) {
		return nil
	}
	logger.Ctx(c.baseCtx()).Warn("port forward relay backlog is full, closing the connection",
		zap.String("channelId", c.channelID))
	c.closeWithoutWaiting()
	return ErrConnClosed
}

// closeWithoutWaiting 当场关掉连接，摘订阅放到别的 goroutine：那一步要跨副本投递一帧，会
// 卡住正在调用这里的投递 goroutine，连累同一条流上的其他通道。
func (c *losslessFrameConn) closeWithoutWaiting() {
	c.once.Do(func() {
		close(c.done)
		c.backlog.Fail()
		if c.detach != nil {
			go c.detach()
		}
	})
}

var _ relay_svc.LosslessWriter = (*losslessFrameConn)(nil)
