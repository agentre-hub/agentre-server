package relay_svc

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/flowstream"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
)

// 与设备端 internal/pkg/plugingate/call.go 及 internal/pkg/pluginrpc/calls_wire.go 同值。
const (
	pluginCallWindowBytes           = 1 << 20
	pluginCallWindowMessages        = 16
	pluginCallConnectionWindowBytes = 4 << 20
	pluginCallConnectionWindowMsgs  = 64
	pluginCallMaxFrameBytes         = 256 << 10
)

// TestRelay_PluginCallFlowControlPreventsFanoutOverflowAndPreservesConversationOrder
// 用真实的中继服务（RedisForwarder + daemonFanout，每通道 256 帧上限且溢出即整批丢弃）
// 验证：单个插件调用按设备端相同的 pkg/wire/flowstream 上限连续发送数千条小消息、
// 浏览器端慢速确认、同时对话通知在同一通道上持续到达时，通道队列永不溢出，
// 全部对话通知与插件消息按序到达且无一丢失。
func TestRelay_PluginCallFlowControlPreventsFanoutOverflowAndPreservesConversationOrder(t *testing.T) {
	const (
		totalPluginMessages    = 3000
		totalConvNotifications = 200
		callID                 = "call-flow-1"
		conversationID         = "conv-flow-1"
	)

	mini := miniredis.RunT(t)
	redisClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { require.NoError(t, redisClient.Close()) })

	cfg := Config{InstanceID: "server-flow", OnlineTTL: 5 * time.Second}
	forwarder := NewRedisForwarder(cfg, redisClient)
	ctrl := gomock.NewController(t)
	svc := New(cfg, mock_device_repo.NewMockDeviceRepo(ctrl), nil, redisClient, forwarder)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	route := Route{AccountID: 42, Fingerprint: "fp-device-flow", InstanceID: cfg.InstanceID}
	daemonWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 512)}
	detachDaemon, err := svc.AttachDaemon(ctx, route, daemonWriter)
	require.NoError(t, err)
	t.Cleanup(detachDaemon)

	// 浏览器侧 writer 缓冲足够大，模拟网络收帧后由慢速消费协程逐条消化并回发 ack。
	clientWriter := &recordingFrameWriter{frames: make(chan recordedFrame, 512)}
	channelID, detachClient, err := svc.AttachClient(ctx, route, clientWriter)
	require.NoError(t, err)
	t.Cleanup(detachClient)

	callLimits := flowstream.Limits{
		Bytes:    pluginCallWindowBytes,
		Messages: pluginCallWindowMessages,
	}
	connBudget := flowstream.NewBudget(flowstream.Limits{
		Bytes:    pluginCallConnectionWindowBytes,
		Messages: pluginCallConnectionWindowMsgs,
	})
	ackThreshold := flowstream.Progress{
		Bytes:    pluginCallWindowBytes / 4,
		Messages: pluginCallWindowMessages / 4,
	}

	sender := flowstream.NewSender(callLimits, connBudget)
	receiver := flowstream.NewReceiver(callLimits)

	// 先发一条对话通知把 fanout 队列建起来，记录它的指针：若运行期间发生溢出，
	// daemonFanout.retire 会摘掉并重建新队列，指针将发生变化。
	firstConvFrame := mustEncodeRuntimeEventFrame(t, conversationID, 1)
	require.NoError(t, svc.ForwardDaemon(ctx, route, websocket.BinaryMessage,
		daemonEnvelope(channelID, firstConvFrame)))

	fanout, ok := svc.(*relaySvc).fanoutFor(route)
	require.True(t, ok, "daemon fanout should be registered")
	fanout.mu.Lock()
	initialQueue := fanout.queues[channelID]
	fanout.mu.Unlock()
	require.NotNil(t, initialQueue, "channel queue should exist after first frame")

	var (
		wg                sync.WaitGroup
		convSeqsMu        sync.Mutex
		convSeqs          []int64
		pluginMsgsMu      sync.Mutex
		pluginMsgSeqs     []uint64
		browserReadErr    error
		daemonAckErr      error
		pluginSendErr     error
		convSendErr       error
		browserConsumeErr error
	)

	// 1) 设备侧收浏览器回发的 PluginCallAckNotification，推进 sender 窗口。
	ackDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ackDone:
				return
			case <-ctx.Done():
				return
			case rec := <-daemonWriter.frames:
				gotChannel, payload, err := relayenvelope.Unwrap(rec.frame)
				if err != nil {
					daemonAckErr = err
					return
				}
				if gotChannel != channelID || len(payload) == 0 {
					continue
				}
				var frame agentrewire.RpcFrame
				if err := proto.Unmarshal(payload, &frame); err != nil {
					daemonAckErr = err
					return
				}
				notif := frame.GetNotification()
				if notif == nil {
					continue
				}
				ack := notif.GetPluginCallAck()
				if ack == nil || ack.GetCallId() != callID {
					continue
				}
				if err := sender.Ack(flowstream.Progress{
					Bytes:    int64(ack.GetBytes()),
					Messages: int64(ack.GetMessages()),
				}); err != nil {
					daemonAckErr = err
					return
				}
			}
		}
	}()

	// 2) 浏览器侧读循环：按序记录对话通知，把插件消息投递到 flowstream.Receiver。
	allDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-allDone:
				return
			case <-ctx.Done():
				return
			case rec := <-clientWriter.frames:
				var frame agentrewire.RpcFrame
				if err := proto.Unmarshal(rec.frame, &frame); err != nil {
					browserReadErr = err
					return
				}
				notif := frame.GetNotification()
				if notif == nil {
					continue
				}
				if ev := notif.GetRuntimeEvent(); ev != nil {
					convSeqsMu.Lock()
					convSeqs = append(convSeqs, ev.GetSeq())
					convSeqsMu.Unlock()
					continue
				}
				if pm := notif.GetPluginCallMessages(); pm != nil && pm.GetCallId() == callID {
					batch := make([]flowstream.Message, 0, len(pm.GetMessages()))
					for _, m := range pm.GetMessages() {
						batch = append(batch, flowstream.Message{
							Seq:  m.GetSeq(),
							Data: append([]byte(nil), m.GetData()...),
						})
					}
					if err := receiver.DeliverBatch(batch); err != nil {
						browserReadErr = err
						return
					}
				}
			}
		}
	}()

	// 3) 浏览器侧慢速消费者：逐条取走插件消息，刻意放慢确认节奏，按阈值（或排空时）回发 ack。
	consumedAllPlugin := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(consumedAllPlugin)
		for i := 1; i <= totalPluginMessages; i++ {
			msg, err := receiver.Take(ctx)
			if err != nil {
				browserConsumeErr = err
				return
			}
			pluginMsgsMu.Lock()
			pluginMsgSeqs = append(pluginMsgSeqs, msg.Seq)
			pluginMsgsMu.Unlock()

			// 模拟浏览器主线程 / iframe 消费慢于设备生产。
			if i%4 == 0 {
				time.Sleep(500 * time.Microsecond)
			}

			threshold := ackThreshold
			if receiver.Received() == receiver.Consumed() {
				threshold = flowstream.Progress{}
			}
			if progress, shouldAck := receiver.AckIf(threshold); shouldAck {
				ackFrame := mustEncodePluginCallAckFrame(t, callID, progress)
				if err := svc.ForwardClient(ctx, route, channelID, websocket.BinaryMessage, ackFrame); err != nil {
					browserConsumeErr = err
					return
				}
			}
		}
	}()

	// 4) 设备侧并发发送 3000 条小插件消息（受 flowstream 窗口与连接预算约束，相邻小消息合并成帧）。
	wg.Add(1)
	go func() {
		defer wg.Done()
		pending := make([][]byte, 0, totalPluginMessages)
		for i := 1; i <= totalPluginMessages; i++ {
			pending = append(pending, []byte(fmt.Sprintf("p-%04d", i)))
		}
		for len(pending) > 0 {
			// 每次最多喂一小批给 AcquireBatch，既验证合并也保证持续多帧往返。
			chunk := pending
			if len(chunk) > 8 {
				chunk = pending[:8]
			}
			batch, err := sender.AcquireBatch(ctx, chunk, pluginCallMaxFrameBytes)
			if err != nil {
				pluginSendErr = err
				return
			}
			pending = pending[len(batch.Messages):]
			frameBytes := mustEncodePluginCallMessagesFrame(t, callID, batch.Messages)
			if err := svc.ForwardDaemon(ctx, route, websocket.BinaryMessage,
				daemonEnvelope(channelID, frameBytes)); err != nil {
				pluginSendErr = err
				return
			}
		}
	}()

	// 5) 设备侧在同一通道上并发发送剩余对话通知（seq 2..totalConvNotifications）。
	wg.Add(1)
	go func() {
		defer wg.Done()
		for seq := int64(2); seq <= totalConvNotifications; seq++ {
			frameBytes := mustEncodeRuntimeEventFrame(t, conversationID, seq)
			if err := svc.ForwardDaemon(ctx, route, websocket.BinaryMessage,
				daemonEnvelope(channelID, frameBytes)); err != nil {
				convSendErr = err
				return
			}
			if seq%10 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()

	select {
	case <-consumedAllPlugin:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for all plugin messages (got %d/%d)",
			len(pluginMsgSeqs), totalPluginMessages)
	}

	require.Eventually(t, func() bool {
		convSeqsMu.Lock()
		defer convSeqsMu.Unlock()
		return len(convSeqs) == totalConvNotifications
	}, 5*time.Second, 10*time.Millisecond, "all conversation notifications must arrive")

	// 确认 fanout 队列从未溢出被替换。
	fanout.mu.Lock()
	finalQueue := fanout.queues[channelID]
	fanout.mu.Unlock()
	require.Same(t, initialQueue, finalQueue,
		"channel fanout queue overflowed and was retired/replaced")

	close(ackDone)
	close(allDone)
	sender.Close(flowstream.Outcome{Reason: "result"})
	receiver.Close(flowstream.Outcome{Reason: "result"})
	wg.Wait()

	require.NoError(t, browserReadErr)
	require.NoError(t, daemonAckErr)
	require.NoError(t, pluginSendErr)
	require.NoError(t, convSendErr)
	require.NoError(t, browserConsumeErr)

	// 校验每条对话通知严格按 1..N 到达。
	require.Len(t, convSeqs, totalConvNotifications)
	for i, seq := range convSeqs {
		require.Equal(t, int64(i+1), seq, "conversation notification out of order at index %d", i)
	}

	// 校验每条插件消息严格按 1..M 到达。
	require.Len(t, pluginMsgSeqs, totalPluginMessages)
	for i, seq := range pluginMsgSeqs {
		require.Equal(t, uint64(i+1), seq, "plugin message out of order at index %d", i)
	}
}

