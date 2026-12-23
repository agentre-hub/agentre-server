package model_price_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo/mock_activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const userID = int64(7)

type mocks struct {
	object  *mock_sync_repo.MockSyncObjectRepo
	state   *mock_sync_repo.MockSyncStateRepo
	tokens  *mock_activity_repo.MockTokenDailyRepo
	catalog *mock_model_catalog_svc.MockModelCatalogSvc
	// broadcasts 是广播过的版本号。
	broadcasts []int64
}

func setup(t *testing.T) *mocks {
	t.Helper()
	ctrl := gomock.NewController(t)
	m := &mocks{
		object:  mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		state:   mock_sync_repo.NewMockSyncStateRepo(ctrl),
		tokens:  mock_activity_repo.NewMockTokenDailyRepo(ctrl),
		catalog: mock_model_catalog_svc.NewMockModelCatalogSvc(ctrl),
	}
	sync_repo.RegisterSyncObject(m.object)
	sync_repo.RegisterSyncState(m.state)
	activity_repo.RegisterTokenDaily(m.tokens)
	prev := model_catalog_svc.ModelCatalog()
	model_catalog_svc.SetDefault(m.catalog)
	orgwrite.SetBroadcaster(func(_ context.Context, id, version int64) {
		assert.Equal(t, userID, id)
		m.broadcasts = append(m.broadcasts, version)
	})
	t.Cleanup(func() {
		model_catalog_svc.SetDefault(prev)
		orgwrite.SetBroadcaster(nil)
	})
	return m
}

// writeCtx 备好一次直写事务：Begin、Commit 或 Rollback，账号序列锁归 mock。
func (m *mocks) writeCtx(t *testing.T, commit bool) context.Context {
	t.Helper()
	ctx, _, sql := hubtest.Database(t)
	sql.ExpectBegin()
	if commit {
		sql.ExpectCommit()
	} else {
		sql.ExpectRollback()
	}
	m.state.EXPECT().LockAccountSeq(gomock.Any(), userID).Return(nil)
	t.Cleanup(func() { assert.NoError(t, sql.ExpectationsWereMet()) })
	return ctx
}

func (m *mocks) live(rows ...*sync_entity.SyncObject) {
	m.object.EXPECT().FindLiveByNaturalKeys(gomock.Any(), userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, keys []sync_repo.NaturalKey) (map[sync_repo.NaturalKey]*sync_entity.SyncObject, error) {
			out := map[sync_repo.NaturalKey]*sync_entity.SyncObject{}
			for _, key := range keys {
				for _, row := range rows {
					if key.Kind == row.Kind && key.ScopeSyncID == row.ScopeSyncID && key.AgentredFingerprint == "" {
						out[key] = row
					}
				}
			}
			return out, nil
		})
}

func (m *mocks) saved(version int64) *sync_entity.SyncObject {
	got := new(sync_entity.SyncObject)
	m.state.EXPECT().NextVersion(gomock.Any(), userID, int64(1)).Return(version, nil)
	m.object.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, obj *sync_entity.SyncObject) error { *got = *obj; return nil })
	return got
}

func draft(input, output float64) usagekit.PriceDraft {
	return usagekit.PriceDraft{Input: &input, Output: &output}
}

func priceRow(syncID, provider, name, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID: 3, UserID: userID, Kind: syncwire.KindModelPrice, SyncID: syncID, Version: 4,
		ScopeSyncID: sync_entity.ModelPriceKey(provider, name), Payload: payload,
	}
}

func TestSave_GivenNoLiveRow_ThenCreatesOneAndBroadcasts(t *testing.T) {
	m := setup(t)
	ctx := m.writeCtx(t, true)
	m.live()
	got := m.saved(12)

	err := ModelPrice().Save(ctx, SaveInput{UserID: userID, ProviderKey: " relay", Name: "gpt-6-astra", Price: draft(1.5, 7)})

	require.NoError(t, err)
	assert.Equal(t, syncwire.KindModelPrice, got.Kind)
	assert.NotEmpty(t, got.SyncID)
	assert.Equal(t, sync_entity.ModelPriceKey("relay", "gpt-6-astra"), got.ScopeSyncID)
	assert.Empty(t, got.AgentredFingerprint)
	assert.Zero(t, got.DeletedAt)
	assert.JSONEq(t, `{"provider_key":"relay","name":"gpt-6-astra","input":1.5,"output":7}`, got.Payload)
	require.NoError(t, syncwire.RequirePayloadFields(got.Kind, []byte(got.Payload)))
	assert.Equal(t, []int64{12}, m.broadcasts)
}

