package relay_ctr_test

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/relay_ctr/relayws"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_token_repo/mock_device_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

var protobufRelayDialer = websocket.Dialer{Subprotocols: []string{relayws.ProtobufSubprotocol}}

// ticketRelayDialer 照浏览器的样子提两个子协议：真协议 + 载着票的伪子协议
// （api.relayTokenBridge 从后者取票）。票不进 URL，所以这里也不拼 query。
func ticketRelayDialer(ticket string) websocket.Dialer {
	return websocket.Dialer{Subprotocols: []string{
		relayws.ProtobufSubprotocol, "agentre.bearer." + ticket,
	}}
}

type relayStub struct {
	daemonRoute       relay_svc.Route
	daemonErr         error
	clientErr         error
	registered        chan struct{}
	renewed           chan struct{}
	daemonFrames      chan struct{}
	clientFrames      chan struct{}
	daemonForwardErrs chan error
	clientForwardErrs chan error
	daemonDetached    chan struct{}
	clientDetached    chan struct{}
	clientAccounts    chan int64
	clientTargets     chan string
	// touched 收每次「刷新这台设备最后在线时间」的调用（设备 ID）；touchErr 非空时调用失败。
	touched  chan int64
	touchErr error
}

func (s *relayStub) TouchDaemonSeen(_ context.Context, deviceID int64) error {
	if s.touched != nil {
		s.touched <- deviceID
	}
	return s.touchErr
}

func (s *relayStub) PrepareDaemon(context.Context, int64, int64, string) (relay_svc.Route, error) {
	if s.daemonErr != nil {
		return relay_svc.Route{}, s.daemonErr
	}
	return s.daemonRoute, nil
}

func (s *relayStub) RegisterDaemon(context.Context, relay_svc.Route) error {
	select {
	case s.registered <- struct{}{}:
	default:
	}
	return nil
}

func (s *relayStub) RenewDaemon(context.Context, relay_svc.Route) error {
	select {
	case s.renewed <- struct{}{}:
	default:
	}
	return nil
}

func (s *relayStub) ConnectClient(_ context.Context, accountID int64, target string) (relay_svc.Route, error) {
	if s.clientAccounts != nil {
		s.clientAccounts <- accountID
	}
	if s.clientTargets != nil {
		s.clientTargets <- target
	}
	if s.clientErr != nil {
		return relay_svc.Route{}, s.clientErr
	}
	return s.daemonRoute, nil
}

func (s *relayStub) ResolveTarget(ctx context.Context, accountID int64, target string) (relay_svc.Route, error) {
	return s.ConnectClient(ctx, accountID, target)
}

// 票据认得出账号，而目标由通道自己声明（决策 10）：URL 上不再有 daemon_fingerprint，
// 两者在通道开通那一刻汇合。
func TestRelayClientAcceptsSessionTicketFromSubprotocol(t *testing.T) {
	testutils.Redis(t)
	ticket := relayTicket(t, installRelayAuth(t), 7)

	stub := newForwardingRelayStub()
	stub.clientAccounts = make(chan int64, 1)
	stub.clientTargets = make(chan string, 1)
	server := newRelayServer(t, stub)
	endpoint := wsURL(server.URL, "/v1/relay/client")
	dialer := ticketRelayDialer(ticket)
	conn, response, err := dialer.Dial(endpoint, nil)
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope("c1", []byte("machine:fp-daemon"))))
	require.Equal(t, int64(7), receiveWithin(t, stub.clientAccounts, relayWait,
		"relay ticket user id did not reach the channel target resolver"))
	require.Equal(t, "machine:fp-daemon", receiveWithin(t, stub.clientTargets, relayWait,
		"relay channel target did not reach the resolver"))
}

func (s *relayStub) IsDaemonOnline(context.Context, int64, string) (bool, error) {
	return false, nil
}

func (s *relayStub) DaemonConnID(context.Context, int64, string) (string, error) {
	return "", relay_svc.ErrDaemonOffline
}

func (s *relayStub) AttachDaemon(_ context.Context, _ relay_svc.Route, _ relay_svc.FrameWriter) (func(), error) {
	return func() {
		select {
		case s.daemonDetached <- struct{}{}:
		default:
		}
	}, nil
}

func (s *relayStub) AttachClient(_ context.Context, _ relay_svc.Route, _ relay_svc.FrameWriter) (string, func(), error) {
	return "channel-id", func() {
		select {
		case s.clientDetached <- struct{}{}:
		default:
		}
	}, nil
}

func (s *relayStub) ForwardDaemon(context.Context, relay_svc.Route, int, []byte) error {
	select {
	case s.daemonFrames <- struct{}{}:
	default:
	}
	select {
	case err := <-s.daemonForwardErrs:
		return err
	default:
		return nil
	}
}

func (s *relayStub) ForwardClient(context.Context, relay_svc.Route, string, int, []byte) error {
	select {
	case s.clientFrames <- struct{}{}:
	default:
	}
	select {
	case err := <-s.clientForwardErrs:
		return err
	default:
		return nil
	}
}

