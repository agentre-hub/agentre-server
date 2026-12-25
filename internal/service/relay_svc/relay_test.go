package relay_svc

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

type fakeForwarder struct{ err error }

func (f fakeForwarder) Check(context.Context, Route) error { return f.err }

func (f fakeForwarder) Forward(context.Context, Route, Peer, string, int, []byte) error { return f.err }

func newRelayForTest(t *testing.T, forwarder Forwarder) (RelaySvc, *miniredis.Miniredis, *mock_device_repo.MockDeviceRepo) {
	t.Helper()
	svc, mini, devices, _ := newRelayWithSaves(t, forwarder)
	return svc, mini, devices
}

func activeDaemon() *device_entity.Device {
	return &device_entity.Device{
		ID: 9, UserID: 7, Kind: device_entity.KindAgentred,
		Fingerprint: "fp-daemon", Status: 1,
	}
}

func activeDesktop() *device_entity.Device {
	return &device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop,
		Fingerprint: "fp-desktop", Status: 1,
	}
}

func TestIsDaemonOnline(t *testing.T) {
	ctx := context.Background()
	svc, mini, _ := newRelayForTest(t, fakeForwarder{})
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"}

	// 未登记 → 离线
	online, err := svc.IsDaemonOnline(ctx, 7, "fp-daemon")
	require.NoError(t, err)
	require.False(t, online)

	// 登记（带 TTL）→ 在线
	require.NoError(t, svc.RegisterDaemon(ctx, route))
	online, err = svc.IsDaemonOnline(ctx, 7, "fp-daemon")
	require.NoError(t, err)
	require.True(t, online)

	// 过期自动消失（R20，无人续期）→ 离线
	mini.FastForward(2 * time.Second)
	online, err = svc.IsDaemonOnline(ctx, 7, "fp-daemon")
	require.NoError(t, err)
	require.False(t, online)
}

func TestRelayDaemonRegistrationExpiresAfterServerStopsRenewing(t *testing.T) {
	svc, mini, devices := newRelayForTest(t, fakeForwarder{})
	devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeDaemon(), nil)
	devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-daemon").Return(activeDaemon(), nil).Times(2)

	route, err := svc.PrepareDaemon(context.Background(), 7, 9, device_entity.KindAgentred)
	require.NoError(t, err)
	require.Equal(t, "server-a", route.InstanceID)
	require.NoError(t, svc.RegisterDaemon(context.Background(), route))

	resolved, err := svc.ConnectClient(context.Background(), 7, "fp-daemon")
	require.NoError(t, err)
	require.Equal(t, route, resolved)

	// 模拟注册此 daemon 的 server 实例崩溃：没有任何续期，TTL 必须清除在线态。
	mini.FastForward(2 * time.Second)
	_, err = svc.ConnectClient(context.Background(), 7, "fp-daemon")
	require.ErrorIs(t, err, ErrDaemonOffline)
}

type recordedFrame struct {
	messageType int
	frame       []byte
}

type recordingFrameWriter struct{ frames chan recordedFrame }

func (w *recordingFrameWriter) WriteMessage(messageType int, frame []byte) error {
	w.frames <- recordedFrame{messageType: messageType, frame: frame}
	return nil
}

type failingFrameWriter struct{ writes chan recordedFrame }

func (w *failingFrameWriter) WriteMessage(messageType int, frame []byte) error {
	w.writes <- recordedFrame{messageType: messageType, frame: frame}
	return errors.New("relay client websocket is closed")
}

func requireRelayStreamDrained(t *testing.T, client *goredis.Client, stream string) {
	t.Helper()
	require.Eventually(t, func() bool {
		length, err := client.XLen(context.Background(), stream).Result()
		return err == nil && length == 0
	}, time.Second, 10*time.Millisecond, "relay frame remained in stream history")
	pending, err := client.XPending(context.Background(), stream, frameBusGroup).Result()
	require.NoError(t, err)
	require.Zero(t, pending.Count, "relay frame remained pending")
}

func requireNoDeliveryAck(t *testing.T, client *goredis.Client, stream string) {
	t.Helper()
	keys, err := client.Keys(context.Background(), stream+":ack:*").Result()
	require.NoError(t, err)
	require.Empty(t, keys, "undelivered relay frame received a delivery acknowledgement")
}

// 中转客户端断开时,daemon 必须收到该通道的「空载荷信封」。共享的 relay websocket
// 还开着,所以整链路的断开事件不会触发 —— 没有这个逐通道信号,daemon 侧就留下一个
// 幽灵对端:MCP 隧道(R11)会把工具请求发给一条永远不会回应的通道,调用方只能干等到
// 自己的 ctx 超时,而不是立刻拿到「发起端不在线」的语义错误。
func TestAttachClientDetachSignalsChannelCloseToDaemon(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	controller := gomock.NewController(t)
	svc := New(config, mock_device_repo.NewMockDeviceRepo(controller), nil, client, forwarder)

	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	daemonWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 4)}
	detachDaemon, err := svc.AttachDaemon(context.Background(), route, daemonWriter)
	require.NoError(t, err)
	t.Cleanup(detachDaemon)

	clientWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 4)}
	channelID, detachClient, err := svc.AttachClient(context.Background(), route, clientWriter)
	require.NoError(t, err)

	detachClient()

	select {
	case received := <-daemonWriter.frames:
		gotChannel, payload, err := relayenvelope.Unwrap(received.frame)
		require.NoError(t, err)
		require.Equal(t, channelID, gotChannel)
		require.Empty(t, payload, "通道关闭以空载荷信封表示")
	case <-time.After(time.Second):
		t.Fatal("daemon was never told the relay client channel closed")
	}
}

