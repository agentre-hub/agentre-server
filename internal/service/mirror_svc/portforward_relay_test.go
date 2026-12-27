package mirror_svc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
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
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// 本文件测控制台的端口转发经**真实中继**收到的字节：连接池、拨号、relayFrameConn、
// relay_svc 的分派与帧总线都是真的，设备那一端是一份守下行窗口规则的剧本。

// relayDevice 是中继另一端的那台机器：每条虚拟通道一条协议连接，收到 open 就按窗口把
// body 分片发回去。
type relayDevice struct {
	t     *testing.T
	svc   relay_svc.RelaySvc
	route relay_svc.Route
	body  []byte
	// chunk 是一片多大：daemon 一次从本机 socket 读到多少就发多少。
	chunk int
	// length 为真时响应头带 Content-Length。
	length bool
	// ignoreWindow 为真时不守下行窗口，有多少发多少。
	ignoreWindow bool
	// stallAfter 大于零时发够这么多字节就停住，不收尾。
	stallAfter int

	mu       sync.Mutex
	channels map[string]*relayDeviceChannel
}

type relayDeviceChannel struct {
	device *relayDevice
	id     string
	in     chan []byte
	done   chan struct{}
	once   sync.Once
}

func (c *relayDeviceChannel) ReadFrame() ([]byte, error) {
	select {
	case frame := <-c.in:
		return frame, nil
	case <-c.done:
		return nil, io.EOF
	}
}

func (c *relayDeviceChannel) WriteFrame(frame []byte) error {
	envelope, err := relayenvelope.Wrap(c.id, frame)
	if err != nil {
		return err
	}
	return c.device.svc.ForwardDaemon(context.Background(), c.device.route, websocket.BinaryMessage, envelope)
}

func (c *relayDeviceChannel) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *relayDeviceChannel) Done() <-chan struct{} { return c.done }

// WriteMessage 收中继发给这台机器的信封，按通道分给各自的连接。
func (d *relayDevice) WriteMessage(_ int, envelope []byte) error {
	id, payload, err := relayenvelope.Unwrap(envelope)
	if err != nil {
		return err
	}
	d.mu.Lock()
	channel := d.channels[id]
	if channel == nil && len(payload) > 0 {
		channel = &relayDeviceChannel{device: d, id: id, in: make(chan []byte, 1024), done: make(chan struct{})}
		d.channels[id] = channel
		conn := protorpc.NewConn(channel, protorpc.NewRegistry())
		d.serve(conn)
		go conn.Serve(context.Background())
	}
	d.mu.Unlock()
	if channel == nil {
		return nil
	}
	if len(payload) == 0 {
		return channel.Close()
	}
	channel.in <- append([]byte(nil), payload...)
	return nil
}

func (d *relayDevice) serve(conn *protorpc.Conn) {
	var mu sync.Mutex
	streams := map[string]*flowstream.ByteSender{}
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol}, nil
		})
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			sender := flowstream.NewByteSender(wirelimits.PortForwardWindowBytes)
			mu.Lock()
			streams[request.GetStreamId()] = sender
			mu.Unlock()
			go d.stream(conn, request.GetStreamId(), sender)
			return &agentrewire.PortForwardOpenResponse{StreamId: request.GetStreamId()}, nil
		})
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK),
		func() *agentrewire.PortForwardAckRequest { return &agentrewire.PortForwardAckRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
			mu.Lock()
			sender := streams[request.GetStreamId()]
			mu.Unlock()
			if sender != nil {
				_ = sender.Ack(int64(request.GetConsumedBytes()))
			}
			return &agentrewire.Empty{}, nil
		})
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE),
		func() *agentrewire.PortForwardCloseRequest { return &agentrewire.PortForwardCloseRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardCloseRequest) (*agentrewire.Empty, error) {
			mu.Lock()
			sender := streams[request.GetStreamId()]
			mu.Unlock()
			if sender != nil {
				sender.Close(flowstream.Outcome{Reason: "closed"})
			}
			return &agentrewire.Empty{}, nil
		})
}

