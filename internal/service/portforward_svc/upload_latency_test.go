package portforward_svc_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/wireversion"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// 本文件测经 server 的上传：连接池、拨号、中继与帧总线都是生产上的那一套，只有 server 到设备的
// 那一段是延时线，设备是一份会收上行的剧本。

const (
	uploadUser    = int64(7)
	uploadMachine = "sha256:fp-far-away"
	// uploadRTT 是 server 与设备之间一次往返。
	uploadRTT = 100 * time.Millisecond
)

// delayLine 按原次序把每一件晚到半个往返。
type delayLine struct{ queue chan delayed }

type delayed struct {
	due     time.Time
	deliver func()
}

func newDelayLine(t *testing.T) *delayLine {
	line := &delayLine{queue: make(chan delayed, 4096)}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case item := <-line.queue:
				time.Sleep(time.Until(item.due))
				item.deliver()
			case <-stop:
				return
			}
		}
	}()
	return line
}

func (l *delayLine) send(deliver func()) {
	l.queue <- delayed{due: time.Now().Add(uploadRTT / 2), deliver: deliver}
}

// farMachine 是中继另一端的那台机器。
type farMachine struct {
	svc      relay_svc.RelaySvc
	route    relay_svc.Route
	down, up *delayLine
	// holdAcks 为真时收齐之前一条确认都不回。
	holdAcks bool

	mu       sync.Mutex
	channels map[string]*farChannel
}

type farChannel struct {
	machine *farMachine
	id      string
	in      chan []byte
	done    chan struct{}
	once    sync.Once
}

func (c *farChannel) ReadFrame() ([]byte, error) {
	select {
	case frame := <-c.in:
		return frame, nil
	case <-c.done:
		return nil, io.EOF
	}
}

func (c *farChannel) WriteFrame(frame []byte) error {
	envelope, err := relayenvelope.Wrap(c.id, frame)
	if err != nil {
		return err
	}
	m := c.machine
	m.up.send(func() { _ = m.svc.ForwardDaemon(context.Background(), m.route, websocket.BinaryMessage, envelope) })
	return nil
}

func (c *farChannel) Close() error {
	c.once.Do(func() { close(c.done) })
	return nil
}
func (c *farChannel) Done() <-chan struct{} { return c.done }

// WriteMessage 收中继发给这台机器的信封。
func (m *farMachine) WriteMessage(_ int, envelope []byte) error {
	id, payload, err := relayenvelope.Unwrap(envelope)
	if err != nil {
		return err
	}
	payload = append([]byte(nil), payload...)
	m.down.send(func() { m.receive(id, payload) })
	return nil
}

func (m *farMachine) receive(id string, payload []byte) {
	m.mu.Lock()
	channel := m.channels[id]
	if channel == nil && len(payload) > 0 {
		channel = &farChannel{machine: m, id: id, in: make(chan []byte, 4096), done: make(chan struct{})}
		m.channels[id] = channel
		conn := protorpc.NewConn(channel, protorpc.NewRegistry())
		m.serve(conn)
		go conn.Serve(context.Background())
	}
	m.mu.Unlock()
	switch {
	case channel == nil:
	case len(payload) == 0:
		_ = channel.Close()
	default:
		channel.in <- payload
	}
}

// serve 收下上行，逐条回累计确认；收齐之后把收到的字节数当成响应正文答回去。
func (m *farMachine) serve(conn *protorpc.Conn) {
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(context.Context, *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{Ok: true, ProtocolVersion: wireversion.Protocol}, nil
		})
	protorpc.RegisterMethod(conn.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			return &agentrewire.PortForwardOpenResponse{StreamId: request.GetStreamId()}, nil
		})
	type progress struct{ bytes, messages uint64 }
	received := map[string]*progress{}
	conn.Registry().SubscribeNotification(func(_ context.Context, notification *agentrewire.RpcNotification) error {
		upload := notification.GetPortForwardUpload()
		if upload == nil {
			return nil
		}
		id := upload.GetStreamId()
		seen := received[id]
		if seen == nil {
			seen = &progress{}
			received[id] = seen
		}
		seen.bytes += uint64(len(upload.GetData()))
		seen.messages++
		if !m.holdAcks || upload.GetEof() {
			_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardUploadAck{
				PortForwardUploadAck: &agentrewire.PortForwardUploadAckNotification{
					StreamId: id, ConsumedBytes: seen.bytes, ConsumedMessages: seen.messages,
				},
			}})
		}
		if !upload.GetEof() {
			return nil
		}
		_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
			PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: id, Status: http.StatusOK},
		}})
		_ = conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
			PortForwardData: &agentrewire.PortForwardDataNotification{
				StreamId: id, Data: []byte(strconv.FormatUint(seen.bytes, 10)),
			},
		}})
		return conn.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
			PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: id, Reason: "eof"},
		}})
	})
}

