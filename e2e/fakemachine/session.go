package main

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

const (
	modeInsert    = "insert"
	modeAfterTurn = "after_turn"
	modeNow       = "now"

	stateWaitingStep = "waiting_step"
	stateAfterTurn   = "after_turn"
	stateSent        = "sent"

	scopeUndelivered = "undelivered"

	fakeTurnReply = "好的，我继续。"
)

var (
	errSteerNotFound = &rpcerror.Error{Code: rpcerror.CodeRuntimeSteerNotFound, Message: "steer not found"}
	errNoActiveTurn  = &rpcerror.Error{Code: rpcerror.CodeRuntimeNoActiveTurn, Message: "no active turn"}
)

// sessionSpec 是经控制端口打开的一条运行中会话。不打开就没有会话，审阅用例只看投递记录。
type sessionSpec struct {
	ConversationID string `json:"conversation_id"`
	AgentSyncID    string `json:"agent_sync_id"`
	Title          string `json:"title"`
	UserText       string `json:"user_text"`
}

type queuedSteer struct {
	id         string
	text       string
	blocks     []*agentrewire.StoredBlock
	images     []*agentrewire.ImageBlock
	mode       string
	source     string
	sourceName string
}

// fakeSession 只演送达方式这一段：排队、改方式、领取、轮末为排着的消息自开一轮，停下时把它们留在
// 「未发送」。每次变化都把完整的队列发给挂上来的页面。
// 它没有步骤可言，插入当前轮的消息会一直等到这一轮结束。所有字段由 machineState.mu 保护。
type fakeSession struct {
	spec        sessionSpec
	hostRunID   string
	running     bool
	autonomous  bool
	queue       []queuedSteer
	undelivered []queuedSteer
	revision    uint64
	claims      map[string]*agentrewire.RuntimeCancelSteerResponse
	log         []*agentrewire.DurableNotification
	conns       []*protorpc.Conn
}

func (s *machineState) openSession(spec sessionSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.session = &fakeSession{
		spec: spec, hostRunID: s.hostRunID, claims: map[string]*agentrewire.RuntimeCancelSteerResponse{},
	}
	s.session.startTurn(spec.UserText)
}

// finishTurn 让当前一轮正常结束；还排着的消息由机器自己开下一轮送出去。
func (s *machineState) finishTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == nil || !s.session.running {
		return
	}
	s.session.endTurn(&agentrewire.RunResultDoneNotification{})
	if queued := s.session.queue; len(queued) > 0 {
		s.session.queue = nil
		s.session.openQueuedTurn(queued)
		s.session.queueChanged()
	}
}

func (s *machineState) findSession(conversationID string) *fakeSession {
	if s.session != nil && s.session.spec.ConversationID == conversationID {
		return s.session
	}
	return nil
}

// startTurn 收下空闲时发来的一条消息。
func (s *fakeSession) startTurn(text string) {
	s.running, s.autonomous = true, false
	s.event(&agentrewire.RuntimeEventNotification{
		Event: &agentrewire.RuntimeEventNotification_UserMessage{UserMessage: &agentrewire.UserMessage{Text: text}},
	})
	s.reply(fakeTurnReply)
}

func (s *fakeSession) lifecycle() string {
	if s.running {
		return "running"
	}
	return "idle"
}

func (s *fakeSession) latestSeq() int64 { return int64(len(s.log)) }

func (s *fakeSession) summary(fingerprint string) *agentrewire.SessionSummary {
	return &agentrewire.SessionSummary{
		ConversationId: s.spec.ConversationID, PeerFingerprint: fingerprint, Title: s.spec.Title,
		AgentSyncId: s.spec.AgentSyncID, BackendType: "claudecode", LifecycleState: s.lifecycle(),
		LatestSeq: s.latestSeq(), LastMessageAt: time.Now().UnixMilli(),
	}
}

// emit 给通知编号、落进回放日志，再广播给挂上来的页面。
func (s *fakeSession) emit(n *agentrewire.RpcNotification) {
	seq := s.latestSeq() + 1
	switch p := n.Payload.(type) {
	case *agentrewire.RpcNotification_RuntimeEvent:
		p.RuntimeEvent.Seq = seq
	case *agentrewire.RpcNotification_AutonomousTurnEvent:
		p.AutonomousTurnEvent.Seq = seq
	case *agentrewire.RpcNotification_AutonomousTurnStarted:
		p.AutonomousTurnStarted.Seq = seq
	case *agentrewire.RpcNotification_RunResultDone:
		p.RunResultDone.Seq = seq
	case *agentrewire.RpcNotification_AutonomousTurnDone:
		p.AutonomousTurnDone.Seq = seq
	}
	s.log = append(s.log, &agentrewire.DurableNotification{Seq: seq, Payload: n, Createtime: time.Now().UnixMilli()})
	s.conns = slices.DeleteFunc(s.conns, func(c *protorpc.Conn) bool { return c.Notify(n) != nil })
}