func TestDesktopCanRegisterAndBeResolvedWithinAccount(t *testing.T) {
	ctx := context.Background()
	svc, _, devices := newRelayForTest(t, fakeForwarder{})
	desktop := activeDesktop()
	devices.EXPECT().Find(gomock.Any(), desktop.ID).Return(desktop, nil)
	devices.EXPECT().FindByFingerprint(gomock.Any(), desktop.UserID, desktop.Fingerprint).Return(desktop, nil)

	route, err := svc.PrepareDaemon(ctx, desktop.UserID, desktop.ID, device_entity.KindDesktop)
	require.NoError(t, err)
	require.Equal(t, Route{
		AccountID: desktop.UserID, Fingerprint: desktop.Fingerprint,
		InstanceID: "server-a", ConnID: route.ConnID,
	}, route)
	require.NotEmpty(t, route.ConnID, "每条 daemon 连接都要有自己的身份,见 Route.ConnID")
	require.NoError(t, svc.RegisterDaemon(ctx, route))

	resolved, err := svc.ConnectClient(ctx, desktop.UserID, desktop.Fingerprint)
	require.NoError(t, err)
	require.Equal(t, route, resolved)
}

// PrepareDaemon 是 /v1/relay/daemon 唯一的准入判据：只有本账号名下、活跃且可寻址的
// agentred 或 desktop 设备才能把自己登记成中转目标。kind、账号归属和撤销状态必须在
// websocket upgrade 前复核，避免无权设备占住账号+指纹的中继路由。
func TestPrepareDaemonAcceptsOnlyThisAccountsActiveAddressableDevices(t *testing.T) {
	ctx := context.Background()

	t.Run("kind=web 无法登记为可寻址目标", func(t *testing.T) {
		svc, _, _ := newRelayForTest(t, fakeForwarder{})
		// kind 在读库之前就被拒，连 Find 都不该发生（devices mock 没有 EXPECT）。
		_, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindWeb)
		require.ErrorIs(t, err, ErrDaemonForbidden)
	})

	t.Run("deviceID 属于别的账号", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{})
		other := activeDaemon()
		other.UserID = 8 // 调用方 JWT 里的账号是 7
		devices.EXPECT().Find(gomock.Any(), int64(9)).Return(other, nil)
		_, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindAgentred)
		require.ErrorIs(t, err, ErrDaemonForbidden)
	})

	t.Run("撤销一台 desktop 不影响其它设备", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{})
		revoked := activeDesktop()
		revoked.Status = 2
		devices.EXPECT().Find(gomock.Any(), revoked.ID).Return(revoked, nil)
		_, err := svc.PrepareDaemon(ctx, revoked.UserID, revoked.ID, device_entity.KindDesktop)
		require.ErrorIs(t, err, ErrDaemonForbidden)

		devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeDaemon(), nil)
		route, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindAgentred)
		require.NoError(t, err)
		require.Equal(t, Route{
			AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: route.ConnID,
		}, route)
	})
}

func TestUnwrapEnvelopeRejectsNonUTF8ChannelID(t *testing.T) {
	_, _, err := relayenvelope.Unwrap([]byte{0, 1, 0xff})
	require.Error(t, err)
}

func TestRedisForwarderDeliversLocalFramesWithoutWritingAStream(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	attachments := forwarder.(AttachmentForwarder)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}

	detach, err := attachments.Attach(context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)
	require.NoError(t, forwarder.Forward(context.Background(), route, PeerClient, "", 2, []byte("request")))

	select {
	case received := <-writer.frames:
		require.Equal(t, 2, received.messageType)
		require.Equal(t, []byte("request"), received.frame)
	case <-time.After(time.Second):
		t.Fatal("local relay frame was not delivered")
	}
	length, err := client.XLen(context.Background(), streamKey(route)).Result()
	require.NoError(t, err)
	require.Zero(t, length)
}

func TestRedisForwarderRoutesDaemonFramesByChannel(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-b"}
	first := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	second := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}

	firstDetach, err := forwarder.(AttachmentForwarder).Attach(context.Background(), route, PeerClient, "channel-first", first)
	require.NoError(t, err)
	t.Cleanup(firstDetach)
	secondDetach, err := forwarder.(AttachmentForwarder).Attach(context.Background(), route, PeerClient, "channel-second", second)
	require.NoError(t, err)
	t.Cleanup(secondDetach)

	require.NoError(t, forwarder.Forward(context.Background(), route, PeerDaemon, "channel-first", 2, []byte("response")))
	select {
	case received := <-first.frames:
		require.Equal(t, 2, received.messageType)
		require.Equal(t, []byte("response"), received.frame)
	case <-time.After(time.Second):
		t.Fatal("matching client channel did not receive the relay frame")
	}
	select {
	case received := <-second.frames:
		t.Fatalf("non-matching client channel received relay frame: %q", received.frame)
	case <-time.After(100 * time.Millisecond):
	}
}

