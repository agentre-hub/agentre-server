package automation_svc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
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
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
)

const (
	logWebhookDamaged   = "automation_svc.CheckWebhookKeys: stored automation webhook is damaged, left unchanged"
	logWebhookStillUsed = "automation_svc.ResealWebhookKeys: old encryption keys are still in use and must be kept"
)

// newTestMasterKey 用真实随机源生成一把 32 字节的主密钥，确保测试不依赖固定常量。
func newTestMasterKey(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(raw)
}

func parseMasterKeys(t *testing.T, current string, old ...string) *providerkey.Keys {
	t.Helper()
	keys, err := providerkey.ParseKeys(current, old...)
	require.NoError(t, err)
	return keys
}

func sealWebhookValue(t *testing.T, master string, userID int64, syncID, plain string) string {
	t.Helper()
	if plain == "" {
		return ""
	}
	c := parseMasterKeys(t, master).Cipher(providerkey.PurposeAutomationWebhook)
	sealed, err := c.Seal(webhookRef(userID, syncID), plain)
	require.NoError(t, err)
	return sealed
}

func makeWebhookRow(t *testing.T, master string, userID int64, syncID, token, secret string) *automation_entity.Webhook {
	t.Helper()
	row, err := automation_entity.NewWebhook(userID, syncID, token,
		sealWebhookValue(t, master, userID, syncID, token), testNowMs)
	require.NoError(t, err)
	row.SecretSealed = sealWebhookValue(t, master, userID, syncID, secret)
	return row
}

func corruptSealed(t *testing.T, sealed string) string {
	t.Helper()
	i := strings.LastIndex(sealed, ":") + 1
	require.Greater(t, i, 0)
	flipped := "A"
	if sealed[i] == 'A' {
		flipped = "B"
	}
	return sealed[:i] + flipped + sealed[i+1:]
}

// webhookKeyStore 是 MockWebhookRepo 背后那张表，模拟跨账号主键分页扫描与按旧密文 CAS 更新。
type webhookKeyStore struct {
	t     *testing.T
	ctx   context.Context
	logs  *observer.ObservedLogs
	rows  []*automation_entity.Webhook
	pages []int

	beforeResealToken  func(id int64)
	beforeResealSecret func(id int64)
	resealTokenErr     func(id int64) error
	resealSecretErr    func(id int64) error
	tokenWrites        []int64
	secretWrites       []int64
}

func setupWebhookKeyStore(t *testing.T, keys *providerkey.Keys, rows ...*automation_entity.Webhook) *webhookKeyStore {
	t.Helper()
	prevDefault := providerkey.Default()
	prevCfg := currentWebhookConfig()
	SetWebhookConfig(WebhookConfig{PublicURL: testWebhookURL}) // Cipher 留空，走生产 CipherFor 路径
	providerkey.SetDefaultKeys(keys)
	t.Cleanup(func() {
		providerkey.SetDefault(prevDefault)
		SetWebhookConfig(prevCfg)
	})

	ctrl := gomock.NewController(t)
	repo := mock_automation_repo.NewMockWebhookRepo(ctrl)
	automation_repo.RegisterWebhook(repo)
	t.Cleanup(func() { automation_repo.RegisterWebhook(nil) })

	core, logs := observer.New(zapcore.DebugLevel)
	s := &webhookKeyStore{
		t:    t,
		ctx:  logger.WithContextLogger(context.Background(), zap.New(core)),
		logs: logs,
	}
	for i, row := range rows {
		cp := *row
		cp.ID = int64(i + 1)
		s.rows = append(s.rows, &cp)
	}

	repo.EXPECT().ListAllAfter(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, afterID int64, limit int) ([]*automation_entity.Webhook, error) {
			require.Positive(t, limit)
			require.LessOrEqual(t, limit, 500, "按有限的一页一页读")
			var page []*automation_entity.Webhook
			for _, row := range s.rows {
				if row.ID > afterID && len(page) < limit {
					cp := *row
					page = append(page, &cp)
				}
			}
			s.pages = append(s.pages, len(page))
			return page, nil
		}).AnyTimes()

	repo.EXPECT().ResealToken(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id int64, oldSealed, newSealed string) (bool, error) {
			if s.beforeResealToken != nil {
				s.beforeResealToken(id)
			}
			if s.resealTokenErr != nil {
				if err := s.resealTokenErr(id); err != nil {
					return false, err
				}
			}
			for _, row := range s.rows {
				if row.ID == id && row.TokenSealed == oldSealed {
					if row.TokenSealed == newSealed {
						return false, nil
					}
					row.TokenSealed = newSealed
					s.tokenWrites = append(s.tokenWrites, id)
					return true, nil
				}
			}
			return false, nil
		}).AnyTimes()

	repo.EXPECT().ResealSecret(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id int64, oldSealed, newSealed string) (bool, error) {
			if s.beforeResealSecret != nil {
				s.beforeResealSecret(id)
			}
			if s.resealSecretErr != nil {
				if err := s.resealSecretErr(id); err != nil {
					return false, err
				}
			}
			for _, row := range s.rows {
				if row.ID == id && row.SecretSealed == oldSealed {
					if row.SecretSealed == newSealed {
						return false, nil
					}
					row.SecretSealed = newSealed
					s.secretWrites = append(s.secretWrites, id)
					return true, nil
				}
			}
			return false, nil
		}).AnyTimes()

	return s
}

