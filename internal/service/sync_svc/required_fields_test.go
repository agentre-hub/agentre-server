package sync_svc

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 同步载荷的必填字段（规格 2026-11-30「server 与控制台」）：推上来的条目缺了只拒这一条，明确
// 的空值照收；墓碑本来就不带正文，不受影响。

// Given 一条有效条目缺必填字段（键不在、为 null，或整份没有正文）When 与一条正常的一起推
// Then 只有它被拒，原因是载荷不合法，正常的那条照常落库。
func TestPush_GivenALiveItemWithoutItsRequiredFields_ThenOnlyThatItemIsRejected(t *testing.T) {
	cases := map[string]PushItem{
		"project without the default device":    {Kind: syncwire.KindProject, Payload: []byte(`{"name":"x"}`)},
		"department with a null default engine": {Kind: syncwire.KindDepartment, Payload: []byte(`{"name":"x","default_engine_profile_sync_id":null}`)},
		"agent without the constraint mode":     {Kind: syncwire.KindAgent, Payload: []byte(`{"memory_enabled":true,"engine":{"exec_constraint":{}}}`)},
		"issue without the device":              {Kind: syncwire.KindIssue, Payload: []byte(`{"title":"x"}`)},
		"provider without reach":                {Kind: syncwire.KindLLMProvider, Payload: []byte(`{"name":"x","api_key":""}`)},
		"project without a payload":             {Kind: syncwire.KindProject},
		"provider without a payload":            {Kind: syncwire.KindLLMProvider},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)
			expectFindMany(m)
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, gomock.Any()).Return(int64(9), nil).AnyTimes()
			var saved []*sync_entity.SyncObject
			captureCreateBatch(m, &saved)
			bad.SyncID, bad.UpdatedAt = "bad", testNow

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{bad, projectItem("good", 0)}})

			require.NoError(t, err)
			require.Len(t, out.Results, 2)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
			assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
			require.Len(t, saved, 1)
			assert.Equal(t, "good", saved[0].SyncID)
		})
	}
}

// Given 每种有必填字段的对象各删一行，且都不带正文 When 推上来 Then 全部落成墓碑。
func TestPush_GivenDeletionsWithoutAPayload_ThenRequiredFieldsDoNotApply(t *testing.T) {
	var items []PushItem
	for _, kind := range []string{syncwire.KindProject, syncwire.KindDepartment, syncwire.KindAgent, syncwire.KindIssue, syncwire.KindLLMProvider} {
		items = append(items, PushItem{Kind: kind, SyncID: "gone-" + kind, UpdatedAt: testNow, DeletedAt: testNow})
	}
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(len(items))).Return(int64(len(items)), nil)
	var saved []*sync_entity.SyncObject
	captureCreateBatch(m, &saved)
	// 删任务连带它的会话关联，这里一条都没有。
	m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{syncwire.KindSessionIssueLink}).Return(nil, nil)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: items})

	require.NoError(t, err)
	require.Len(t, saved, len(items))
	for i, item := range items {
		assert.Equal(t, PushStatusAccepted, out.Results[i].Status, item.Kind)
		assert.Equal(t, testNow, saved[i].DeletedAt, item.Kind)
	}
}
