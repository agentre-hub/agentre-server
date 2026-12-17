package bootstrap

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	logCombinedRemovable = "bootstrap.EnsureEncryptionKeys: old encryption keys are no longer used and can be removed"
	logWebhookKept       = "automation_svc.ResealWebhookKeys: old encryption keys are still in use and must be kept"
	logProviderKept      = "engine_svc.ResealProviderKeys: old encryption keys are still in use and must be kept"
)

func genMasterKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(raw)
}

func mustParseKeys(t *testing.T, current string, old ...string) *providerkey.Keys {
	t.Helper()
	keys, err := providerkey.ParseKeys(current, old...)
	require.NoError(t, err)
	return keys
}

type combinedKeyFixture struct {
	t             *testing.T
	ctx           context.Context
	logs          *observer.ObservedLogs
	providers     []*sync_entity.SyncObject
	webhooks      []*automation_entity.Webhook
	providerWrite int
	webhookWrite  int
}

func setupCombinedKeyFixture(
	t *testing.T,
	keys *providerkey.Keys,
	providers []*sync_entity.SyncObject,
	webhooks []*automation_entity.Webhook,
) *combinedKeyFixture {
	t.Helper()
	prev := providerkey.Default()
	providerkey.SetDefaultKeys(keys)
	automation_svc.SetWebhookConfig(automation_svc.WebhookConfig{PublicURL: "https://app.example.com"})
	t.Cleanup(func() {
		providerkey.SetDefault(prev)
		automation_svc.SetWebhookConfig(automation_svc.WebhookConfig{})
	})

	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	states := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	hooks := mock_automation_repo.NewMockWebhookRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	sync_repo.RegisterSyncState(states)
	automation_repo.RegisterWebhook(hooks)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(nil)
		sync_repo.RegisterSyncState(nil)
		automation_repo.RegisterWebhook(nil)
	})

	ctx, _ := hubtest.TxDatabase(t)
	core, logs := observer.New(zapcore.DebugLevel)
	f := &combinedKeyFixture{
		t:    t,
		ctx:  logger.WithContextLogger(ctx, zap.New(core)),
		logs: logs,
	}
	for i, p := range providers {
		cp := *p
		cp.ID = int64(i + 1)
		cp.Kind = sync_entity.KindLLMProvider
		f.providers = append(f.providers, &cp)
	}
	for i, w := range webhooks {
		cp := *w
		cp.ID = int64(i + 1)
		f.webhooks = append(f.webhooks, &cp)
	}

	objects.EXPECT().ListAllByKindAfter(gomock.Any(), sync_entity.KindLLMProvider, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, afterID int64, limit int) ([]*sync_entity.SyncObject, error) {
			var page []*sync_entity.SyncObject
			for _, row := range f.providers {
				if row.ID > afterID && len(page) < limit {
					cp := *row
					page = append(page, &cp)
				}
			}
			return page, nil
		}).AnyTimes()
	states.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	objects.EXPECT().FindForUpdate(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
			for _, row := range f.providers {
				if row.UserID == userID && row.SyncID == syncID {
					cp := *row
					return &cp, nil
				}
			}
			return nil, nil
		}).AnyTimes()
	objects.EXPECT().ReplacePayload(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id int64, payload string) error {
			for _, row := range f.providers {
				if row.ID == id {
					row.Payload = payload
					f.providerWrite++
					return nil
				}
			}
			return nil
		}).AnyTimes()

	hooks.EXPECT().ListAllAfter(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, afterID int64, limit int) ([]*automation_entity.Webhook, error) {
			var page []*automation_entity.Webhook
			for _, row := range f.webhooks {
				if row.ID > afterID && len(page) < limit {
					cp := *row
					page = append(page, &cp)
				}
			}
			return page, nil
		}).AnyTimes()
	hooks.EXPECT().ResealToken(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id int64, oldSealed, newSealed string) (bool, error) {
			for _, row := range f.webhooks {
				if row.ID == id && row.TokenSealed == oldSealed {
					row.TokenSealed = newSealed
					f.webhookWrite++
					return true, nil
				}
			}
			return false, nil
		}).AnyTimes()
	hooks.EXPECT().ResealSecret(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id int64, oldSealed, newSealed string) (bool, error) {
			for _, row := range f.webhooks {
				if row.ID == id && row.SecretSealed == oldSealed {
					row.SecretSealed = newSealed
					f.webhookWrite++
					return true, nil
				}
			}
			return false, nil
		}).AnyTimes()

	return f
}

