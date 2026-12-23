package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/wireview"
)

func TestConversationFramesReadBackAsOneTurnInOrder(t *testing.T) {
	var in conversationInput
	require.NoError(t, json.Unmarshal([]byte(
		`{"conversation_id":"c-1","title":"t","turns":[{"user":"ask","assistant":"answer"}]}`), &in))

	frames, err := conversationFrames(42, absentMachine("run"), in, 1234)
	require.NoError(t, err)

	var got []string
	for i, f := range frames {
		assert.Equal(t, int64(i+1), f.Seq)
		assert.Equal(t, int64(42), f.UserID)
		assert.Equal(t, "webe2e-absent-run", f.PeerFingerprint)
		method, params, err := wireview.DecodeStoredFrame(f.Payload)
		require.NoError(t, err)
		var body struct {
			Seq   int64 `json:"seq"`
			Event struct {
				Kind string `json:"kind"`
				Text string `json:"text"`
			} `json:"event"`
		}
		require.NoError(t, json.Unmarshal(params, &body))
		assert.Equal(t, f.Seq, body.Seq)
		got = append(got, method+" "+body.Event.Kind+" "+body.Event.Text)
	}
	assert.Equal(t, []string{
		"runtime.event user_message ask",
		"runtime.event text_delta answer",
		"runtime.runResultDone  ",
	}, got)

	_, err = conversationFrames(42, "m", conversationInput{ConversationID: "c-1"}, 1234)
	assert.Error(t, err)
}
