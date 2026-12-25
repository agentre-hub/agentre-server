package sync_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 会话关联的上行（规格 2026-12-22-app-panels「关联」）：账号内自然键由服务端从载荷算出，
// 算不出的单条拒收，同一对只留一行，删任务时它的关联一并落墓碑。

func linkItem(syncID, conversationID, issueSyncID string) PushItem {
	return PushItem{
		Kind: syncwire.KindSessionIssueLink, SyncID: syncID, UpdatedAt: testNow,
		ScopeSyncID: "client-supplied", AgentredFingerprint: "client-fp",
		Payload: []byte(`{"conversation_id":"` + conversationID + `","issue_sync_id":"` + issueSyncID + `"}`),
	}
}

func storedLink(id int64, syncID, conversationID, issueSyncID string, version int64) *sync_entity.SyncObject {
	item := linkItem(syncID, conversationID, issueSyncID)
	return &sync_entity.SyncObject{
		ID: id, UserID: testUserID, Kind: item.Kind, SyncID: syncID, Version: version,
		ScopeSyncID: syncwire.SessionIssueLinkKey(conversationID, issueSyncID), Payload: string(item.Payload),
	}
}

// 两台设备各自关联了同一对：后推上来的留下，先前那行落墓碑，墓碑的版本号在胜者之前——接收端
// 按版本升序落地，任何一刻都不会见到两行存活的同一对。
func TestPush_GivenTheSamePairLinkedTwice_ThenTheLaterOneWinsAndTheTombstoneComesFirst(t *testing.T) {
	ctx, _, m, svc, store := setupPushStoreTest(t, storedLink(55, "link-A", "conv-1", "issue-1", 4))
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(2)).Return(int64(9), nil)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{
		linkItem("link-B", "conv-1", "issue-1"), linkItem("link-C", "conv-1", "issue-2"),
	}})

	require.NoError(t, err)
	assert.Equal(t, "link-A", out.Results[0].MergedSyncID)
	assert.Equal(t, PushStatusAccepted, out.Results[1].Status, "同一条会话的另一个任务是另一个键")
	rows := map[string]sync_entity.SyncObject{}
	for _, row := range store.snapshot() {
		rows[row.SyncID] = row
	}
	assert.NotZero(t, rows["link-A"].DeletedAt)
	assert.Less(t, rows["link-A"].Version, rows["link-B"].Version)
	assert.Zero(t, rows["link-B"].DeletedAt)
	assert.Equal(t, syncwire.SessionIssueLinkKey("conv-1", "issue-1"), rows["link-B"].ScopeSyncID, "不采信上行带来的键")
	assert.Empty(t, rows["link-B"].AgentredFingerprint)
}

func TestPush_GivenALinkWithoutBothIdentifiers_ThenOnlyThatItemIsRejected(t *testing.T) {
	extra := linkItem("bad", "conv-1", "issue-1")
	extra.Payload = []byte(`{"conversation_id":"conv-1","issue_sync_id":"issue-1","cwd":"/srv"}`)
	notText := linkItem("bad", "conv-1", "issue-1")
	notText.Payload = []byte(`{"conversation_id":1,"issue_sync_id":"issue-1"}`)
	for name, bad := range map[string]PushItem{
		"no session": linkItem("bad", "", "issue-1"),
		"no issue":   linkItem("bad", "conv-1", ""),
		"extra key":  extra,
		"not a text": notText,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, _, m, svc, store := setupPushStoreTest(t)
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{bad, linkItem("ok", "conv-1", "issue-1")}})

			require.NoError(t, err)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
			require.Len(t, store.snapshot(), 1)
			assert.Equal(t, "ok", store.snapshot()[0].SyncID)
		})
	}
}

// 取消关联是墓碑：旧副本推不活它；再关联用新的同步标识，照常存活。
func TestPush_GivenALinkWasRemoved_ThenOnlyANewIdentifierLinksItAgain(t *testing.T) {
	removed := storedLink(55, "link-A", "conv-1", "issue-1", 4)
	removed.DeletedAt = testNow - 1000
	ctx, _, m, svc, store := setupPushStoreTest(t, removed)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(2)).Return(int64(9), nil)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{
		linkItem("link-A", "conv-1", "issue-1"), linkItem("link-B", "conv-1", "issue-1"),
	}})

	require.NoError(t, err)
	assert.Equal(t, PushRejectReasonDeleted, out.Results[0].Reason)
	assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
	assert.NotZero(t, store.snapshot()[0].DeletedAt)
}

// 设备推上来任务的删除：控制台刚建、那台设备还没拉到的关联也在同一个事务里落墓碑，
// 广播带的是它们用掉的最高版本号。
func TestPush_GivenAnIssueIsDeleted_ThenItsSessionLinksAreTombstonedInTheSameTransaction(t *testing.T) {
	ctx, txLog, m, svc := setupSyncTxTest(t)
	onlineDevice(m)
	stub := registerAccountChanStub(t)
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 3, UserID: testUserID, Kind: syncwire.KindIssue, SyncID: "issue-1", Version: 2, Payload: `{}`,
	})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)
	m.object.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{syncwire.KindSessionIssueLink}).
		Return([]*sync_entity.SyncObject{
			storedLink(55, "link-A", "conv-1", "issue-1", 4), storedLink(56, "link-B", "conv-1", "issue-2", 5),
		}, nil)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(11), nil)
	m.object.EXPECT().Tombstone(gomock.Any(), int64(55), int64(11), gomock.Any()).Return(int64(1), nil)

	_, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{{Kind: syncwire.KindIssue, SyncID: "issue-1", BaseVersion: 2, DeletedAt: testNow}}})

	require.NoError(t, err)
	assert.Equal(t, []string{"BEGIN", "COMMIT"}, txLog.Events())
	require.Len(t, stub.recordedCalls(), 1)
	assert.Equal(t, int64(11), stub.recordedCalls()[0].version)
}
