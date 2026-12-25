package relay_ctr

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// goneRelay 是一条目标永远解析得到、附着与转发由用例摆布的中继。
type goneRelay struct {
	relay_svc.RelaySvc
	onAttach  func(relay_svc.DaemonGoneListener)
	onForward func() error

	mu       sync.Mutex
	writer   relay_svc.FrameWriter
	detached int
}

func (r *goneRelay) ResolveTarget(context.Context, int64, string) (relay_svc.Route, error) {
	return relay_svc.Route{}, nil
}

func (r *goneRelay) AttachClient(
	_ context.Context, _ relay_svc.Route, writer relay_svc.FrameWriter,
) (string, func(), error) {
	r.mu.Lock()
	r.writer = writer
	r.mu.Unlock()
	if r.onAttach != nil {
		r.onAttach(writer.(relay_svc.DaemonGoneListener))
	}
	return "daemon-channel", func() {
		r.mu.Lock()
		r.detached++
		r.mu.Unlock()
	}, nil
}

func (r *goneRelay) ForwardClient(context.Context, relay_svc.Route, string, int, []byte) error {
	if r.onForward != nil {
		return r.onForward()
	}
	return nil
}

func (r *goneRelay) detachedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.detached
}

// frameLog 记下写给客户端的每一帧；gate 非空时每一次写都要先等它放行。
type frameLog struct {
	gate    chan struct{}
	entered chan struct{}

	mu     sync.Mutex
	frames [][]byte
}

func (l *frameLog) WriteMessage(_ int, envelope []byte) error {
	if l.gate != nil {
		select {
		case l.entered <- struct{}{}:
		default:
		}
		<-l.gate
	}
	_, frame, err := relayenvelope.Unwrap(envelope)
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.frames = append(l.frames, append([]byte(nil), frame...))
	l.mu.Unlock()
	return nil
}

// requireOnlyClose 断言写给客户端的恰好是一份错误加一帧关闭。
func (l *frameLog) requireOnlyClose(t *testing.T, expected int32) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Len(t, l.frames, 2, "一条通道恰好收到一份错误与一帧关闭")
	decoded := &agentrewire.RpcFrame{}
	require.NoError(t, proto.Unmarshal(l.frames[0], decoded))
	require.Equal(t, expected, decoded.GetError().GetCode())
	require.Empty(t, l.frames[1])
}

const machineTarget = "machine:fp-alpha"

// 通知可以抢在通道登记进注册表之前到：帧总线一附着上就看得见这条通道。漏掉的话，
// 这条通道会带着一条死连接一直开下去。
func TestClientChannels_GivenTheMachineIsGoneBeforeTheChannelIsRecorded_ThenItStillCloses(t *testing.T) {
	relay := &goneRelay{onAttach: func(l relay_svc.DaemonGoneListener) { l.DaemonGone() }}
	log := &frameLog{}
	channels := newClientChannels(relay, log, 7)

	channels.handle(context.Background(), "c1", []byte(machineTarget))

	log.requireOnlyClose(t, relay_svc.ChannelCodeTargetOffline)
	require.Empty(t, channels.open, "关掉的通道不该还留在注册表里")
	require.Equal(t, 1, relay.detachedCount())
}

// 转发失败与机器断开的通知同时判死同一条通道：客户端只收到一份。
func TestClientChannels_GivenForwardFailsWhileTheMachineIsGone_ThenClosesOnce(t *testing.T) {
	relay := &goneRelay{}
	log := &frameLog{}
	channels := newClientChannels(relay, log, 7)
	channels.handle(context.Background(), "c1", []byte(machineTarget))
	relay.onForward = func() error {
		relay.writer.(relay_svc.DaemonGoneListener).DaemonGone()
		return relay_svc.ErrForwardFailed
	}

	channels.handle(context.Background(), "c1", []byte{0x08, 0x01})

	log.requireOnlyClose(t, relay_svc.ChannelCodeTargetOffline)
	require.Equal(t, 1, relay.detachedCount())
	require.Error(t, relay.writer.WriteMessage(2, []byte{0x08, 0x02}),
		"关闭帧之后机器迟到的帧不该再写给客户端")
	log.requireOnlyClose(t, relay_svc.ChannelCodeTargetOffline)
}

// 关闭帧还没写完时客户端的帧到了：它属于正在关的那条通道，不是一条新通道的目标声明。
// 当成后者会抢先回一帧「目标不成形」，客户端据那个码会放弃重开。
func TestClientChannels_GivenAFrameArrivesWhileTheChannelIsClosing_ThenItIsDropped(t *testing.T) {
	relay := &goneRelay{}
	log := &frameLog{gate: make(chan struct{}), entered: make(chan struct{}, 1)}
	channels := newClientChannels(relay, log, 7)
	channels.handle(context.Background(), "c1", []byte(machineTarget))
	relay.onForward = func() error {
		t.Error("正在收场的通道不该再往机器转发")
		return nil
	}
	closed := make(chan struct{})
	go func() {
		relay.writer.(relay_svc.DaemonGoneListener).DaemonGone()
		close(closed)
	}()
	<-log.entered

	handled := make(chan struct{})
	go func() {
		channels.handle(context.Background(), "c1", []byte{0x08, 0x01})
		channels.handle(context.Background(), "c1", nil)
		close(handled)
	}()
	select {
	case <-handled:
	case <-time.After(5 * time.Second):
		t.Error("正在收场的通道把整条连接的读循环堵住了")
	}
	close(log.gate)
	<-closed
	<-handled

	log.requireOnlyClose(t, relay_svc.ChannelCodeTargetOffline)
	require.Equal(t, 1, relay.detachedCount())

	// 收完场之后，同一个号重新声明目标就是一条新通道。
	channels.handle(context.Background(), "c1", []byte(machineTarget))
	require.Contains(t, channels.open, "c1")
}
