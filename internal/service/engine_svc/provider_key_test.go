package engine_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 规格 2026-11-25「凭据 › server」：供应商 key 以应用层加密后存储，加密密钥来自 server
// 配置。控制台读写对调用方透明——视图上的掩码尾四位、租约用的 openedProvider 都来自
// 解开的明文（引擎快照不带 key，见 snapshot_test.go）——而落进 sync_objects 的只有密文。

const (
	testEncryptionKey  = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64("0123456789abcdef0123456789abcdef")
	otherEncryptionKey = "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=" // base64("fedcba9876543210fedcba9876543210")
)

func mustKeys(raw string) *providerkey.Cipher {
	c, err := providerkey.ParseKey(raw)
	if err != nil || c == nil {
		panic("engine_svc test: bad encryption key")
	}
	return c
}

// TestMain 给整个包装上加密密钥：控制台的每一条供应商写路径都要加密，没配密钥的那几条
// 用例自己摘掉它（withoutEncryptionKey）。
func TestMain(m *testing.M) {
	providerkey.SetDefault(mustKeys(testEncryptionKey))
	model_catalog_svc.SetDefault(emptyCatalog{})
	os.Exit(m.Run())
}

func withoutEncryptionKey(t *testing.T) {
	t.Helper()
	providerkey.SetDefault(nil)
	t.Cleanup(func() { providerkey.SetDefault(mustKeys(testEncryptionKey)) })
}

// opened 解开存着的载荷，交回明文形态，供断言「存进去的就是这份正文」。
func opened(t *testing.T, row *sync_entity.SyncObject) string {
	t.Helper()
	require.NotNil(t, row)
	out, err := providerkey.OpenPayload(providerkey.Default(), providerkey.Ref{UserID: row.UserID, SyncID: row.SyncID}, row.Payload)
	require.NoError(t, err)
	return out
}

func sealedFor(t *testing.T, userID int64, syncID, payload string) string {
	t.Helper()
	out, err := providerkey.SealPayload(providerkey.Default(), providerkey.Ref{UserID: userID, SyncID: syncID}, payload)
	require.NoError(t, err)
	return out
}

// assertStoredSealed 判存着的 api_key 是密文、库里不出现明文 plain。
func assertStoredSealed(t *testing.T, row *sync_entity.SyncObject, plain string) {
	t.Helper()
	require.NotNil(t, row)
	assert.NotContains(t, row.Payload, plain, "库里不落明文")
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &doc))
	stored, _ := doc["api_key"].(string)
	assert.True(t, providerkey.IsSealed(stored), "存着的 api_key 是密文")
}

const storedProviderPlain = `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old","default_model_key":"","enabled":true,"models":[],"reach":{"mode":"any"}}`

func providerMocks(t *testing.T) (*mock_sync_repo.MockSyncObjectRepo, *mock_sync_repo.MockSyncStateRepo) {
	t.Helper()
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	return objects, states
}

func captureProviderSave(objects *mock_sync_repo.MockSyncObjectRepo, states *mock_sync_repo.MockSyncStateRepo, saved **sync_entity.SyncObject) {
	allowSeqLock(states)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		cp := *row
		*saved = &cp
		return nil
	})
}

func TestCreateProvider_ThenStoresTheAPIKeyEncrypted(t *testing.T) {
	objects, states := providerMocks(t)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
	})

	require.NoError(t, err)
	assertStoredSealed(t, saved, "sk-secret")
	assert.Equal(t, "sk-secret", payloadString(t, opened(t, saved), "api_key"))
	assert.Equal(t, "cret", got.MaskedTail, "视图的掩码尾四位来自明文")
}

// 没配加密密钥：新建带 key 的供应商失败，一行都不写、一个号都不取——不退回明文存储。
func TestCreateProvider_GivenNoEncryptionKey_ThenFailsWithoutSaving(t *testing.T) {
	withoutEncryptionKey(t)
	providerMocks(t) // 没有任何 EXPECT：取号、落库都不该发生。

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
	})

	assert.ErrorIs(t, err, providerkey.ErrNotConfigured)
}

