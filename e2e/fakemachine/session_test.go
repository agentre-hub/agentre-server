package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

const testConversation = "11111111-1111-7111-8111-111111111111"

// sessionRig 是一条打开着的运行中会话，连同页面那一侧收到的通知。
type sessionRig struct {
	state  *machineState
	caller wirecall.Caller
	notes  chan *agentrewire.RpcNotification
	// queues 是排队快照，单独一路：它们没有号，与轮次帧的先后不在断言里。
	queues chan *agentrewire.MessageQueueNotification
}

func newSessionRig(t *testing.T) *sessionRig {
	t.Helper()
	state := newMachineState("fp-session", "")
	state.openSession(sessionSpec{
		ConversationID: testConversation, AgentSyncID: "agent-1", Title: "重构登录页", UserText: "先看看",
	})
	clientCh, serverCh := newPipePair()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = clientCh.Close()
		_ = serverCh.Close()
	})
	clientReg := protorpc.NewRegistry()
	rig := &sessionRig{
		state: state, notes: make(chan *agentrewire.RpcNotification, 32),
		queues: make(chan *agentrewire.MessageQueueNotification, 32),
	}
	clientReg.SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		if queue := n.GetMessageQueue(); queue != nil {
			rig.queues <- queue
			return nil
		}
		rig.notes <- n
		return nil
	})
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverCh), newRegistry(state).Clone())
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientCh), clientReg)
	go server.Serve(ctx)
	go client.Serve(ctx)
	rig.caller = wirecall.On(client)
	if _, err := wirecall.SessionAttach(ctx, rig.caller, &agentrewire.SessionAttachRequest{ConversationId: testConversation}); err != nil {
		t.Fatalf("SessionAttach: %v", err)
	}
	return rig
}

func (r *sessionRig) next(t *testing.T) *agentrewire.RpcNotification {
	t.Helper()
	select {
	case n := <-r.notes:
		return n
	case <-time.After(5 * time.Second):
		t.Fatal("no notification arrived")
		return nil
	}
}

// queue 是下一份快照：各列的编号，以及快照本身。
func (r *sessionRig) queue(t *testing.T) (queued, undelivered []string, snapshot *agentrewire.MessageQueueNotification) {
	t.Helper()
	select {
	case snapshot = <-r.queues:
	case <-time.After(5 * time.Second):
		t.Fatal("no queue snapshot arrived")
	}
	for _, m := range snapshot.GetQueued() {
		queued = append(queued, m.GetQueuedId())
	}
	for _, m := range snapshot.GetUndelivered() {
		undelivered = append(undelivered, m.GetQueuedId())
	}
	return queued, undelivered, snapshot
}

func (r *sessionRig) claim(t *testing.T, req *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
	t.Helper()
	req.ConversationId = testConversation
	return wirecall.RuntimeCancelSteer(context.Background(), r.caller, req)
}

func (r *sessionRig) steer(t *testing.T, req *agentrewire.RuntimeSteerRequest) *agentrewire.RuntimeSteerResponse {
	t.Helper()
	req.ConversationId = testConversation
	resp, err := wirecall.RuntimeSteer(context.Background(), r.caller, req)
	if err != nil {
		t.Fatalf("RuntimeSteer: %v", err)
	}
	return resp
}

func codeOf(err error) int32 {
	var rpcErr *rpcerror.Error
	if errors.As(err, &rpcErr) {
		return rpcErr.Code
	}
	return 0
}

func imageBlock() *agentrewire.StoredBlock {
	return &agentrewire.StoredBlock{
		Type: "image", Data: []byte(`{"media_type":"image/png","source":{"inline":"cG5n"}}`),
	}
}

func TestSessionListsAsRunningAndReplaysItsTranscript(t *testing.T) {
	rig := newSessionRig(t)
	ctx := context.Background()

	list, err := wirecall.SessionList(ctx, rig.caller, &agentrewire.SessionListRequest{})
	if err != nil || len(list.GetSessions()) != 1 {
		t.Fatalf("SessionList = %+v, %v; want the opened session", list, err)
	}
	if got := list.GetSessions()[0]; got.GetLifecycleState() != "running" || got.GetAgentSyncId() != "agent-1" {
		t.Fatalf("summary = %+v", got)
	}
	page, err := wirecall.SessionPull(ctx, rig.caller, &agentrewire.SessionPullRequest{ConversationId: testConversation, Limit: 50})
	if err != nil || len(page.GetNotifications()) == 0 {
		t.Fatalf("SessionPull = %+v, %v", page, err)
	}
	if got := page.GetNotifications()[0].GetPayload().GetRuntimeEvent().GetUserMessage().GetText(); got != "先看看" {
		t.Fatalf("first frame = %q, want the user message", got)
	}
	caps, err := wirecall.RuntimeCapabilities(ctx, rig.caller, &agentrewire.RuntimeCapabilitiesRequest{ConversationId: testConversation})
	if err != nil || len(caps.GetDelivery().GetModes()) != 3 {
		t.Fatalf("RuntimeCapabilities = %+v, %v; want all three delivery modes", caps, err)
	}
}

