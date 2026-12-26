package relay_svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/pkg/relaywire"
)

// 本文件测桌面端那种普通通道：会话帧与端口转发共用它，积压放不下时只断一条流，会话不受影响；
// 以及整个副本的积压总上限。

const sharedChannel = "shared"

func notificationFrame(t testing.TB, notification *agentrewire.RpcNotification) []byte {
	t.Helper()
	frame, err := relaywire.EncodeFrame(&agentrewire.RpcFrame{
		Body: &agentrewire.RpcFrame_Notification{Notification: notification},
	})
	require.NoError(t, err)
	return frame
}

func dataFrame(t testing.TB, stream string, data []byte) []byte {
	return notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
		PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: stream, Data: data},
	}})
}

func closedFrame(t testing.TB, stream string) []byte {
	return notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardClosed{
		PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: stream, Reason: "eof"},
	}})
}

func sessionFrame(t testing.TB, seq int64) []byte {
	return notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{
		RuntimeEvent: &agentrewire.RuntimeEventNotification{ConversationId: "conversation-1", Seq: seq},
	}})
}

// readChannel 把一条通道收到的帧还原成人看得懂的样子：每条流的正文与收尾原因、会话的号。
type channelTranscript struct {
	bodies map[string]string
	ends   map[string]string
	// after 是收尾之后又来的帧数。
	after int
	seqs  []int64
	order []string
}

func readChannel(t *testing.T, frames []string) channelTranscript {
	t.Helper()
	out := channelTranscript{bodies: map[string]string{}, ends: map[string]string{}}
	for _, raw := range frames {
		var frame agentrewire.RpcFrame
		require.NoError(t, proto.Unmarshal([]byte(raw), &frame))
		require.NotEmpty(t, raw, "普通通道不该收到「通道没了」")
		switch payload := frame.GetNotification().GetPayload().(type) {
		case *agentrewire.RpcNotification_PortForwardData:
			id := payload.PortForwardData.GetStreamId()
			if _, ended := out.ends[id]; ended {
				out.after++
			}
			out.bodies[id] += string(payload.PortForwardData.GetData())
			out.order = append(out.order, id)
		case *agentrewire.RpcNotification_PortForwardClosed:
			out.ends[payload.PortForwardClosed.GetStreamId()] = payload.PortForwardClosed.GetReason()
		case *agentrewire.RpcNotification_RuntimeEvent:
			out.seqs = append(out.seqs, payload.RuntimeEvent.GetSeq())
			out.order = append(out.order, "session")
		}
	}
	return out
}

func eventually(t *testing.T, condition func() bool, message string) {
	t.Helper()
	require.Eventually(t, condition, 10*time.Second, 2*time.Millisecond, message)
}

func TestClassifyTransfer_RecognisesOnlyPortForwardNotifications(t *testing.T) {
	request, err := relaywire.EncodeFrame(&agentrewire.RpcFrame{Id: 3, Body: &agentrewire.RpcFrame_Request{
		Request: &agentrewire.Request{MethodId: 9, EncodedPayload: []byte("s-1")},
	}})
	require.NoError(t, err)
	data := dataFrame(t, "s-1", []byte("payload"))
	for name, tc := range map[string]struct {
		frame  []byte
		kind   transferKind
		stream string
	}{
		"响应头": {notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
			PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: "s-1", Status: 200},
		}}), transferData, "s-1"},
		"数据": {data, transferData, "s-1"},
		"上行确认": {notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardUploadAck{
			PortForwardUploadAck: &agentrewire.PortForwardUploadAckNotification{StreamId: "s-1", ConsumedBytes: 7},
		}}), transferData, "s-1"},
		"收尾": {closedFrame(t, "s-1"), transferClosed, "s-1"},
		"撤销": {notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardRevoked{
			PortForwardRevoked: &agentrewire.PortForwardRevokedNotification{MappingId: 4},
		}}), transferRevoked, ""},
		"会话事件": {sessionFrame(t, 1), transferNone, ""},
		"排队的消息": {notificationFrame(t, &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_MessageQueue{
			MessageQueue: &agentrewire.MessageQueueNotification{ConversationId: "s-1", HostRunId: "run-1", Revision: 3},
		}}), transferNone, ""},
		"请求":    {request, transferNone, ""},
		"没有流号":  {dataFrame(t, "", []byte("x")), transferNone, ""},
		"截断的帧":  {data[:len(data)/2], transferNone, ""},
		"不是协议帧": {[]byte("garbage"), transferNone, ""},
		"空帧":    {nil, transferNone, ""},
	} {
		t.Run(name, func(t *testing.T) {
			kind, stream := classifyTransfer(tc.frame)
			assert.Equal(t, tc.kind, kind)
			assert.Equal(t, tc.stream, stream)
		})
	}
}