func TestListProviders_GivenEncryptedKey_ThenMaskedTailComesFromThePlaintext(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindLLMProvider}).Return([]*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedFor(t, 7, "anthropic-main", storedProviderPlain)},
	}, nil)

	got, err := New().ListProviders(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "-old", got[0].MaskedTail)
}

// 配置里的密钥打不开库里的密文（换了密钥、密文被改过）：如实失败，不拿密文的尾四位
// 冒充掩码。
func TestListProviders_GivenCiphertextTheConfiguredKeyCannotOpen_ThenFails(t *testing.T) {
	objects, _ := providerMocks(t)
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, storedProviderPlain)
	require.NoError(t, err)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindLLMProvider}).Return([]*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign},
	}, nil)

	_, err = New().ListProviders(context.Background(), 7)

	assert.ErrorIs(t, err, providerkey.ErrUnopenable)
}

// 改名不带 key：存着的 key 原样保留（解开再加密，换一个 nonce），掩码占位符照样认得出。
func TestUpdateProvider_GivenEncryptedStoredKey_ThenKeepsItEncrypted(t *testing.T) {
	for name, apiKey := range map[string]string{"empty key": "", "masked placeholder": "••••-old"} {
		t.Run(name, func(t *testing.T) {
			objects, states := providerMocks(t)
			objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
				ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
				Payload: sealedFor(t, 7, "anthropic-main", storedProviderPlain),
			}, nil)
			var saved *sync_entity.SyncObject
			captureProviderSave(objects, states, &saved)

			ctx, _ := hubtest.TxDatabase(t)
			got, err := New().UpdateProvider(ctx, ProviderWriteInput{
				UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2"), APIKey: stringPtr(apiKey),
			})

			require.NoError(t, err)
			assertStoredSealed(t, saved, "sk-old")
			assert.Equal(t, "sk-old", payloadString(t, opened(t, saved), "api_key"))
			assert.Equal(t, "Anthropic 2", got.Name)
			assert.Equal(t, "-old", got.MaskedTail)
		})
	}
}

// 存着的 key 不是密文：按数据损坏处理，与打不开的密文一样。列表、改写都失败而不落库，
// 租约不发放，错误里没有那串值。
func TestProviderReads_GivenStoredKeyThatIsNotCiphertext_ThenFailWithoutExposingIt(t *testing.T) {
	stored := func() *sync_entity.SyncObject {
		return &sync_entity.SyncObject{
			ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: storedProviderPlain,
		}
	}
	for name, call := range map[string]func(ctx context.Context, objects *mock_sync_repo.MockSyncObjectRepo) error{
		"list": func(ctx context.Context, objects *mock_sync_repo.MockSyncObjectRepo) error {
			objects.EXPECT().ListByKinds(gomock.Any(), int64(7), gomock.Any()).Return([]*sync_entity.SyncObject{stored()}, nil)
			out, err := New().ListProviders(ctx, 7)
			assert.Nil(t, out)
			return err
		},
		"update": func(ctx context.Context, objects *mock_sync_repo.MockSyncObjectRepo) error {
			objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(stored(), nil)
			out, err := New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2")})
			assert.Nil(t, out)
			return err
		},
		"lease": func(ctx context.Context, objects *mock_sync_repo.MockSyncObjectRepo) error {
			objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(stored(), nil)
			out, err := openedProvider(ctx, 7, "anthropic-main")
			assert.Empty(t, out)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			objects, states := providerMocks(t)
			allowSeqLock(states) // 没有 NextVersion / Save 的 EXPECT：一行都不写。
			logs := hubtest.Logs(t)
			ctx, _ := hubtest.TxDatabase(t)

			err := call(ctx, objects)

			require.ErrorIs(t, err, providerkey.ErrUnopenable)
			assert.NotContains(t, err.Error(), "sk-old")
			assertNotLogged(t, logs, "sk-old")
		})
	}
}

func assertNotLogged(t *testing.T, logs *observer.ObservedLogs, secret string) {
	t.Helper()
	require.NotZero(t, logs.Len(), "这次失败要留下日志")
	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message+fmt.Sprint(entry.ContextMap()), secret)
	}
}

