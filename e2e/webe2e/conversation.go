package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/wireview"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
)

// conversationInput 是要写入账号的一条已镜像的对话。
type conversationInput struct {
	ConversationID string `json:"conversation_id"`
	Title          string `json:"title"`
	Turns          []struct {
		User      string `json:"user"`
		Assistant string `json:"assistant"`
	} `json:"turns"`
}

// absentMachine 是承载这条对话的机器的指纹；本轮账号里没有这台设备。
func absentMachine(runID string) string { return "webe2e-absent-" + runID }

// runConversation 把标准输入里的对话写成镜像落库后的样子：保存名单、摘要与逐帧转录，编码与
// 仓储都用 mirror_svc 用的那一套。
func runConversation(args []string, stdin io.Reader) error {
	st, err := openStores("conversation", "run id used at seed time", args)
	if err != nil {
		return err
	}
	defer func() { _ = st.rc.Close() }()
	var in conversationInput
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return fmt.Errorf("decode conversation: %w", err)
	}
	ids, err := runUserIDs(st.gdb, st.runID)
	if err != nil {
		return err
	}
	if len(ids) != 1 {
		return fmt.Errorf("run has %d users, want 1", len(ids))
	}

	now := time.Now().UnixMilli()
	machine := absentMachine(st.runID)
	frames, err := conversationFrames(ids[0], machine, in, now)
	if err != nil {
		return err
	}
	ctx := db.WithContextDB(context.Background(), st.gdb)
	if err := agent_session_repo.NewSave().Save(ctx, &agent_session_entity.SessionSave{
		UserID: ids[0], ConversationID: in.ConversationID,
		DeviceFingerprint: machine, PeerFingerprint: machine,
		FollowedAt: now, Createtime: now, Updatetime: now,
	}); err != nil {
		return fmt.Errorf("save conversation: %w", err)
	}
	if err := agent_session_repo.NewSummary().UpsertSummary(ctx, &agent_session_entity.SessionSummary{
		UserID: ids[0], ConversationID: in.ConversationID, PeerFingerprint: machine,
		Title: in.Title, BackendType: "claudecode", LatestSeq: int64(len(frames)),
		LastMessageAt: now, Createtime: now, Updatetime: now,
	}); err != nil {
		return fmt.Errorf("write summary: %w", err)
	}
	if err := agent_session_repo.NewDurableFrame().WriteFrames(ctx, frames); err != nil {
		return fmt.Errorf("write frames: %w", err)
	}
	return emit(map[string]any{"conversation_id": in.ConversationID, "frames": len(frames)})
}

func conversationFrames(userID int64, machine string, in conversationInput, at int64) ([]*agent_session_entity.DurableFrame, error) {
	if in.ConversationID == "" || len(in.Turns) == 0 {
		return nil, errors.New("conversation_id and at least one turn are required")
	}
	var frames []*agent_session_entity.DurableFrame
	add := func(build func(seq int64) *agentrewire.RpcNotification) error {
		seq := int64(len(frames)) + 1
		payload, err := wireview.EncodeStoredFrame(build(seq))
		if err != nil {
			return fmt.Errorf("encode frame %d: %w", seq, err)
		}
		frames = append(frames, &agent_session_entity.DurableFrame{
			UserID: userID, ConversationID: in.ConversationID, PeerFingerprint: machine,
			Seq: seq, Payload: payload, Createtime: at,
		})
		return nil
	}
	event := func(fill func(*agentrewire.RuntimeEventNotification)) func(int64) *agentrewire.RpcNotification {
		return func(seq int64) *agentrewire.RpcNotification {
			n := &agentrewire.RuntimeEventNotification{ConversationId: in.ConversationID, Seq: seq}
			fill(n)
			return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RuntimeEvent{RuntimeEvent: n}}
		}
	}
	for _, turn := range in.Turns {
		for _, build := range []func(int64) *agentrewire.RpcNotification{
			event(func(n *agentrewire.RuntimeEventNotification) {
				n.Event = &agentrewire.RuntimeEventNotification_UserMessage{UserMessage: &agentrewire.UserMessage{Text: turn.User}}
			}),
			event(func(n *agentrewire.RuntimeEventNotification) {
				n.Event = &agentrewire.RuntimeEventNotification_TextDelta{TextDelta: &agentrewire.TextDelta{Text: turn.Assistant}}
			}),
			func(seq int64) *agentrewire.RpcNotification {
				return &agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_RunResultDone{
					RunResultDone: &agentrewire.RunResultDoneNotification{ConversationId: in.ConversationID, Seq: seq},
				}}
			},
		} {
			if err := add(build); err != nil {
				return nil, err
			}
		}
	}
	return frames, nil
}