func sealedProvider(t *testing.T, master string, userID int64, syncID, apiKey string) *sync_entity.SyncObject {
	t.Helper()
	c := mustParseKeys(t, master).Cipher(providerkey.PurposeProviderAPIKey)
	payload, err := providerkey.SealPayload(c, providerkey.Ref{UserID: userID, SyncID: syncID},
		`{"name":"Anthropic","api_key":"`+apiKey+`"}`)
	require.NoError(t, err)
	return &sync_entity.SyncObject{UserID: userID, SyncID: syncID, Payload: payload}
}

func sealedWebhook(t *testing.T, master string, userID int64, syncID, token, secret string) *automation_entity.Webhook {
	t.Helper()
	c := mustParseKeys(t, master).Cipher(providerkey.PurposeAutomationWebhook)
	ref := providerkey.Ref{UserID: userID, SyncID: syncID, Object: providerkey.RefObjectAutomationWebhook}
	tokSealed, err := c.Seal(ref, token)
	require.NoError(t, err)
	row, err := automation_entity.NewWebhook(userID, syncID, token, tokSealed, 1700000000000)
	require.NoError(t, err)
	if secret != "" {
		row.SecretSealed, err = c.Seal(ref, secret)
		require.NoError(t, err)
	}
	return row
}

func flipBodyChar(t *testing.T, sealed string) string {
	t.Helper()
	i := strings.LastIndex(sealed, ":") + 1
	require.Greater(t, i, 0)
	ch := "A"
	if sealed[i] == 'A' {
		ch = "B"
	}
	return sealed[:i] + ch + sealed[i+1:]
}

func (f *combinedKeyFixture) assertNoSecretsLogged(secrets ...string) {
	f.t.Helper()
	secrets = append(secrets, "enc:v1:")
	for _, w := range f.webhooks {
		secrets = append(secrets, w.TokenDigest, w.TokenSealed, w.SecretSealed)
	}
	for _, entry := range f.logs.All() {
		line := entry.Message + fmt.Sprint(entry.ContextMap())
		for _, s := range secrets {
			if s == "" {
				continue
			}
			assert.NotContains(f.t, line, s)
		}
	}
}

