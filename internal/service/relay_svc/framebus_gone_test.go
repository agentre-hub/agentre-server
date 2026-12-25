package relay_svc

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// goneWriter 记下自己被通知了几次「daemon 连接没了」。
type goneWriter struct {
	discardingFrameWriter
	gone chan struct{}
}

func newGoneWriter() *goneWriter { return &goneWriter{gone: make(chan struct{}, 8)} }

func (w *goneWriter) DaemonGone() { w.gone <- struct{}{} }

// goneNoticeWait 是「当场得知」的上限。它必须短于续期复查的间隔（这些用例的 TTL 下是
// 5 秒），否则漏发的通知会被兜底盖过去。
const goneNoticeWait = 3 * time.Second

func (w *goneWriter) requireGone(t *testing.T, failure string) {
	t.Helper()
	select {
	case <-w.gone:
	case <-time.After(goneNoticeWait):
		t.Fatal(failure)
	}
}

func (w *goneWriter) requireAlive(t *testing.T, failure string) {
	t.Helper()
	select {
	case <-w.gone:
		t.Fatal(failure)
	case <-time.After(200 * time.Millisecond):
	}
}

// relayReplica 是一个副本：自己的实例号，与别的副本共用一个 Redis。
func relayReplica(t *testing.T, mini *miniredis.Miniredis, instanceID string, ttl time.Duration) RelaySvc {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{
		Addr: mini.Addr(), MaxRetries: -1, DialerRetryTimeout: time.Millisecond,
	})
	t.Cleanup(func() { _ = client.Close() })
	config := Config{InstanceID: instanceID, OnlineTTL: ttl}
	return New(config, nil, nil, client, NewRedisForwarder(config, client))
}

func daemonLink(instanceID, connID string) Route {
	return Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: instanceID, ConnID: connID}
}

// connectDaemon 走一遍 handler 的附着与登记，交回它的收尾。
func connectDaemon(t *testing.T, svc RelaySvc, route Route) func() {
	t.Helper()
	detach, err := svc.AttachDaemon(context.Background(), route, &discardingFrameWriter{})
	require.NoError(t, err)
	require.NoError(t, svc.RegisterDaemon(context.Background(), route))
	return detach
}

func attachClient(t *testing.T, svc RelaySvc, route Route, writer FrameWriter) {
	t.Helper()
	_, detach, err := svc.AttachClient(context.Background(), route, writer)
	require.NoError(t, err)
	t.Cleanup(detach)
}

// daemon 连接收尾时，每个副本上附着在它上面的通道都恰好得知一次。
func TestDaemonGone_GivenClientsOnEveryReplica_ThenEachIsToldExactlyOnce(t *testing.T) {
	mini := miniredis.RunT(t)
	here := relayReplica(t, mini, "server-a", 30*time.Second)
	there := relayReplica(t, mini, "server-b", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	detach := connectDaemon(t, here, link)
	local, remote := newGoneWriter(), newGoneWriter()
	attachClient(t, here, link, local)
	attachClient(t, there, link, remote)

	detach()
	detach()

	local.requireGone(t, "同副本的通道没有得知 daemon 连接断开")
	remote.requireGone(t, "另一个副本上的通道没有得知 daemon 连接断开")
	local.requireAlive(t, "同一条通道被通知了两次")
	remote.requireAlive(t, "同一条通道被通知了两次")
}

// 新连接接替旧连接：旧连接上的通道在新连接登记那一刻就得知，不等旧 handler 收尾；
// 旧 handler 迟到的收尾碰不到已经开在新连接上的通道。新旧连接同副本、跨副本都一样，
// 旧连接所在的副本已经死了（永远不会收尾）也一样。
func TestDaemonGone_GivenTheMachineRelinks_ThenOnlyChannelsOfTheOldLinkAreTold(t *testing.T) {
	for _, tc := range []struct{ name, relinkedTo string }{
		{name: "同一个副本", relinkedTo: "server-a"},
		{name: "另一个副本", relinkedTo: "server-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mini := miniredis.RunT(t)
			replicas := map[string]RelaySvc{
				"server-a": relayReplica(t, mini, "server-a", 30*time.Second),
				"server-b": relayReplica(t, mini, "server-b", 30*time.Second),
			}
			oldLink, newLink := daemonLink("server-a", "conn-old"), daemonLink(tc.relinkedTo, "conn-new")
			detachOld := connectDaemon(t, replicas["server-a"], oldLink)
			stale := map[string]*goneWriter{}
			for name, svc := range replicas {
				stale[name] = newGoneWriter()
				attachClient(t, svc, oldLink, stale[name])
			}

			detachNew := connectDaemon(t, replicas[tc.relinkedTo], newLink)
			t.Cleanup(detachNew)
			for name, writer := range stale {
				writer.requireGone(t, name+" 上开在旧连接的通道没有得知连接换了")
			}

			current := map[string]*goneWriter{}
			for name, svc := range replicas {
				current[name] = newGoneWriter()
				attachClient(t, svc, newLink, current[name])
			}
			detachOld()
			for name, writer := range current {
				writer.requireAlive(t, name+" 上开在新连接的通道被旧连接迟到的收尾关掉了")
			}
			for name, writer := range stale {
				writer.requireAlive(t, name+" 上的旧通道被通知了两次")
			}
		})
	}
}