func TestUpdateProvider_GivenNewAPIKey_ThenStoresTheNewKeyEncrypted(t *testing.T) {
	objects, states := providerMocks(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", storedProviderPlain),
	}, nil)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "anthropic-main", APIKey: stringPtr("sk-new-1234")})

	require.NoError(t, err)
	assertStoredSealed(t, saved, "sk-new-1234")
	assert.Equal(t, "sk-new-1234", payloadString(t, opened(t, saved), "api_key"))
	assert.Equal(t, "1234", got.MaskedTail)
}

// 存着的密文打不开：改写整体失败、不落库，绝不拿一段打不开的密文去覆盖。
func TestUpdateProvider_GivenStoredKeyTheConfiguredKeyCannotOpen_ThenFailsWithoutSaving(t *testing.T) {
	objects, states := providerMocks(t)
	allowSeqLock(states)
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, storedProviderPlain)
	require.NoError(t, err)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign,
	}, nil)

	ctx, _ := hubtest.TxDatabase(t)
	_, err = New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2")})

	assert.ErrorIs(t, err, providerkey.ErrUnopenable)
}

// 单模型端点走同一条加锁骨架：改模型不碰 key，key 照旧以密文存着、解得开。
func TestUpdateProviderModel_GivenEncryptedKey_ThenKeyStaysEncryptedAndIntact(t *testing.T) {
	objects, states := providerMocks(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", twoModelProviderPayload()),
	}, nil)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	enabled := false
	got, err := New().UpdateProviderModel(ctx, ModelWriteInput{UserID: 7, ProviderKey: "anthropic-main", ModelKey: "m1", Enabled: &enabled})

	require.NoError(t, err)
	assertStoredSealed(t, saved, "sk-secret")
	assert.Equal(t, "sk-secret", payloadString(t, opened(t, saved), "api_key"))
	assert.Equal(t, "cret", got.MaskedTail)
}

// openedProvider 是 server 上取一把 key 明文的那一处（租约从这里拿）。
func TestOpenedProvider_GivenEncryptedKey_ThenReturnsThePlaintext(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedFor(t, 7, "anthropic-main", storedProviderPlain),
	}, nil)

	got, err := openedProvider(context.Background(), 7, "anthropic-main")

	require.NoError(t, err)
	assert.Equal(t, "sk-old", got.APIKey)
}

func TestOpenedProvider_GivenNoSuchLiveProvider_ThenProviderNotFound(t *testing.T) {
	cases := map[string]*sync_entity.SyncObject{
		"missing":        nil,
		"tombstoned":     {UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: `{}`, DeletedAt: 1},
		"not a provider": {UserID: 7, Kind: sync_entity.KindAgent, SyncID: "anthropic-main", Payload: `{"name":"a"}`},
	}
	for name, row := range cases {
		t.Run(name, func(t *testing.T) {
			objects, _ := providerMocks(t)
			objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(row, nil)

			_, err := openedProvider(context.Background(), 7, "anthropic-main")

			assert.Equal(t, code.EngineProviderNotFound, engineErrorCode(t, err))
		})
	}
}

func TestOpenedProvider_GivenCiphertextTheConfiguredKeyCannotOpen_ThenFails(t *testing.T) {
	objects, _ := providerMocks(t)
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, storedProviderPlain)
	require.NoError(t, err)
	objects.EXPECT().Find(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign,
	}, nil)

	_, err = openedProvider(context.Background(), 7, "anthropic-main")

	assert.ErrorIs(t, err, providerkey.ErrUnopenable)
}

// 删除只落墓碑、用不着明文：配置里的密钥打不开存着的密文时照样删得掉，墓碑里留着原样的
// 密文。
func TestDeleteProvider_GivenCiphertextTheConfiguredKeyCannotOpen_ThenStillTombstonesKeepingTheCiphertext(t *testing.T) {
	objects, states := providerMocks(t)
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, storedProviderPlain)
	require.NoError(t, err)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign,
	}, nil)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	require.NoError(t, New().DeleteProvider(ctx, 7, "anthropic-main"))

	assert.True(t, saved.IsDeleted())
	assert.Equal(t, foreign, saved.Payload)
}
