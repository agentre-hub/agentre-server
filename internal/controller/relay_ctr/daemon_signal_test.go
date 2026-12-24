package relay_ctr_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// 账号信号走 daemon 那条连接（决策 13）：agentred 不单开信号连接，保留通道
// relay_svc.SignalChannelID 由服务端在它的 /v1/relay/daemon 连接上主动推送——与
// Client() 那一路对称。
//
// 这是补上的回归（T9 note）：Daemon() 从前只订阅设备归属，从不订阅账号信号，一台
// 在线 agentred 因此只能靠下一次中继重连才刷新引擎快照。
func TestRelayDaemon_GivenAnAccountBroadcast_ThenItArrivesOnTheReservedChannel(t *testing.T) {
	harness := newSignalHarness(t)
	alpha := harness.machine(t, 9, "fp-alpha", device_entity.KindAgentred)

	for _, frame := range []accountchan_svc.Frame{
		{Type: accountchan_svc.FrameTypeSyncVersion, Version: 42},
		{Type: accountchan_svc.FrameTypeMirrorChanged},
		{Type: accountchan_svc.FrameTypeDevicePresence},
	} {
		require.NoError(t, harness.accountChan.Broadcast(context.Background(), 7, frame))
		channelID, payload := readDaemonEnvelope(t, alpha, "账号信号没有从 daemon 连接的保留通道抵达")
		require.Equal(t, relay_svc.SignalChannelID, channelID)
		method, version := decodeAccountNotification(t, payload)
		require.Equal(t, accountNotificationMethod(frame.Type), method)
		require.Equal(t, frame.Version, version)
	}
}

// 订阅建不起来时按通道级降级作答，不牵连 daemon 那条连接的 RPC 转发——与
// Client() 的 TestRelayClient_GivenTheSignalSubscriptionFails_ThenOnlyTheSignalChannelDegrades
// 对称（Hard invariant 5：变的只有它跑在哪条 socket 上）。
func TestRelayDaemon_GivenTheSignalSubscriptionFails_ThenRPCForwardingStillWorks(t *testing.T) {
	svc := newDaemonForwardingRelayStub()
	server := newRelayServerWithAccountChan(t, svc, unavailableAccountChan{})
	alpha := dialRelayDaemon(t, server, deviceToken(7, 9, device_entity.KindAgentred))

	channelID, payload := readDaemonEnvelope(t, alpha, "订阅失败没有在 daemon 连接的保留通道上如实作答")
	require.Equal(t, relay_svc.SignalChannelID, channelID)
	require.Equal(t, relay_svc.ChannelCodeSignalUnavailable, requireChannelError(t, payload))
	closedChannel, closedFrame := readDaemonEnvelope(t, alpha, "订阅失败之后 daemon 连接上的保留通道没有随即关闭")
	require.Equal(t, relay_svc.SignalChannelID, closedChannel)
	require.Empty(t, closedFrame)

	// 那两帧在 AttachDaemon 之前就发出，读到它们不代表这台 daemon 已经挂上；抢在挂接
	// 之前发出的请求永远到不了它这一侧。
	receiveWithin(t, svc.registered, relayWait, "信号订阅失败之后 daemon 没有登记在线")

	// 连接照常服务 RPC：普通通道开得起来、帧转发得出去。
	client, response, err := protobufRelayDialer.Dial(wsURL(server.URL, "/v1/relay/client"),
		http.Header{"Authorization": {"Bearer " + deviceToken(7, 4, device_entity.KindDesktop)}})
	if response != nil {
		t.Cleanup(func() { require.NoError(t, response.Body.Close()) })
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	link := newClientLink(client)
	link.open(t, "c-alpha", "machine:fp-alpha")
	request := []byte{0x08, 0x01, 0x12, 0x01, 0x7f}
	link.send(t, "c-alpha", request)
	frameChannel, frame := readDaemonEnvelope(t, alpha, "信号订阅失败连坐了 daemon 连接的 RPC 转发")
	require.Equal(t, request, frame)
	require.NotEqual(t, relay_svc.SignalChannelID, frameChannel)
}

// daemonForwardingRelayStub 只实现这个控制器用例需要的帧转发边界。账号信号失败
// 与 Redis 在线态、跨副本帧总线无关，因此这里不启动 miniredis；真实 websocket
// 仍由 httptest server 驱动，mock 只替代 RelaySvc。
type daemonForwardingRelayStub struct {
	*relayStub

	mu           sync.Mutex
	daemonWriter relay_svc.FrameWriter
}

func newDaemonForwardingRelayStub() *daemonForwardingRelayStub {
	return &daemonForwardingRelayStub{relayStub: newForwardingRelayStub()}
}

func (s *daemonForwardingRelayStub) AttachDaemon(
	_ context.Context, _ relay_svc.Route, writer relay_svc.FrameWriter,
) (func(), error) {
	s.mu.Lock()
	s.daemonWriter = writer
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.daemonWriter = nil
		s.mu.Unlock()
	}, nil
}