func TestSteerHoldsTheMessageUntilTheTurnEndsThenOpensATurnForIt(t *testing.T) {
	rig := newSessionRig(t)

	resp := rig.steer(t, &agentrewire.RuntimeSteerRequest{
		QueuedId: "q1", Text: "再看看这张图", Mode: "after_turn", UserBlocks: []*agentrewire.StoredBlock{imageBlock()},
	})
	if resp.GetMode() != "after_turn" || resp.GetState() != "after_turn" || !resp.GetCancellable() || !resp.GetCanSendNow() {
		t.Fatalf("receipt = %+v", resp)
	}
	msgs := rig.state.snapshotMessages()
	if len(msgs) != 1 || msgs[0].Mode != "after_turn" || msgs[0].Images != 1 {
		t.Fatalf("recorded = %+v, want mode and image count", msgs)
	}

	rig.state.finishTurn()
	if rig.next(t).GetRunResultDone() == nil {
		t.Fatal("the running turn should end first")
	}
	started := rig.next(t).GetAutonomousTurnStarted()
	if q := started.GetQueued(); len(q) != 1 || q[0].GetQueuedId() != "q1" {
		t.Fatalf("started = %+v, want the queued message it answers", started)
	}
	if got := rig.next(t).GetAutonomousTurnEvent().GetUserMessage().GetText(); got != "再看看这张图" {
		t.Fatalf("user message = %q", got)
	}
	if img := rig.next(t).GetAutonomousTurnEvent().GetImage(); string(img.GetSource().GetInline()) != "png" || img.GetStartsMessage() {
		t.Fatalf("image = %+v", img)
	}
}

func TestSteerNowEndsTheRunningTurnAsPreempted(t *testing.T) {
	rig := newSessionRig(t)
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "等会儿", Mode: "after_turn"})
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Mode: "now", ChangeMode: true})

	if done := rig.next(t).GetRunResultDone(); !done.GetPreempted() {
		t.Fatalf("done = %+v, want preempted", done)
	}
	if q := rig.next(t).GetAutonomousTurnStarted().GetQueued(); len(q) != 1 || q[0].GetText() != "等会儿" {
		t.Fatalf("queued = %+v", q)
	}
}

func TestCancelSteerRemovesItOnceAndRefusesAfterwards(t *testing.T) {
	rig := newSessionRig(t)
	ctx := context.Background()
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "不要了"})

	req := &agentrewire.RuntimeCancelSteerRequest{ConversationId: testConversation, QueuedId: "q1"}
	resp, err := wirecall.RuntimeCancelSteer(ctx, rig.caller, req)
	if err != nil || len(resp.GetRemoved()) != 1 {
		t.Fatalf("RuntimeCancelSteer = %+v, %v", resp, err)
	}
	if _, err = wirecall.RuntimeCancelSteer(ctx, rig.caller, req); codeOf(err) != rpcerror.CodeRuntimeSteerNotFound {
		t.Fatalf("second withdrawal = %v, want steer not found", err)
	}
	_, err = wirecall.RuntimeSteer(ctx, rig.caller, &agentrewire.RuntimeSteerRequest{
		ConversationId: testConversation, QueuedId: "q1", Mode: "now", ChangeMode: true,
	})
	if codeOf(err) != rpcerror.CodeRuntimeSteerNotFound {
		t.Fatalf("changing a withdrawn message = %v, want steer not found", err)
	}
}

