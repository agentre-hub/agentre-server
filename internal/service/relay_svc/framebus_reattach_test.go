package relay_svc

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

// 本文件测一条 stream 的消费循环收工之后还剩下的那次读。最后一条通道关掉时循环被取消，可它
// 挂在 Redis 上的 XREADGROUP 收不回来，最多还要挂满 consumerBlock；这期间到的帧归它。

type reattachRig struct {
	mini *miniredis.Miniredis
	// publisher 接着机器，replica 接着页面。
	publisher, replica *redisForwarder
	route              Route
}

func newReattachRig(t *testing.T) *reattachRig {
	t.Helper()
	mini := miniredis.RunT(t)
	newForwarder := func(instanceID string) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: 30 * time.Second}, client).(*redisForwarder)
	}
	rig := &reattachRig{
		mini: mini, publisher: newForwarder("server-a"), replica: newForwarder("server-b"),
		route: Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "c1"},
	}
	rig.publisher.deliveryWait = time.Second
	return rig
}

func (r *reattachRig) open(t *testing.T, channelID string) (*recordingFrameWriter, func()) {
	t.Helper()
	page := &recordingFrameWriter{frames: make(chan recordedFrame, 8)}
	detach, err := r.replica.Attach(t.Context(), r.route, PeerClient, channelID, page)
	require.NoError(t, err)
	t.Cleanup(detach)
	return page, detach
}

// closeLastPage 开一条通道、收一帧、关掉，留下一次还挂着的读。
func (r *reattachRig) closeLastPage(t *testing.T, channelID string) *recordingFrameWriter {
	t.Helper()
	page, detach := r.open(t, channelID)
	require.NoError(t, r.publisher.Forward(t.Context(), r.route, PeerDaemon, channelID, 2, []byte("hello")))
	require.Equal(t, []byte("hello"), receiveRecordedFrame(t, page.frames).frame)
	time.Sleep(50 * time.Millisecond) // 等它再次挂上去读
	detach()
	return page
}

// 刷新页面：那台机器在这个副本上的最后一条通道关掉，紧接着又开一条。帧被上一次读取走时照样
// 要回执，否则发布方等满超时、再把整条 stream 熔断，新页面什么也收不到；也只能送到一次。
func TestForward_GivenTheLastPageWasJustReloaded_ThenEveryFrameArrivesAndIsAcknowledged(t *testing.T) {
	rig := newReattachRig(t)
	rig.closeLastPage(t, "before")
	page, _ := rig.open(t, "after")

	for _, frame := range []string{"1", "2", "3"} {
		require.NoError(t, rig.publisher.Forward(t.Context(), rig.route, PeerDaemon, "after", 2, []byte(frame)), "第 %s 帧", frame)
		require.Equal(t, []byte(frame), receiveRecordedFrame(t, page.frames).frame)
	}
	require.Empty(t, page.frames)
}

// 剩下的那次读取走的帧，收件人要按这一刻还接着的通道找：没有就回「没有」，不能当作送到了，
// 也不能交给已经关掉的页面或别的页面。
func TestForward_GivenALeftoverReadTakesAFrameForAClosedChannel_ThenItAnswersMissing(t *testing.T) {
	for name, reopened := range map[string]bool{"没有别的页面": false, "又开了别的页面": true} {
		t.Run(name, func(t *testing.T) {
			rig := newReattachRig(t)
			closed := rig.closeLastPage(t, "closed")
			other := &recordingFrameWriter{frames: make(chan recordedFrame, 8)}
			if reopened {
				other, _ = rig.open(t, "other")
			}
			destination := rig.route
			destination.InstanceID = "server-b"

			// 重开时这一刻有两次读挂着，连发几帧让两边都轮到。
			for range 3 {
				err := rig.publisher.publishAndWait(t.Context(), destination, PeerClient, "closed", 2, []byte("late"))
				require.ErrorIs(t, err, errLocalTargetMissing)
				if !reopened {
					break // 剩下的那次读只有一次
				}
			}
			require.Empty(t, closed.frames)
			require.Empty(t, other.frames)
		})
	}
}

// stuckPipelines 让删帧、确认、回执那一笔事务一直没有回音，直到它自己的 ctx 到期。
type stuckPipelines struct{ entered chan struct{} }

func (stuckPipelines) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (stuckPipelines) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook { return next }

func (h stuckPipelines) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		if !slices.ContainsFunc(cmds, func(cmd goredis.Cmder) bool { return cmd.Name() == "xdel" }) {
			return next(ctx, cmds) // 建连接时的握手
		}
		h.entered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
}

// 收尾不随消费循环一起取消，所以它得有自己的期限：Redis 没有回音时，收了工的循环也要退出。
func TestConsume_GivenRedisHangsWhileSettlingAFrame_ThenACancelledLoopStillExits(t *testing.T) {
	rig := newReattachRig(t)
	rig.replica.settleWait = 100 * time.Millisecond
	hook := stuckPipelines{entered: make(chan struct{}, 8)}
	rig.replica.redis.AddHook(hook)
	stream := streamKey(rig.route)
	require.NoError(t, rig.publisher.redis.XAdd(t.Context(), &goredis.XAddArgs{Stream: stream, Values: map[string]any{
		"peer": string(PeerClient), "channel": "gone", "type": "2", "raw": "x", "ack": "a", "ackto": "server-a",
	}}).Err())

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- rig.replica.consumeOnce(ctx, stream, false, func() {}) }()
	<-hook.entered
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("消费循环卡在收尾上，没有退出")
	}
}