func TestFanout_GivenATransferIsQueued_WhenASessionFrameArrives_ThenItGoesFirstAndNothingIsLost(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	want := ""
	for i := range 4 * channelQueueDepth {
		piece := fmt.Sprintf("%04d", i)
		want += piece
		require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "s-1", []byte(piece))))
	}
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, "s-1")))
	for seq := range int64(20) {
		require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, sessionFrame(t, seq+1)))
	}
	close(script.gate)

	eventually(t, func() bool { return len(script.delivered(sharedChannel)) == 4*channelQueueDepth+21 }, "有帧没送到")
	got := readChannel(t, script.delivered(sharedChannel))
	assert.Equal(t, want, got.bodies["s-1"])
	assert.Equal(t, "eof", got.ends["s-1"])
	require.Len(t, got.seqs, 20)
	for i, seq := range got.seqs {
		assert.Equal(t, int64(i+1), seq)
	}
	last := 0
	for i, from := range got.order {
		if from == "session" {
			last = i
		}
	}
	assert.Less(t, last, 30, "会话帧排在了下载后面")
}

func TestFanout_GivenTransfersExceedTheChannelLimit_ThenOnlyTheHeaviestStreamIsInterrupted(t *testing.T) {
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	fanout.losslessLimit = 64 << 10
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, sessionFrame(t, 1)))
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "small", []byte("small-body"))))
	for range 40 {
		require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "big", make([]byte, 4<<10))))
	}
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, "big")))
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, "small")))
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, sessionFrame(t, 2)))
	close(script.gate)

	eventually(t, func() bool {
		return len(readChannel(t, script.delivered(sharedChannel)).ends) == 2
	}, "两条流都该有收尾")
	got := readChannel(t, script.delivered(sharedChannel))
	assert.Equal(t, transferInterruptedReason, got.ends["big"], "断掉的流不能以 eof 结束")
	assert.Equal(t, "eof", got.ends["small"])
	assert.Equal(t, "small-body", got.bodies["small"])
	assert.Zero(t, got.after)
	eventually(t, func() bool { return len(readChannel(t, script.delivered(sharedChannel)).seqs) == 2 }, "会话帧丢了")
}

func TestFanout_GivenATransferFrameCannotBeForwarded_ThenItsStreamIsInterruptedAndTheOthersFinish(t *testing.T) {
	failed := false
	script := &scriptedForward{fail: func(_ int, frame []byte) error {
		if _, stream := classifyTransfer(frame); stream == "unlucky" && !failed {
			failed = true
			return errors.New("redis hiccup")
		}
		return nil
	}}
	fanout := newLosslessFanout(t, script)
	for _, stream := range []string{"lucky", "unlucky"} {
		for _, piece := range []string{"a", "b", "c"} {
			require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, stream, []byte(piece))))
		}
		require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, stream)))
	}
	eventually(t, func() bool { return len(readChannel(t, script.delivered(sharedChannel)).ends) == 2 }, "两条流都该有收尾")
	got := readChannel(t, script.delivered(sharedChannel))
	assert.Equal(t, "eof", got.ends["lucky"])
	assert.Equal(t, "abc", got.bodies["lucky"])
	assert.Equal(t, transferInterruptedReason, got.ends["unlucky"])
	assert.Zero(t, got.after)
}

// 客户端的登记不见了一阵（续期断过）：没有交给谁的那一帧算没送到，那条流要断掉，不能等登记
// 恢复之后接着投。
func TestFanout_GivenTheClientRegistrationLapses_ThenTheTransferIsInterrupted(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	lapsed := false
	fanout := newDaemonFanout(daemonRouteForTest(), func(ctx context.Context, _ string, frame []byte) error {
		mu.Lock()
		defer mu.Unlock()
		if !lapsed && strings.Contains(string(frame), "lost") {
			lapsed = true
			return channelGone(ctx)
		}
		sent = append(sent, string(frame))
		return nil
	})
	fanout.closeRetryDelay = time.Millisecond
	t.Cleanup(fanout.close)
	for _, piece := range []string{"kept", "lost", "after"} {
		require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "s-1", []byte(piece))))
	}
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, "s-1")))

	delivered := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), sent...)
	}
	eventually(t, func() bool { return len(readChannel(t, delivered()).ends) == 1 }, "那条流没有收尾")
	got := readChannel(t, delivered())
	assert.Equal(t, transferInterruptedReason, got.ends["s-1"])
	assert.Equal(t, "kept", got.bodies["s-1"])
}