func (d *relayDevice) stream(conn *protorpc.Conn, id string, sender *flowstream.ByteSender) {
	headers := map[string]*agentrewire.HeaderValues{}
	if d.length {
		headers["Content-Length"] = &agentrewire.HeaderValues{Values: []string{strconv.Itoa(len(d.body))}}
	}
	_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
		PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: id, Status: 200, Headers: headers},
	}})
	for rest := d.body; len(rest) > 0; {
		if d.stallAfter > 0 && len(d.body)-len(rest) >= d.stallAfter {
			return
		}
		n := min(d.chunk, len(rest))
		if !d.ignoreWindow {
			credit, err := sender.WaitCredit(context.Background(), 30*time.Second)
			if err != nil {
				return
			}
			n = min(int(credit), n)
			_ = sender.Commit(int64(n))
		}
		if conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
			PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: rest[:n]},
		}}) != nil {
			return
		}
		rest = rest[n:]
	}
	_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
		PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: id, Reason: "eof"},
	}})
}

// slowDialer 让拨出来的每条连接的读循环每收一条通知停一下：副本忙的时候它就是这样落在
// 中继后面的。
type slowDialer struct {
	portforward_svc.MachineDialer
	pause time.Duration
}

func (d slowDialer) DialPortForward(
	ctx context.Context, userID int64, fingerprint string, timeout time.Duration,
) (*protorpc.Conn, func(), error) {
	conn, release, err := d.MachineDialer.DialPortForward(ctx, userID, fingerprint, timeout)
	if err == nil && d.pause > 0 {
		conn.Registry().SubscribeNotification(func(context.Context, *agentrewire.RpcNotification) error {
			time.Sleep(d.pause)
			return nil
		})
	}
	return conn, release, err
}

type relayRig struct {
	address string
	device  *relayDevice
	// unplug 断开那台机器的中继链路。
	unplug func()
}