// 改一条已有的：同一行、同一个同步标识；清掉的缓存格从正文里消失，不认识的键保留。
func TestSave_GivenLiveRow_ThenUpdatesItInPlace(t *testing.T) {
	m := setup(t)
	ctx := m.writeCtx(t, true)
	m.live(priceRow("mp-A", "relay", "gpt-6-astra",
		`{"provider_key":"relay","name":"gpt-6-astra","input":9,"output":9,"cache_read":1,"later":9007199254740993}`))
	got := m.saved(13)

	err := ModelPrice().Save(ctx, SaveInput{UserID: userID, ProviderKey: "relay", Name: "gpt-6-astra", Price: draft(1, 2)})

	require.NoError(t, err)
	assert.Equal(t, "mp-A", got.SyncID)
	assert.JSONEq(t, `{"provider_key":"relay","name":"gpt-6-astra","input":1,"output":2,"later":9007199254740993}`, got.Payload)
	assert.Contains(t, got.Payload, `"later":9007199254740993`, "大整数不能经浮点数走样")
}

func TestSave_GivenNewSeriesAlreadyThere_ThenRefused(t *testing.T) {
	m := setup(t)
	ctx := m.writeCtx(t, false)
	m.live(priceRow("mp-A", "relay", "gpt-6*", `{}`))

	err := ModelPrice().Save(ctx, SaveInput{UserID: userID, ProviderKey: "relay", Name: "GPT-6*", Price: draft(1, 2), Add: true})

	var invalid *usagekit.FieldError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, usagekit.FieldError{Field: usagekit.FieldName, Reason: ReasonDuplicate}, *invalid)
	assert.Empty(t, m.broadcasts)
}

// 不合法时指出字段，一次库都不碰。
func TestSave_GivenInvalidPrice_ThenNamesTheField(t *testing.T) {
	setup(t)
	bad := 10_001.0
	for field, in := range map[usagekit.Field]SaveInput{
		usagekit.FieldOutput: {Name: "m", Price: draft(1, bad)},
		usagekit.FieldInput:  {Name: "m", Price: draft(-1, 1)},
		usagekit.FieldName:   {Name: "*", Price: draft(1, 1)},
	} {
		var invalid *usagekit.FieldError
		require.ErrorAs(t, ModelPrice().Save(context.Background(), in), &invalid)
		assert.Equal(t, field, invalid.Field)
	}
}

func TestClear_ThenTombstonesTheLiveRow(t *testing.T) {
	m := setup(t)
	ctx := m.writeCtx(t, true)
	m.live(priceRow("mp-A", "relay", "gpt-6-astra", `{"input":1}`))
	got := m.saved(14)

	require.NoError(t, ModelPrice().Clear(ctx, userID, " relay ", "openai/GPT-6-Astra"))

	assert.Equal(t, "mp-A", got.SyncID)
	assert.Positive(t, got.DeletedAt)
	assert.Equal(t, []int64{14}, m.broadcasts)
}

func TestClear_GivenNothingThere_ThenNoWrite(t *testing.T) {
	m := setup(t)
	ctx := m.writeCtx(t, true)
	m.live()

	require.NoError(t, ModelPrice().Clear(ctx, userID, "relay", "gpt-6-astra"))
	assert.Empty(t, m.broadcasts)
}

func stored(kind, syncID string, createtime int64, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{UserID: userID, Kind: kind, SyncID: syncID, Createtime: createtime, Payload: payload}
}

func price(provider, name, input string) *sync_entity.SyncObject {
	return stored(syncwire.KindModelPrice, provider+name, 0,
		`{"provider_key":"`+provider+`","name":"`+name+`","input":`+input+`,"output":2}`)
}

func TestCustomPrices_ThenTheAccountsPricesForTheBillingRules(t *testing.T) {
	m := setup(t)
	m.object.EXPECT().ListByKinds(gomock.Any(), userID, []string{syncwire.KindModelPrice}).Return(
		[]*sync_entity.SyncObject{price("relay", "m-2", "3"), price("", "m-1", "1"),
			stored(syncwire.KindModelPrice, "broken", 0, `{}`)}, nil)

	got, err := ModelPrice().CustomPrices(context.Background(), userID)

	require.NoError(t, err)
	assert.Equal(t, []usagekit.CustomPrice{
		{ProviderKey: "", Name: "m-1", Price: usagekit.Price{Input: 1_000_000, Output: 2_000_000}},
		{ProviderKey: "relay", Name: "m-2", Price: usagekit.Price{Input: 3_000_000, Output: 2_000_000}},
	}, got)
}

var official = usagekit.Price{Input: 5_000_000, Output: 25_000_000}

// account 摆出一个账号：一家现存供应商、几条自定义价、用过的模型与官方价。
func (m *mocks) account() {
	m.object.EXPECT().ListByKinds(gomock.Any(), userID,
		[]string{syncwire.KindLLMProvider, syncwire.KindModelPrice}).Return([]*sync_entity.SyncObject{
		stored(syncwire.KindLLMProvider, "relay", 1, `{"name":"Relay","api_key":"sealed","models":[`+
			`{"model_id":"claude-opus-5","enabled":true},{"model_id":"claude-off","enabled":false}]}`),
		price("relay", "claude-*", "2"),
		price("relay", "claude-sonnet-5", "3"),
		price("gone", "solo-*", "4"),
	}, nil)
	m.tokens.EXPECT().ListUsedModels(gomock.Any(), userID).Return(
		[]activity_repo.UsedModel{
			{ProviderKey: "relay", ModelKey: "Claude-Opus-5-20261001"},
			{ProviderKey: "relay", ModelKey: "claude-sonnet-5"},
			{ProviderKey: "relay", ModelKey: "mystery"},
			{ProviderKey: "", ModelKey: "claude-opus-5"},
			{ProviderKey: "", ModelKey: ""},
		}, nil)
	m.catalog.EXPECT().Current(gomock.Any()).Return(usagekit.Catalog{Models: []usagekit.ModelEntry{
		{Name: "claude-opus-5", Prices: []usagekit.DatedPrice{{EffectiveFrom: "2026-01-01", Price: official}}},
		{Name: "claude-sonnet-5", Prices: []usagekit.DatedPrice{{EffectiveFrom: "2026-01-01", Price: official}}},
	}}, nil).AnyTimes()
}

