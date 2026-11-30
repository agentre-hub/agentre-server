package engine_svc

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 新建供应商时不能要求启用，能不能启用由默认模型决定。判在 service 这一层，
// 控制台与 ctl 两条入口都绕不过去。
func TestCreateProvider_GivenEnabledTrue_ThenRefusedBeforeAnyWrite(t *testing.T) {
	cases := map[string]string{
		"en":    "create the provider, add a model, then enable it",
		"zh-CN": "添加模型",
	}
	for lang, want := range cases {
		t.Run(lang, func(t *testing.T) {
			providerMocks(t) // 没有任何仓储期望：拒绝发生在事务、取号与加密之前
			ctx, _ := hubtest.TxDatabase(t)

			_, err := New().CreateProvider(i18n.WithLanguage(ctx, lang), ProviderWriteInput{
				UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
				BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
				Enabled: boolPtr(true),
			})

			require.Error(t, err)
			assert.Equal(t, code.EngineProviderEnabledOnCreate, engineErrorCode(t, err))
			var httpErr *httputils.Error
			require.True(t, errors.As(err, &httpErr))
			assert.Contains(t, httpErr.Msg, want)
		})
	}
}

// 显式 false 就是停用，即使默认模型本身是启用的。
func TestCreateProvider_GivenEnabledFalse_ThenCreatedDisabled(t *testing.T) {
	objects, states := providerMocks(t)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
		BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
		DefaultModelKey: stringPtr("sonnet"),
		Models:          &[]Model{{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true}},
		Enabled:         boolPtr(false),
	})

	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.False(t, storedProviderPayload(t, saved).Enabled)
}

// 不带 enabled 时，只有同一请求里的默认模型存在且已启用才启用，其余一律
// 停用。控制台共享表单会送 models 与 default_model_key，因此正常新建仍会是启用的。
func TestCreateProvider_GivenEnabledOmitted_ThenEnabledOnlyWithAnEnabledDefaultModel(t *testing.T) {
	cases := []struct {
		name       string
		models     []Model
		defaultKey string
		want       bool
	}{
		{"enabled default model", []Model{{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true}}, "sonnet", true},
		{"no models", nil, "", false},
		{"default key omitted", []Model{{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true}}, "", false},
		{"unknown default key", []Model{{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: true}}, "missing", false},
		{"disabled default model", []Model{{ModelKey: "sonnet", ModelID: "claude-sonnet-4", Name: "Sonnet", Enabled: false}}, "sonnet", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			objects, states := providerMocks(t)
			var saved *sync_entity.SyncObject
			captureProviderSave(objects, states, &saved)

			in := ProviderWriteInput{
				UserID: 7, Name: stringPtr("Anthropic"), Type: stringPtr("anthropic"),
				BaseURL: stringPtr("https://api.anthropic.com"), APIKey: stringPtr("sk-secret"),
			}
			if tc.models != nil {
				in.Models = &tc.models
			}
			if tc.defaultKey != "" {
				in.DefaultModelKey = stringPtr(tc.defaultKey)
			}

			ctx, _ := hubtest.TxDatabase(t)
			got, err := New().CreateProvider(ctx, in)

			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Enabled)
			assert.Equal(t, tc.want, storedProviderPayload(t, saved).Enabled)
		})
	}
}

// 更新路径不变：--enable 仍然把已停用的供应商启用。
func TestUpdateProvider_GivenEnabledTrue_ThenStillEnablesIt(t *testing.T) {
	objects, states := providerMocks(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old","enabled":false,"models":[]}`),
	}, nil)
	var saved *sync_entity.SyncObject
	captureProviderSave(objects, states, &saved)

	ctx, _ := hubtest.TxDatabase(t)
	got, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Enabled: boolPtr(true),
	})

	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.True(t, storedProviderPayload(t, saved).Enabled)
}

func storedProviderPayload(t *testing.T, row *sync_entity.SyncObject) syncwire.LLMProviderPayload {
	t.Helper()
	require.NotNil(t, row)
	var p syncwire.LLMProviderPayload
	require.NoError(t, json.Unmarshal([]byte(opened(t, row)), &p))
	return p
}

func boolPtr(v bool) *bool { return &v }
