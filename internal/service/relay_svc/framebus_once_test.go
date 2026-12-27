package relay_svc

import (
	"bytes"
	"context"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// lostReplyConn 丢掉一条 XADD 的应答：Redis 已经执行，客户端只看到连接断了。
type lostReplyConn struct {
	net.Conn
	armed *atomic.Bool
	lost  bool
}

func (c *lostReplyConn) Write(p []byte) (int, error) {
	if bytes.Contains(bytes.ToLower(p), []byte("xadd")) && c.armed.CompareAndSwap(true, false) {
		c.lost = true
	}
	return c.Conn.Write(p)
}

func (c *lostReplyConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err == nil && c.lost {
		return 0, io.EOF
	}
	return n, err
}

// Given 一帧已经写进流、应答却丢了，When Redis 客户端自动重发，Then 收件人每帧仍恰好收到一次。
// 端口转发的数据没有序号，多投一次就是下载的文件里多出一段。
func TestForward_GivenRedisLosesAReplyAndTheClientResends_ThenEachFrameArrivesExactlyOnce(t *testing.T) {
	mini := miniredis.RunT(t)
	armed := &atomic.Bool{}
	replica := func(instanceID string, dialer func(context.Context, string, string) (net.Conn, error)) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr(), Dialer: dialer})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: time.Minute}, client).(*redisForwarder)
	}
	publisher := replica("server-a", func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &lostReplyConn{Conn: conn, armed: armed}, nil
	})
	receiver := replica("server-b", nil)
	route := daemonLink("server-a", "conn-1")
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 16)}
	detach, err := receiver.Attach(t.Context(), route, PeerClient, "chan-1", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	armed.Store(true)
	for _, frame := range []string{"one", "two", "three"} {
		require.NoError(t, publisher.Forward(t.Context(), route, PeerDaemon, "chan-1", 2, []byte(frame)))
	}

	require.False(t, armed.Load(), "应答没有丢在 XADD 上")
	// 三帧都有了回执；重复的那一份排在第二帧前面，此刻也已经处理完了。
	for _, frame := range []string{"one", "two", "three"} {
		require.Equal(t, frame, string(receiveRecordedFrame(t, writer.frames).frame))
	}
	require.Empty(t, writer.frames)
}

// Given 投过的帧比记得住的多，Then 最近的都还认得，更早的让出位置。
func TestDeliveredFrames_GivenMoreThanItRemembers_ThenTheOldestAreForgotten(t *testing.T) {
	frames := newDeliveredFrames()
	for i := range deliveredHistory + 2 {
		frames.add(strconv.Itoa(i))
		frames.add(strconv.Itoa(i))
	}
	require.Len(t, frames.seen, deliveredHistory)
	require.NotContains(t, frames.seen, "0")
	require.NotContains(t, frames.seen, "1")
	require.Contains(t, frames.seen, "2")
	require.Contains(t, frames.seen, strconv.Itoa(deliveredHistory+1))
}