func (s *fakeSession) event(e *agentrewire.RuntimeEventNotification) {
	e.ConversationId = s.spec.ConversationID
	if s.autonomous {
		s.emit(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_AutonomousTurnEvent{AutonomousTurnEvent: e}})
		return
	}
	s.emit(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{RuntimeEvent: e}})
}

func (s *fakeSession) reply(text string) {
	s.event(&agentrewire.RuntimeEventNotification{
		Event: &agentrewire.RuntimeEventNotification_TextDelta{TextDelta: &agentrewire.TextDelta{Text: text}},
	})
}

func (s *fakeSession) endTurn(done *agentrewire.RunResultDoneNotification) {
	s.running = false
	done.ConversationId = s.spec.ConversationID
	if s.autonomous {
		s.emit(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_AutonomousTurnDone{AutonomousTurnDone: done}})
		return
	}
	s.emit(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RunResultDone{RunResultDone: done}})
}

func (s *fakeSession) openQueuedTurn(queued []queuedSteer) {
	s.running, s.autonomous = true, true
	started := &agentrewire.AutonomousTurnStartedNotification{
		ConversationId: s.spec.ConversationID, Trigger: "queued_message",
	}
	for _, q := range queued {
		started.Queued = append(started.Queued, &agentrewire.ConsumedSteer{QueuedId: q.id, Text: q.text, Images: q.images})
	}
	s.emit(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_AutonomousTurnStarted{AutonomousTurnStarted: started}})
	for _, q := range queued {
		if q.text != "" {
			s.event(&agentrewire.RuntimeEventNotification{
				Event: &agentrewire.RuntimeEventNotification_UserMessage{UserMessage: &agentrewire.UserMessage{Text: q.text}},
			})
		}
		for i, image := range q.images {
			img := proto.Clone(image).(*agentrewire.ImageBlock)
			img.StartsMessage = q.text == "" && i == 0
			s.event(&agentrewire.RuntimeEventNotification{Event: &agentrewire.RuntimeEventNotification_Image{Image: img}})
		}
	}
	s.reply(fakeTurnReply)
}

// queueSnapshot 是此刻完整的队列，没有号，不进回放日志。
func (s *fakeSession) queueSnapshot() *agentrewire.RpcNotification {
	queue := &agentrewire.MessageQueueNotification{
		ConversationId: s.spec.ConversationID, HostRunId: s.hostRunID, Revision: s.revision,
	}
	for _, q := range s.queue {
		queue.Queued = append(queue.Queued, s.queuedMessage(q))
	}
	for _, q := range s.undelivered {
		m := s.queuedMessage(q)
		m.State, m.CanSendNow, m.CanSwitchMode = "", false, false
		queue.Undelivered = append(queue.Undelivered, m)
	}
	return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_MessageQueue{MessageQueue: queue}}
}

func (s *fakeSession) queuedMessage(q queuedSteer) *agentrewire.QueuedMessage {
	receipt := s.receipt(q)
	return &agentrewire.QueuedMessage{
		QueuedId: q.id, Text: q.text, ImageCount: int32(len(q.images)), //nolint:gosec // 几张图
		SourceDevice: q.source, SourceDeviceName: q.sourceName,
		Mode: receipt.GetMode(), State: receipt.GetState(), Cancellable: receipt.GetCancellable(),
		CanSendNow: receipt.GetCanSendNow(), CanSwitchMode: receipt.GetCancellable(),
	}
}

func (s *fakeSession) queueChanged() {
	s.revision++
	n := s.queueSnapshot()
	s.conns = slices.DeleteFunc(s.conns, func(c *protorpc.Conn) bool { return c.Notify(n) != nil })
}

func (s *fakeSession) receipt(q queuedSteer) *agentrewire.RuntimeSteerResponse {
	state := map[string]string{modeInsert: stateWaitingStep, modeAfterTurn: stateAfterTurn, modeNow: stateSent}[q.mode]
	return &agentrewire.RuntimeSteerResponse{
		QueuedId: q.id, Cancellable: q.mode != modeNow, Mode: q.mode, State: state, CanSendNow: q.mode != modeNow,
	}
}