// 一条投递不出去的帧不得把整条 stream 的消费卡死。
//
// 触发状态（多实例部署里的常态）：实例 B 上同时挂着 daemon D 和一个客户端 C ——
// 两者算出的 streamKey 是同一条（Attach 对 PeerClient 把 local.InstanceID 改写成
// 本实例）。D 掉线后 attachments[stream] 里还剩 C，消费 goroutine 因此**不会**被
// detach 取消；而 Redis 路由键在 OnlineTTL 内仍指向 B，实例 A 照旧把发往 daemon
// 的帧 XAdd 进这条 stream。消费者读到它、deliver 报 "no local daemon relay
// websocket"，于是 pending 置回 true —— 下一轮又只读 PEL("0")、又是同一条队头、
// 又失败，永远轮不到 ">"。发往 C 的帧从此一条也进不来（而发布方那边早在 5s 的
// deliveryWaitTimeout 就已经放弃，重试对它毫无意义）。
func TestRedisForwarderUndeliverableFrameDoesNotStallTheStream(t *testing.T) {
	mini := miniredis.RunT(t)
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	hook := &failFirstFrameAckTxHook{failed: make(chan struct{})}
	clientB.AddHook(hook)
	configA := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configB.InstanceID}

	// B 上先有 daemon,再接一个客户端 —— 两者共用同一条 stream。
	daemonWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	daemonDetach, err := forwarderB.(AttachmentForwarder).Attach(
		context.Background(), route, PeerDaemon, "", daemonWriter)
	require.NoError(t, err)
	clientWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	clientDetach, err := forwarderB.(AttachmentForwarder).Attach(
		context.Background(), route, PeerClient, "channel-live", clientWriter)
	require.NoError(t, err)
	t.Cleanup(clientDetach)

	// daemon 掉线;客户端还在,所以消费 goroutine 继续跑。
	daemonDetach()

	// 实例 A 推一条发往 daemon 的帧:它在 B 上永远投递不出去。
	stalled := make(chan error, 1)
	go func() {
		stalled <- forwarderA.Forward(context.Background(), route, PeerClient, "", 2, []byte("to-dead-daemon"))
	}()
	// 给消费者时间把它读进 PEL。
	time.Sleep(200 * time.Millisecond)

	// 之后发往**客户端**的帧必须照常到达 —— 队头那条投不出去的帧不该挡住它。
	require.NoError(t, forwarderA.Forward(
		context.Background(), route, PeerDaemon, "channel-live", 2, []byte("to-live-client")))
	select {
	case received := <-clientWriter.frames:
		require.Equal(t, []byte("to-live-client"), received.frame)
	case <-time.After(2 * time.Second):
		t.Fatal("一条投递不出去的帧把整条 stream 的消费卡死了")
	}
	// 发布方仍然如实收到失败:投不出去就是投不出去,不能假装成功。
	select {
	case err := <-stalled:
		require.Error(t, err)
	case <-time.After(6 * time.Second):
		t.Fatal("undeliverable forward never returned")
	}
	select {
	case <-hook.failed:
	case <-time.After(time.Second):
		t.Fatal("undeliverable frame deletion and acknowledgement were not transacted")
	}
	requireRelayStreamDrained(t, clientB, streamKey(route))
}

func TestRedisForwarderMalformedFrameIsDeletedAndAcknowledgedWithoutDeliveryAck(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	detach, err := forwarder.(AttachmentForwarder).Attach(
		context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	stream := streamKey(route)
	ack := stream + ":ack:malformed"
	_, err = client.XAdd(context.Background(), &goredis.XAddArgs{
		Stream: stream,
		Values: map[string]any{
			"peer": "invalid", "channel": "", "type": "2", "frame": "frame", "ack": ack,
		},
	}).Result()
	require.NoError(t, err)

	requireRelayStreamDrained(t, client, stream)
	require.ErrorIs(t, client.Get(context.Background(), ack).Err(), goredis.Nil)
}

// Given 一条发给这台 daemon 的帧，只少了 ackto（投递回执的目的地）；When 消费到它；
// Then 它按坏帧处理：删掉并确认组消费，但既不交给 daemon，也不写任何回执——发布方照常
// 等满超时、如实收到转发失败。紧跟着的一条好帧照常送达并回执，证明这条路径本身是通的。
func TestRedisForwarderFrameWithoutAcknowledgementDestinationIsNeverReportedAsDelivered(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 2)}
	detach, err := forwarder.(AttachmentForwarder).Attach(
		context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	stream := streamKey(route)
	add := func(frame, ack string, extra map[string]any) {
		values := map[string]any{
			"peer": string(PeerDaemon), "channel": "channel-1", "type": "2",
			"frame": base64.RawStdEncoding.EncodeToString([]byte(frame)), "ack": ack,
		}
		maps.Copy(values, extra)
		require.NoError(t, client.XAdd(context.Background(), &goredis.XAddArgs{Stream: stream, Values: values}).Err())
	}
	add("no destination", "ack-bad", nil)
	add("good", "ack-good", map[string]any{"ackto": "server-a"})

	select {
	case received := <-writer.frames:
		require.Contains(t, string(received.frame), "good", "坏帧不许交给 daemon")
	case <-time.After(5 * time.Second):
		t.Fatal("坏帧之后的好帧没有送达")
	}
	requireRelayStreamDrained(t, client, stream)
	require.Empty(t, writer.frames)
	// 全部回执键：只有好帧的那一条，推给它的发布方。
	require.Eventually(t, func() bool { return mini.Exists(ackListKey("server-a")) }, time.Second, 10*time.Millisecond)
	keys, err := client.Keys(context.Background(), "*ack*").Result()
	require.NoError(t, err)
	require.Equal(t, []string{ackListKey("server-a")}, keys)
	acks, err := client.LRange(context.Background(), ackListKey("server-a"), 0, -1).Result()
	require.NoError(t, err)
	require.Equal(t, []string{"ack-good"}, acks)
}

