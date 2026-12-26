package relay_svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 本文件测无损通道：积压放得下就一帧不少，放不下或投不出去就让整条通道失败，绝不跳过几帧
// 接着投。

const losslessTestChannel = losslessChannelPrefix + "c1"

// scriptedForward 记下每一次投递；fail 决定这一次成不成，gate 非 nil 时每次投递先等它。
type scriptedForward struct {
	gate chan struct{}
	fail func(attempt int, frame []byte) error

	mu       sync.Mutex
	attempts int
	sent     map[string][]string
}

func (s *scriptedForward) forward(_ context.Context, channelID string, frame []byte) error {
	if s.gate != nil {
		<-s.gate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attempts++
	if s.fail != nil {
		if err := s.fail(s.attempts, frame); err != nil {
			return err
		}
	}
	if s.sent == nil {
		s.sent = map[string][]string{}
	}
	s.sent[channelID] = append(s.sent[channelID], string(frame))
	return nil
}

func (s *scriptedForward) delivered(channelID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.sent[channelID]...)
}

func (s *scriptedForward) attemptCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attempts
}

func newLosslessFanout(t *testing.T, script *scriptedForward) *daemonFanout {
	t.Helper()
	fanout := newDaemonFanout(daemonRouteForTest(), script.forward)
	fanout.closeRetryDelay = time.Millisecond
	fanout.budget = newBacklogBudget(ReplicaBacklogBytes)
	t.Cleanup(fanout.close)
	return fanout
}

func enqueueNumbered(t *testing.T, fanout *daemonFanout, channelID string, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		require.NoError(t, fanout.enqueue(t.Context(), channelID, fmt.Appendf(nil, "%04d", i)))
	}
}

func numbered(from, to int) []string {
	out := make([]string, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("%04d", i))
	}
	return out
}

func TestFanout_GivenALosslessChannelStalls_WhenManySmallFramesQueue_ThenEveryFrameArrivesInOrder(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	enqueueNumbered(t, fanout, losslessTestChannel, 0, 4*channelQueueDepth)
	close(script.gate)

	require.Eventually(t, func() bool { return len(script.delivered(losslessTestChannel)) == 4*channelQueueDepth },
		5*time.Second, 5*time.Millisecond)
	assert.Equal(t, numbered(0, 4*channelQueueDepth), script.delivered(losslessTestChannel))
}

func TestFanout_GivenALosslessChannelExceedsItsLimit_ThenTheChannelIsClosedAndNothingAfterTheGapArrives(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	fanout.losslessLimit = 10 * (4 + backlogFrameOverhead)
	enqueueNumbered(t, fanout, losslessTestChannel, 0, 40)
	enqueueNumbered(t, fanout, "ordinary", 0, 3)
	close(script.gate)

	require.Eventually(t, func() bool {
		got := script.delivered(losslessTestChannel)
		return len(got) > 0 && got[len(got)-1] == ""
	}, 5*time.Second, 5*time.Millisecond, "超过上限的通道没有收到「这条通道没了」")
	enqueueNumbered(t, fanout, losslessTestChannel, 40, 45)
	time.Sleep(50 * time.Millisecond)
	got := script.delivered(losslessTestChannel)
	assert.Equal(t, append(numbered(0, len(got)-1), ""), got, "关闭之前只能是连续的一段，关闭之后什么都不该再来")
	assert.Eventually(t, func() bool { return len(script.delivered("ordinary")) == 3 },
		5*time.Second, 5*time.Millisecond, "别的通道不该受牵连")
}

func TestFanout_GivenALosslessFrameCannotBeForwarded_ThenTheChannelIsClosedEvenIfTheNoticeNeedsRetries(t *testing.T) {
	script := &scriptedForward{fail: func(attempt int, _ []byte) error {
		if attempt >= 3 && attempt <= 5 { // 第三帧，以及头两次关闭通知
			return errors.New("redis hiccup")
		}
		return nil
	}}
	fanout := newLosslessFanout(t, script)
	enqueueNumbered(t, fanout, losslessTestChannel, 0, 10)

	require.Eventually(t, func() bool { return len(script.delivered(losslessTestChannel)) == 3 },
		5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, []string{"0000", "0001", ""}, script.delivered(losslessTestChannel))
}

func TestFanout_GivenTheDaemonLinkEndsWithFramesQueued_ThenTheLosslessChannelIsClosed(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	enqueueNumbered(t, fanout, losslessTestChannel, 0, 10)
	fanout.close()
	close(script.gate)

	require.Eventually(t, func() bool {
		got := script.delivered(losslessTestChannel)
		return len(got) > 0 && got[len(got)-1] == ""
	}, 5*time.Second, 5*time.Millisecond, "链路没了，排着的帧送不到，通道必须明确关掉")
	assert.LessOrEqual(t, len(script.delivered(losslessTestChannel)), 2)
}

