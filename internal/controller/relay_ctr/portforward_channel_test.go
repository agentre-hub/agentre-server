package relay_ctr

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// 本文件测桌面端经 /v1/relay/client 的一条通道：会话流、普通 RPC 与端口转发共用它。转发
// 数据不能静默缺字节，而会话不能因为一次下载受损——通道不断，会话帧不丢。

const (
	desktopTestAccount     = int64(7)
	desktopTestFingerprint = "fp-machine"
)

// frameQueue 是一条协议连接的收件箱，写侧交给 send。
type frameQueue struct {
	in   chan []byte
	send func([]byte) error
	done chan struct{}
	once sync.Once
}

func newFrameQueue(send func([]byte) error) *frameQueue {
	return &frameQueue{in: make(chan []byte, 1<<16), send: send, done: make(chan struct{})}
}

func (q *frameQueue) ReadFrame() ([]byte, error) {
	select {
	case frame := <-q.in:
		return frame, nil
	case <-q.done:
		return nil, io.EOF
	}
}
func (q *frameQueue) WriteFrame(frame []byte) error { return q.send(frame) }
func (q *frameQueue) Close() error {
	q.once.Do(func() { close(q.done) })
	return nil
}
func (q *frameQueue) Done() <-chan struct{} { return q.done }

// sharedMachine 是通道另一端的那台机器：答转发的 open / ack，也往同一条通道上发会话帧。
type sharedMachine struct {
	svc   relay_svc.RelaySvc
	route relay_svc.Route
	body  []byte
	chunk int
	// greedy 为真时不守下行窗口。
	greedy bool
	// poured 在 greedy 的那次发完时关掉。
	poured chan struct{}

	mu      sync.Mutex
	conn    *protorpc.Conn
	queue   *frameQueue
	streams map[string]*flowstream.ByteSender
}

func (m *sharedMachine) setGreedy(greedy bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.greedy = greedy
}

func (m *sharedMachine) WriteMessage(_ int, envelope []byte) error {
	id, payload, err := relayenvelope.Unwrap(envelope)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn == nil {
		m.queue = newFrameQueue(func(frame []byte) error {
			out, wrapErr := relayenvelope.Wrap(id, frame)
			if wrapErr != nil {
				return wrapErr
			}
			return m.svc.ForwardDaemon(context.Background(), m.route, websocket.BinaryMessage, out)
		})
		m.conn = protorpc.NewConn(m.queue, protorpc.NewRegistry())
		m.serve(m.conn)
		go m.conn.Serve(context.Background())
	}
	if len(payload) == 0 {
		return m.queue.Close()
	}
	m.queue.in <- append([]byte(nil), payload...)
	return nil
}

func (m *sharedMachine) serve(conn *protorpc.Conn) {
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			sender := flowstream.NewByteSender(wirelimits.PortForwardWindowBytes)
			m.mu.Lock()
			m.streams[request.GetStreamId()] = sender
			greedy := m.greedy
			m.mu.Unlock()
			go m.stream(conn, request.GetStreamId(), sender, greedy)
			return &agentrewire.PortForwardOpenResponse{StreamId: request.GetStreamId()}, nil
		})
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK),
		func() *agentrewire.PortForwardAckRequest { return &agentrewire.PortForwardAckRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
			m.mu.Lock()
			sender := m.streams[request.GetStreamId()]
			m.mu.Unlock()
			if sender != nil {
				_ = sender.Ack(int64(request.GetConsumedBytes()))
			}
			return &agentrewire.Empty{}, nil
		})
}

func (m *sharedMachine) stream(conn *protorpc.Conn, id string, sender *flowstream.ByteSender, greedy bool) {
	_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
		PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: id, Status: 200},
	}})
	for rest := m.body; len(rest) > 0; {
		n := min(m.chunk, len(rest))
		if !greedy {
			credit, err := sender.WaitCredit(context.Background(), 30*time.Second)
			if err != nil {
				return
			}
			n = min(n, int(credit))
			_ = sender.Commit(int64(n))
		}
		_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
			PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: rest[:n]},
		}})
		rest = rest[n:]
	}
	if greedy {
		close(m.poured)
	}
	_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
		PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: id, Reason: "eof"},
	}})
}