// 连接断开后在线态还会留到过期，别的副本这段时间里仍把目标解析到它。附着必须当场
// 答离线，否则这条通道谁也不会再来通知。
func TestAttachClient_GivenTheDaemonLinkIsAlreadyGone_ThenAnswersOffline(t *testing.T) {
	mini := miniredis.RunT(t)
	here := relayReplica(t, mini, "server-a", 30*time.Second)
	there := relayReplica(t, mini, "server-b", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	connectDaemon(t, here, link)()

	_, _, err := there.AttachClient(context.Background(), link, newGoneWriter())

	require.ErrorIs(t, err, ErrDaemonOffline)
}

// daemon 连接所在的副本死了、机器也没再回来：没有谁会来宣告。在线态过期之后，客户端
// 所在的副本在下一次续期时自己发现。在线态还在的时候一条都不关。
func TestDaemonGone_GivenTheReplicaHoldingTheLinkDied_ThenPresenceExpiryIsNoticed(t *testing.T) {
	mini := miniredis.RunT(t)
	dead := relayReplica(t, mini, "server-a", 2*time.Second)
	there := relayReplica(t, mini, "server-b", 2*time.Second)
	link := daemonLink("server-a", "conn-1")
	connectDaemon(t, dead, link) // 副本死了：它的收尾永远不会跑。
	writer := newGoneWriter()
	attachClient(t, there, link, writer)

	select {
	case <-writer.gone:
		t.Fatal("在线态还在，通道不该被判成没了")
	case <-time.After(1500 * time.Millisecond): // 盖过一次续期（TTL 的一半，1 秒）。
	}
	mini.Del(routeKey(link.AccountID, link.Fingerprint))

	writer.requireGone(t, "在线态过期之后，续期没有发现 daemon 连接已经没了")
}

// Redis 不可用时，本副本的通道照样当场得知。
func TestDaemonGone_GivenRedisIsDown_ThenLocalClientsAreStillTold(t *testing.T) {
	mini := miniredis.RunT(t)
	svc := relayReplica(t, mini, "server-a", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	detach := connectDaemon(t, svc, link)
	writer := newGoneWriter()
	attachClient(t, svc, link, writer)
	mini.Close()

	detach()

	writer.requireGone(t, "Redis 不可用时本副本的通道没有得知 daemon 连接断开")
}

// stuckWriter 是一个收场时卡住的客户端。
type stuckWriter struct {
	discardingFrameWriter
	release chan struct{}
}

func (w *stuckWriter) DaemonGone() { <-w.release }

// 一个慢客户端既不拖住 daemon handler 的收尾，也不拖住别的通道的通知。
func TestDaemonGone_GivenAStuckClient_ThenTheHandlerAndOtherClientsAreNotHeld(t *testing.T) {
	mini := miniredis.RunT(t)
	svc := relayReplica(t, mini, "server-a", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	detach := connectDaemon(t, svc, link)
	stuck, other := &stuckWriter{release: make(chan struct{})}, newGoneWriter()
	t.Cleanup(func() { close(stuck.release) })
	attachClient(t, svc, link, stuck)
	attachClient(t, svc, link, other)

	returned := make(chan struct{})
	go func() {
		detach()
		close(returned)
	}()

	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("一个卡住的客户端拖住了 daemon handler 的收尾")
	}
	other.requireGone(t, "一个卡住的客户端拖住了别的通道的通知")
}

// 不实现 DaemonGoneListener 的写端（server 自己的常驻镜像）不会收到任何多出来的帧。
func TestDaemonGone_GivenAnInProcessConsumer_ThenItGetsNoExtraFrames(t *testing.T) {
	mini := miniredis.RunT(t)
	here := relayReplica(t, mini, "server-a", 30*time.Second)
	there := relayReplica(t, mini, "server-b", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	detachDaemon := connectDaemon(t, here, link)
	consumer := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	attachClient(t, there, link, consumer)
	witness := newGoneWriter()
	attachClient(t, there, link, witness)

	detachDaemon()

	witness.requireGone(t, "通知没有到达这个副本")
	require.Empty(t, consumer.frames)
}

// daemon 连接已经没了的通道收尾时，不再往那边发关闭通知：没有谁会回执，跨副本时每条
// 通道都要白等满一次投递超时。
func TestAttachClientDetach_GivenTheDaemonLinkIsGone_ThenDoesNotWaitForAnAcknowledgement(t *testing.T) {
	mini := miniredis.RunT(t)
	here := relayReplica(t, mini, "server-a", 30*time.Second)
	there := relayReplica(t, mini, "server-b", 30*time.Second)
	link := daemonLink("server-a", "conn-1")
	detachDaemon := connectDaemon(t, here, link)
	writer := newGoneWriter()
	_, detachClient, err := there.AttachClient(context.Background(), link, writer)
	require.NoError(t, err)
	detachDaemon()
	writer.requireGone(t, "通知没有到达这个副本")

	started := time.Now()
	detachClient()

	require.Less(t, time.Since(started), channelCloseTimeout/2)
}

// 同一台机器的两条连接登记乱了序：旧的那条登记得慢，盖过了已经在用的新连接，随后自己
// 断开。在线态从此指着一条死连接，新连接再替它续期，这台机器就会一直「在线」却谁也
// 接不上；续期必须答离线，让它重连、重新登记。同副本与跨副本一样。
func TestRenewDaemon_GivenPresenceNamesAnotherLink_ThenAnswersOffline(t *testing.T) {
	for _, late := range []string{"server-a", "server-b"} {
		t.Run(late, func(t *testing.T) {
			mini := miniredis.RunT(t)
			svc := relayReplica(t, mini, "server-a", 30*time.Second)
			current := daemonLink("server-a", "conn-new")
			t.Cleanup(connectDaemon(t, svc, current))
			require.NoError(t, svc.RenewDaemon(context.Background(), current))

			connectDaemon(t, relayReplica(t, mini, late, 30*time.Second), daemonLink(late, "conn-old"))()

			require.ErrorIs(t, svc.RenewDaemon(context.Background(), current), ErrDaemonOffline)
		})
	}
}