func TestRelayEndpointsRequireDeviceJWTAndDaemonRenewsOnHeartbeat(t *testing.T) {
	testutils.Redis(t)
	stub := &relayStub{
		daemonRoute:  relay_svc.Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"},
		registered:   make(chan struct{}, 1),
		renewed:      make(chan struct{}, 1),
		daemonFrames: make(chan struct{}, 1),
		clientFrames: make(chan struct{}, 1),
	}

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{},
		Cfg:    &bootstrap.ServerConfig{},
		Relay:  stub,
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	noAuth, err := http.NewRequest(http.MethodGet, server.URL+"/v1/relay/daemon", nil)
	require.NoError(t, err)
	response, err := http.DefaultClient.Do(noAuth)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, response.StatusCode)
	require.NoError(t, response.Body.Close())

	token := deviceToken(7, 9, device_entity.KindAgentred)
	noUpgrade, err := http.NewRequest(http.MethodGet, server.URL+"/v1/relay/daemon", nil)
	require.NoError(t, err)
	noUpgrade.Header.Set("Authorization", "Bearer "+token)
	response, err = http.DefaultClient.Do(noUpgrade)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, response.StatusCode)
	require.NoError(t, response.Body.Close())
	select {
	case <-stub.registered:
		t.Fatal("non-websocket request registered an online daemon")
	default:
	}

	headers := http.Header{"Authorization": {"Bearer " + token}}
	conn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/daemon"), headers)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	daemonPongs := make(chan struct{}, 1)
	conn.SetPongHandler(func(string) error {
		select {
		case daemonPongs <- struct{}{}:
		default:
		}
		return nil
	})
	go drainRelayConnection(conn)
	require.NoError(t, conn.WriteControl(websocket.PingMessage, []byte("route"), time.Now().Add(time.Second)))
	receiveWithin(t, stub.renewed, relayWait, "daemon ping did not renew its route")
	receiveWithin(t, daemonPongs, relayWait, "daemon ping did not receive a pong")

	// ForwardDaemon 只拆 relay 的 channel 路由信封；内层 Protobuf RpcFrame 是 opaque
	// bytes，服务端不解析，也不要求它是 UTF-8/JSON。
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope("channel-id", []byte{0x08, 0x01, 0x12, 0x02, 0xff, 0x00})))

	select {
	case <-stub.daemonFrames:
	case <-time.After(time.Second):
		t.Fatal("daemon frame did not reach the forwarding seam")
	}
	// 上面那个 ping 刚续过一次,紧跟着的这一帧因此被节流掉:在线态续期挂在心跳上,
	// 不再逐帧重复(逐帧那次给每帧多加两次串行 Redis 往返,而转发就跑在读循环上)。
	// 节流本身由 TestRelayDaemonThrottlesOnlineRenewalAcrossFrames 单独钉住。
	select {
	case <-stub.renewed:
		t.Fatal("紧跟在一次续期之后的帧不应该再续一次在线态")
	default:
	}

	clientConn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/client"), headers)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clientConn.Close()) })
	clientPongs := make(chan struct{}, 1)
	clientConn.SetPongHandler(func(string) error {
		select {
		case clientPongs <- struct{}{}:
		default:
		}
		return nil
	})
	go drainRelayConnection(clientConn)
	require.NoError(t, clientConn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)))
	receiveWithin(t, clientPongs, relayWait, "client ping did not receive a pong")
	select {
	case <-stub.renewed:
		t.Fatal("client ping renewed a daemon route")
	default:
	}
	require.NoError(t, clientConn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope("c1", []byte("machine:fp-daemon"))))
	require.NoError(t, clientConn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope("c1", []byte("request"))))
	select {
	case <-stub.clientFrames:
	case <-time.After(time.Second):
		t.Fatal("client frame did not reach the forwarding seam")
	}
}

func TestDesktopRelayTargetCanBeAddressedThroughEndpoints(t *testing.T) {
	testutils.Redis(t)
	mini := miniredis.RunT(t)

	controller := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(controller)
	devices.EXPECT().TouchLastSeen(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 中继连上 / 断开会刷新最后在线
	desktop := &device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "fp-desktop", Status: 1,
	}
	devices.EXPECT().Find(gomock.Any(), desktop.ID).Return(desktop, nil)
	devices.EXPECT().FindByFingerprint(gomock.Any(), desktop.UserID, desktop.Fingerprint).Return(desktop, nil)

	config := relay_svc.Config{InstanceID: "server-a", OnlineTTL: time.Second}
	redisClient := newRelayRedisClient(t, mini)
	svc := newDaemonRegistrations(relay_svc.New(
		config, devices, nil, redisClient, relay_svc.NewRedisForwarder(config, redisClient),
	))
	server := newRelayServer(t, svc)
	targetToken := deviceToken(desktop.UserID, desktop.ID, device_entity.KindDesktop)
	clientToken := deviceToken(desktop.UserID, 4, device_entity.KindAgentred)

	targetConn, _, err := protobufRelayDialer.Dial(
		wsURL(server.URL, "/v1/relay/daemon"),
		http.Header{"Authorization": {"Bearer " + targetToken}},
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, targetConn.Close()) })
	// 握上手不等于可寻址，见 daemonRegistrations。
	svc.await(t, desktop.Fingerprint)

	clientConn, response, err := protobufRelayDialer.Dial(
		wsURL(server.URL, "/v1/relay/client"),
		http.Header{"Authorization": {"Bearer " + clientToken}},
	)
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clientConn.Close()) })

	// 可寻址与否现在是逐通道判的，所以判据也得逐通道看：一条声明了这台桌面端的
	// 通道，其请求确实落到了它身上。
	request := []byte{0x08, 0x01, 0x12, 0x01, 0x2a}
	require.NoError(t, clientConn.WriteMessage(websocket.BinaryMessage,
		relayEnvelope("c1", []byte("machine:"+desktop.Fingerprint))))
	require.NoError(t, clientConn.WriteMessage(websocket.BinaryMessage, relayEnvelope("c1", request)))
	require.NoError(t, targetConn.SetReadDeadline(time.Now().Add(relayWait)))
	messageType, frame, err := targetConn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, messageType)
	_, inner := decodeRelayEnvelope(t, frame)
	require.Equal(t, request, inner)
}

func TestRelayLifecycleRejectsOversizedMessagesAndDetaches(t *testing.T) {
	testutils.Redis(t)

	for _, tc := range []struct {
		name       string
		path       string
		kind       string
		daemonWire bool
		framesOf   func(*relayStub) <-chan struct{}
		detachedOf func(*relayStub) <-chan struct{}
	}{
		{
			name: "daemon", path: "/v1/relay/daemon", kind: device_entity.KindAgentred, daemonWire: true,
			framesOf:   func(stub *relayStub) <-chan struct{} { return stub.daemonFrames },
			detachedOf: func(stub *relayStub) <-chan struct{} { return stub.daemonDetached },
		},
		{
			name: "client", path: "/v1/relay/client", kind: device_entity.KindDesktop, daemonWire: true,
			framesOf:   func(stub *relayStub) <-chan struct{} { return stub.clientFrames },
			detachedOf: func(stub *relayStub) <-chan struct{} { return stub.clientDetached },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &relayStub{
				daemonRoute: relay_svc.Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"},
				registered:  make(chan struct{}, 1), renewed: make(chan struct{}, 1),
				daemonFrames: make(chan struct{}, 1), clientFrames: make(chan struct{}, 1),
				daemonDetached: make(chan struct{}, 1), clientDetached: make(chan struct{}, 1),
			}
			server := newRelayServer(t, stub)
			token := deviceToken(7, 9, tc.kind)
			conn, _, err := protobufRelayDialer.Dial(
				wsURL(server.URL, tc.path), http.Header{"Authorization": {"Bearer " + token}},
			)
			require.NoError(t, err)
			t.Cleanup(func() { _ = conn.Close() })

			require.NoError(t, conn.SetWriteDeadline(time.Now().Add(relayWait)))
			if tc.path == "/v1/relay/client" {
				// 客户端那条链路上通道要先声明目标，之后的帧才是载荷。
				require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
					relayEnvelope("channel-id", []byte("machine:fp-daemon"))))
			}
			// 上限是**载荷**的上限，三个仓同一个数（wirelimits.MaxPayloadBytes）。
			// 两条链路上跑的都是信封（2 字节长度 + 通道 ID），所以读上限都要比载荷
			// 预算高出一个信封头 —— 否则一份刚好 10 MiB 的合法载荷，只因为带了信封
			// 就被 1009 打掉，而且打掉的是**整条**物理连接，上面所有虚拟通道一起陪葬。
			limit := int(wirelimits.MaxPayloadBytes)
			if tc.daemonWire {
				limit += int(relayenvelope.MaxEnvelopeBytes)
			}
			require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, relayPayloadOfSize(limit, tc.daemonWire)))
			receiveWithin(t, tc.framesOf(stub), time.Second, "maximum relay message was not accepted")
			require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, relayPayloadOfSize(limit+1, tc.daemonWire)))
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
			_, _, err = conn.ReadMessage()
			require.True(t, websocket.IsCloseError(err, websocket.CloseMessageTooBig), err)
			select {
			case <-tc.detachedOf(stub):
			case <-time.After(time.Second):
				t.Fatal("oversized relay peer did not run detach cleanup")
			}
		})
	}
}