// 通道已经关了是正常情况，和它在本机时一样不算转发失败（见下一条）；帧照样删掉、不留投递回执。
func TestRedisForwarderRemoteMissingClientTargetDropsObsoleteResponse(t *testing.T) {
	mini := miniredis.RunT(t)
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	configA := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configA.InstanceID}

	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	detach, err := forwarderB.(AttachmentForwarder).Attach(
		context.Background(), route, PeerClient, "live-channel", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	staleChannel := "stale-remote-channel"
	require.NoError(t, clientB.Set(
		context.Background(), clientChannelKey(route, staleChannel), configB.InstanceID, time.Second,
	).Err())
	// 这条用例钉的是**帧总线**的契约，所以直接调它。svc.ForwardDaemon 现在只把帧排给那条虚拟通道就返回 —— 转发的成败发生在
	// worker 里，不再同步回到读循环（见 fanout.go）。服务层那一侧的契约由
	// framebus_fanout_test.go 覆盖。
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	forwardErr := forwarderA.Forward(ctx, route, PeerDaemon, staleChannel, 2, []byte("late-response"))
	stream := streamKey(Route{
		AccountID: route.AccountID, Fingerprint: route.Fingerprint, InstanceID: configB.InstanceID,
	})
	requireRelayStreamDrained(t, clientB, stream)
	requireNoDeliveryAck(t, clientB, stream)
	require.NoError(t, forwardErr)
	require.Empty(t, writer.frames, "别的通道不该收到它")
}

func TestRedisForwarderLocalMissingClientTargetDropsObsoleteResponseWithoutStream(t *testing.T) {
	for _, stalePresence := range []bool{false, true} {
		name := "presence-absent"
		if stalePresence {
			name = "stale-local-presence"
		}
		t.Run(name, func(t *testing.T) {
			mini := miniredis.RunT(t)
			client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
			t.Cleanup(func() { require.NoError(t, client.Close()) })
			config := Config{InstanceID: "server-a", OnlineTTL: time.Second}
			forwarder := NewRedisForwarder(config, client)
			route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
			channelID := "stale-local-channel"

			if stalePresence {
				require.NoError(t, client.Set(
					context.Background(), clientChannelKey(route, channelID), config.InstanceID, time.Second,
				).Err())
			}
			// 同上：这里钉的是帧总线在「本机根本没有这条通道」时的行为。
			require.NoError(t, forwarder.Forward(
				context.Background(), route, PeerDaemon, channelID, 2, []byte("late-response")))
			length, err := client.XLen(context.Background(), streamKey(route)).Result()
			require.NoError(t, err)
			require.Zero(t, length)
		})
	}
}

// 客户端写入失败必须如实返回转发错误；若跨实例，未完成的 socket 写入不得生成
// delivery ACK。共享 daemon websocket 是否继续由 controller 的连接编排负责。
func TestRelayDaemonClientWriteFailuresReturnForwardingErrorWithoutRemoteDeliveryAck(t *testing.T) {
	for _, remote := range []bool{false, true} {
		name := "local"
		if remote {
			name = "remote"
		}
		t.Run(name, func(t *testing.T) {
			mini := miniredis.RunT(t)
			daemonRedis := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
			clientRedis := daemonRedis
			t.Cleanup(func() { require.NoError(t, daemonRedis.Close()) })

			daemonConfig := Config{InstanceID: "server-a", OnlineTTL: time.Second}
			clientConfig := daemonConfig
			if remote {
				clientConfig.InstanceID = "server-b"
				clientRedis = goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
				t.Cleanup(func() { require.NoError(t, clientRedis.Close()) })
			}
			daemonForwarder := NewRedisForwarder(daemonConfig, daemonRedis)
			clientForwarder := daemonForwarder
			if remote {
				clientForwarder = NewRedisForwarder(clientConfig, clientRedis)
			}
			route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: daemonConfig.InstanceID}
			channelID := "closing-client"
			writer := &failingFrameWriter{writes: make(chan recordedFrame, 1)}
			detach, err := clientForwarder.(AttachmentForwarder).Attach(
				context.Background(), route, PeerClient, channelID, writer)
			require.NoError(t, err)
			t.Cleanup(detach)

			// 同上：写失败要如实回到帧总线的调用方（现在那是 fanout 的 worker）。
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			forwardErr := daemonForwarder.Forward(
				ctx, route, PeerDaemon, channelID, 2, []byte("late-response"))
			received := receiveRecordedFrame(t, writer.writes)
			require.Equal(t, []byte("late-response"), received.frame)
			if remote {
				stream := streamKey(Route{
					AccountID: route.AccountID, Fingerprint: route.Fingerprint,
					InstanceID: clientConfig.InstanceID,
				})
				requireRelayStreamDrained(t, clientRedis, stream)
				requireNoDeliveryAck(t, clientRedis, stream)
			}
			require.Error(t, forwardErr)
		})
	}
}