type uploadIssuer struct{}

func (uploadIssuer) IssueServerMirror(context.Context, int64, string) (string, error) {
	return "credential", nil
}

// newUploadServer 接好整条路。crossReplica 为真时浏览器与设备各连着一个副本。
func newUploadServer(t *testing.T, crossReplica, holdAcks bool) string {
	t.Helper()
	mini := miniredis.RunT(t)
	rdb := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	devices.EXPECT().FindByFingerprint(gomock.Any(), uploadUser, uploadMachine).Return(&device_entity.Device{
		ID: 9, UserID: uploadUser, Kind: device_entity.KindAgentred, Fingerprint: uploadMachine, Status: 1,
	}, nil).AnyTimes()
	replica := func(instance string) relay_svc.RelaySvc {
		cfg := relay_svc.Config{InstanceID: instance, OnlineTTL: time.Minute}
		return relay_svc.New(cfg, devices, nil, rdb, relay_svc.NewRedisForwarder(cfg, rdb))
	}
	machineSide := replica("replica-machine")
	browserSide := machineSide
	if crossReplica {
		browserSide = replica("replica-browser")
	}
	machine := &farMachine{
		svc: machineSide, holdAcks: holdAcks, down: newDelayLine(t), up: newDelayLine(t),
		channels: map[string]*farChannel{},
		route: relay_svc.Route{
			AccountID: uploadUser, Fingerprint: uploadMachine, InstanceID: "replica-machine", ConnID: "link-1",
		},
	}
	detach, err := machineSide.AttachDaemon(t.Context(), machine.route, machine)
	require.NoError(t, err)
	t.Cleanup(detach)
	require.NoError(t, machineSide.RegisterDaemon(t.Context(), machine.route))

	supervisor := mirror_svc.NewSupervisor(
		mirror_svc.Config{InstanceID: "replica-browser"}, browserSide, uploadIssuer{}, rdb)
	pool := portforward_svc.New(portforward_svc.Config{}, supervisor)
	t.Cleanup(func() { pool.Stop(context.Background()) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler, release, err := pool.Acquire(r.Context(), uploadUser, uploadMachine, 1)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer release()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func upload(t *testing.T, address string, size int) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(make([]byte, size)))
	require.NoError(t, err)
	started := time.Now()
	response, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, strconv.Itoa(size), string(body), "设备收到的字节数")
	return time.Since(started)
}

func forEachReplicaLayout(t *testing.T, run func(t *testing.T, crossReplica bool)) {
	for name, crossReplica := range map[string]bool{"同一副本": false, "跨副本": true} {
		t.Run(name, func(t *testing.T) { run(t, crossReplica) })
	}
}

// 1 MiB 分成 32 KiB 一块要 32 块；一块等一次应答就是 32 个往返、3.2 秒以上。
func TestUpload_GivenAFarAwayDevice_ThenItDoesNotWaitARoundTripPerChunk(t *testing.T) {
	forEachReplicaLayout(t, func(t *testing.T, crossReplica bool) {
		address := newUploadServer(t, crossReplica, false)
		upload(t, address, 1) // 建连接与握手不算在内
		took := upload(t, address, 1<<20)
		assert.GreaterOrEqual(t, took, uploadRTT, "延时线没有生效")
		assert.Less(t, took, 16*uploadRTT)
	})
}

// 设备收齐之前一条确认都不回，上传也走得完：路上没有任何一处在逐块等。
func TestUpload_GivenNothingIsAcknowledged_ThenItStillReachesTheDevice(t *testing.T) {
	forEachReplicaLayout(t, func(t *testing.T, crossReplica bool) {
		upload(t, newUploadServer(t, crossReplica, true), 256<<10)
	})
}