// say 往同一条通道上发一帧带号的会话事件。
func (m *sharedMachine) say(seq int64) {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{
		RuntimeEvent: &agentrewire.RuntimeEventNotification{ConversationId: "conversation-1", Seq: seq},
	}})
}

// slowSocket 是桌面端那条共享中继连接：每写一帧停一下，像一条慢的上行网络。
type slowSocket struct {
	pause time.Duration
	// stuck 非 nil 时，它关掉之前一帧也写不出去。
	stuck chan struct{}
	queue *frameQueue
	ended chan struct{}
	once  sync.Once
}

func (s *slowSocket) WriteMessage(_ int, envelope []byte) error {
	time.Sleep(s.pause)
	_, payload, err := relayenvelope.Unwrap(envelope)
	if err != nil {
		return err
	}
	if s.stuck != nil && len(payload) >= 64<<10 {
		<-s.stuck
	}
	if len(payload) == 0 {
		s.once.Do(func() { close(s.ended) })
		return nil
	}
	s.queue.in <- append([]byte(nil), payload...)
	return nil
}

type desktopRig struct {
	address string
	machine *sharedMachine
	socket  *slowSocket

	mu   sync.Mutex
	seqs []int64
}

func (r *desktopRig) heard() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]int64(nil), r.seqs...)
}

func (r *desktopRig) download() ([]byte, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	response, err := client.Get(r.address) //nolint:noctx // 用例里的一次同步请求
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	got, err := io.ReadAll(response.Body)
	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("status %d", response.StatusCode)
	}
	return got, err
}

func newDesktopRig(t *testing.T, pause time.Duration, machine *sharedMachine) *desktopRig {
	t.Helper()
	mini := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	devices.EXPECT().FindByFingerprint(gomock.Any(), desktopTestAccount, desktopTestFingerprint).Return(&device_entity.Device{
		ID: 9, UserID: desktopTestAccount, Kind: device_entity.KindAgentred, Fingerprint: desktopTestFingerprint, Status: 1,
	}, nil).AnyTimes()
	config := relay_svc.Config{InstanceID: "replica-a", OnlineTTL: time.Minute}
	svc := relay_svc.New(config, devices, nil, rdb, relay_svc.NewRedisForwarder(config, rdb))
	machine.svc, machine.streams = svc, map[string]*flowstream.ByteSender{}
	machine.route = relay_svc.Route{AccountID: desktopTestAccount, Fingerprint: desktopTestFingerprint, InstanceID: "replica-a", ConnID: "link-1"}
	detach, err := svc.AttachDaemon(t.Context(), machine.route, machine)
	require.NoError(t, err)
	t.Cleanup(detach)
	require.NoError(t, svc.RegisterDaemon(t.Context(), machine.route))

	socket := &slowSocket{pause: pause, ended: make(chan struct{})}
	channels := newClientChannels(svc, socket, desktopTestAccount)
	t.Cleanup(channels.closeAll)
	socket.queue = newFrameQueue(func(frame []byte) error {
		channels.handle(context.Background(), "desktop-1", frame)
		return nil
	})
	channels.handle(t.Context(), "desktop-1", []byte("machine:"+desktopTestFingerprint))
	rig := &desktopRig{machine: machine, socket: socket}
	conn := protorpc.NewConn(socket.queue, protorpc.NewRegistry())
	conn.Registry().SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if event := n.GetRuntimeEvent(); event != nil {
			rig.mu.Lock()
			rig.seqs = append(rig.seqs, event.GetSeq())
			rig.mu.Unlock()
		}
		return nil
	})
	go conn.Serve(context.Background())
	t.Cleanup(func() { _ = conn.Close() })
	proxy := portforwardhost.NewProxy(conn, 1, nil)
	t.Cleanup(proxy.Close)
	server := httptest.NewServer(proxy)
	t.Cleanup(server.Close)
	rig.address = server.URL
	return rig
}