func (s *webhookKeyStore) messages(msg string) []observer.LoggedEntry {
	return s.logs.FilterMessage(msg).All()
}

func snapshotWebhookRows(rows []*automation_entity.Webhook) []automation_entity.Webhook {
	out := make([]automation_entity.Webhook, 0, len(rows))
	for _, r := range rows {
		out = append(out, *r)
	}
	return out
}

func (s *webhookKeyStore) assertNothingSecretLogged(secrets ...string) {
	s.t.Helper()
	secrets = append(secrets, "enc:v1:")
	for _, row := range s.rows {
		if row.TokenDigest != "" {
			secrets = append(secrets, row.TokenDigest)
		}
		if row.TokenSealed != "" {
			secrets = append(secrets, row.TokenSealed)
		}
		if row.SecretSealed != "" {
			secrets = append(secrets, row.SecretSealed)
		}
	}
	for _, entry := range s.logs.All() {
		line := entry.Message + fmt.Sprint(entry.ContextMap())
		for _, secret := range secrets {
			if secret == "" {
				continue
			}
			assert.NotContains(s.t, line, secret)
		}
	}
}

func TestCheckWebhookKeys_GivenEmptyOrCurrentKeyOnly_ThenNoOldKeyAndNoWrites(t *testing.T) {
	newMaster := newTestMasterKey(t)
	tok1, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tok2, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster),
		makeWebhookRow(t, newMaster, 7, "auto-1", tok1, ""),
		makeWebhookRow(t, newMaster, 8, "auto-2", tok2, "s3cr3t-2"),
	)

	usesOld, err := CheckWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.False(t, usesOld)
	assert.Empty(t, s.tokenWrites)
	assert.Empty(t, s.secretWrites)
	assert.Empty(t, s.logs.All())
}