func TestRelayDaemonContinuesAfterClientDeliveryForwardingError(t *testing.T) {
	stub := newForwardingRelayStub()
	stub.daemonForwardErrs = make(chan error, 2)
	stub.daemonForwardErrs <- relay_svc.ErrForwardFailed
	stub.daemonForwardErrs <- nil
	server, headers := newAuthenticatedRelayServer(t, stub, "/v1/relay/daemon")
	conn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/daemon"), headers)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	require.NoError(t, conn.WriteMessage(
		websocket.BinaryMessage, relayEnvelope("stale-channel", []byte("late-response")),
	))
	receiveWithin(t, stub.daemonFrames, relayWait, "failed daemon response did not reach forwarding")
	require.NoError(t, conn.WriteMessage(
		websocket.BinaryMessage, relayEnvelope("live-channel", []byte("later-response")),
	))
	receiveWithin(t, stub.daemonFrames, relayWait,
		"client delivery failure closed the shared daemon websocket before a later response")
}

// 转发失败发生在通道开通**之后**：它同样只判死那一条通道——连接上还跑着别人的通道。
func TestRelayClientForwardingErrorFailsOnlyThatChannel(t *testing.T) {
	stub := newForwardingRelayStub()
	stub.clientForwardErrs = make(chan error, 1)
	stub.clientForwardErrs <- relay_svc.ErrForwardFailed
	server, headers := newAuthenticatedRelayServer(t, stub, "/v1/relay/client")
	conn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/client"), headers)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	link := newClientLink(conn)

	link.open(t, "c-broken", "machine:fp-daemon")
	link.send(t, "c-broken", []byte("request"))
	receiveWithin(t, stub.clientFrames, relayWait, "failed client request did not reach forwarding")
	require.Equal(t, relay_svc.ChannelCodeForwardFailed,
		requireChannelError(t, link.next(t, "c-broken", "转发失败没有给出通道级错误")))
	require.Empty(t, link.next(t, "c-broken", "失败的通道必须随即关闭"))

	// 连接还在：还能开新通道、还能转发。
	link.open(t, "c-live", "machine:fp-daemon")
	link.send(t, "c-live", []byte("request"))
	receiveWithin(t, stub.clientFrames, relayWait, "一条通道转发失败连坐了整条连接")
}

// PrepareDaemon 的准入判据（本账号名下、活跃且可寻址的设备）被拒时必须走 403，
// 而且必须**在 websocket upgrade 之前**答复：不支持的设备种类拿不到升级后的连接，
// 也就没机会占住这个账号+指纹的中继路由。
func TestRelayDaemonForbiddenAnswers403BeforeUpgrading(t *testing.T) {
	testutils.Redis(t)
	token := deviceToken(7, 4, device_entity.KindWeb)

	stub := &relayStub{
		daemonErr: relay_svc.ErrDaemonForbidden, registered: make(chan struct{}, 1),
		renewed: make(chan struct{}, 1), daemonFrames: make(chan struct{}, 1),
		clientFrames: make(chan struct{}, 1),
	}
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{},
		Cfg:    &bootstrap.ServerConfig{}, Relay: stub,
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	_, response, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/daemon"),
		http.Header{"Authorization": {"Bearer " + token}})
	require.Error(t, err, "a forbidden daemon must never get an upgraded connection")
	require.NotNil(t, response)
	defer response.Body.Close()
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), `"code":`+strconv.Itoa(code.Forbidden))
	select {
	case <-stub.registered:
		t.Fatal("a forbidden daemon registered an online route")
	default:
	}
}

// 通道开通失败的三种理由必须互相区分得开。判定发生在 upgrade 之后，没有 HTTP 状态码
// 可用，区分由通道级错误码承担——每个码对应一个业务码与文案。
func TestRelayClientChannelFailureCodesAreDistinct(t *testing.T) {
	testutils.Redis(t)
	token := deviceToken(7, 4, device_entity.KindDesktop)

	for _, tc := range []struct {
		name string
		err  error
		code int32
	}{
		{name: "not found", err: relay_svc.ErrDaemonNotFound, code: relay_svc.ChannelCodeTargetNotFound},
		{name: "offline", err: relay_svc.ErrDaemonOffline, code: relay_svc.ChannelCodeTargetOffline},
		{name: "forward failed", err: relay_svc.ErrForwardFailed, code: relay_svc.ChannelCodeForwardFailed},
		{name: "forbidden target", err: relay_svc.ErrDaemonForbidden, code: relay_svc.ChannelCodeTargetForbidden},
		{name: "malformed target", err: relay_svc.ErrTargetInvalid, code: relay_svc.ChannelCodeTargetInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &relayStub{
				clientErr: tc.err, registered: make(chan struct{}, 1), renewed: make(chan struct{}, 1),
				daemonFrames: make(chan struct{}, 1), clientFrames: make(chan struct{}, 1),
				clientDetached: make(chan struct{}, 1),
			}
			server := newRelayServer(t, stub)
			conn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/client"),
				http.Header{"Authorization": {"Bearer " + token}})
			require.NoError(t, err, "目标失败不再挡在 upgrade 之前")
			t.Cleanup(func() { _ = conn.Close() })
			link := newClientLink(conn)

			link.open(t, "c1", "machine:fp-daemon")
			require.Equal(t, tc.code, requireChannelError(t, link.next(t, "c1", "通道开通失败没有答复")))
			require.Empty(t, link.next(t, "c1", "失败的通道必须随即关闭"))
		})
	}
}

