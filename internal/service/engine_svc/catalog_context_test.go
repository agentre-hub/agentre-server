package engine_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"
)

// emptyCatalog 是整个包默认装的空模型资料（TestMain 装）：改写供应商的用例交回的视图要查它。
type emptyCatalog struct {
	model_catalog_svc.ModelCatalogSvc
}

func (emptyCatalog) Current(context.Context) (usagekit.Catalog, error) {
	return usagekit.Catalog{}, nil
}

func installCatalog(t *testing.T, catalog usagekit.Catalog, err error) {
	t.Helper()
	mock := mock_model_catalog_svc.NewMockModelCatalogSvc(gomock.NewController(t))
	mock.EXPECT().Current(gomock.Any()).Return(catalog, err).AnyTimes()
	model_catalog_svc.SetDefault(mock)
	t.Cleanup(func() { model_catalog_svc.SetDefault(emptyCatalog{}) })
}

var glmCatalog = usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: "glm-5.4", ContextLength: 600000}}}

func expectProviderList(t *testing.T) {
	t.Helper()
	objects := mock_sync_repo.NewMockSyncObjectRepo(gomock.NewController(t))
	sync_repo.RegisterSyncObject(objects)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindLLMProvider}).
		Return([]*sync_entity.SyncObject{{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "p1", Payload: `{"name":"P","type":"anthropic","models":[` +
			`{"model_key":"a","model_id":"glm-5.4","name":"A","enabled":true},` +
			`{"model_key":"b","model_id":"glm-5.4","name":"B","enabled":true,"context_window":1000},` +
			`{"model_key":"c","model_id":"mystery","name":"C","enabled":true}]}`}}, nil)
}

// 留空的模型带上模型资料里的长度，填过的数字原样保留；资料里没有的不猜。
func TestListProviders_GivenEmptyContextWindow_ThenCarriesCatalogueLength(t *testing.T) {
	installCatalog(t, glmCatalog, nil)
	expectProviderList(t)

	got, err := New().ListProviders(context.Background(), 7)

	require.NoError(t, err)
	models := got[0].Models
	assert.Nil(t, models[0].ContextWindow, "原样值保持「跟随」")
	assert.EqualValues(t, 600000, models[0].CatalogContextWindow)
	require.NotNil(t, models[1].ContextWindow)
	assert.EqualValues(t, 1000, *models[1].ContextWindow)
	assert.EqualValues(t, 600000, models[1].CatalogContextWindow)
	assert.Zero(t, models[2].CatalogContextWindow)
}

func TestListProviders_GivenCatalogueUnreadable_ThenStillListsWithoutLength(t *testing.T) {
	installCatalog(t, usagekit.Catalog{}, errors.New("db down"))
	expectProviderList(t)

	got, err := New().ListProviders(context.Background(), 7)

	require.NoError(t, err)
	assert.Len(t, got[0].Models, 3)
	assert.Zero(t, got[0].Models[0].CatalogContextWindow)
}

func TestContextWindows_ThenOnlyKnownModelsAreAnswered(t *testing.T) {
	installCatalog(t, glmCatalog, nil)

	got, err := ContextWindows(context.Background(), []string{"glm-5.4", "mystery", "", "claude-x[1m]"})

	require.NoError(t, err)
	assert.Equal(t, map[string]int{"glm-5.4": 600000, "claude-x[1m]": 1000000}, got)
}

func TestContextWindows_GivenCatalogueUnreadable_ThenFails(t *testing.T) {
	installCatalog(t, usagekit.Catalog{}, errors.New("db down"))

	_, err := ContextWindows(context.Background(), []string{"glm-5.4"})

	require.Error(t, err)
}