// 缺密钥（未知密钥编号、旧密钥移除过早、没配密钥、密钥列或 token 列任一缺钥）：
// 启动失败，提示配置项与编号，不写任何行，不泄露任何敏感值。
func TestCheckWebhookKeys_GivenMissingKey_ThenFailsWithoutWritingOrLeaking(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)
	strangerMaster := newTestMasterKey(t)

	tokA, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tokB, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	secretStrangerRow := makeWebhookRow(t, newMaster, 8, "auto-sec-stranger", tokB, "")
	secretStrangerRow.SecretSealed = sealWebhookValue(t, strangerMaster, 8, "auto-sec-stranger", "s3cr3t-stranger")

	for name, tc := range map[string]struct {
		keys *providerkey.Keys
		last *automation_entity.Webhook
		want error
	}{
		"unknown key id in token": {
			parseMasterKeys(t, newMaster, oldMaster),
			makeWebhookRow(t, strangerMaster, 8, "auto-last", tokB, ""),
			nil,
		},
		"unknown key id in secret": {
			parseMasterKeys(t, newMaster, oldMaster),
			secretStrangerRow,
			nil,
		},
		"old key removed too early": {
			parseMasterKeys(t, newMaster),
			makeWebhookRow(t, oldMaster, 8, "auto-last", tokB, "s3cr3t-old"),
			nil,
		},
		"no key configured": {
			nil,
			makeWebhookRow(t, newMaster, 8, "auto-last", tokB, ""),
			providerkey.ErrNotConfigured,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []*automation_entity.Webhook
			for i := range webhookKeyScanBatch + 3 {
				rows = append(rows, makeWebhookRow(t, oldMaster, 7, fmt.Sprintf("auto-%d", i), tokA, ""))
			}
			s := setupWebhookKeyStore(t, tc.keys, append(rows, tc.last)...)
			before := snapshotWebhookRows(s.rows)

			usesOld, err := CheckWebhookKeys(s.ctx)

			require.Error(t, err)
			assert.False(t, usesOld)
			if tc.want != nil {
				assert.ErrorIs(t, err, tc.want)
			}
			assert.Contains(t, err.Error(), "server.encryption_key")
			assert.Contains(t, err.Error(), "server.encryption_old_keys")
			for _, secret := range []string{
				oldMaster, newMaster, strangerMaster, tokA, tokB, "s3cr3t-stranger", "s3cr3t-old",
				tc.last.TokenDigest, tc.last.TokenSealed, tc.last.SecretSealed, "enc:v1:",
			} {
				if secret == "" {
					continue
				}
				assert.NotContains(t, err.Error(), secret)
			}
			assert.Equal(t, before, snapshotWebhookRows(s.rows))
			assert.Empty(t, s.tokenWrites)
			assert.Empty(t, s.secretWrites)
			s.assertNothingSecretLogged(oldMaster, newMaster, strangerMaster, tokA, tokB, "s3cr3t-stranger", "s3cr3t-old")
		})
	}
}

// 换密钥主线：旧密钥的 token 与 secret 按正确的 Ref/AAD 重封到当前密钥，token_digest 与
// updatetime 原样不动，空 secret 保持空，换完后只靠当前密钥即可解开，多页也能全部覆写。
func TestResealWebhookKeys_GivenOldKeyRows_ThenResealsInPlaceKeepingDigestAndEmptySecret(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)

	tokOldOnly, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tokOldBoth, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tokMixed, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tokCurrent, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	mixed := makeWebhookRow(t, newMaster, 9, "auto-mixed", tokMixed, "")
	mixed.SecretSealed = sealWebhookValue(t, oldMaster, 9, "auto-mixed", "s3cr3t-mixed")

	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
		makeWebhookRow(t, oldMaster, 7, "auto-tok-only", tokOldOnly, ""),
		makeWebhookRow(t, oldMaster, 8, "auto-both", tokOldBoth, "s3cr3t-both"),
		mixed,
		makeWebhookRow(t, newMaster, 10, "auto-current", tokCurrent, "s3cr3t-current"),
	)
	before := snapshotWebhookRows(s.rows)

	usesOld, err := CheckWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.True(t, usesOld)

	stillOld, err := ResealWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Equal(t, []int64{1, 2}, s.tokenWrites)
	assert.Equal(t, []int64{2, 3}, s.secretWrites)

	// 换完之后只用当前密钥就能解开全部 token 与 secret，且 token_digest / updatetime 不变。
	onlyNew := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeAutomationWebhook)
	wrongPurpose := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeProviderAPIKey)
	wantTokens := []string{tokOldOnly, tokOldBoth, tokMixed, tokCurrent}
	wantSecrets := []string{"", "s3cr3t-both", "s3cr3t-mixed", "s3cr3t-current"}

	for i, row := range s.rows {
		ref := webhookRef(row.UserID, row.AutomationSyncID)
		assert.Equal(t, before[i].TokenDigest, row.TokenDigest, "token_digest 绝不能变")
		assert.Equal(t, before[i].Updatetime, row.Updatetime, "updatetime 不动")
		assert.Equal(t, before[i].Createtime, row.Createtime)

		openedTok, openErr := onlyNew.Open(ref, row.TokenSealed)
		require.NoError(t, openErr, row.AutomationSyncID)
		assert.Equal(t, wantTokens[i], openedTok)
		_, wrongErr := wrongPurpose.Open(ref, row.TokenSealed)
		assert.ErrorIs(t, wrongErr, providerkey.ErrUnopenable, "必须是 automation-webhook 用途")

		if wantSecrets[i] == "" {
			assert.Empty(t, row.SecretSealed, "空 secret 必须保持空串")
		} else {
			openedSec, openErr := onlyNew.Open(ref, row.SecretSealed)
			require.NoError(t, openErr, row.AutomationSyncID)
			assert.Equal(t, wantSecrets[i], openedSec)
		}
	}
	assert.Equal(t, before[3], *s.rows[3], "原本就是当前密钥的行一字节不动")
	assert.Empty(t, s.messages(logWebhookStillUsed))
	s.assertNothingSecretLogged(oldMaster, newMaster, tokOldOnly, tokOldBoth, tokMixed, tokCurrent, "s3cr3t-both", "s3cr3t-mixed", "s3cr3t-current")
}

