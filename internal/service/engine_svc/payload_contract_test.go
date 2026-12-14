package engine_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 这一组钉住控制台写出去的载荷与共享契约 syncwire 的关系。
//
// 引擎配置（engine_profile）与供应商（llm_provider，规格 backend-config-sync 问题 6，S3）
// 都改为**按 JSON 键合并**：只改请求涉及的键，存着的其它键——含本仓 pin 的契约还
// 不认识的键——原样保留；供应商的 models 数组同理，不带 Models 的写入连那个键都不碰，
// 数组里每个模型元素服务端不认识的键因此也原样活下来。这两组因此比的是 JSON 语义
// （键集与取值，assert.JSONEq），不是结构体重编码后的字节序——map 编码的键序本就
// 与 syncwire 结构体的字段声明顺序不同。

func contractJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// 供应商同理：内嵌的模型行也归契约（LLMProviderModel），控制台写出去的
// llm_provider 载荷与桌面端逐字一致。
func TestUpdateProvider_ThenWritesExactlyTheSharedContractEncoding(t *testing.T) {
	stored := syncwire.LLMProviderPayload{
		Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.anthropic.com",
		APIKey: "sk-secret", DefaultModelKey: "sonnet", Enabled: true,
		Models: []syncwire.LLMProviderModel{
			{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true, ContextWindow: 200000, MaxOutput: 8192},
			// 未填上限的一行：契约按 0 = 未知处理，两个键一并缺席。
			{ModelKey: "haiku", ModelID: "claude-haiku-4", Name: "Haiku", Enabled: false},
		},
	}

	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", contractJSON(t, stored)),
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 主号"),
	})

	require.NoError(t, err)
	want := stored
	want.Name = "Anthropic 主号"
	assert.JSONEq(t, contractJSON(t, want), opened(t, saved))

	// 读侧照旧走 engine_svc 自己的 view 类型：上限「未填」在 REST 那一层仍然是
	// 缺席（*int64 为 nil），填了的那一行如实带出来。
	require.Len(t, got.Models, 2)
	require.NotNil(t, got.Models[0].ContextWindow)
	assert.Equal(t, int64(200000), *got.Models[0].ContextWindow)
	require.NotNil(t, got.Models[0].MaxOutput)
	assert.Equal(t, int64(8192), *got.Models[0].MaxOutput)
	assert.Nil(t, got.Models[1].ContextWindow)
	assert.Nil(t, got.Models[1].MaxOutput)
}

// 浏览器送上来的模型行走同一条转换：填了的上限进载荷，没填的（nil）落成契约的
// 0 = 未知，因此在载荷里缺席；text_only 同样只有 true 才进载荷。
func TestCreateProvider_GivenModelsFromBrowser_ThenCarriesTheLimitsIntoTheContract(t *testing.T) {
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(3), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
		DefaultModelKey: stringPtr("sonnet"),
		Models: &[]Model{
			{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true,
				ContextWindow: int64Ptr(200000), MaxOutput: int64Ptr(8192), TextOnly: true},
			{ModelKey: "haiku", ModelID: "claude-haiku-4", Name: "Haiku"},
		},
	})

	require.NoError(t, err)
	assert.JSONEq(t, contractJSON(t, syncwire.LLMProviderPayload{
		Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.anthropic.com",
		APIKey: "sk-secret", DefaultModelKey: "sonnet", Enabled: true,
		Models: []syncwire.LLMProviderModel{
			{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true, ContextWindow: 200000, MaxOutput: 8192, TextOnly: true},
			{ModelKey: "haiku", ModelID: "claude-haiku-4", Name: "Haiku"},
		},
		Reach: syncwire.LLMProviderReach{Mode: syncwire.ReachAny},
	}), opened(t, saved))
	require.Len(t, got.Models, 2)
	assert.True(t, got.Models[0].TextOnly)
	assert.False(t, got.Models[1].TextOnly)
}

// 供应商同样改为按 JSON 键合并（问题 6，S3）：控制台不认识的顶层键与模型内部键
// 原样保留，不因为 re-marshal 消失——数组里没被点名的模型更是原封不动地连同它
// 未知的键一起搬运（与引擎配置那一组同一套断言）。
func TestUpdateProvider_GivenPayloadWithUnknownKeys_ThenOnlyTheTouchedKeyChanges(t *testing.T) {
	stored := syncwire.LLMProviderPayload{
		Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.anthropic.com",
		APIKey: "sk-secret", DefaultModelKey: "sonnet", Enabled: true,
		Models: []syncwire.LLMProviderModel{
			{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true},
		},
	}
	var storedDoc map[string]any
	require.NoError(t, json.Unmarshal([]byte(contractJSON(t, stored)), &storedDoc))
	storedDoc["future_key"] = "added by a newer desktop"
	models, ok := storedDoc["models"].([]any)
	require.True(t, ok)
	firstModel, ok := models[0].(map[string]any)
	require.True(t, ok)
	firstModel["future_model_key"] = "unknown per-model field"

	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	allowSeqLock(states)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", contractJSON(t, storedDoc)),
	}, nil)
	states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(4), nil)
	var saved *sync_entity.SyncObject
	objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	ctx, _ := hubtest.TxDatabase(t)
	_, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("Anthropic 2"),
	})

	require.NoError(t, err)
	storedDoc["name"] = "Anthropic 2"
	assert.JSONEq(t, contractJSON(t, storedDoc), opened(t, saved))
}

func int64Ptr(v int64) *int64 { return &v }