func TestRelayFramesCrossServerInstances(t *testing.T) {
	testutils.Redis(t)
	mini := miniredis.RunT(t)

	controllers := gomock.NewController(t)
	daemonDevices := mock_device_repo.NewMockDeviceRepo(controllers)
	daemonDevices.EXPECT().TouchLastSeen(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 中继连上 / 断开会刷新最后在线
	clientDevices := mock_device_repo.NewMockDeviceRepo(controllers)
	clientDevices.EXPECT().TouchLastSeen(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 中继连上 / 断开会刷新最后在线
	daemon := activeRelayDaemon()
	daemonDevices.EXPECT().Find(gomock.Any(), int64(9)).Return(daemon, nil)
	clientDevices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), daemon.Fingerprint).Return(daemon, nil).Times(2)

	configA := relay_svc.Config{InstanceID: "server-a", OnlineTTL: time.Second}
	redisA := newRelayRedisClient(t, mini)
	serverA := newRelayServer(t, relay_svc.New(
		configA, clientDevices, nil, redisA, relay_svc.NewRedisForwarder(configA, redisA),
	))
	configB := relay_svc.Config{InstanceID: "server-b", OnlineTTL: time.Second}
	redisB := newRelayRedisClient(t, mini)
	svcB := newDaemonRegistrations(relay_svc.New(
		configB, daemonDevices, nil, redisB, relay_svc.NewRedisForwarder(configB, redisB),
	))
	serverB := newRelayServer(t, svcB)

	daemonToken := deviceToken(7, 9, device_entity.KindAgentred)
	clientToken := deviceToken(7, 4, device_entity.KindDesktop)

	daemonConn, _, err := protobufRelayDialer.Dial(
		wsURL(serverB.URL, "/v1/relay/daemon"),
		http.Header{"Authorization": {"Bearer " + daemonToken}},
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, daemonConn.Close()) })
	// 跨实例更要等：客户端在 server-a 上解析这台机器，靠的是 server-b 登记的那份在线态。
	svcB.await(t, daemon.Fingerprint)

	clientConn, response, err := protobufRelayDialer.Dial(
		wsURL(serverA.URL, "/v1/relay/client"),
		http.Header{"Authorization": {"Bearer " + clientToken}},
	)
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, clientConn.Close()) })
	otherClientConn, _, err := protobufRelayDialer.Dial(
		wsURL(serverA.URL, "/v1/relay/client"),
		http.Header{"Authorization": {"Bearer " + clientToken}},
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, otherClientConn.Close()) })

	link := newClientLink(clientConn)
	otherLink := newClientLink(otherClientConn)
	// 两条连接各开一条通道，都指向同一台机器：帧不能串道。
	link.open(t, "c1", "machine:"+daemon.Fingerprint)
	otherLink.open(t, "c1", "machine:"+daemon.Fingerprint)

	requestFrame := []byte{0x08, 0x01, 0x12, 0x03, 0x00, 0xff, 0x80}
	link.send(t, "c1", requestFrame)
	daemonConn.SetReadDeadline(time.Now().Add(relayWait))
	messageType, frame, err := daemonConn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, messageType)
	channelID, innerFrame := decodeRelayEnvelope(t, frame)
	require.NotEmpty(t, channelID)
	require.Equal(t, requestFrame, innerFrame, "relay must not parse or rewrite the Protobuf RpcFrame")

	responseFrame := []byte{0x08, 0x01, 0x1a, 0x04, 0xde, 0xad, 0x00, 0xbe}
	require.NoError(t, daemonConn.WriteMessage(websocket.BinaryMessage, relayEnvelope(channelID, responseFrame)))
	require.Equal(t, responseFrame, link.next(t, "c1", "跨副本的应答没有回到发起它的那条通道"),
		"relay must preserve opaque Protobuf response bytes")

	otherLink.requireQuiet(t, "c1", "另一条连接上同号的通道收到了不属于它的帧")
}

// 中继的两个 websocket 端点只在 upgrade 那一刻过一次鉴权中间件，之后不再经过任何
// 中间件。凭据在连接建好**之后**被撤销时，服务端必须自己把这条连接掐掉，否则登出与
// 设备撤销都只挡得住新连接，一条撤销前建好的连接会继续读写该账号的全部会话。
//
// 下面两个用例用「对端主动发一个 ping」逼服务端立刻复查（生产里这件事由 15s 心跳
// 承担，不依赖对端配合）。断开必须是一个真正的 websocket 关闭帧，好让对端能把它与
// 网络中断区分开：daemon 会退避重连，重连在 upgrade 处被拒才是正确结局。
func TestRelayClientClosesWhenIssuingSessionEnds(t *testing.T) {
	testutils.Redis(t)
	auth := auth_svc.New(redis.Default(), session.New(redis.Default()))
	auth_svc.SetDefault(auth)
	ctx := context.Background()

	// 同一个账号的两个浏览器：各自一次登录会话，各自一张 relay ticket。
	sidA, _, err := auth.StartSession(ctx, 7)
	require.NoError(t, err)
	sidB, _, err := auth.StartSession(ctx, 7)
	require.NoError(t, err)
	ticketA, err := auth.IssueRelayTicket(ctx, sidA, 7)
	require.NoError(t, err)
	ticketB, err := auth.IssueRelayTicket(ctx, sidB, 7)
	require.NoError(t, err)

	server := newRelayServer(t, newForwardingRelayStub())
	connA := dialRelayClient(t, server, ticketA.Token)
	connB := dialRelayClient(t, server, ticketB.Token)

	require.NoError(t, auth.EndSession(ctx, sidA))

	requireRelayPeerClosed(t, connA, "登出后这次会话建好的 client 连接必须被断开")
	requireRelayPeerAlive(t, connB, "登出一个浏览器不能踢掉同账号另一个浏览器的连接")
}