func TestResealWebhookKeys_GivenMoreRowsThanOnePage_ThenEveryPageIsResealed(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	var rows []*automation_entity.Webhook
	for i := range 2*webhookKeyScanBatch + 1 {
		rows = append(rows, makeWebhookRow(t, oldMaster, int64(i%5+1), fmt.Sprintf("auto-%d", i), tok, ""))
	}
	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster), rows...)

	stillOld, err := ResealWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)
	assert.Len(t, s.tokenWrites, len(rows))
	onlyNew := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeAutomationWebhook)
	for _, row := range s.rows {
		opened, openErr := onlyNew.Open(webhookRef(row.UserID, row.AutomationSyncID), row.TokenSealed)
		require.NoError(t, openErr)
		assert.Equal(t, tok, opened)
	}
	for _, n := range s.pages {
		assert.LessOrEqual(t, n, webhookKeyScanBatch)
	}
}

// 损坏的值（空 token_sealed、明文、残缺信封、正文被篡改、跨账号搬行、跨用途密文）：
// 不挡启动、原样留着，警告日志里只有 userId 与 automationSyncId，绝无 token / secret / 密文 / 摘要。
func TestCheckWebhookKeys_GivenDamagedValues_ThenLeavesUntouchedAndLogsOnlyIdentifiers(t *testing.T) {
	newMaster := newTestMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	emptyTok := makeWebhookRow(t, newMaster, 7, "auto-empty-tok", tok, "")
	emptyTok.TokenSealed = ""

	plainTok := makeWebhookRow(t, newMaster, 7, "auto-plain-tok", tok, "")
	plainTok.TokenSealed = tok

	plainSec := makeWebhookRow(t, newMaster, 7, "auto-plain-sec", tok, "")
	plainSec.SecretSealed = "plain-secret-value"

	badEnv := makeWebhookRow(t, newMaster, 8, "auto-bad-env", tok, "")
	badEnv.TokenSealed = "enc:v1:AAAA"

	corruptTok := makeWebhookRow(t, newMaster, 8, "auto-corrupt", tok, "")
	corruptTok.TokenSealed = corruptSealed(t, corruptTok.TokenSealed)

	moved := makeWebhookRow(t, newMaster, 9, "auto-moved", tok, "")
	moved.TokenSealed = sealWebhookValue(t, newMaster, 99, "auto-moved", tok)

	wrongPurpose := makeWebhookRow(t, newMaster, 9, "auto-wrong-purpose", tok, "")
	wrongPurposeSealed, err := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeProviderAPIKey).
		Seal(webhookRef(9, "auto-wrong-purpose"), tok)
	require.NoError(t, err)
	wrongPurpose.TokenSealed = wrongPurposeSealed

	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster),
		emptyTok, plainTok, plainSec, badEnv, corruptTok, moved, wrongPurpose)
	before := snapshotWebhookRows(s.rows)

	usesOld, err := CheckWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.False(t, usesOld)
	assert.Equal(t, before, snapshotWebhookRows(s.rows))
	assert.Empty(t, s.tokenWrites)
	assert.Empty(t, s.secretWrites)

	warns := s.messages(logWebhookDamaged)
	require.Len(t, warns, 7)
	var logged []map[string]any
	for _, entry := range warns {
		assert.Equal(t, zapcore.WarnLevel, entry.Level)
		logged = append(logged, entry.ContextMap())
	}
	assert.Equal(t, []map[string]any{
		{"userId": int64(7), "automationSyncId": "auto-empty-tok"},
		{"userId": int64(7), "automationSyncId": "auto-plain-tok"},
		{"userId": int64(7), "automationSyncId": "auto-plain-sec"},
		{"userId": int64(8), "automationSyncId": "auto-bad-env"},
		{"userId": int64(8), "automationSyncId": "auto-corrupt"},
		{"userId": int64(9), "automationSyncId": "auto-moved"},
		{"userId": int64(9), "automationSyncId": "auto-wrong-purpose"},
	}, logged)
	s.assertNothingSecretLogged(newMaster, tok, "plain-secret-value", "AAAA")
}

