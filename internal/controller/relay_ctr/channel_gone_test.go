package relay_ctr_test

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// goneNoticeWait 是「当场关闭」的上限。它必须短于客户端所在副本续期复查的间隔（5 秒），
// 否则漏发的通知会被那份兜底盖过去，见 relay_svc 的 framebus_gone.go。
const goneNoticeWait = 3 * time.Second

// requireOfflineClose 断言这条通道当场收到「目标离线 + 关闭」，而且只收到这一份。
func requireOfflineClose(t *testing.T, link *clientLink, channelID string) {
	t.Helper()
	require.Equal(t, relay_svc.ChannelCodeTargetOffline, requireChannelError(t,
		receiveWithin(t, link.channel(channelID), goneNoticeWait, "机器断开之后，附着在它上面的通道没有收到任何通知")))
	require.Empty(t, link.next(t, channelID, "离线错误之后必须跟一帧空载荷把通道关掉"))
	link.requireQuiet(t, channelID, "一条通道只该被关一次")
}

// 机器的 daemon 连接一断，附着在它上面的客户端通道当场收到离线错误并关闭：客户端
// 什么都不用做就知道该重开。同连接接着别的机器的通道、账号信号那条保留通道都不受影响。
func TestRelayClient_GivenTheMachineDrops_ThenItsChannelsCloseAtOnceWithTheOfflineCode(t *testing.T) {
	harness := newChannelHarness(t)
	alpha := harness.machine(t, 9, "fp-alpha", device_entity.KindAgentred)
	beta := harness.machine(t, 10, "fp-beta", device_entity.KindDesktop)
	link := harness.client(t)
	for _, id := range []string{"a1", "a2"} {
		link.open(t, id, "machine:fp-alpha")
		link.send(t, id, []byte{0x08, 0x01})
		readDaemonEnvelopeSkippingSignal(t, alpha, "通道没有接上第一台机器")
	}
	link.open(t, "b1", "machine:fp-beta")
	link.send(t, "b1", []byte{0x08, 0x02})
	betaChannel, _ := readDaemonEnvelopeSkippingSignal(t, beta, "通道没有接上第二台机器")

	// 底层 TCP 直接断掉，没有 websocket 关闭握手：进程被 SIGKILL 就是这个样子。
	require.NoError(t, alpha.Close())

	requireOfflineClose(t, link, "a1")
	requireOfflineClose(t, link, "a2")
	link.requireQuiet(t, relay_svc.SignalChannelID, "机器断开不该动账号信号那条保留通道")

	require.NoError(t, beta.WriteMessage(websocket.BinaryMessage, relayEnvelope(betaChannel, []byte{0x08, 0x03})))
	require.Equal(t, []byte{0x08, 0x03}, link.next(t, "b1", "另一台机器的通道被连坐了"))
}

// relayReplicas 是共用一个 Redis 与一份设备表的两个副本。
func relayReplicas(t *testing.T) (a, b *channelHarness) {
	t.Helper()
	testutils.Redis(t)
	mini := miniredis.RunT(t)
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	devices.EXPECT().TouchLastSeen(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes() // 中继连上 / 断开会刷新最后在线
	replica := func(instanceID string) *channelHarness {
		config := relay_svc.Config{InstanceID: instanceID, OnlineTTL: time.Minute}
		client := newRelayRedisClient(t, mini)
		svc := newDaemonRegistrations(
			relay_svc.New(config, devices, nil, client, relay_svc.NewRedisForwarder(config, client)))
		return &channelHarness{server: newRelayServer(t, svc), devices: devices, registered: svc}
	}
	return replica("server-a"), replica("server-b")
}

// 连接怎么断的、客户端落在哪个副本，都不影响通道当场关闭。
func TestRelayClient_GivenAnyWayTheMachineLeaves_ThenChannelsOnEveryReplicaClose(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(t *testing.T, conn *websocket.Conn)
	}{
		{name: "正常关闭", leave: func(t *testing.T, conn *websocket.Conn) {
			require.NoError(t, conn.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
		}},
		{name: "直接断掉", leave: func(t *testing.T, conn *websocket.Conn) {
			require.NoError(t, conn.Close())
		}},
		{name: "handler 因协议违例自己退出", leave: func(t *testing.T, conn *websocket.Conn) {
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("not an envelope")))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := relayReplicas(t)
			machine := a.machine(t, 9, "fp-alpha", device_entity.KindAgentred)
			links := []*clientLink{a.client(t), b.client(t)}
			for _, link := range links {
				link.open(t, "c1", "machine:fp-alpha")
				link.send(t, "c1", []byte{0x08, 0x01})
				readDaemonEnvelopeSkippingSignal(t, machine, "通道没有接上机器")
			}

			tc.leave(t, machine)

			for _, link := range links {
				requireOfflineClose(t, link, "c1")
			}
		})
	}
}

// 机器重连快过旧连接的收尾：旧通道在新连接登记时就关掉，同一个号随即能重新声明目标、
// 开到新连接上，而旧连接迟到的收尾碰不到它。
func TestRelayClient_GivenTheMachineRelinksFirst_ThenOldChannelsCloseAndNewOnesSurvive(t *testing.T) {
	a, b := relayReplicas(t)
	old := a.machine(t, 9, "fp-alpha", device_entity.KindAgentred)
	links := []*clientLink{a.client(t), b.client(t)}
	for _, link := range links {
		link.open(t, "c1", "machine:fp-alpha")
		link.send(t, "c1", []byte{0x08, 0x01})
		readDaemonEnvelopeSkippingSignal(t, old, "通道没有接上旧连接")
	}

	current := b.machine(t, 9, "fp-alpha", device_entity.KindAgentred)
	for _, link := range links {
		requireOfflineClose(t, link, "c1")
		link.open(t, "c1", "machine:fp-alpha")
		link.send(t, "c1", []byte{0x08, 0x02})
		readDaemonEnvelopeSkippingSignal(t, current, "关掉之后同一个号没有重新开到新连接上")
	}

	require.NoError(t, old.Close())

	for _, link := range links {
		link.requireQuiet(t, "c1", "旧连接迟到的收尾关掉了新连接上的通道")
		link.send(t, "c1", []byte{0x08, 0x03})
		_, frame := readDaemonEnvelopeSkippingSignal(t, current, "新连接上的通道不通了")
		require.Equal(t, []byte{0x08, 0x03}, frame)
	}
}