func custom(input usagekit.Rate) *usagekit.Price {
	return &usagekit.Price{Input: input, Output: 2_000_000}
}

func TestList_ThenGroupsByProviderWithEverythingResolved(t *testing.T) {
	m := setup(t)
	m.account()

	got, err := ModelPrice().List(context.Background(), userID)

	require.NoError(t, err)
	assert.Equal(t, []PriceGroup{
		{Provider: Provider{Key: "relay", Name: "Relay"}, Rows: []PriceRow{
			{Name: "claude-*", Series: true, Covers: 1, Source: usagekit.SourceCustom, Price: custom(2_000_000), Clearable: true},
			{Name: "claude-opus-5", Source: usagekit.SourceCustom, PricedBy: "claude-*", Price: custom(2_000_000)},
			{Name: "claude-sonnet-5", Source: usagekit.SourceCustom, Price: custom(3_000_000), Clearable: true,
				AfterClear: usagekit.SourceCustom},
			{Name: "mystery", Source: usagekit.SourceUnpriced},
		}},
		{Provider: Provider{Key: "gone", Kind: ProviderDeleted}, Rows: []PriceRow{
			{Name: "solo-*", Series: true, Source: usagekit.SourceCustom, Price: custom(4_000_000), Clearable: true},
		}},
		{Provider: Provider{Kind: ProviderNone}, Rows: []PriceRow{
			{Name: "claude-opus-5", Source: usagekit.SourceOfficial, Price: &official},
		}},
	}, got)
}

// 是不是系列看整理之后的名字：厂商前缀里的 * 会被去掉，剩下的是一个普通模型名，计价按它算，
// 列表也得把它列成单独定价的那个模型。
func TestList_AWildcardInTheVendorPrefixIsNotASeries(t *testing.T) {
	m := setup(t)
	m.object.EXPECT().ListByKinds(gomock.Any(), userID, gomock.Any()).Return(
		[]*sync_entity.SyncObject{price("relay", "any*/claude-opus-5", "2")}, nil)
	m.tokens.EXPECT().ListUsedModels(gomock.Any(), userID).Return(nil, nil)
	m.catalog.EXPECT().Current(gomock.Any()).Return(usagekit.Catalog{}, nil)

	got, err := ModelPrice().List(context.Background(), userID)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, []PriceRow{{Name: "claude-opus-5", Source: usagekit.SourceCustom, Price: custom(2_000_000),
		Clearable: true, AfterClear: usagekit.SourceUnpriced}}, got[0].Rows)
}

func TestPreviewSeries(t *testing.T) {
	t.Run("写法不合法时不读库", func(t *testing.T) {
		setup(t)
		got, err := ModelPrice().PreviewSeries(context.Background(), PreviewInput{UserID: userID, Pattern: "abc"})
		require.NoError(t, err)
		assert.Equal(t, usagekit.ReasonNoWildcard, got.Problem)
	})
	t.Run("同一家已有相同的一条", func(t *testing.T) {
		m := setup(t)
		m.account()
		got, err := ModelPrice().PreviewSeries(context.Background(),
			PreviewInput{UserID: userID, ProviderKey: "relay", Pattern: "Claude-*"})
		require.NoError(t, err)
		assert.Equal(t, ReasonDuplicate, got.Problem)
	})
	t.Run("写法太宽", func(t *testing.T) {
		setup(t)
		got, err := ModelPrice().PreviewSeries(context.Background(), PreviewInput{UserID: userID, Pattern: "*s*"})
		require.NoError(t, err)
		assert.Equal(t, usagekit.ReasonTooBroad, got.Problem)
	})
}

// 分清会用上、单独定过价、归更具体系列的三组；正在编辑的那个模型也算进本组。
func TestPreviewSeries_Lists(t *testing.T) {
	m := setup(t)
	m.account()
	got, err := ModelPrice().PreviewSeries(context.Background(),
		PreviewInput{UserID: userID, ProviderKey: "relay", Pattern: "cl*5", Model: "cl-new-5"})
	require.NoError(t, err)
	assert.Equal(t, &SeriesPreview{
		Applies: []string{"cl-new-5"}, OwnPriced: []string{"claude-sonnet-5"}, OtherSeries: []string{"claude-opus-5"},
	}, got)
}