// 损坏的旧密钥密文换不了：保留原样，同行的另一列照常换，但最终仍报告 usesOld=true 并打
// 「must be kept」警告（含 userId 与 automationSyncId）。
func TestResealWebhookKeys_GivenCorruptOldCiphertext_ThenKeepsItAndReportsStillInUse(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)
	tok1, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	tok2, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	stuck := makeWebhookRow(t, oldMaster, 8, "auto-stuck", tok1, "s3cr3t-stuck")
	stuck.SecretSealed = corruptSealed(t, stuck.SecretSealed)
	healthy := makeWebhookRow(t, oldMaster, 7, "auto-ok", tok2, "")

	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster), stuck, healthy)
	origCorruptSecret := s.rows[0].SecretSealed

	stillOld, err := ResealWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.True(t, stillOld, "还有旧密钥密文换不了，旧密钥不能移除")
	assert.Equal(t, origCorruptSecret, s.rows[0].SecretSealed, "损坏的旧密文原样留着")

	onlyNew := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeAutomationWebhook)
	openedTok1, err := onlyNew.Open(webhookRef(8, "auto-stuck"), s.rows[0].TokenSealed)
	require.NoError(t, err, "同行里完好的 token 照常换到当前密钥")
	assert.Equal(t, tok1, openedTok1)
	openedTok2, err := onlyNew.Open(webhookRef(7, "auto-ok"), s.rows[1].TokenSealed)
	require.NoError(t, err)
	assert.Equal(t, tok2, openedTok2)

	warns := s.messages(logWebhookStillUsed)
	require.Len(t, warns, 1)
	assert.Equal(t, zapcore.WarnLevel, warns[0].Level)
	assert.Equal(t, map[string]any{"userId": int64(8), "automationSyncId": "auto-stuck"}, warns[0].ContextMap())
	s.assertNothingSecretLogged(oldMaster, newMaster, tok1, tok2, "s3cr3t-stuck")
}