// 供应商与 Webhook 都用旧密钥：一次 EnsureEncryptionKeys 全部换到当前密钥，只靠当前密钥
// 即可解开，并且只在两类都转换完毕后输出一次「可以移除」提示。
func TestEnsureEncryptionKeys_GivenOldProvidersAndWebhooks_ThenResealsBothAndLogsRemovableOnce(t *testing.T) {
	oldMaster := genMasterKey(t)
	newMaster := genMasterKey(t)
	tok1, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tok2, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
		[]*sync_entity.SyncObject{
			sealedProvider(t, oldMaster, 7, "prov-1", "sk-old-1"),
		},
		[]*automation_entity.Webhook{
			sealedWebhook(t, oldMaster, 7, "auto-1", tok1, "hook-secret-1"),
			sealedWebhook(t, oldMaster, 8, "auto-2", tok2, ""),
		},
	)
	origDigest1 := f.webhooks[0].TokenDigest
	origDigest2 := f.webhooks[1].TokenDigest

	require.NoError(t, EnsureEncryptionKeys(f.ctx))

	assert.Equal(t, 1, f.providerWrite)
	assert.Equal(t, 3, f.webhookWrite)
	assert.Equal(t, origDigest1, f.webhooks[0].TokenDigest)
	assert.Equal(t, origDigest2, f.webhooks[1].TokenDigest)
	assert.Empty(t, f.webhooks[1].SecretSealed)

	// 只用新密钥验证两者都能解开。
	onlyNewKeys := mustParseKeys(t, newMaster)
	openedProv, err := providerkey.OpenPayload(onlyNewKeys.Cipher(providerkey.PurposeProviderAPIKey),
		providerkey.Ref{UserID: 7, SyncID: "prov-1"}, f.providers[0].Payload)
	require.NoError(t, err)
	assert.Contains(t, openedProv, "sk-old-1")

	hookNew := onlyNewKeys.Cipher(providerkey.PurposeAutomationWebhook)
	gotTok1, err := hookNew.Open(providerkey.Ref{UserID: 7, SyncID: "auto-1", Object: providerkey.RefObjectAutomationWebhook}, f.webhooks[0].TokenSealed)
	require.NoError(t, err)
	assert.Equal(t, tok1, gotTok1)
	gotSec1, err := hookNew.Open(providerkey.Ref{UserID: 7, SyncID: "auto-1", Object: providerkey.RefObjectAutomationWebhook}, f.webhooks[0].SecretSealed)
	require.NoError(t, err)
	assert.Equal(t, "hook-secret-1", gotSec1)
	gotTok2, err := hookNew.Open(providerkey.Ref{UserID: 8, SyncID: "auto-2", Object: providerkey.RefObjectAutomationWebhook}, f.webhooks[1].TokenSealed)
	require.NoError(t, err)
	assert.Equal(t, tok2, gotTok2)

	assert.Len(t, f.logs.FilterMessage(logCombinedRemovable).All(), 1)
	f.assertNoSecretsLogged(oldMaster, newMaster, "sk-old-1", tok1, tok2, "hook-secret-1")
}

// 哪怕全部供应商都已经换完，只要还有一条 Webhook 仍用着旧密钥（例如损坏的孤立行），
// 「可以移除」提示就绝不能出现，同时打出点名该 Webhook 的「must be kept」警告。
func TestEnsureEncryptionKeys_GivenOneUnconvertibleWebhook_ThenSuppressesRemovableVerdict(t *testing.T) {
	oldMaster := genMasterKey(t)
	newMaster := genMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	stuckHook := sealedWebhook(t, oldMaster, 9, "auto-orphan-stuck", tok, "")
	stuckHook.TokenSealed = flipBodyChar(t, stuckHook.TokenSealed)

	f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
		[]*sync_entity.SyncObject{
			sealedProvider(t, oldMaster, 7, "prov-1", "sk-old-1"),
		},
		[]*automation_entity.Webhook{stuckHook},
	)

	require.NoError(t, EnsureEncryptionKeys(f.ctx))

	assert.Equal(t, 1, f.providerWrite, "完好的供应商仍照常转换")
	assert.Zero(t, f.webhookWrite, "损坏的 Webhook 保持原样")
	assert.Empty(t, f.logs.FilterMessage(logCombinedRemovable).All(), "存在未转换 Webhook 时绝不能提示移除旧密钥")
	kept := f.logs.FilterMessage(logWebhookKept).All()
	require.Len(t, kept, 1)
	assert.Equal(t, map[string]any{"userId": int64(9), "automationSyncId": "auto-orphan-stuck"}, kept[0].ContextMap())
	f.assertNoSecretsLogged(oldMaster, newMaster, "sk-old-1", tok)
}

// 只要还有一条供应商仍用着旧密钥，哪怕全部 Webhook 都已换完，「可以移除」提示同样不得出现。
func TestEnsureEncryptionKeys_GivenOneUnconvertibleProvider_ThenSuppressesRemovableVerdict(t *testing.T) {
	oldMaster := genMasterKey(t)
	newMaster := genMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	stuckProv := sealedProvider(t, oldMaster, 8, "prov-stuck", "sk-stuck")
	// 打断密文正文但保留密钥编号。
	prefixIdx := strings.Index(stuckProv.Payload, "enc:v1:")
	endIdx := strings.Index(stuckProv.Payload[prefixIdx:], `"`)
	sealed := stuckProv.Payload[prefixIdx : prefixIdx+endIdx]
	stuckProv.Payload = strings.Replace(stuckProv.Payload, sealed, flipBodyChar(t, sealed), 1)

	f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
		[]*sync_entity.SyncObject{stuckProv},
		[]*automation_entity.Webhook{sealedWebhook(t, oldMaster, 7, "auto-1", tok, "")},
	)

	require.NoError(t, EnsureEncryptionKeys(f.ctx))

	assert.Zero(t, f.providerWrite)
	assert.Equal(t, 1, f.webhookWrite, "完好的 Webhook 仍照常转换")
	assert.Empty(t, f.logs.FilterMessage(logCombinedRemovable).All())
	assert.Len(t, f.logs.FilterMessage(logProviderKept).All(), 1)
	f.assertNoSecretsLogged(oldMaster, newMaster, "sk-stuck", tok)
}