func (s *daemonForwardingRelayStub) ForwardClient(
	_ context.Context, _ relay_svc.Route, channelID string, messageType int, frame []byte,
) error {
	s.mu.Lock()
	writer := s.daemonWriter
	s.mu.Unlock()
	if writer == nil {
		return errors.New("daemon is not attached")
	}
	envelope, err := relayenvelope.Wrap(channelID, frame)
	if err != nil {
		return err
	}
	return writer.WriteMessage(messageType, envelope)
}

var _ relay_svc.RelaySvc = (*daemonForwardingRelayStub)(nil)

// 供应商租约吊销（规格 2026-11-25「凭据 › agentred：按需租用」）只落在**被点名的那台**
// daemon 连接上，编码成 wire 的 Notification.account_lease_revoked{provider_keys}：别的
// 机器收不到它（下一条同步信号先到），浏览器 / 桌面端的客户端连接也收不到。Devices 为空
// 是「账号下每一台」。
func TestRelayDaemon_GivenLeaseRevoked_ThenOnlyTheTargetedDaemonConnectionsReceiveIt(t *testing.T) {
	harness := newSignalHarness(t)
	alpha := harness.machine(t, 9, "fp-alpha", device_entity.KindAgentred)
	beta := harness.machine(t, 10, "fp-beta", device_entity.KindAgentred)
	link := harness.client(t)
	ctx := context.Background()

	require.NoError(t, harness.accountChan.Broadcast(ctx, 7, accountchan_svc.Frame{
		Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: []string{"fp-alpha"}, ProviderKeys: []string{"openai"}}))
	_, payload := readDaemonEnvelope(t, alpha, "被点名的 agentred 没收到吊销")
	require.Equal(t, []string{"openai"}, decodeLeaseRevoked(t, payload))

	// 栅栏：一条同步信号随后发出，没被点名的连接收到的第一帧必须是它。
	require.NoError(t, harness.accountChan.Broadcast(ctx, 7,
		accountchan_svc.Frame{Type: accountchan_svc.FrameTypeSyncVersion, Version: 43}))
	_, payload = readDaemonEnvelope(t, beta, "没被点名的 agentred 收不到随后的同步信号")
	method, version := decodeAccountNotification(t, payload)
	require.Equal(t, "account.sync_version", method, "吊销漏到了没被点名的 daemon 连接上")
	require.Equal(t, int64(43), version)
	method, _ = decodeAccountNotification(t, link.next(t, relay_svc.SignalChannelID, "客户端连接收不到同步信号"))
	require.Equal(t, "account.sync_version", method, "吊销漏到了客户端连接上")
	_, payload = readDaemonEnvelope(t, alpha, "被点名的 agentred 收不到随后的同步信号")
	method, _ = decodeAccountNotification(t, payload)
	require.Equal(t, "account.sync_version", method)

	// 不点名设备 = 账号下每一台 daemon 都作废；provider_keys 为空 = 那台的全部租约。
	require.NoError(t, harness.accountChan.Broadcast(ctx, 7,
		accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked}))
	for _, conn := range []*websocket.Conn{alpha, beta} {
		_, payload = readDaemonEnvelope(t, conn, "账号级吊销没有落到每一台 daemon 上")
		require.Empty(t, decodeLeaseRevoked(t, payload))
	}
}

// decodeLeaseRevoked 把保留通道上的一帧解成租约吊销通知，交回它点名的供应商。
func decodeLeaseRevoked(t *testing.T, payload []byte) []string {
	t.Helper()
	var envelope agentrewire.WireFrame
	require.NoError(t, proto.Unmarshal(payload, &envelope))
	revoked := envelope.GetNotification().GetAccountLeaseRevoked()
	require.NotNil(t, revoked, "吊销必须编码成 wire 的 account_lease_revoked 通知")
	return revoked.GetProviderKeys()
}