// 并发安全：扫描之后、CAS 写入之前用户执行了 Rotate / SetSecret 或另一副本已经重封，
// 陈旧的重封绝不覆盖较新的值。
func TestResealWebhookKeys_GivenConcurrentRotateOrSetSecretOrReplica_ThenNewerValueWins(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)

	t.Run("concurrent Rotate wins over stale token reseal while secret still upgrades", func(t *testing.T) {
		oldTok, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		rotatedTok, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		rotatedDigest := automation_entity.WebhookTokenDigest(rotatedTok)
		rotatedSealed := sealWebhookValue(t, newMaster, 7, "auto-1", rotatedTok)

		s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
			makeWebhookRow(t, oldMaster, 7, "auto-1", oldTok, "s3cr3t-old"))
		s.beforeResealToken = func(id int64) {
			s.rows[0].TokenDigest = rotatedDigest
			s.rows[0].TokenSealed = rotatedSealed
			s.rows[0].Updatetime = testNowMs + 500
		}

		stillOld, err := ResealWebhookKeys(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)
		assert.Empty(t, s.tokenWrites, "CAS 失配不覆盖 Rotate 写下的新 token")
		assert.Equal(t, rotatedDigest, s.rows[0].TokenDigest)
		assert.Equal(t, rotatedSealed, s.rows[0].TokenSealed)
		assert.Equal(t, testNowMs+500, s.rows[0].Updatetime)

		onlyNew := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeAutomationWebhook)
		openedSec, openErr := onlyNew.Open(webhookRef(7, "auto-1"), s.rows[0].SecretSealed)
		require.NoError(t, openErr, "未冲突的 secret 照常换到当前密钥")
		assert.Equal(t, "s3cr3t-old", openedSec)
	})

	t.Run("concurrent SetSecret wins over stale secret reseal while token still upgrades", func(t *testing.T) {
		tok, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		freshSecret := sealWebhookValue(t, newMaster, 7, "auto-1", "s3cr3t-fresh")

		s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
			makeWebhookRow(t, oldMaster, 7, "auto-1", tok, "s3cr3t-old"))
		s.beforeResealSecret = func(id int64) {
			s.rows[0].SecretSealed = freshSecret
			s.rows[0].Updatetime = testNowMs + 500
		}

		stillOld, err := ResealWebhookKeys(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)
		assert.Equal(t, []int64{1}, s.tokenWrites)
		assert.Empty(t, s.secretWrites, "CAS 失配不覆盖 SetSecret 写下的新 secret")
		assert.Equal(t, freshSecret, s.rows[0].SecretSealed)
	})

	t.Run("another replica resealed first", func(t *testing.T) {
		tok, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		winnerTok := sealWebhookValue(t, newMaster, 7, "auto-1", tok)

		s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
			makeWebhookRow(t, oldMaster, 7, "auto-1", tok, ""))
		s.beforeResealToken = func(id int64) {
			s.rows[0].TokenSealed = winnerTok
		}

		stillOld, err := ResealWebhookKeys(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)
		assert.Empty(t, s.tokenWrites)
		assert.Equal(t, winnerTok, s.rows[0].TokenSealed)
	})

	t.Run("old-key write appears behind the scan", func(t *testing.T) {
		tok1, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		tok2, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)
		tokAgain, err := automation_entity.NewWebhookToken()
		require.NoError(t, err)

		s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
			makeWebhookRow(t, newMaster, 7, "auto-early", tok1, ""),
			makeWebhookRow(t, oldMaster, 7, "auto-late", tok2, ""),
		)
		s.beforeResealToken = func(id int64) {
			s.beforeResealToken = nil
			s.rows[0].TokenDigest = automation_entity.WebhookTokenDigest(tokAgain)
			s.rows[0].TokenSealed = sealWebhookValue(t, oldMaster, 7, "auto-early", tokAgain)
		}

		stillOld, err := ResealWebhookKeys(s.ctx)
		require.NoError(t, err)
		assert.True(t, stillOld, "确认扫描看到了后写的旧密钥内容")
		assert.Len(t, s.messages(logWebhookStillUsed), 1)

		// 下一次启动接着换完。
		stillOld, err = ResealWebhookKeys(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)
		onlyNew := parseMasterKeys(t, newMaster).Cipher(providerkey.PurposeAutomationWebhook)
		opened, openErr := onlyNew.Open(webhookRef(7, "auto-early"), s.rows[0].TokenSealed)
		require.NoError(t, openErr)
		assert.Equal(t, tokAgain, opened)
	})
}

// 中途写库失败：返回错误；已换过的行留着，下一次启动只处理剩下的。
func TestResealWebhookKeys_GivenInterrupted_ThenNextStartContinues(t *testing.T) {
	oldMaster := newTestMasterKey(t)
	newMaster := newTestMasterKey(t)
	tok, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)

	s := setupWebhookKeyStore(t, parseMasterKeys(t, newMaster, oldMaster),
		makeWebhookRow(t, oldMaster, 7, "auto-1", tok, ""),
		makeWebhookRow(t, oldMaster, 7, "auto-2", tok, ""),
		makeWebhookRow(t, oldMaster, 7, "auto-3", tok, ""),
	)
	boom := errors.New("connection lost")
	s.resealTokenErr = func(id int64) error {
		if id == 2 {
			return boom
		}
		return nil
	}

	_, err = ResealWebhookKeys(s.ctx)
	require.ErrorIs(t, err, boom)
	assert.Equal(t, []int64{1}, s.tokenWrites)

	s.resealTokenErr = nil
	stillOld, err := ResealWebhookKeys(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)
	assert.Equal(t, []int64{1, 2, 3}, s.tokenWrites, "第一行不再重写")
}