// 撤销必须能掐到「连接挂在另一个 server 副本上」的情形：撤销请求落在哪个实例上无关
// 紧要，判据是共享 MySQL 里的设备状态（device_svc.Revoke 落库），持有那条连接的实例在
// 心跳复查时自己读得到，不需要任何实例间寻址，也不经 Redis。
//
// 两个副本共用的「库」由 repo mock 表示：设备行的状态随 Revoke 翻转。撤销走的是生产那个
// device_svc.Revoke，复查走的是生产那个 device_svc.OwnedDevice。
func TestRelayDaemonClosesWhenDeviceRevokedOnAnotherInstance(t *testing.T) {
	testutils.Redis(t)
	ctx := context.Background()

	var revoked atomic.Bool
	controller := gomock.NewController(t)
	devices := mock_device_repo.NewMockDeviceRepo(controller)
	devices.EXPECT().TouchLastSeen(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 中继连上 / 断开会刷新最后在线
	tokens := mock_device_token_repo.NewMockDeviceTokenRepo(controller)
	devices.EXPECT().Find(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*device_entity.Device, error) {
			status := consts.ACTIVE
			if id == 10 && revoked.Load() {
				status = consts.DELETE
			}
			return &device_entity.Device{
				ID: id, UserID: 7, Kind: device_entity.KindAgentred,
				Fingerprint: "fp-" + strconv.FormatInt(id, 10), Status: status,
			}, nil
		}).AnyTimes()
	devices.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return(nil, nil)
	tokens.EXPECT().RevokeChain(gomock.Any(), int64(10), gomock.Any()).Return(nil)
	devices.EXPECT().Revoke(gomock.Any(), int64(10), gomock.Any()).DoAndReturn(
		func(context.Context, int64, int64) error { revoked.Store(true); return nil })
	// 撤销顺带删掉这台设备的情况上报。
	facts := mock_device_facts_repo.NewMockDeviceFactsRepo(controller)
	facts.EXPECT().DeleteByDevice(gomock.Any(), int64(10)).Return(nil)
	device_repo.RegisterDevice(devices)
	device_token_repo.RegisterDeviceToken(tokens)
	device_facts_repo.RegisterDeviceFacts(facts)
	device_svc.SetDefault(device_svc.New(device_svc.Config{}))
	t.Cleanup(func() {
		device_svc.SetDefault(nil)
		device_repo.RegisterDevice(nil)
		device_token_repo.RegisterDeviceToken(nil)
		device_facts_repo.RegisterDeviceFacts(nil)
	})

	serverA := newRelayServer(t, newForwardingRelayStub())
	serverB := newRelayServer(t, newForwardingRelayStub())
	kept := dialRelayDaemon(t, serverA, deviceToken(7, 9, device_entity.KindAgentred))  // 账号下另一台 daemon，挂在实例 A
	gone := dialRelayDaemon(t, serverB, deviceToken(7, 10, device_entity.KindAgentred)) // 被撤销的那台，挂在实例 B

	require.NoError(t, device_svc.Default().Revoke(ctx, 10))

	requireRelayPeerClosed(t, gone, "设备撤销后它已经建好的 daemon 连接必须被断开")
	requireRelayPeerAlive(t, kept, "撤销一台设备不能踢掉同账号另一台设备的 daemon 连接")
}

// installRelayAuth 装上本用例的 auth_svc 默认实例。中继客户端入口在路由装配时取它来解析
// 浏览器票据，所以要在 newRelayServer 之前调用。
func installRelayAuth(t *testing.T) auth_svc.AuthSvc {
	t.Helper()
	auth := auth_svc.New(redis.Default(), session.New(redis.Default()))
	auth_svc.SetDefault(auth)
	return auth
}

// relayTicket 用一次真实登录会话换一张浏览器中继票据。
func relayTicket(t *testing.T, auth auth_svc.AuthSvc, accountID int64) string {
	t.Helper()
	ctx := context.Background()
	sid, _, err := auth.StartSession(ctx, accountID)
	require.NoError(t, err)
	ticket, err := auth.IssueRelayTicket(ctx, sid, accountID)
	require.NoError(t, err)
	return ticket.Token
}

// deviceToken 发一枚代表这台设备的 access token。本包的路由装配都注入 bearertest 的
// 解析方，它只认自己发出的令牌。
func deviceToken(accountID, deviceID int64, kind string) string {
	return bearertest.Issue(device_svc.Principal{AccountID: accountID, DeviceID: deviceID, Kind: kind})
}

func dialRelayClient(t *testing.T, server *httptest.Server, ticket string) *websocket.Conn {
	t.Helper()
	dialer := ticketRelayDialer(ticket)
	conn, response, err := dialer.Dial(wsURL(server.URL, "/v1/relay/client"), nil)
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func dialRelayDaemon(t *testing.T, server *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	conn, response, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/daemon"),
		http.Header{"Authorization": {"Bearer " + token}})
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// requireRelayPeerClosed 先发一个 ping 逼服务端复查凭据，再要求读到一个真正的关闭帧
// （而不是对端只能看见 EOF 的 1006 异常断开）。
func requireRelayPeerClosed(t *testing.T, conn *websocket.Conn, failure string) {
	t.Helper()
	// 服务端可能已经先一步关掉了连接，写 ping 失败本身不是断言对象。
	_ = conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	_, _, err := conn.ReadMessage()
	require.Error(t, err, failure)
	require.True(t, websocket.IsCloseError(err, websocket.ClosePolicyViolation), "%s: %v", failure, err)
}

func requireRelayPeerAlive(t *testing.T, conn *websocket.Conn, failure string) {
	t.Helper()
	require.NoError(t, conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(time.Second)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(300*time.Millisecond)))
	_, _, err := conn.ReadMessage()
	require.Error(t, err, failure)
	var networkErr net.Error
	require.ErrorAs(t, err, &networkErr, "%s: %v", failure, err)
	require.True(t, networkErr.Timeout(), "%s: %v", failure, err)
}

func relayPayloadOfSize(size int, daemonWire bool) []byte {
	payload := make([]byte, size)
	if !daemonWire {
		return payload
	}
	channelID := "channel-id"
	binary.BigEndian.PutUint16(payload[:2], uint16(len(channelID)))
	copy(payload[2:], channelID)
	return payload
}

func relayEnvelope(channelID string, frame []byte) []byte {
	payload := make([]byte, 2+len(channelID)+len(frame))
	binary.BigEndian.PutUint16(payload, uint16(len(channelID)))
	copy(payload[2:], channelID)
	copy(payload[2+len(channelID):], frame)
	return payload
}