func receiveRecordedFrame(t *testing.T, frames <-chan recordedFrame) recordedFrame {
	t.Helper()
	select {
	case frame := <-frames:
		return frame
	case <-time.After(time.Second):
		t.Fatal("relay client write was not attempted")
		return recordedFrame{}
	}
}

// 退避阶梯必须单调不减、且永不越过自己声明的上限 —— 它是 Redis 抖动时唯一的
// 限流手段,越限意味着恢复后可能多等一个投递窗口,不单调则说明判据写错了位置。
func TestConsumerRetryDelayIsMonotonicAndCapped(t *testing.T) {
	previous := time.Duration(0)
	for failures := range 12 {
		delay := consumerRetryDelay(failures)
		require.LessOrEqual(t, delay, time.Second,
			"failures=%d 的退避 %s 越过了 1s 上限", failures, delay)
		require.GreaterOrEqual(t, delay, previous,
			"failures=%d 的退避 %s 比上一级 %s 还短", failures, delay, previous)
		previous = delay
	}
}

// 续期命令可能已脱离被取消的 goroutine context，在另一条 Redis 连接上晚于
// detach 的 DEL 到达。清理一旦删掉 presence，任何晚到续期都只能续已有键，不能
// 把已断开的客户端重新登记一个完整 TTL。
func TestRedisForwarderLateClientPresenceRenewalCannotRecreateDetachedPresence(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-a", OnlineTTL: 2 * time.Second}
	forwarder := NewRedisForwarder(config, client).(*redisForwarder)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	channelID := "channel-racing-detach"
	presence := clientChannelKey(route, channelID)
	hook := newBlockingPresenceRenewalHook(presence)
	client.AddHook(hook)

	require.NoError(t, forwarder.registerClient(context.Background(), route, &attachedPeer{channelID: channelID}))
	hook.arm()
	t.Cleanup(func() {
		forwarder.unregisterClient(route, channelID)
		hook.releaseRenewal()
	})

	select {
	case <-hook.started:
	case <-time.After(3 * time.Second):
		t.Fatal("client presence renewal was not attempted")
	}
	forwarder.unregisterClient(route, channelID)
	require.ErrorIs(t, client.Get(context.Background(), presence).Err(), goredis.Nil)

	hook.releaseRenewal()
	select {
	case <-hook.finished:
	case <-time.After(time.Second):
		t.Fatal("late client presence renewal did not finish")
	}
	require.ErrorIs(t, client.Get(context.Background(), presence).Err(), goredis.Nil)
}

type blockingPresenceRenewalHook struct {
	key      string
	started  chan struct{}
	release  chan struct{}
	finished chan struct{}

	mu          sync.Mutex
	armed       bool
	blocked     bool
	releaseOnce sync.Once
}

func newBlockingPresenceRenewalHook(key string) *blockingPresenceRenewalHook {
	return &blockingPresenceRenewalHook{
		key: key, started: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{}),
	}
}

func (h *blockingPresenceRenewalHook) arm() {
	h.mu.Lock()
	h.armed = true
	h.mu.Unlock()
}

func (h *blockingPresenceRenewalHook) releaseRenewal() {
	h.releaseOnce.Do(func() { close(h.release) })
}

func (h *blockingPresenceRenewalHook) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (h *blockingPresenceRenewalHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return next
}

// 续期与登记副本、复查 daemon 连接同在一条 pipeline 里。
func (h *blockingPresenceRenewalHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		if !slices.ContainsFunc(cmds, h.shouldBlock) {
			return next(ctx, cmds)
		}
		close(h.started)
		<-h.release
		err := next(context.WithoutCancel(ctx), cmds)
		close(h.finished)
		return err
	}
}

func (h *blockingPresenceRenewalHook) shouldBlock(cmd goredis.Cmder) bool {
	args := cmd.Args()
	if len(args) < 2 || (cmd.Name() != "set" && cmd.Name() != "expire") || args[1] != h.key {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.armed || h.blocked {
		return false
	}
	h.blocked = true
	return true
}

func TestRedisForwarderClientDetachRemovesExpiringPresence(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	config := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	forwarder := NewRedisForwarder(config, client)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-b"}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}

	channelID := "channel-a"
	detach, err := forwarder.(AttachmentForwarder).Attach(context.Background(), route, PeerClient, channelID, writer)
	require.NoError(t, err)
	presence := clientChannelKey(route, channelID)
	ttl, err := client.TTL(context.Background(), presence).Result()
	require.NoError(t, err)
	require.Positive(t, ttl)

	detach()
	require.ErrorIs(t, client.Get(context.Background(), presence).Err(), goredis.Nil)
}

type blockingFrameWriter struct {
	started chan struct{}
	release chan struct{}
}

func (w *blockingFrameWriter) WriteMessage(int, []byte) error {
	w.started <- struct{}{}
	<-w.release
	return nil
}

type failFirstFrameAckTxHook struct {
	once               sync.Once
	failed             chan struct{}
	requireDeliveryAck bool
}

func (h *failFirstFrameAckTxHook) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (h *failFirstFrameAckTxHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return next
}

func (h *failFirstFrameAckTxHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		var hasDelete, hasGroupAck, hasDeliveryAck bool
		for _, cmd := range cmds {
			switch cmd.Name() {
			case "xdel":
				hasDelete = true
			case "xack":
				hasGroupAck = true
			// 投递回执就是推进发布方那条回执队列。这个钩子关心的是「回执事务」本身。
			case "rpush":
				hasDeliveryAck = true
			}
		}
		if hasDelete && hasGroupAck && (!h.requireDeliveryAck || hasDeliveryAck) {
			failed := false
			h.once.Do(func() {
				failed = true
				close(h.failed)
			})
			if failed {
				return errors.New("transient frame acknowledgement failure")
			}
		}
		return next(ctx, cmds)
	}
}