func TestAbortEndsTheTurnAndKeepsQueuedMessagesUnsent(t *testing.T) {
	rig := newSessionRig(t)
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "停之前排的", Mode: "after_turn"})
	if _, err := wirecall.RuntimeAbort(context.Background(), rig.caller, &agentrewire.RuntimeAbortRequest{ConversationId: testConversation}); err != nil {
		t.Fatalf("RuntimeAbort: %v", err)
	}
	if done := rig.next(t).GetRunResultDone(); done.GetStopErrorCode() != rpcerror.CodeRuntimeAborted || done.GetStopErrorMessage() == "" {
		t.Fatalf("done = %+v, want the stop reported as an abort", done)
	}
	list, err := wirecall.SessionList(context.Background(), rig.caller, &agentrewire.SessionListRequest{})
	if err != nil || list.GetSessions()[0].GetLifecycleState() != "idle" {
		t.Fatalf("SessionList = %+v, %v; want idle", list, err)
	}
	if _, err = wirecall.RuntimeRun(context.Background(), rig.caller, &agentrewire.RuntimeRunRequest{ConversationId: testConversation, UserText: "再来"}); err != nil {
		t.Fatalf("RuntimeRun: %v", err)
	}
	if got := rig.next(t).GetRuntimeEvent().GetUserMessage().GetText(); got != "再来" {
		t.Fatalf("next turn opens with %q", got)
	}
	_ = rig.next(t)
	select {
	case n := <-rig.notes:
		t.Fatalf("stopping must not send the queued message, got %+v", n)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestQueueSnapshotsFollowEveryChangeAndNameWhoSentTheMessage(t *testing.T) {
	rig := newSessionRig(t)
	if queued, undelivered, first := rig.queue(t); len(queued)+len(undelivered) != 0 || first.GetHostRunId() == "" {
		t.Fatalf("attaching must send the current (empty) queue, got %+v", first)
	}

	resp := rig.steer(t, &agentrewire.RuntimeSteerRequest{
		QueuedId: "q1", Text: "看图", UserBlocks: []*agentrewire.StoredBlock{imageBlock()},
		SourceDevice: "fp-web", SourceDeviceName: "Browser",
	})
	queued, _, snapshot := rig.queue(t)
	if len(queued) != 1 || queued[0] != "q1" || resp.GetQueueRevision() != snapshot.GetRevision() {
		t.Fatalf("snapshot = %+v, reply = %+v", snapshot, resp)
	}
	m := snapshot.GetQueued()[0]
	if m.GetText() != "看图" || m.GetImageCount() != 1 || m.GetSourceDevice() != "fp-web" || m.GetMode() != modeInsert ||
		m.GetState() != stateWaitingStep || !m.GetCancellable() || !m.GetCanSendNow() || !m.GetCanSwitchMode() {
		t.Fatalf("message = %+v", m)
	}

	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Mode: modeAfterTurn, ChangeMode: true})
	_, _, changed := rig.queue(t)
	if changed.GetRevision() <= snapshot.GetRevision() || changed.GetQueued()[0].GetMode() != modeAfterTurn {
		t.Fatalf("after the mode change = %+v", changed)
	}

	rig.state.finishTurn()
	if queued, undelivered, _ := rig.queue(t); len(queued)+len(undelivered) != 0 {
		t.Fatalf("a delivered message must leave the queue, got %v / %v", queued, undelivered)
	}
}

func TestClaimHandsTheContentOverOnceAndAnswersARetryTheSame(t *testing.T) {
	rig := newSessionRig(t)
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "看图", UserBlocks: []*agentrewire.StoredBlock{imageBlock()}})

	claim := &agentrewire.RuntimeCancelSteerRequest{ClaimId: "c1", Scope: "queued", QueuedIds: []string{"q1"}}
	for range 2 {
		resp, err := rig.claim(t, claim)
		if err != nil || len(resp.GetRemoved()) != 1 || len(resp.GetContents()) != 1 {
			t.Fatalf("claim = %+v, %v", resp, err)
		}
		if got := resp.GetContents()[0]; got.GetQueuedId() != "q1" || got.GetText() != "看图" || len(got.GetUserBlocks()) != 1 {
			t.Fatalf("content = %+v", got)
		}
	}
	_, err := rig.claim(t, &agentrewire.RuntimeCancelSteerRequest{ClaimId: "c2", Scope: "queued", QueuedIds: []string{"q1"}})
	if codeOf(err) != rpcerror.CodeRuntimeSteerNotFound {
		t.Fatalf("another claim = %v, want steer not found", err)
	}
}

func TestAbortMovesTheQueueToUndeliveredWhereItCanBeClaimed(t *testing.T) {
	rig := newSessionRig(t)
	rig.steer(t, &agentrewire.RuntimeSteerRequest{QueuedId: "q1", Text: "停之前排的"})
	resp, err := wirecall.RuntimeAbort(context.Background(), rig.caller, &agentrewire.RuntimeAbortRequest{ConversationId: testConversation})
	if err != nil || resp.GetUndelivered() != 1 {
		t.Fatalf("RuntimeAbort = %+v, %v; want one undelivered message", resp, err)
	}
	_, _, _ = rig.queue(t)
	_, _, _ = rig.queue(t)
	queued, undelivered, snapshot := rig.queue(t)
	if len(queued) != 0 || len(undelivered) != 1 || snapshot.GetUndelivered()[0].GetState() != "" {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	got, err := rig.claim(t, &agentrewire.RuntimeCancelSteerRequest{ClaimId: "c1", Scope: "undelivered", Discard: true})
	if err != nil || len(got.GetRemoved()) != 1 || len(got.GetContents()) != 0 {
		t.Fatalf("discard = %+v, %v; want it removed without its content", got, err)
	}
	if _, undelivered, _ = rig.queue(t); len(undelivered) != 0 {
		t.Fatalf("undelivered = %v after the discard", undelivered)
	}
}