// steer 收下或改一条排队消息。「立即」以被打断结束当前轮，随即为它自己开一轮。
func (s *fakeSession) steer(req *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
	if !s.running {
		return nil, errNoActiveTurn
	}
	at := slices.IndexFunc(s.queue, func(q queuedSteer) bool { return q.id == req.GetQueuedId() })
	if req.GetChangeMode() {
		if at < 0 {
			return nil, errSteerNotFound
		}
	} else {
		images, err := steerImages(req.GetUserBlocks())
		if err != nil {
			return nil, err
		}
		s.queue = append(s.queue, queuedSteer{
			id: req.GetQueuedId(), text: req.GetText(), blocks: req.GetUserBlocks(), images: images,
			source: req.GetSourceDevice(), sourceName: req.GetSourceDeviceName(),
		})
		at = len(s.queue) - 1
	}
	s.queue[at].mode = defaultString(req.GetMode(), modeInsert)
	q := s.queue[at]
	if q.mode == modeNow {
		s.queue = slices.Delete(s.queue, at, at+1)
		s.endTurn(&agentrewire.RunResultDoneNotification{Preempted: true})
		s.openQueuedTurn([]queuedSteer{q})
	}
	s.queueChanged()
	resp := s.receipt(q)
	if !req.GetChangeMode() {
		resp.QueueRevision = s.revision
	}
	return resp, nil
}

// cancelSteer 撤回一条（没有领取号），或把消息的完整内容交给领取它的那一处。同一个领取号重试交回同一份。
func (s *fakeSession) cancelSteer(req *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
	if known := s.claims[req.GetClaimId()]; known != nil {
		return known, nil
	}
	from, ids := &s.queue, req.GetQueuedIds()
	if req.GetClaimId() == "" {
		ids = []string{req.GetQueuedId()}
	} else if req.GetScope() == scopeUndelivered {
		from = &s.undelivered
	}
	resp := &agentrewire.RuntimeCancelSteerResponse{}
	*from = slices.DeleteFunc(slices.Clone(*from), func(q queuedSteer) bool {
		if len(ids) > 0 && !slices.Contains(ids, q.id) {
			return false
		}
		resp.Removed = append(resp.Removed, q.id)
		if req.GetClaimId() != "" && !req.GetDiscard() {
			resp.Contents = append(resp.Contents, &agentrewire.ClaimedMessage{QueuedId: q.id, Text: q.text, UserBlocks: q.blocks})
		}
		return true
	})
	if len(resp.Removed) == 0 && len(ids) > 0 && req.GetScope() != scopeUndelivered {
		return nil, errSteerNotFound
	}
	if req.GetClaimId() != "" {
		s.claims[req.GetClaimId()] = resp
	}
	s.queueChanged()
	return resp, nil
}

func steerImages(blocks []*agentrewire.StoredBlock) ([]*agentrewire.ImageBlock, error) {
	var images []*agentrewire.ImageBlock
	for _, block := range blocks {
		if block.GetType() != "image" {
			continue
		}
		var data struct {
			MediaType string `json:"media_type"`
			Source    struct {
				Inline []byte `json:"inline"`
			} `json:"source"`
		}
		if err := json.Unmarshal(block.GetData(), &data); err != nil {
			return nil, rpcerror.ErrInvalidParams
		}
		images = append(images, &agentrewire.ImageBlock{
			MediaType: data.MediaType,
			Source:    &agentrewire.BlobSource{Inline: data.Source.Inline},
		})
	}
	return images, nil
}

// onSession 注册一个只对打开着的那条会话有意义的方法，锁内执行。
func onSession[Req interface {
	proto.Message
	GetConversationId() string
}, Resp proto.Message](
	reg *protorpc.Registry, state *machineState, method agentrewire.RpcMethod,
	newRequest func() Req, handle func(context.Context, *fakeSession, Req) (Resp, error),
) {
	protorpc.RegisterMethod(reg, uint32(method), newRequest, func(ctx context.Context, req Req) (Resp, error) {
		state.mu.Lock()
		defer state.mu.Unlock()
		session := state.findSession(req.GetConversationId())
		if session == nil {
			var none Resp
			return none, errNoActiveTurn
		}
		return handle(ctx, session, req)
	})
}