func TestRedisForwarderWaitsForRemoteDeliveryAcknowledgement(t *testing.T) {
	mini := miniredis.RunT(t)
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	configA := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configB.InstanceID}
	writer := &blockingFrameWriter{started: make(chan struct{}, 1), release: make(chan struct{})}
	detach, err := forwarderB.(AttachmentForwarder).Attach(context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	forwarded := make(chan error, 1)
	go func() {
		forwarded <- forwarderA.Forward(context.Background(), route, PeerClient, "", 2, []byte("request"))
	}()
	select {
	case <-writer.started:
	case <-time.After(time.Second):
		t.Fatal("remote relay frame was not delivered")
	}
	select {
	case err := <-forwarded:
		t.Fatalf("forward returned before delivery was acknowledged: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(writer.release)
	select {
	case err := <-forwarded:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("forward did not return after delivery acknowledgement")
	}
	requireRelayStreamDrained(t, clientB, streamKey(route))
}

func TestRedisForwarderRecoversPendingFrameWhenAcknowledgementTransactionFails(t *testing.T) {
	mini := miniredis.RunT(t)
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	hook := &failFirstFrameAckTxHook{
		failed: make(chan struct{}), requireDeliveryAck: true,
	}
	clientB.AddHook(hook)
	configA := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configB.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 2)}
	detach, err := forwarderB.(AttachmentForwarder).Attach(
		context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	forwarded := make(chan error, 1)
	go func() {
		forwarded <- forwarderA.Forward(
			context.Background(), route, PeerClient, "", 2, []byte("request"))
	}()

	for delivery := 1; delivery <= 2; delivery++ {
		select {
		case received := <-writer.frames:
			require.Equal(t, []byte("request"), received.frame)
		case <-time.After(time.Second):
			t.Fatalf("pending relay frame was not delivered for attempt %d", delivery)
		}
	}
	select {
	case <-hook.failed:
	case <-time.After(time.Second):
		t.Fatal("frame acknowledgement transaction was not attempted")
	}
	select {
	case err := <-forwarded:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("forward did not recover after the transient acknowledgement failure")
	}
	requireRelayStreamDrained(t, clientB, streamKey(route))
}

// 消费循环的生命周期是「本实例还有 websocket 附着在这条 stream 上」，由 detach
// 结束——不是「Redis 一次都没抖过」。一次瞬时 Redis 故障（主从切换 / LOADING /
// 读超时）让消费 goroutine 退出，而 f.consumers[stream] 里那条 cancel 还在，
// startConsumerLocked 因此再也不会重启它：daemon 的 websocket 还连着、Check 仍然
// 通过、客户端照常接入，但跨实例来的帧从此没有任何人消费，每一帧都只能等到 5s
// 投递超时。恢复后必须自愈。
func TestRedisForwarderConsumerRecoversFromTransientRedisFailure(t *testing.T) {
	mini := miniredis.RunT(t)
	clientA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	clientB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, clientA.Close()) })
	t.Cleanup(func() { require.NoError(t, clientB.Close()) })
	configA := Config{InstanceID: "server-a", OnlineTTL: time.Second}
	configB := Config{InstanceID: "server-b", OnlineTTL: time.Second}
	forwarderA := NewRedisForwarder(configA, clientA)
	forwarderB := NewRedisForwarder(configB, clientB)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: configB.InstanceID}
	writer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}

	detach, err := forwarderB.(AttachmentForwarder).Attach(context.Background(), route, PeerDaemon, "", writer)
	require.NoError(t, err)
	t.Cleanup(detach)

	// daemon 的 websocket 全程没动过，只有 Redis 抖了一下。
	mini.SetError("LOADING Redis is loading the dataset in memory")
	time.Sleep(300 * time.Millisecond)
	mini.SetError("")

	require.NoError(t, forwarderA.Forward(context.Background(), route, PeerClient, "", 2, []byte("after-outage")))
	select {
	case received := <-writer.frames:
		require.Equal(t, []byte("after-outage"), received.frame)
	case <-time.After(2 * time.Second):
		t.Fatal("the frame-bus consumer never came back after the Redis outage")
	}
}

// Default() 是包级单例存取口：调用方（比如只装配了部分服务的测试或 handler）
// 在忘记 SetDefault() 时不该拿到 nil 接口去 panic，而应得到一个明确报错的
// 安全实现——这也是 device_svc.ListUserDevices 对在线态 fail-open 的前提。
func TestDefaultIsNeverNilWithoutRegistration(t *testing.T) {
	old := defaultSvc
	defaultSvc = nil
	t.Cleanup(func() { defaultSvc = old })

	svc := Default()
	require.NotNil(t, svc)

	online, err := svc.IsDaemonOnline(context.Background(), 7, "fp-daemon")
	require.ErrorIs(t, err, ErrRelayUnconfigured)
	require.False(t, online)
}