func decodeRelayEnvelope(t *testing.T, payload []byte) (string, []byte) {
	t.Helper()
	require.GreaterOrEqual(t, len(payload), 2)
	channelLength := int(binary.BigEndian.Uint16(payload[:2]))
	require.Greater(t, channelLength, 0)
	require.GreaterOrEqual(t, len(payload), 2+channelLength)
	return string(payload[2 : 2+channelLength]), payload[2+channelLength:]
}

func activeRelayDaemon() *device_entity.Device {
	return &device_entity.Device{
		ID: 9, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "fp-daemon", Status: 1,
	}
}

func newRelayServer(t *testing.T, svc relay_svc.RelaySvc) *httptest.Server {
	t.Helper()
	server, _ := newRelayServerWithDeps(t, svc)
	return server
}

// newRelayServerWithDeps 额外交回装配用的 RouterDeps —— 优雅下线那条路要拿它
// 排空中继 websocket(DrainRelays)。
func newRelayServerWithDeps(
	t *testing.T, svc relay_svc.RelaySvc,
) (*httptest.Server, *api.RouterDeps) {
	t.Helper()
	return newRelayServerDeps(t, svc,
		accountchan_svc.New(newRelayRedisClient(t, miniredis.RunT(t))))
}

// newRelayServerWithAccountChan 换掉账号信号那一路的实现：中继客户端连接现在同时
// 承载保留通道上的账号信号（决策 13），所以它是这个端点装配的一部分。
func newRelayServerWithAccountChan(
	t *testing.T, svc relay_svc.RelaySvc,
	accountChan accountchan_svc.AccountChanSvc,
) *httptest.Server {
	t.Helper()
	server, _ := newRelayServerDeps(t, svc, accountChan)
	return server
}

func newRelayServerDeps(
	t *testing.T, svc relay_svc.RelaySvc,
	accountChan accountchan_svc.AccountChanSvc,
) (*httptest.Server, *api.RouterDeps) {
	t.Helper()
	testMux := muxtest.NewTestMux()
	deps := &api.RouterDeps{
		Bearer:      bearertest.Resolver{},
		Cfg:         &bootstrap.ServerConfig{},
		Relay:       svc,
		AccountChan: accountChan,
	}
	require.NoError(t, deps.Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server, deps
}

func newRelayRedisClient(t *testing.T, mini *miniredis.Miniredis) *goredis.Client {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return client
}

func newForwardingRelayStub() *relayStub {
	return &relayStub{
		daemonRoute: relay_svc.Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"},
		registered:  make(chan struct{}, 1), renewed: make(chan struct{}, 16),
		daemonFrames: make(chan struct{}, 16), clientFrames: make(chan struct{}, 16),
		daemonDetached: make(chan struct{}, 1), clientDetached: make(chan struct{}, 1),
	}
}

func newAuthenticatedRelayServer(
	t *testing.T,
	stub *relayStub,
	path string,
) (*httptest.Server, http.Header) {
	t.Helper()
	testutils.Redis(t)
	server := newRelayServer(t, stub)

	kind := device_entity.KindDesktop
	if path == "/v1/relay/daemon" {
		kind = device_entity.KindAgentred
	}
	token := deviceToken(7, 9, kind)
	return server, http.Header{"Authorization": {"Bearer " + token}}
}

// daemonRegistrations 把「服务端登记完这台 daemon」变成一件等得到的事。
//
// 为什么需要它：/v1/relay/daemon 的处理顺序是 upgrade → AttachDaemon →
// RegisterDaemon，而 websocket.Dial 在 upgrade 一完成就返回。于是拨号方手里已经
// 有连接了，服务端却可能还没把这台机器登记成在线——实测 dial 返回的那一刻有
// 10% 还没登记。这段窗口里客户端开到它的通道会被判 target offline，那一帧**永远**
// 不会到达 daemon 这一侧，所以「把读超时调长」治不了：等多久都没有。
//
// 包住真的 relay_svc 而不是去轮询 Redis：等的就是生产路径上那一步本身，登记成功
// 返回即放行，不引入新的时间假设。
type daemonRegistrations struct {
	relay_svc.RelaySvc

	mu    sync.Mutex
	waits map[string]chan struct{}
}

func newDaemonRegistrations(svc relay_svc.RelaySvc) *daemonRegistrations {
	return &daemonRegistrations{RelaySvc: svc, waits: map[string]chan struct{}{}}
}

func (d *daemonRegistrations) RegisterDaemon(ctx context.Context, route relay_svc.Route) error {
	if err := d.RelaySvc.RegisterDaemon(ctx, route); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	select {
	case <-d.waiterLocked(route.Fingerprint):
		// 同一个指纹重连过，已经放行过一次。
	default:
		close(d.waiterLocked(route.Fingerprint))
	}
	return nil
}

func (d *daemonRegistrations) waiterLocked(fingerprint string) chan struct{} {
	wait, ok := d.waits[fingerprint]
	if !ok {
		wait = make(chan struct{})
		d.waits[fingerprint] = wait
	}
	return wait
}

// await 挡到服务端登记完这台机器为止。
func (d *daemonRegistrations) await(t *testing.T, fingerprint string) {
	t.Helper()
	d.mu.Lock()
	wait := d.waiterLocked(fingerprint)
	d.mu.Unlock()
	select {
	case <-wait:
	case <-time.After(relayWait):
		t.Fatalf("服务端始终没有登记 %s：这条连接还不可寻址", fingerprint)
	}
}

// relayWait 是这个包里「等一件本该立刻到达的事」的统一死线：一帧转发、一条登记、
// 一行日志。它只是上限，不是任何用例的正常耗时。
//
// 取 10s 而不是原先散落各处的 2s：这些都是 wall-clock，CI 的双核 runner 上
// goroutine 被挤开就会超时。但要说清楚，间歇红的**根因不是它**——真正的原因是
// daemon 握手完成与服务端登记完之间那段窗口，现在由 daemonRegistrations 挡住
// (见 channel_test.go)。放宽只是给慢机器留余量，不指望它治竞态：一条等不到的
// 帧，等 2 秒和等 10 秒一样红。
//
// 代价：真卡住的用例要 10 秒才报出来。刻意不动的是那些「断言某件事不该发生」的
// 短窗口(200ms)：等久一点只会让它更慢，不会让它更准。
const relayWait = 10 * time.Second

func receiveWithin[T any](t *testing.T, values <-chan T, timeout time.Duration, failure string) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(timeout):
		t.Fatal(failure)
		var zero T
		return zero
	}
}

func drainRelayConnection(conn *websocket.Conn) {
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			return
		}
	}
}

func wsURL(httpURL, path string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + path
}

var _ relay_svc.RelaySvc = (*relayStub)(nil)

