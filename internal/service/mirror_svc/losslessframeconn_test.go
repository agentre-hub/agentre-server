package mirror_svc

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

func newLosslessConnForTest(limit int) (*losslessFrameConn, chan struct{}) {
	base := newRelayFrameConn(context.Background(), newRecordingDialer(), relay_svc.Route{}, time.Second)
	detached := make(chan struct{})
	base.detach = func() { close(detached) }
	conn := newLosslessFrameConn(base)
	conn.backlog = relay_svc.NewLosslessBacklog(limit)
	return conn, detached
}

func awaitDetached(t *testing.T, detached <-chan struct{}) {
	t.Helper()
	select {
	case <-detached:
	case <-time.After(5 * time.Second):
		t.Fatal("连接关了却没有摘掉中继订阅")
	}
}

func TestLosslessFrameConn_GivenNobodyReads_WhenManyFramesArrive_ThenNoneIsDropped(t *testing.T) {
	conn, _ := newLosslessConnForTest(1 << 20)
	const frames = 4 * relayInboxBuffer
	for i := range frames {
		require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte{byte(i), byte(i >> 8)}))
	}
	for i := range frames {
		frame, err := conn.ReadFrame()
		require.NoError(t, err)
		require.Equal(t, []byte{byte(i), byte(i >> 8)}, frame)
	}
}

func TestLosslessFrameConn_WhenTheBacklogIsFull_ThenTheConnectionClosesInsteadOfSkippingAFrame(t *testing.T) {
	conn, detached := newLosslessConnForTest(1 << 10)
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, make([]byte, 600)))
	require.ErrorIs(t, conn.WriteMessage(websocket.BinaryMessage, make([]byte, 600)), ErrConnClosed)

	_, err := conn.ReadFrame()
	require.ErrorIs(t, err, io.EOF)
	require.ErrorIs(t, conn.WriteMessage(websocket.BinaryMessage, []byte{1}), ErrConnClosed)
	awaitDetached(t, detached)
}

func TestLosslessFrameConn_WhenTheRelaySaysTheChannelIsGone_ThenTheConnectionCloses(t *testing.T) {
	conn, detached := newLosslessConnForTest(1 << 10)
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, nil))
	_, err := conn.ReadFrame()
	require.ErrorIs(t, err, io.EOF)
	awaitDetached(t, detached)
}

// 摘订阅要走一次跨副本投递，可能卡上几秒；它不能卡在中继的投递 goroutine 上。
func TestLosslessFrameConn_GivenDetachIsSlow_WhenItOverflows_ThenTheDeliveringGoroutineIsNotBlocked(t *testing.T) {
	conn, _ := newLosslessConnForTest(1)
	blocked := make(chan struct{})
	defer close(blocked)
	conn.detach = func() { <-blocked }

	returned := make(chan struct{})
	go func() {
		_ = conn.WriteMessage(websocket.BinaryMessage, []byte{1})
		close(returned)
	}()
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("投递 goroutine 被这条通道的收尾卡住了")
	}
}

// 会话镜像与普通 RPC 的连接照旧：信箱满了丢帧、连接不断，空载荷不收连接。
func TestRelayFrameConn_GivenNobodyReads_WhenTheInboxIsFull_ThenItDropsAndStaysOpen(t *testing.T) {
	conn := newRelayFrameConn(context.Background(), newRecordingDialer(), relay_svc.Route{}, time.Second)
	for i := range relayInboxBuffer + 5 {
		require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte{byte(i)}))
	}
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, nil))
	select {
	case <-conn.Done():
		t.Fatal("普通连接不该因为信箱满而断开")
	default:
	}
	assert.Len(t, conn.inbox, relayInboxBuffer)
}