// newRelayRig 接好整条路。crossReplica 为真时控制台那一侧与 daemon 各在一个副本上，帧经
// 帧总线转投。
func newRelayRig(t *testing.T, crossReplica bool, pause time.Duration, device *relayDevice) *relayRig {
	t.Helper()
	mini := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	devices.EXPECT().FindByFingerprint(gomock.Any(), int64(testUserID), testMachine).Return(&device_entity.Device{
		ID: 9, UserID: testUserID, Kind: device_entity.KindAgentred, Fingerprint: testMachine, Status: 1,
	}, nil).AnyTimes()
	replicaSvc := func(instance string) relay_svc.RelaySvc {
		cfg := relay_svc.Config{InstanceID: instance, OnlineTTL: time.Minute}
		return relay_svc.New(cfg, devices, nil, rdb, relay_svc.NewRedisForwarder(cfg, rdb))
	}
	daemonSide := replicaSvc("replica-daemon")
	consoleSide := daemonSide
	if crossReplica {
		consoleSide = replicaSvc("replica-console")
	}
	device.t, device.svc, device.channels = t, daemonSide, map[string]*relayDeviceChannel{}
	device.route = relay_svc.Route{AccountID: testUserID, Fingerprint: testMachine, InstanceID: "replica-daemon", ConnID: "link-1"}
	detach, err := daemonSide.AttachDaemon(t.Context(), device.route, device)
	require.NoError(t, err)
	t.Cleanup(detach)
	require.NoError(t, daemonSide.RegisterDaemon(t.Context(), device.route))

	sup := NewSupervisor(Config{InstanceID: "replica-console"}, consoleSide, &fakeIssuer{}, rdb)
	pool := portforward_svc.New(portforward_svc.Config{}, slowDialer{MachineDialer: sup, pause: pause})
	t.Cleanup(func() { pool.Stop(context.Background()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, release, acquireErr := pool.Acquire(r.Context(), testUserID, testMachine, 1)
		if acquireErr != nil {
			http.Error(w, acquireErr.Error(), http.StatusBadGateway)
			return
		}
		defer release()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return &relayRig{address: server.URL, device: device, unplug: detach}
}

// download 下载一次，交回收到的文件字节与「浏览器看到的」错误（非 200 也算，那时正文是错误说明，不算文件字节）。
func (r *relayRig) download() ([]byte, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	response, err := client.Get(r.address + "/file") //nolint:noctx // 用例里的一次同步请求
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	got, err := io.ReadAll(response.Body)
	if err == nil && response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s %s", response.Status, strings.TrimSpace(string(got)))
	}
	return got, err
}

func randomBody(size int) []byte {
	body := make([]byte, size)
	_, _ = rand.New(rand.NewSource(30)).Read(body)
	return body
}

// Given 转发连接的读循环落在中继后面，When 按窗口规则发来一批小分片，Then 下载逐字完整。
func TestPortForwardOverRelay_GivenASlowReader_WhenDownloading_ThenEveryByteArrives(t *testing.T) {
	for name, tc := range map[string]struct {
		crossReplica bool
		size         int
		parallel     int
	}{
		"同副本，一窗之内":      {false, 3 << 20, 1},
		"同副本，三个下载各超过一窗": {false, 6 << 20, 3},
		"跨副本，一窗之内":      {true, 3 << 20, 1},
		"跨副本，三个下载各超过一窗": {true, 6 << 20, 3},
	} {
		t.Run(name, func(t *testing.T) {
			body := randomBody(tc.size)
			rig := newRelayRig(t, tc.crossReplica, 50*time.Microsecond, &relayDevice{body: body, chunk: 8 << 10})
			var running sync.WaitGroup
			for i := range tc.parallel {
				running.Go(func() {
					got, err := rig.download()
					assert.NoError(t, err, "第 %d 个下载", i)
					assert.True(t, bytes.Equal(body, got),
						"第 %d 个下载缺了字节而浏览器看到的错误是 %v：收到 %d / %d", i, err, len(got), len(body))
				})
			}
			running.Wait()
		})
	}
}

// Given 对端不守窗口、积压超过上限，When 下载，Then 浏览器看到失败，而不是一份缺了一段的文件。
func TestPortForwardOverRelay_GivenTheBacklogExceedsItsLimit_ThenTheBrowserSeesAFailure(t *testing.T) {
	for name, crossReplica := range map[string]bool{"同副本": false, "跨副本": true} {
		t.Run(name, func(t *testing.T) {
			body := randomBody(relay_svc.LosslessBacklogBytes * 5 / 2)
			rig := newRelayRig(t, crossReplica, 50*time.Millisecond,
				&relayDevice{body: body, chunk: 256 << 10, ignoreWindow: true})
			got, err := rig.download()
			require.Error(t, err)
			assert.NotErrorIs(t, err, context.DeadlineExceeded, "要当场失败，不是等浏览器自己超时")
			assert.Less(t, len(got), len(body))
			assert.True(t, bytes.HasPrefix(body, got), "断开之前送到的必须是连续的一段")
		})
	}
}

// Given 下载进行到一半，When 那台机器的中继链路断了，Then 浏览器看到失败，而不是一直等。
func TestPortForwardOverRelay_GivenTheDaemonLinkEndsMidDownload_ThenTheBrowserSeesAFailure(t *testing.T) {
	for name, crossReplica := range map[string]bool{"同副本": false, "跨副本": true} {
		t.Run(name, func(t *testing.T) {
			rig := newRelayRig(t, crossReplica, 0,
				&relayDevice{body: randomBody(2 << 20), chunk: 64 << 10, stallAfter: 1 << 20})
			time.AfterFunc(500*time.Millisecond, rig.unplug)
			_, err := rig.download()
			require.Error(t, err)
			assert.NotErrorIs(t, err, context.DeadlineExceeded, "要当场失败，不是等浏览器自己超时")
		})
	}
}