func TestRelayClientFailuresAreDistinguishable(t *testing.T) {
	ctx := context.Background()

	t.Run("target belongs to another account", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{})
		// FindByFingerprint 按账号限定查询；另一个账号里的同指纹对账号 7 不可见。
		devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-other-account").Return(nil, nil)

		_, err := svc.ConnectClient(ctx, 7, "fp-other-account")
		require.ErrorIs(t, err, ErrDaemonNotFound)
	})

	t.Run("revoked desktop is not addressable", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{})
		revoked := activeDesktop()
		revoked.Status = 2
		devices.EXPECT().FindByFingerprint(gomock.Any(), revoked.UserID, revoked.Fingerprint).Return(revoked, nil)

		_, err := svc.ConnectClient(ctx, revoked.UserID, revoked.Fingerprint)
		require.ErrorIs(t, err, ErrDaemonNotFound)
	})

	t.Run("registered daemon is offline", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{})
		devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-daemon").Return(activeDaemon(), nil)

		_, err := svc.ConnectClient(ctx, 7, "fp-daemon")
		require.ErrorIs(t, err, ErrDaemonOffline)
	})

	t.Run("online daemon cannot be forwarded to", func(t *testing.T) {
		svc, _, devices := newRelayForTest(t, fakeForwarder{err: errors.New("frame bus unavailable")})
		devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeDaemon(), nil)
		devices.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-daemon").Return(activeDaemon(), nil)
		route, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindAgentred)
		require.NoError(t, err)
		require.NoError(t, svc.RegisterDaemon(ctx, route))

		_, err = svc.ConnectClient(ctx, 7, "fp-daemon")
		require.ErrorIs(t, err, ErrForwardFailed)
	})
}

// ── 上线要出声 ─────────────────────────────────────────────────────────────

// presenceSignals 记下广播出去的每一帧。SetDefault 换掉包级入口，所以这里看得见
// relay 到底往账号级通道上发了什么。
type presenceSignals struct {
	mu     sync.Mutex
	frames []accountchan_svc.Frame
}

func (s *presenceSignals) Broadcast(_ context.Context, _ int64, frame accountchan_svc.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames = append(s.frames, frame)
	return nil
}

func (s *presenceSignals) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, accountchan_svc.ErrChannelUnconfigured
}

func (s *presenceSignals) recorded() []accountchan_svc.Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]accountchan_svc.Frame(nil), s.frames...)
}

func recordPresenceSignals(t *testing.T) *presenceSignals {
	t.Helper()
	signals := &presenceSignals{}
	accountchan_svc.SetDefault(signals)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	return signals
}

// Given 一台 daemon 连上来;When 它登记在线;Then 这个账号收到一条 device_presence
// —— 否则控制台的设备列表与侧栏在线数要等兜底轮询才看得到它上线。
func TestRegisterDaemon_SignalsThatPresenceChanged(t *testing.T) {
	svc, _, _ := newRelayForTest(t, fakeForwarder{})
	signals := recordPresenceSignals(t)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"}

	require.NoError(t, svc.RegisterDaemon(context.Background(), route))

	require.Equal(t, []accountchan_svc.Frame{
		{Type: accountchan_svc.FrameTypeDevicePresence},
	}, signals.recorded())
}

// attachableForwarder 只补上挂接，让 AttachDaemon 走得通。
type attachableForwarder struct{ fakeForwarder }

func (attachableForwarder) Attach(context.Context, Route, Peer, string, FrameWriter) (func(), error) {
	return func() {}, nil
}

func (attachableForwarder) AnnounceDaemonGone(context.Context, Route) error { return nil }

// Given 一台在线的 daemon;When 它断开、在线登记到期;Then 账号再收到一条 device_presence
// —— 信号通道正常时页面不做兜底轮询，不说这一声，开着的页面会一直当它在线。
func TestDaemonDisconnect_SignalsOnceItsPresenceExpires(t *testing.T) {
	svc, redis, _ := newRelayForTest(t, attachableForwarder{})
	svc.(*relaySvc).config.OnlineTTL = 50 * time.Millisecond
	signals := recordPresenceSignals(t)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "conn-1"}
	detach, err := svc.AttachDaemon(context.Background(), route, nil)
	require.NoError(t, err)
	require.NoError(t, svc.RegisterDaemon(context.Background(), route))

	detach()
	redis.FastForward(time.Second)

	require.Eventually(t, func() bool { return len(signals.recorded()) == 2 }, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, accountchan_svc.FrameTypeDevicePresence, signals.recorded()[1].Type)
}

// Given 一台 daemon 断开;When 登记到期之前它已经重连;Then 不说离线 —— 在线态没有变过。
func TestDaemonDisconnect_StaysQuietWhenItReconnectsInTime(t *testing.T) {
	svc, _, _ := newRelayForTest(t, attachableForwarder{})
	svc.(*relaySvc).config.OnlineTTL = 20 * time.Millisecond
	signals := recordPresenceSignals(t)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "conn-1"}
	detach, err := svc.AttachDaemon(context.Background(), route, nil)
	require.NoError(t, err)
	require.NoError(t, svc.RegisterDaemon(context.Background(), route))

	detach()
	relinked := route
	relinked.ConnID = "conn-2"
	require.NoError(t, svc.RegisterDaemon(context.Background(), relinked))

	require.Never(t, func() bool { return len(signals.recorded()) > 2 }, 200*time.Millisecond, 10*time.Millisecond)
}