// 封禁只能改库（产品里没有封禁动作），因此它对一条**已经建好**的中继连接的生效路径
// 只有一条：逐次复查时闸门的缓存到期、重新查库、判出 UserBanned。这里用独享 miniredis
// 的 FastForward 让缓存到期，再用一个 ping 逼服务端立刻复查（生产里由 15s 心跳承担，
// 不依赖对端配合）。
func TestRelayDaemonClosesWhenAccountBannedAfterConnect(t *testing.T) {
	testutils.Redis(t)
	const gateTTL = time.Minute
	banned := installRelayAccountGate(t, gateTTL)

	// client 那条连接的票要挂在一次**真实存在**的登录会话上：否则归属会话查无此 key，
	// 既有的凭据复查自己就会断开它，用例便测不出账号闸门有没有生效。
	ticket := relayTicket(t, installRelayAuth(t), 7)
	server := newRelayServer(t, newForwardingRelayStub())
	bannedToken := deviceToken(7, 9, device_entity.KindAgentred)
	keptToken := deviceToken(8, 10, device_entity.KindAgentred)

	bannedDaemon := dialRelayDaemon(t, server, bannedToken)
	bannedClient := dialRelayClient(t, server, ticket)
	keptDaemon := dialRelayDaemon(t, server, keptToken)

	banned.ban()

	requireRelayPeerClosed(t, bannedDaemon, "账号被封后它已经建好的 daemon 连接必须被断开")
	requireRelayPeerClosed(t, bannedClient, "账号被封后它已经建好的 client 连接必须被断开")
	requireRelayPeerAlive(t, keptDaemon, "封一个账号不能踢掉另一个账号的连接")
}

// 封禁要立即断开这个账号已经建好的中继连接，在**每个**副本上，而不是等各自的 15 秒心跳
// （决策 15）。封禁提交后发一条「复查连接」信号，挂着这个账号连接的副本收到就当场重跑
// 连接守卫——判据还是那一份，所以闸门仍放行时信号什么都不断。
//
// 两个副本共用一份 miniredis（账号通道的 Pub/Sub），信号从第三个客户端发出，就像封禁落在
// 别的副本上。被断言断开的那两条**不发 ping**：断开只能来自信号，不能来自对端活动触发的
// 复查。「判过就不断」用另两条同账号的连接作证——gorilla 的连接读超时一次就坏了，被
// requireRelayPeerAlive 读过的连接不能再拿来等关闭帧。
func TestRelay_GivenARecheckSignalAfterABan_ThenEveryReplicaClosesTheAccountsConnectionsAtOnce(t *testing.T) {
	testutils.Redis(t)
	ctx := context.Background()
	banned := installRelayAccountGate(t, time.Minute)
	auth := installRelayAuth(t)
	ticket, witnessTicket := relayTicket(t, auth, 7), relayTicket(t, auth, 7)
	mini := miniredis.RunT(t)
	replicaA := newRelayServerWithAccountChan(t, newForwardingRelayStub(),
		accountchan_svc.New(newRelayRedisClient(t, mini)))
	replicaB := newRelayServerWithAccountChan(t, newForwardingRelayStub(),
		accountchan_svc.New(newRelayRedisClient(t, mini)))
	publisher := accountchan_svc.New(newRelayRedisClient(t, mini))
	recheck := accountchan_svc.Frame{Type: accountchan_svc.FrameTypeConnectionRecheck}

	bannedDaemon := dialRelayDaemon(t, replicaA, deviceToken(7, 9, device_entity.KindAgentred))
	bannedClient := dialRelayClient(t, replicaB, ticket)
	witnessDaemon := dialRelayDaemon(t, replicaA, deviceToken(7, 11, device_entity.KindAgentred))
	witnessClient := dialRelayClient(t, replicaB, witnessTicket)
	keptDaemon := dialRelayDaemon(t, replicaB, deviceToken(8, 10, device_entity.KindAgentred))

	require.NoError(t, publisher.Broadcast(ctx, 7, recheck))
	requireRelayPeerAlive(t, witnessDaemon, "闸门仍放行时，复查信号不该断开 daemon 连接")
	requireRelayPeerAlive(t, witnessClient, "闸门仍放行时，复查信号不该断开 client 连接")
	// 见证连接到此为止，先让服务端把它们收干净：否则下面那条封禁信号也会落到它们身上，
	// 而那次复查没人等——负载一高它就晚于用例收尾，撞上闸门与仓储替身的复位。
	closeRelayPeers(t, mini, 7, 2, witnessDaemon, witnessClient)

	banned.ban()
	require.NoError(t, publisher.Broadcast(ctx, 7, recheck))
	require.NoError(t, publisher.Broadcast(ctx, 8, recheck))

	requireRelayPeerRevokedBySignal(t, bannedDaemon, "封禁后副本 A 上的 daemon 连接必须随信号立即断开")
	requireRelayPeerRevokedBySignal(t, bannedClient, "封禁后副本 B 上的 client 连接必须随信号立即断开")
	// 闸门缓存在 ban() 里已经到期，账号 8 的复查必然查一次库：等到它，「复查之后照常活着」
	// 才是复查真的跑过之后的结论。
	banned.awaitLookup(t, 8)
	requireRelayPeerAlive(t, keptDaemon, "另一个账号的连接复查之后照常活着")
	closeRelayPeers(t, mini, 8, 0, keptDaemon)
}

// closeRelayPeers 从对端关掉这些连接，等服务端那侧的 handler 全部收完：账号信号的订阅是
// handler 最后一步才退的，这个账号频道上的订阅数降到 remaining，就说明它们的复查都停了，
// 不会再去碰闸门。频道名是 accountchan_svc 的 signalChannel。
func closeRelayPeers(
	t *testing.T, mini *miniredis.Miniredis, accountID int64, remaining int, conns ...*websocket.Conn,
) {
	t.Helper()
	for _, conn := range conns {
		require.NoError(t, conn.Close())
	}
	channel := "accountchan:signal:" + strconv.FormatInt(accountID, 10)
	require.Eventually(t, func() bool { return mini.PubSubNumSub(channel)[channel] == remaining },
		5*time.Second, 10*time.Millisecond, "对端关掉之后服务端没有收掉账号 %d 的连接", accountID)
}

// requireRelayPeerRevokedBySignal 不发 ping，只等服务端自己送来 1008 关闭帧。期限远短于
// 15 秒心跳，于是等到的关闭只可能来自复查信号。
func requireRelayPeerRevokedBySignal(t *testing.T, conn *websocket.Conn, failure string) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		require.True(t, websocket.IsCloseError(err, websocket.ClosePolicyViolation), "%s: %v", failure, err)
		return
	}
}