func mustEncodeRuntimeEventFrame(t *testing.T, conversationID string, seq int64) []byte {
	t.Helper()
	frame := &agentrewire.RpcFrame{
		Id: 0,
		Body: &agentrewire.RpcFrame_Notification{
			Notification: &agentrewire.RpcNotification{
				Payload: &agentrewire.RpcNotification_RuntimeEvent{
					RuntimeEvent: &agentrewire.RuntimeEventNotification{
						ConversationId: conversationID,
						Seq:            seq,
					},
				},
			},
		},
	}
	b, err := proto.Marshal(frame)
	require.NoError(t, err)
	return b
}

func mustEncodePluginCallMessagesFrame(t *testing.T, callID string, msgs []flowstream.Message) []byte {
	t.Helper()
	wireMsgs := make([]*agentrewire.PluginCallMessage, 0, len(msgs))
	for _, m := range msgs {
		wireMsgs = append(wireMsgs, &agentrewire.PluginCallMessage{
			Seq:  m.Seq,
			Type: "text",
			Data: m.Data,
		})
	}
	frame := &agentrewire.RpcFrame{
		Id: 0,
		Body: &agentrewire.RpcFrame_Notification{
			Notification: &agentrewire.RpcNotification{
				Payload: &agentrewire.RpcNotification_PluginCallMessages{
					PluginCallMessages: &agentrewire.PluginCallMessagesNotification{
						CallId:   callID,
						Messages: wireMsgs,
					},
				},
			},
		},
	}
	b, err := proto.Marshal(frame)
	require.NoError(t, err)
	return b
}

func mustEncodePluginCallAckFrame(t *testing.T, callID string, progress flowstream.Progress) []byte {
	t.Helper()
	frame := &agentrewire.RpcFrame{
		Id: 0,
		Body: &agentrewire.RpcFrame_Notification{
			Notification: &agentrewire.RpcNotification{
				Payload: &agentrewire.RpcNotification_PluginCallAck{
					PluginCallAck: &agentrewire.PluginCallAckNotification{
						CallId:   callID,
						Bytes:    progress.Bytes,
						Messages: progress.Messages,
					},
				},
			},
		},
	}
	b, err := proto.Marshal(frame)
	require.NoError(t, err)
	return b
}