// Given 一台已经在线的 daemon;When 心跳续期;Then 一声不出。续期不是状态变化,
// 每 15 秒喊一次会让这个账号所有在线连接跟着白拉一页设备列表。
// Given 一台 daemon 在线;When 它断开重连(handler 把 PrepareDaemon + RegisterDaemon
// 重跑一遍);Then 在线态答得出「换了一条链路」—— DaemonConnID 的值必须变。
//
// 只答「在不在线」答不出这件事:容器重启比 OnlineTTL(30 秒)快得多,在线态键从头到尾
// 没断过。而 daemon 侧的虚拟通道连同鉴权状态都活在那条链路上,换代之后旧通道在它那侧
// 已经不存在 —— 拿着旧值的常驻镜像正是靠这个差别发现自己手里那条通道作废了,
// 见 mirror_svc.follower.keepalive。
func TestDaemonConnID_ChangesWhenTheDaemonRelinks(t *testing.T) {
	svc, _, devices := newRelayForTest(t, fakeForwarder{})
	devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeDaemon(), nil).Times(2)
	ctx := context.Background()

	first, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindAgentred)
	require.NoError(t, err)
	require.NoError(t, svc.RegisterDaemon(ctx, first))
	before, err := svc.DaemonConnID(ctx, 7, "fp-daemon")
	require.NoError(t, err)
	require.NotEmpty(t, before, "在线的机器必须报得出自己那条链路")

	second, err := svc.PrepareDaemon(ctx, 7, 9, device_entity.KindAgentred)
	require.NoError(t, err)
	require.NoError(t, svc.RegisterDaemon(ctx, second))
	after, err := svc.DaemonConnID(ctx, 7, "fp-daemon")

	require.NoError(t, err)
	require.NotEqual(t, before, after, "换了一条链路,在线态必须答得出来")
	online, err := svc.IsDaemonOnline(ctx, 7, "fp-daemon")
	require.NoError(t, err)
	require.True(t, online, "换链路期间在线态一秒都没断 —— 这正是只看在线态发现不了换代的原因")
}

// Given 机器不在线;When 问它那条链路;Then ErrDaemonOffline —— 调用方要把「联系不上」
// 与「在线但换了链路」分开处理。
func TestDaemonConnID_OfflineMachineIsNotARelink(t *testing.T) {
	svc, _, _ := newRelayForTest(t, fakeForwarder{})

	_, err := svc.DaemonConnID(context.Background(), 7, "fp-daemon")

	require.ErrorIs(t, err, ErrDaemonOffline)
}

// Given 在线态键里存着一个只有实例、没有连接段的值（写坏了，当前写入方只会写两段）；
// When 问那条链路；Then 报错，而不是交出空串。空串不该被当成一个连接身份：调用方会
// 在启动时把它记下来，之后每次比对都相等，一条已经作废的通道就此永远看不出换代。
func TestDaemonConnID_GivenAMalformedPresenceValue_ThenItIsNoConnection(t *testing.T) {
	svc, mini, _ := newRelayForTest(t, fakeForwarder{})
	require.NoError(t, mini.Set(routeKey(7, "fp-daemon"), "server-a"))

	_, err := svc.DaemonConnID(context.Background(), 7, "fp-daemon")

	require.Error(t, err)
	require.NotErrorIs(t, err, ErrDaemonOffline, "在线态还在：这不是「机器不在线」")
}

func TestRenewDaemon_SaysNothing(t *testing.T) {
	svc, _, _ := newRelayForTest(t, fakeForwarder{})
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a"}
	require.NoError(t, svc.RegisterDaemon(context.Background(), route))
	signals := recordPresenceSignals(t)

	require.NoError(t, svc.RenewDaemon(context.Background(), route))

	require.Empty(t, signals.recorded())
}

// 执行端的中继连接连上 / 断开时刷新设备的 last_seen_at：服务层只把「现在」交给仓储，
// 单调护栏在仓储那条 UPDATE 里，多副本各写各的也不会把时间写回去。
func TestTouchDaemonSeen_WritesNowForThatDevice(t *testing.T) {
	svc, _, devices := newRelayForTest(t, fakeForwarder{})
	before := time.Now().UnixMilli()
	devices.EXPECT().TouchLastSeen(gomock.Any(), int64(9), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, nowMs int64) error {
			require.GreaterOrEqual(t, nowMs, before)
			require.LessOrEqual(t, nowMs, time.Now().UnixMilli())
			return nil
		})

	require.NoError(t, svc.TouchDaemonSeen(context.Background(), 9))
}

func TestTouchDaemonSeen_ReturnsRepositoryError(t *testing.T) {
	svc, _, devices := newRelayForTest(t, fakeForwarder{})
	boom := errors.New("boom")
	devices.EXPECT().TouchLastSeen(gomock.Any(), int64(9), gomock.Any()).Return(boom)

	require.ErrorIs(t, svc.TouchDaemonSeen(context.Background(), 9), boom)
}