func TestFanout_GivenTheDaemonLinkEnds_ThenEveryOpenTransferIsInterrupted(t *testing.T) {
	script := &scriptedForward{}
	fanout := newLosslessFanout(t, script)
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "open", []byte("half"))))
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, dataFrame(t, "done", []byte("all"))))
	require.NoError(t, fanout.enqueue(t.Context(), sharedChannel, closedFrame(t, "done")))
	eventually(t, func() bool { return len(script.delivered(sharedChannel)) == 3 }, "帧没送到")
	fanout.close()

	eventually(t, func() bool { return len(readChannel(t, script.delivered(sharedChannel)).ends) == 2 }, "没送完的流要有收尾")
	assert.Equal(t, map[string]string{"open": transferInterruptedReason, "done": "eof"},
		readChannel(t, script.delivered(sharedChannel)).ends)
}

func TestTransferLane_GivenAStreamWasInterrupted_ThenItsLateFramesAreRefusedUntilItsOwnEnd(t *testing.T) {
	budget := newBacklogBudget(1 << 20)
	lane := newTransferLane(budget, 7, 1<<20)
	require.True(t, lane.push(transferData, "s-1", []byte("a")))
	lane.interruptAll()
	notice, ok := lane.pop()
	require.True(t, ok)
	require.True(t, notice.notice)

	lane.push(transferData, "s-1", []byte("late"))
	assert.True(t, lane.empty(), "收尾已经送出，迟到的帧还是被收下了")
	lane.push(transferClosed, "s-1", []byte("eof"))
	assert.True(t, lane.empty(), "断掉的流不能再以 eof 结束")
	assert.Empty(t, lane.streams, "两边的收尾都过去了，不该还记着这条流")
	assert.Zero(t, budget.used)
}

// Given 一条忙着的通道上有过上千条已经投空、却没等到收尾的流（设备的上行确认可能排在收尾之后）,
// When 又来一条新的流, Then 它照常收下：投空的流什么都不占，不能把通道永远占满。
func TestTransferLane_GivenManyDrainedStreams_ThenANewStreamIsStillAccepted(t *testing.T) {
	lane := newTransferLane(newBacklogBudget(ReplicaBacklogBytes), 1, LosslessBacklogBytes)
	for i := range maxStreamsPerLane {
		require.True(t, lane.push(transferData, fmt.Sprintf("s%d", i), []byte("ack")))
		_, ok := lane.pop()
		require.True(t, ok)
	}

	require.True(t, lane.push(transferData, "fresh", []byte("head")))
	frame, ok := lane.pop()
	require.True(t, ok)
	assert.Equal(t, "fresh", frame.streamID)
}

// ── 副本总上限 ──────────────────────────────────────────────────────────

// Given 一个账号在几条机器链路上开了几千条通道，全都收不动，把副本的积压灌满，When 另一个账号
// 正常聊天与下载，Then 总量不越过上限，断的都是前者，后者一帧不少。
func TestBacklogBudget_GivenOneAccountFloodsThousandsOfChannels_ThenAnotherAccountIsUntouched(t *testing.T) {
	const limit = 32 << 20
	budget := newBacklogBudget(limit)
	stuck := &scriptedForward{gate: make(chan struct{})}
	links := make([]*daemonFanout, 0, 4)
	for i := range 4 {
		route := daemonRouteForTest()
		route.AccountID, route.ConnID = 666, fmt.Sprintf("link-%d", i)
		link := newDaemonFanout(route, stuck.forward)
		link.budget, link.closeRetryDelay = budget, time.Millisecond
		links = append(links, link)
	}
	// 每条通道只占一点点，任何一处都比受害者那一处小。
	flood := dataFrame(t, "s-1", make([]byte, 16<<10))
	chatter := sessionFrame(t, 1)
	var flooding sync.WaitGroup
	for i, link := range links {
		flooding.Go(func() {
			for channel := range 1000 {
				for range 4 {
					assert.NoError(t, link.enqueue(context.Background(), fmt.Sprintf("evil-%d-%d", i, channel), flood))
					assert.NoError(t, link.enqueue(context.Background(), fmt.Sprintf("evil-%d-%d", i, channel), chatter))
				}
			}
		})
	}

	victim := &scriptedForward{gate: make(chan struct{})}
	route := daemonRouteForTest()
	link := newDaemonFanout(route, victim.forward)
	link.budget = budget
	body := strings.Repeat("v", 64<<10)
	for i := range 64 { // 4 MiB：一条流的一整个窗口
		require.NoError(t, link.enqueue(t.Context(), sharedChannel, dataFrame(t, "download", []byte(body))))
		require.NoError(t, link.enqueue(t.Context(), sharedChannel, sessionFrame(t, int64(i+1))))
	}
	require.NoError(t, link.enqueue(t.Context(), sharedChannel, closedFrame(t, "download")))
	flooding.Wait()

	budget.mu.Lock()
	assert.LessOrEqual(t, budget.used, limit+1<<20, "只有收尾通知可以越过上限")
	budget.mu.Unlock()

	close(victim.gate)
	eventually(t, func() bool { return len(victim.delivered(sharedChannel)) == 129 }, "正常账号的帧没送齐")
	got := readChannel(t, victim.delivered(sharedChannel))
	assert.Equal(t, "eof", got.ends["download"])
	assert.Len(t, got.bodies["download"], 64*len(body))
	assert.Len(t, got.seqs, 64)

	close(stuck.gate)
	for _, link := range links {
		link.close()
	}
	link.close()
	eventually(t, func() bool {
		budget.mu.Lock()
		defer budget.mu.Unlock()
		return budget.used == 0 && len(budget.accounts) == 0
	}, "通道都收了，账上还有占用")
}