// relayAccountGate 是上面那个用例的封禁开关：ban() 之后既翻转库里的状态，也把闸门
// 已缓存的「可用」结论快进到过期——否则封禁最多要等一个 TTL 才可观察，用例就得真的睡。
type relayAccountGate struct {
	banned *atomic.Bool
	expire func()
	// lookups 收到每一次查库的账号 id（闸门缓存没命中时才查）。
	lookups chan int64
}

// ban 之后的查库只可能来自 ban 之后的复查：缓存已经到期，之前的查库记录清掉。
func (g *relayAccountGate) ban() {
	g.banned.Store(true)
	g.expire()
	for {
		select {
		case <-g.lookups:
		default:
			return
		}
	}
}

// awaitLookup 等到闸门为这个账号查一次库。
func (g *relayAccountGate) awaitLookup(t *testing.T, accountID int64) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case id := <-g.lookups:
			if id == accountID {
				return
			}
		case <-deadline:
			t.Fatalf("账号 %d 的复查没有去问闸门", accountID)
		}
	}
}

func installRelayAccountGate(t *testing.T, ttl time.Duration) *relayAccountGate {
	t.Helper()
	banned := &atomic.Bool{}
	lookups := make(chan int64, 64)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mock_user_repo.NewMockUserRepo(ctrl)
	repo.EXPECT().FindIgnoreStatus(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*user_entity.User, error) {
			select {
			case lookups <- id:
			default:
			}
			status := consts.ACTIVE
			if id == 7 && banned.Load() {
				status = consts.BAN
			}
			return &user_entity.User{ID: id, Status: status}, nil
		}).AnyTimes()
	user_repo.RegisterUser(repo)

	mini := miniredis.RunT(t)
	client := newRelayRedisClient(t, mini)
	user_svc.SetGate(user_svc.NewGate(client, ttl))
	t.Cleanup(func() {
		user_svc.SetGate(nil)
		user_repo.RegisterUser(nil)
	})
	return &relayAccountGate{
		banned: banned, expire: func() { mini.FastForward(ttl + time.Second) }, lookups: lookups,
	}
}

// daemon 读循环里的在线态续期必须节流。在线态 TTL 是 30 秒,而心跳的 pong 每 15 秒
// 就会走一次 OnPeerActivity 续期(见上面那个用例),于是「每收一帧再续一次」是纯冗余
// ——代价却不小:RenewDaemon 是 GET + EXPIRE 两次**串行** Redis 往返,而转发就跑在
// 这条读循环上,这两次往返原样计入每一帧的转发延迟。一次 LLM 流式回答每秒几十上百
// 个 text_delta,逐帧续期能把单条 daemon 连接的吞吐直接压掉三分之二。
//
// 保留读循环这一路(而不是删掉、只靠 pong)是因为:一条只顾发数据、pong 迟迟不来的
// 连接,读超时是 45 秒而 TTL 只有 30 秒,中间那 15 秒它会被当成离线。
func TestRelayDaemonThrottlesOnlineRenewalAcrossFrames(t *testing.T) {
	testutils.Redis(t)
	const frames = 5
	stub := &relayStub{
		daemonRoute:  relay_svc.Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"},
		registered:   make(chan struct{}, 1),
		renewed:      make(chan struct{}, frames),
		daemonFrames: make(chan struct{}, frames),
	}

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{},
		Cfg:    &bootstrap.ServerConfig{},
		Relay:  stub,
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	token := deviceToken(7, 9, device_entity.KindAgentred)
	conn, _, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/daemon"),
		http.Header{"Authorization": {"Bearer " + token}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	go drainRelayConnection(conn)
	receiveWithin(t, stub.registered, relayWait, "daemon was never registered")

	// 连续发帧,不发 ping —— 唯一可能触发续期的就是读循环自己。
	for range frames {
		require.NoError(t, conn.WriteMessage(websocket.BinaryMessage,
			relayEnvelope("channel-id", []byte{0x08, 0x01})))
	}
	for i := range frames {
		receiveWithin(t, stub.daemonFrames, relayWait,
			"daemon frame "+strconv.Itoa(i)+" did not reach the forwarding seam")
	}

	// 登记这一步刚刚把 TTL 写满,这一串帧一次续期都不该再发。
	require.Empty(t, stub.renewed, "读循环对每一帧都续了一次在线态")
}

/*
优雅下线:副本要走的时候,先告诉对端再关。

不这么做的话,对端读到的是 1006 —— 与网线被拔一模一样,于是它按网络抖动退避
重试。而这一次它本该立刻重连、并落到另一个还活着的副本上(LB 已经把这个 Pod
摘出去了)。1001(Going Away)是唯一能把这两件事分开的信号。

同时 handler 必须**返回**:它的 detach 是把这条连接从帧总线上摘掉的唯一一步,
而 mux 的 Shutdown 会等 handler 返回 —— 读循环阻塞在 ReadMessage 上不返回,
整个进程就卡在停止那一步直到被 SIGKILL。
*/
func TestRelayDrainTellsPeersAndReleasesHandlers(t *testing.T) {
	testutils.Redis(t)
	stub := &relayStub{
		daemonRoute:    relay_svc.Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"},
		registered:     make(chan struct{}, 1),
		renewed:        make(chan struct{}, 1),
		daemonFrames:   make(chan struct{}, 1),
		clientFrames:   make(chan struct{}, 1),
		daemonDetached: make(chan struct{}, 1),
		clientDetached: make(chan struct{}, 1),
	}
	server, deps := newRelayServerWithDeps(t, stub)
	token := deviceToken(7, 9, device_entity.KindAgentred)
	conn, _, err := protobufRelayDialer.Dial(
		wsURL(server.URL, "/v1/relay/daemon"), http.Header{"Authorization": {"Bearer " + token}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	receiveWithin(t, stub.registered, relayWait, "daemon did not register")

	require.Positive(t, deps.DrainRelays(), "排空必须数到这条 daemon 连接")

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	_, _, err = conn.ReadMessage()
	require.True(t, websocket.IsCloseError(err, websocket.CloseGoingAway),
		"daemon 必须收到 1001 而不是 1006: %v", err)
	receiveWithin(t, stub.daemonDetached, relayWait,
		"排空之后 handler 没有返回:它的 detach 一直没跑,mux 的 Shutdown 会一直等它")
}
