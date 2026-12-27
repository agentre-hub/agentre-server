package sync_svc

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 派发记录的上行（规格 2026-12-22-app-panels「关联」）：没有自然键，按同步标识更新；未保存的
// 一端原样留空，之后由同一个标识补上。

func dispatchItem(syncID, dispatcher, dispatched, status string) PushItem {
	payload, _ := json.Marshal(syncwire.SessionDispatchPayload{
		DispatcherConversationID: dispatcher, DispatchedConversationID: dispatched,
		Method: syncwire.DispatchMethodAgrctlSend, Status: status, StartedAt: 1000,
	})
	return PushItem{Kind: syncwire.KindSessionDispatch, SyncID: syncID, UpdatedAt: testNow, Payload: payload}
}

// 同一对会话派发两次是两条记录，不合并；没保存的一端存成空，不补任何东西。
func TestPush_GivenDispatches_ThenEachIsKeptAndAnUnsavedEndStaysEmpty(t *testing.T) {
	ctx, _, m, svc, store := setupPushStoreTest(t)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(3)).Return(int64(9), nil)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{
		dispatchItem("d-1", "conv-1", "conv-2", syncwire.DispatchStatusCompleted),
		dispatchItem("d-2", "conv-1", "conv-2", syncwire.DispatchStatusRunning),
		dispatchItem("d-3", "conv-1", "", syncwire.DispatchStatusRunning),
	}})

	require.NoError(t, err)
	for _, res := range out.Results {
		assert.Equal(t, PushStatusAccepted, res.Status)
	}
	rows := store.snapshot()
	require.Len(t, rows, 3)
	var last syncwire.SessionDispatchPayload
	require.NoError(t, json.Unmarshal([]byte(rows[2].Payload), &last))
	assert.Empty(t, last.DispatchedConversationID)
}

// 那一端后来保存了：桌面端用同一个标识再推一次，还是那一行。
func TestPush_GivenTheOtherEndIsSavedLater_ThenTheSameRecordIsFilledIn(t *testing.T) {
	first := dispatchItem("d-1", "conv-1", "", syncwire.DispatchStatusRunning)
	ctx, _, m, svc, store := setupPushStoreTest(t, &sync_entity.SyncObject{
		ID: 5, UserID: testUserID, Kind: first.Kind, SyncID: "d-1", Version: 4, Payload: string(first.Payload)})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(9), nil)

	next := dispatchItem("d-1", "conv-1", "conv-2", syncwire.DispatchStatusCompleted)
	next.BaseVersion = 4
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{next}})

	require.NoError(t, err)
	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	rows := store.snapshot()
	require.Len(t, rows, 1)
	assert.JSONEq(t, string(next.Payload), rows[0].Payload)
}

// 任务原文是对话内容，不许经这条通道上来；两端都没保存的记录没有人看得见，也不收。会话删掉后
// 迟到的状态更新推不活墓碑。
func TestPush_GivenADispatchThatMustNotBeStored_ThenOnlyThatItemIsRejected(t *testing.T) {
	withTask := dispatchItem("bad", "conv-1", "conv-2", syncwire.DispatchStatusRunning)
	withTask.Payload = []byte(`{"task":"secret",` + string(withTask.Payload[1:]))
	for name, tc := range map[string]struct {
		item   PushItem
		reason string
	}{
		"task text":      {withTask, PushRejectReasonPayload},
		"no saved end":   {dispatchItem("bad", "", "", syncwire.DispatchStatusRunning), PushRejectReasonPayload},
		"unknown status": {dispatchItem("bad", "conv-1", "conv-2", "paused"), PushRejectReasonPayload},
		"deleted":        {dispatchItem("gone", "conv-1", "conv-2", syncwire.DispatchStatusCompleted), PushRejectReasonDeleted},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, _, m, svc, store := setupPushStoreTest(t, &sync_entity.SyncObject{
				ID: 5, UserID: testUserID, Kind: syncwire.KindSessionDispatch, SyncID: "gone", Version: 4,
				DeletedAt: testNow - 1000, Payload: `{}`})
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, gomock.Any()).Return(int64(9), nil)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{
				tc.item, dispatchItem("ok", "conv-1", "conv-2", syncwire.DispatchStatusRunning)}})

			require.NoError(t, err)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, tc.reason, out.Results[0].Reason)
			assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
			rows := store.snapshot()
			require.Len(t, rows, 2)
			assert.NotZero(t, rows[0].DeletedAt)
		})
	}
}