// 客户端早就走了：关闭通知送不到任何人，worker 不能永远重试下去。
func TestFanout_GivenTheLosslessClientIsGone_ThenTheWorkerGivesUp(t *testing.T) {
	script := &scriptedForward{fail: func(int, []byte) error { return errClientChannelGone }}
	fanout := newLosslessFanout(t, script)
	fanout.idleTimeout = 30 * time.Millisecond
	enqueueNumbered(t, fanout, losslessTestChannel, 0, 1)
	require.Eventually(t, func() bool { return script.attemptCount() > 1 }, 5*time.Second, time.Millisecond)
	enqueueNumbered(t, fanout, losslessTestChannel, 1, 5) // 失败之后迟到的帧：不许再攒着

	require.Eventually(t, func() bool {
		fanout.mu.Lock()
		defer fanout.mu.Unlock()
		return len(fanout.lossless) == 0
	}, 5*time.Second, 5*time.Millisecond)
	settled := script.attemptCount()
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, settled, script.attemptCount(), "放弃之后不该还在重试")
}

// 普通通道的既有行为：积压溢出丢掉整段，之后的帧照常投，通道不关。
func TestFanout_GivenAnOrdinaryChannelOverflows_ThenItKeepsFlowingWithoutAClose(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	enqueueNumbered(t, fanout, "ordinary", 0, 2*channelQueueDepth)
	close(script.gate)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, fanout.enqueue(t.Context(), "ordinary", []byte("later")))

	require.Eventually(t, func() bool {
		got := script.delivered("ordinary")
		return len(got) > 0 && got[len(got)-1] == "later"
	}, 5*time.Second, 5*time.Millisecond)
	got := script.delivered("ordinary")
	assert.Less(t, len(got), 2*channelQueueDepth)
	assert.NotContains(t, got, "")
}

func TestLosslessBacklog_GivenTinyFrames_ThenPerFrameOverheadCountsTowardsTheLimit(t *testing.T) {
	backlog := newLosslessBacklog(newBacklogBudget(1<<20), 7, 10*(1+backlogFrameOverhead))
	for range 10 {
		require.True(t, backlog.Push([]byte{1}))
	}
	_, ok := backlog.Pop()
	require.True(t, ok)
	require.True(t, backlog.Push([]byte{1}), "取走一帧就该腾出它的位置")
	assert.False(t, backlog.Push([]byte{1}))
}

type losslessFrameWriter struct{ discardingFrameWriter }

func (*losslessFrameWriter) Lossless() {}

func TestAttachClient_GivenALosslessWriter_ThenOnlyItsChannelIDIsMarked(t *testing.T) {
	svc, _, _ := newRelayForTest(t, newBlockingForwarder("none"))
	marked, detachMarked, err := svc.AttachClient(t.Context(), daemonRouteForTest(), &losslessFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detachMarked)
	plain, detachPlain, err := svc.AttachClient(t.Context(), daemonRouteForTest(), &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detachPlain)

	assert.True(t, isLosslessChannel(marked))
	assert.Greater(t, len(strings.TrimPrefix(marked, losslessChannelPrefix)), 16)
	assert.False(t, isLosslessChannel(plain))
}

// 通道的在线登记不见了（客户端走了，或它的续期断过一阵）：会话帧当作「对面走了」不报错；
// 端口转发的帧必须报，否则登记恢复之后，后面的帧会接在缺口后面送到。
func TestForward_GivenTheClientRegistrationIsMissing_ThenOnlyAStrictDeliveryReportsIt(t *testing.T) {
	f, _, route, _, _, cleanup := localRig(t)
	defer cleanup()

	require.NoError(t, f.Forward(t.Context(), route, PeerDaemon, "chan-gone", 2, []byte("x")))
	require.ErrorIs(t, f.Forward(withStrictDelivery(t.Context()), route, PeerDaemon, "chan-gone", 2, []byte("x")), errClientChannelGone)
}

// 登记还在，那个副本却说没有这条通道（刚关掉、登记还没删，或登记是别的连接留下的）：同样只有
// 端口转发的帧要报。第一次投递现查路由，第二次先用缓存、再查到同一个副本，两条路都要报。
func TestForward_GivenAnotherReplicaSaysTheChannelIsMissing_ThenOnlyAStrictDeliveryReportsIt(t *testing.T) {
	mini := miniredis.RunT(t)
	newForwarder := func(instanceID string) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: 30 * time.Second}, client).(*redisForwarder)
	}
	here, there := newForwarder("server-a"), newForwarder("server-b")
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "c1"}
	detach, err := there.Attach(t.Context(), route, PeerClient, "page", &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detach)
	require.NoError(t, here.redis.Set(t.Context(), clientChannelKey(route, "chan-gone"), "server-b", time.Minute).Err())

	strict := withStrictDelivery(t.Context())
	for _, attempt := range []string{"现查路由", "缓存的路由"} {
		require.ErrorIs(t, here.Forward(strict, route, PeerDaemon, "chan-gone", 2, []byte("x")), errClientChannelGone, attempt)
	}
	require.NoError(t, here.Forward(t.Context(), route, PeerDaemon, "chan-gone", 2, []byte("x")))
}