func sequence(n int64) []int64 {
	out := make([]int64, 0, n)
	for i := int64(1); i <= n; i++ {
		out = append(out, i)
	}
	return out
}

func desktopBody(size int) []byte {
	body := make([]byte, size)
	_, _ = rand.New(rand.NewSource(31)).Read(body)
	return body
}

// talkWhile 在 run 跑着的时候发会话帧（比 slowSocket 收得慢，会话自己不会溢出），返回发了多少。
func (r *desktopRig) talkWhile(run func()) int64 {
	stop, stopped := make(chan struct{}), make(chan int64)
	go func() {
		var seq int64
		pause := time.Millisecond // 第一句要赶在下载结束之前，下载可能只有几十毫秒
		for {
			select {
			case <-stop:
				stopped <- seq
				return
			case <-time.After(pause):
				if r.machine.ready() {
					seq++
					r.machine.say(seq)
					pause = 50 * time.Millisecond
				}
			}
		}
	}()
	run()
	close(stop)
	return <-stopped
}

func (m *sharedMachine) ready() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conn != nil
}

func (r *desktopRig) requireSessionIntact(t *testing.T, sent int64) {
	t.Helper()
	require.Positive(t, sent)
	assert.Eventually(t, func() bool { return int64(len(r.heard())) == sent }, 10*time.Second, 5*time.Millisecond,
		"会话帧因为同一条通道上的下载丢了")
	assert.Equal(t, sequence(sent), r.heard())
	select {
	case <-r.socket.ended:
		t.Fatal("会话共用的通道被断开了")
	default:
	}
}

// Given 桌面端的网络慢、几个下载与会话共用一条通道，When 下载按窗口规则进行，Then 每个下载
// 逐字完整，会话帧一帧不少。
func TestDesktopChannel_GivenASlowNetwork_WhenDownloadsShareItWithASession_ThenBothArriveWhole(t *testing.T) {
	body := desktopBody(6 << 20)
	rig := newDesktopRig(t, 100*time.Microsecond, &sharedMachine{body: body, chunk: 8 << 10})
	sent := rig.talkWhile(func() {
		var running sync.WaitGroup
		for i := range 3 {
			running.Go(func() {
				got, err := rig.download()
				assert.NoError(t, err, "第 %d 个下载", i)
				assert.True(t, bytes.Equal(body, got),
					"第 %d 个下载缺了字节而错误是 %v：收到 %d / %d", i, err, len(got), len(body))
			})
		}
		running.Wait()
	})
	rig.requireSessionIntact(t, sent)
}

// Given 一个不守窗口的下载把积压撑过上限，Then 只有它失败：浏览器看到错误，会话帧不丢、通道
// 不断，下一次下载照常成功。
func TestDesktopChannel_GivenADownloadExceedsTheBacklog_ThenOnlyThatDownloadFails(t *testing.T) {
	machine := &sharedMachine{body: desktopBody(relay_svc.LosslessBacklogBytes * 3 / 2), chunk: 256 << 10, greedy: true, poured: make(chan struct{})}
	rig := newDesktopRig(t, 0, machine)
	rig.socket.stuck = machine.poured
	sent := rig.talkWhile(func() {
		got, err := rig.download()
		require.Error(t, err)
		assert.NotErrorIs(t, err, context.DeadlineExceeded)
		assert.True(t, bytes.HasPrefix(machine.body, got), "断开之前送到的必须是连续的一段")
	})
	rig.requireSessionIntact(t, sent)

	machine.setGreedy(false)
	machine.body = machine.body[:1<<20]
	got, err := rig.download()
	require.NoError(t, err)
	assert.True(t, bytes.Equal(machine.body, got))
}