// 任一域缺密钥都必须在写入任何一行之前阻断启动：哪怕另一域排在前面且有旧密钥内容，也一字节都不写。
func TestEnsureEncryptionKeys_GivenMissingKeyInEitherDomain_ThenFailsBeforeAnyWrite(t *testing.T) {
	oldMaster := genMasterKey(t)
	newMaster := genMasterKey(t)
	strangerMaster := genMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	t.Run("missing key in webhook stops provider writes", func(t *testing.T) {
		f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
			[]*sync_entity.SyncObject{sealedProvider(t, oldMaster, 7, "prov-1", "sk-old")},
			[]*automation_entity.Webhook{sealedWebhook(t, strangerMaster, 8, "auto-stranger", tok, "")},
		)

		err := EnsureEncryptionKeys(f.ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "server.encryption_key")
		assert.Zero(t, f.providerWrite, "只读检查未通过前绝不能先改写供应商")
		assert.Zero(t, f.webhookWrite)
		assert.Empty(t, f.logs.FilterMessage(logCombinedRemovable).All())
	})

	t.Run("missing key in provider stops webhook writes", func(t *testing.T) {
		f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
			[]*sync_entity.SyncObject{sealedProvider(t, strangerMaster, 7, "prov-stranger", "sk-stranger")},
			[]*automation_entity.Webhook{sealedWebhook(t, oldMaster, 8, "auto-old", tok, "")},
		)

		err := EnsureEncryptionKeys(f.ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "server.encryption_key")
		assert.Zero(t, f.providerWrite)
		assert.Zero(t, f.webhookWrite, "只读检查未通过前绝不能先改写 Webhook")
		assert.Empty(t, f.logs.FilterMessage(logCombinedRemovable).All())
	})
}

// 没配旧密钥时不输出「可以移除」提示；配了旧密钥但两类都已经全是当前密钥时不写库并输出提示。
func TestEnsureEncryptionKeys_GivenNoOldKeyUsage_ThenRemovableLoggedOnlyWhenOldKeysConfigured(t *testing.T) {
	oldMaster := genMasterKey(t)
	newMaster := genMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	t.Run("no old keys configured", func(t *testing.T) {
		f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster),
			[]*sync_entity.SyncObject{sealedProvider(t, newMaster, 7, "prov-1", "sk-cur")},
			[]*automation_entity.Webhook{sealedWebhook(t, newMaster, 8, "auto-1", tok, "")},
		)
		require.NoError(t, EnsureEncryptionKeys(f.ctx))
		assert.Zero(t, f.providerWrite)
		assert.Zero(t, f.webhookWrite)
		assert.Empty(t, f.logs.FilterMessage(logCombinedRemovable).All())
	})

	t.Run("old keys configured but nothing uses them", func(t *testing.T) {
		f := setupCombinedKeyFixture(t, mustParseKeys(t, newMaster, oldMaster),
			[]*sync_entity.SyncObject{sealedProvider(t, newMaster, 7, "prov-1", "sk-cur")},
			[]*automation_entity.Webhook{sealedWebhook(t, newMaster, 8, "auto-1", tok, "")},
		)
		require.NoError(t, EnsureEncryptionKeys(f.ctx))
		assert.Zero(t, f.providerWrite)
		assert.Zero(t, f.webhookWrite)
		assert.Len(t, f.logs.FilterMessage(logCombinedRemovable).All(), 1)
	})
}