func registerSessionMethods(reg *protorpc.Registry, state *machineState) {
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_SESSION_LIST),
		func() *agentrewire.SessionListRequest { return &agentrewire.SessionListRequest{} },
		func(_ context.Context, _ *agentrewire.SessionListRequest) (*agentrewire.SessionListResponse, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			if state.session == nil {
				return &agentrewire.SessionListResponse{}, nil
			}
			return &agentrewire.SessionListResponse{
				Sessions: []*agentrewire.SessionSummary{state.session.summary(state.fingerprint)}, Total: 1,
			}, nil
		},
	)
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CAPABILITIES),
		func() *agentrewire.RuntimeCapabilitiesRequest { return &agentrewire.RuntimeCapabilitiesRequest{} },
		func(_ context.Context, _ *agentrewire.RuntimeCapabilitiesRequest) (*agentrewire.RuntimeCapabilitiesResponse, error) {
			return &agentrewire.RuntimeCapabilitiesResponse{Delivery: &agentrewire.DeliveryProfile{
				Modes: []string{modeInsert, modeAfterTurn, modeNow}, WithdrawInserted: true, Receipts: true, ImagesMidTurn: true,
			}}, nil
		},
	)
	onSession(reg, state, agentrewire.RpcMethod_RPC_METHOD_SESSION_ATTACH,
		func() *agentrewire.SessionAttachRequest { return &agentrewire.SessionAttachRequest{} },
		func(ctx context.Context, s *fakeSession, _ *agentrewire.SessionAttachRequest) (*agentrewire.SessionAttachResponse, error) {
			if conn := protorpc.ConnFromContext(ctx); conn != nil && !slices.Contains(s.conns, conn) {
				s.conns = append(s.conns, conn)
				if err := conn.Notify(s.queueSnapshot()); err != nil {
					return nil, err
				}
			}
			return &agentrewire.SessionAttachResponse{
				ConversationId: s.spec.ConversationID, BackendType: "claudecode",
				LifecycleState: s.lifecycle(), LatestSeq: s.latestSeq(),
			}, nil
		})
	onSession(reg, state, agentrewire.RpcMethod_RPC_METHOD_SESSION_PULL,
		func() *agentrewire.SessionPullRequest { return &agentrewire.SessionPullRequest{} },
		func(_ context.Context, s *fakeSession, req *agentrewire.SessionPullRequest) (*agentrewire.SessionPullResponse, error) {
			// 整份日志一页给完：它只有几十帧。
			from := min(max(req.GetCursor(), 0), s.latestSeq())
			return &agentrewire.SessionPullResponse{
				Notifications: slices.Clone(s.log[from:]), Cursor: s.latestSeq(), OldestSeq: 1,
			}, nil
		})
	onSession(reg, state, agentrewire.RpcMethod_RPC_METHOD_SESSION_PENDING_WAITERS,
		func() *agentrewire.SessionPendingWaitersRequest { return &agentrewire.SessionPendingWaitersRequest{} },
		func(context.Context, *fakeSession, *agentrewire.SessionPendingWaitersRequest) (*agentrewire.SessionPendingWaitersResponse, error) {
			return &agentrewire.SessionPendingWaitersResponse{}, nil
		})
	onSession(reg, state, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_CANCEL_STEER,
		func() *agentrewire.RuntimeCancelSteerRequest { return &agentrewire.RuntimeCancelSteerRequest{} },
		func(_ context.Context, s *fakeSession, req *agentrewire.RuntimeCancelSteerRequest) (*agentrewire.RuntimeCancelSteerResponse, error) {
			return s.cancelSteer(req)
		})
	onSession(reg, state, agentrewire.RpcMethod_RPC_METHOD_RUNTIME_ABORT,
		func() *agentrewire.RuntimeAbortRequest { return &agentrewire.RuntimeAbortRequest{} },
		func(_ context.Context, s *fakeSession, _ *agentrewire.RuntimeAbortRequest) (*agentrewire.RuntimeAbortResponse, error) {
			if !s.running {
				return nil, errNoActiveTurn
			}
			undelivered := len(s.queue)
			s.undelivered = append(s.undelivered, s.queue...)
			s.queue = nil
			s.queueChanged()
			s.endTurn(&agentrewire.RunResultDoneNotification{
				StopErrorMessage: "aborted", StopErrorCode: rpcerror.CodeRuntimeAborted,
			})
			return &agentrewire.RuntimeAbortResponse{Undelivered: int32(undelivered)}, nil //nolint:gosec // 几条消息
		})
}
