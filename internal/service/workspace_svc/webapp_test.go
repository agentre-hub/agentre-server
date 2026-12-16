package workspace_svc

import (
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestListWebApps_ReturnsActiveRowsSortedAndSkipsDeleted(t *testing.T) {
	ctx, _, _ := hubtest.Database(t)
	objRepo, _, _ := setupPluginSvcTest(t)

	p1, _ := json.Marshal(syncwire.WebAppPayload{
		Name: "Zeta Calc",
		Icon: "calculator",
		HTML: "<h1>Zeta</h1>",
	})
	p2, _ := json.Marshal(syncwire.WebAppPayload{
		Name:                 "Alpha Board",
		HTML:                 "<h1>Alpha</h1>",
		OriginConversationID: "conv-1",
	})

	objRepo.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindWebApp}).Return([]*sync_entity.SyncObject{
		{SyncID: "web-1", Kind: sync_entity.KindWebApp, Version: 10, SyncUpdatedAt: 1000, Payload: string(p1)},
		{SyncID: "web-2", Kind: sync_entity.KindWebApp, Version: 12, SyncUpdatedAt: 2000, Payload: string(p2)},
		{SyncID: "web-dead", Kind: sync_entity.KindWebApp, Version: 13, DeletedAt: 1, Payload: string(p1)},
		{SyncID: "web-bad", Kind: sync_entity.KindWebApp, Version: 14, Payload: "{bad json"},
	}, nil)

	got, err := New().ListWebApps(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "web-2", got[0].SyncID)
	assert.Equal(t, "Alpha Board", got[0].Payload.Name)
	assert.Equal(t, "conv-1", got[0].Payload.OriginConversationID)
	assert.Equal(t, "web-1", got[1].SyncID)
	assert.Equal(t, "<h1>Zeta</h1>", got[1].Payload.HTML)
}

func TestDeleteWebApp_TombstonesRowAndNotifiesChannel(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, chanStub := setupPluginSvcTest(t)

	p1, _ := json.Marshal(syncwire.WebAppPayload{Name: "Calc", HTML: "<h1>Calc</h1>"})

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "web-1").Return(&sync_entity.SyncObject{
		ID:      1,
		UserID:  7,
		Kind:    sync_entity.KindWebApp,
		SyncID:  "web-1",
		Version: 5,
		Payload: string(p1),
	}, nil)
	stateRepo.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(6), nil)
	var saved *sync_entity.SyncObject
	objRepo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ any, obj *sync_entity.SyncObject) error {
		saved = obj
		return nil
	})
	mock.ExpectCommit()

	res, err := New().DeleteWebApp(ctx, 7, "web-1")
	require.NoError(t, err)
	assert.Equal(t, "web-1", res.SyncID)
	assert.Equal(t, int64(6), res.Version)
	require.NotNil(t, saved)
	assert.True(t, saved.IsDeleted())
	require.Len(t, chanStub.recordedCalls(), 1)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteWebApp_NotFoundOrWrongKindReturns404(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	objRepo, stateRepo, _ := setupPluginSvcTest(t)

	mock.ExpectBegin()
	stateRepo.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	objRepo.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plug-1").Return(&sync_entity.SyncObject{
		UserID: 7,
		Kind:   sync_entity.KindPlugin,
		SyncID: "plug-1",
	}, nil)
	mock.ExpectRollback()

	_, err := New().DeleteWebApp(ctx, 7, "plug-1")
	require.Error(t, err)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, code.OrgObjectNotFound, httpErr.Code)
	require.NoError(t, mock.ExpectationsWereMet())
}