func TestBacklogBudget_GivenOneAccountReachesTheLimit_ThenItsHeaviestTransferGoesBeforeItsSessionFrames(t *testing.T) {
	budget := newBacklogBudget(256 << 10)
	script := &scriptedForward{gate: make(chan struct{})}
	fanout := newLosslessFanout(t, script)
	fanout.budget = budget
	// 会话那一处（128 KiB）比哪条流都大，也不该先动它。
	for range 32 {
		require.NoError(t, fanout.enqueue(t.Context(), "chat", make([]byte, 4<<10)))
	}
	require.NoError(t, fanout.enqueue(t.Context(), "small", dataFrame(t, "small", make([]byte, 32<<10))))
	for range 20 {
		require.NoError(t, fanout.enqueue(t.Context(), "big", dataFrame(t, "big", make([]byte, 16<<10))))
	}
	close(script.gate)

	eventually(t, func() bool { return readChannel(t, script.delivered("big")).ends["big"] != "" }, "最大的那条流没有收尾")
	assert.Equal(t, transferInterruptedReason, readChannel(t, script.delivered("big")).ends["big"])
	eventually(t, func() bool { return len(script.delivered("chat")) == 32 }, "会话帧先被丢了")
	assert.Empty(t, readChannel(t, script.delivered("small")).ends, "小的那条流不该被断")
}

// 一个账号用会话帧灌满副本时也一样：丢的是它自己的积压。
func TestBacklogBudget_GivenOneAccountFloodsWithSessionFrames_ThenOnlyItsOwnBacklogIsDropped(t *testing.T) {
	budget := newBacklogBudget(1 << 20)
	flood := &scriptedForward{gate: make(chan struct{})}
	evilRoute := daemonRouteForTest()
	evilRoute.AccountID = 666
	evil := newDaemonFanout(evilRoute, flood.forward)
	evil.budget = budget
	t.Cleanup(evil.close)
	victim := &scriptedForward{gate: make(chan struct{})}
	link := newLosslessFanout(t, victim)
	link.budget = budget

	for seq := range int64(100) {
		require.NoError(t, link.enqueue(t.Context(), "chat", sessionFrame(t, seq+1)))
	}
	large := make([]byte, 64<<10)
	for i := range 200 {
		require.NoError(t, evil.enqueue(t.Context(), fmt.Sprintf("evil-%d", i), large))
	}
	budget.mu.Lock()
	assert.LessOrEqual(t, budget.used, 1<<20)
	budget.mu.Unlock()
	close(victim.gate)
	close(flood.gate)
	eventually(t, func() bool { return len(readChannel(t, victim.delivered("chat")).seqs) == 100 }, "别人的会话帧被丢了")
}

// 控制台转发连接的积压记在同一本账上：副本到顶时它整条失败，占用还清。
func TestBacklogBudget_GivenTheReplicaIsFull_ThenALosslessBacklogOfTheHeaviestAccountFails(t *testing.T) {
	budget := newBacklogBudget(64 << 10)
	heavy := newLosslessBacklog(budget, 666, 1<<20)
	light := newLosslessBacklog(budget, 7, 1<<20)
	require.True(t, heavy.Push(make([]byte, 40<<10)))
	require.True(t, light.Push(make([]byte, 10<<10)))
	require.True(t, light.Push(make([]byte, 20<<10)), "腾得出地方就该收下")

	select {
	case <-heavy.Failed():
	default:
		t.Fatal("占用最多的那处没有失败")
	}
	assert.False(t, heavy.Push([]byte("later")))
	light.Fail()
	assert.Zero(t, budget.used)
}
