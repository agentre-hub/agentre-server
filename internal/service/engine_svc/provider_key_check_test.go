package engine_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/agentre-hub/agentre-server/internal/model/entity/keycheck_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/keycheck_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/keycheck_repo/mock_keycheck_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 规格 2026-11-30「加密密钥」：启动时先检查全部密文（墓碑也算），有一处密钥配错就失败、
// 一个字节都不改；检查通过后把旧密钥的内容换成当前密钥，再确认还有没有用着旧密钥的。

// 测试里轮换的三把密钥：oldKey → newKey，strangerKey 从没配置过。
const (
	oldKey      = otherEncryptionKey
	newKey      = testEncryptionKey
	strangerKey = "YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE=" // base64("a"*32)

	logStillInUse = "engine_svc.ResealProviderKeys: old encryption keys are still in use and must be kept"
	logDamaged    = "engine_svc.CheckProviderKeys: stored provider api key is damaged, left unchanged"
)

// runProviderKeyCheck 按 bootstrap.EnsureEncryptionKeys 的两阶段协议跑供应商这一侧：
// 先只读检查，配了旧密钥且存在旧内容时再重封并确认，返回是否还有行在使用旧密钥。
func runProviderKeyCheck(ctx context.Context) (stillUsesOld bool, err error) {
	usesOld, err := CheckProviderKeys(ctx)
	if err != nil {
		return false, err
	}
	if !providerkey.Default().HasOldKeys() || !usesOld {
		return usesOld, nil
	}
	return ResealProviderKeys(ctx)
}

// keyStore 是仓储 mock 背后那张表：按主键排好的 llm_provider 行。扫描交出副本，于是扫描
// 之后的并发改写不会反映在手里那一份上，与真库的非加锁读一致。
type keyStore struct {
	t     *testing.T
	ctx   context.Context
	logs  *observer.ObservedLogs
	trace *engineTxTrace
	rows  []*sync_entity.SyncObject
	pages []int // 每一页交出的行数

	beforeLock func(*sync_entity.SyncObject) // 加锁读之前发生的并发改写
	replaceErr func(id int64) error
	writes     []int64
}

// setupKeyStore 装好仓储 mock。没有 EXPECT 的调用（Save、Tombstone、NextVersion……）一律
// 让用例失败：重新加密不取版本号、不走同步写入。
func setupKeyStore(t *testing.T, keys *providerkey.Cipher, rows ...*sync_entity.SyncObject) *keyStore {
	t.Helper()
	providerkey.SetDefault(keys)
	t.Cleanup(func() { providerkey.SetDefault(mustKeys(testEncryptionKey)) })

	objects, states := providerMocks(t)
	ctx, txLog := hubtest.TxDatabase(t)
	core, logs := observer.New(zapcore.DebugLevel)
	s := &keyStore{
		t: t, ctx: logger.WithContextLogger(ctx, zap.New(core)), logs: logs,
		trace: &engineTxTrace{txLog: txLog},
	}
	for i, row := range rows {
		row.ID, row.Kind = int64(i+1), sync_entity.KindLLMProvider
		s.rows = append(s.rows, row)
	}
	installAccountChan(t, s.trace)

	objects.EXPECT().ListAllByKindAfter(gomock.Any(), sync_entity.KindLLMProvider, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ string, afterID int64, limit int) ([]*sync_entity.SyncObject, error) {
			require.Positive(t, limit)
			require.LessOrEqual(t, limit, 500, "按有限的一页一页读")
			var page []*sync_entity.SyncObject
			for _, row := range s.rows {
				if row.ID > afterID && len(page) < limit {
					cp := *row
					page = append(page, &cp)
				}
			}
			s.pages = append(s.pages, len(page))
			return page, nil
		}).AnyTimes()
	states.EXPECT().LockAccountSeq(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, userID int64) error {
		s.trace.record(ctx, fmt.Sprintf("LockAccountSeq(%d)", userID))
		return nil
	}).AnyTimes()
	objects.EXPECT().FindForUpdate(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, userID int64, syncID string) (*sync_entity.SyncObject, error) {
			require.True(t, hubtest.InTransaction(ctx), "加锁读必须在事务里")
			s.trace.record(ctx, "FindForUpdate("+syncID+")")
			find := func() *sync_entity.SyncObject {
				for _, row := range s.rows {
					if row.UserID == userID && row.SyncID == syncID {
						return row
					}
				}
				return nil
			}
			if row := find(); row != nil && s.beforeLock != nil {
				s.beforeLock(row)
			}
			row := find()
			if row == nil {
				return nil, nil
			}
			cp := *row
			return &cp, nil
		}).AnyTimes()
	objects.EXPECT().ReplacePayload(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(ctx context.Context, id int64, payload string) error {
			require.True(t, hubtest.InTransaction(ctx), "写回与加锁读在同一个事务里")
			s.trace.record(ctx, fmt.Sprintf("ReplacePayload(%d)", id))
			if s.replaceErr != nil {
				if err := s.replaceErr(id); err != nil {
					return err
				}
			}
			s.writes = append(s.writes, id)
			s.row(id).Payload = payload
			return nil
		}).AnyTimes()
	return s
}

func (s *keyStore) row(id int64) *sync_entity.SyncObject {
	s.t.Helper()
	for _, row := range s.rows {
		if row.ID == id {
			return row
		}
	}
	s.t.Fatalf("no row %d", id)
	return nil
}

func (s *keyStore) messages(msg string) []observer.LoggedEntry {
	return s.logs.FilterMessage(msg).All()
}

func checkPlain(apiKey string) string {
	return `{"name":"Anthropic","type":"anthropic","api_key":"` + apiKey + `","context_window":200000}`
}

// providerRow 造一行用 key 加密的供应商。
func providerRow(t *testing.T, key string, userID int64, syncID, apiKey string) *sync_entity.SyncObject {
	t.Helper()
	payload, err := providerkey.SealPayload(mustKeys(key), providerkey.Ref{UserID: userID, SyncID: syncID}, checkPlain(apiKey))
	require.NoError(t, err)
	return &sync_entity.SyncObject{UserID: userID, SyncID: syncID, Payload: payload, Version: 5, SyncUpdatedAt: 1000, Updatetime: 2000}
}

// corrupted 打断一行密文的正文，信封与密钥编号保持原样。
func corrupted(t *testing.T, row *sync_entity.SyncObject) *sync_entity.SyncObject {
	t.Helper()
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(row.Payload), &doc))
	sealed := doc["api_key"].(string)
	i := strings.LastIndex(sealed, ":") + 1
	flipped := "A"
	if sealed[i] == 'A' {
		flipped = "B"
	}
	row.Payload = strings.Replace(row.Payload, sealed, sealed[:i]+flipped+sealed[i+1:], 1)
	require.False(t, opensWith(row, key(t, oldKey, newKey)), "正文确实打不开了")
	return row
}

func key(t *testing.T, current string, old ...string) *providerkey.Cipher {
	t.Helper()
	c, err := providerkey.ParseKey(current, old...)
	require.NoError(t, err)
	return c
}

func opensWith(row *sync_entity.SyncObject, c *providerkey.Cipher) bool {
	_, err := providerkey.OpenPayload(c, providerkey.Ref{UserID: row.UserID, SyncID: row.SyncID}, row.Payload)
	return err == nil
}

func snapshotRows(rows []*sync_entity.SyncObject) []sync_entity.SyncObject {
	out := make([]sync_entity.SyncObject, 0, len(rows))
	for _, row := range rows {
		out = append(out, *row)
	}
	return out
}

// assertNothingSecretLogged 判日志里没有任何一份载荷、密文、明文 key 或加密密钥。
func (s *keyStore) assertNothingSecretLogged(secrets ...string) {
	s.t.Helper()
	secrets = append(secrets, oldKey, newKey, strangerKey, "enc:v1:", "api_key")
	for _, entry := range s.logs.All() {
		line := entry.Message + fmt.Sprint(entry.ContextMap())
		for _, secret := range secrets {
			assert.NotContains(s.t, line, secret)
		}
	}
}

func TestCheckProviderKeys_GivenNoStoredKeysAndNoKeyConfigured_ThenStarts(t *testing.T) {
	s := setupKeyStore(t, nil,
		&sync_entity.SyncObject{UserID: 7, SyncID: "ollama", Payload: `{"name":"Ollama","api_key":""}`},
		&sync_entity.SyncObject{UserID: 7, SyncID: "gone", Payload: `{}`, DeletedAt: 9},
	)

	usesOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, usesOld)

	assert.Empty(t, s.trace.recorded())
	assert.Empty(t, s.logs.All(), "空 key 是「没填」，不是损坏")
}

// 密钥配错就启动失败，在改动任何一行之前：排在前面的旧密钥内容也不许先换掉。
func TestCheckProviderKeys_GivenAKeyIsMissing_ThenFailsNamingTheConfigWithoutWriting(t *testing.T) {
	tombstone := func(row *sync_entity.SyncObject) *sync_entity.SyncObject {
		row.DeletedAt = 1700
		return row
	}
	for name, tc := range map[string]struct {
		keys func(t *testing.T) *providerkey.Cipher
		last *sync_entity.SyncObject
		want error
	}{
		"unknown key id": {
			func(t *testing.T) *providerkey.Cipher { return key(t, newKey, oldKey) },
			providerRow(t, strangerKey, 8, "prov-last", "sk-last"), nil,
		},
		"unknown key id on a deleted row": {
			func(t *testing.T) *providerkey.Cipher { return key(t, newKey, oldKey) },
			tombstone(providerRow(t, strangerKey, 8, "prov-last", "sk-last")), nil,
		},
		"the old key was removed too early": {
			func(t *testing.T) *providerkey.Cipher { return key(t, newKey) },
			providerRow(t, oldKey, 8, "prov-last", "sk-last"), nil,
		},
		"no key configured": {
			func(*testing.T) *providerkey.Cipher { return nil },
			tombstone(providerRow(t, newKey, 8, "prov-last", "sk-last")), providerkey.ErrNotConfigured,
		},
	} {
		t.Run(name, func(t *testing.T) {
			keys := tc.keys(t)
			var rows []*sync_entity.SyncObject
			// 第一页全是旧密钥的内容，配错的那一行排在第二页：只有整张表都查过才动手。
			for i := range providerKeyScanBatch + 5 {
				row := &sync_entity.SyncObject{UserID: 7, SyncID: fmt.Sprintf("prov-%d", i), Payload: `{"api_key":""}`}
				if keys.HasOldKeys() {
					row = providerRow(t, oldKey, 7, row.SyncID, "sk-first")
				}
				rows = append(rows, row)
			}
			s := setupKeyStore(t, keys, append(rows, tc.last)...)
			before := snapshotRows(s.rows)

			_, err := runProviderKeyCheck(s.ctx)

			require.Error(t, err)
			if tc.want != nil {
				assert.ErrorIs(t, err, tc.want)
			}
			assert.Contains(t, err.Error(), "server.encryption_key")
			assert.Contains(t, err.Error(), "server.encryption_old_keys")
			for _, secret := range []string{oldKey, newKey, strangerKey, "sk-", "enc:v1:", tc.last.Payload} {
				assert.NotContains(t, err.Error(), secret)
			}
			assert.Equal(t, before, snapshotRows(s.rows))
			assert.Empty(t, s.trace.recorded(), "没开过写入事务，也没有广播")
			s.assertNothingSecretLogged("sk-first", "sk-last")
		})
	}
}

// 换密钥的主线：存活行与墓碑都换成当前密钥，除载荷外一列不动；已经是当前密钥的行不碰；
// 每一行先排账号序列、再锁行、再写，同在一个事务里；没有取版本号、没有广播。
func TestResealProviderKeys_GivenOldContent_ThenReencryptsItInPlaceAndReportsNoOldKeyLeft(t *testing.T) {
	deleted := providerRow(t, oldKey, 8, "prov-deleted", "sk-deleted")
	deleted.DeletedAt = 1700
	s := setupKeyStore(t, key(t, newKey, strangerKey, oldKey),
		providerRow(t, oldKey, 7, "prov-live", "sk-live"),
		providerRow(t, newKey, 7, "prov-current", "sk-current"),
		deleted,
	)
	before := snapshotRows(s.rows)

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Equal(t, []int64{1, 3}, s.writes)
	for i, plain := range []string{"sk-live", "sk-current", "sk-deleted"} {
		row := *s.rows[i]
		opened, err := providerkey.OpenPayload(key(t, newKey), providerkey.Ref{UserID: row.UserID, SyncID: row.SyncID}, row.Payload)
		require.NoError(t, err, "只靠当前密钥就打得开")
		assert.JSONEq(t, checkPlain(plain), opened)
		row.Payload = before[i].Payload
		assert.Equal(t, before[i], row, "除载荷外一列不动")
	}
	assert.Equal(t, before[1], *s.rows[1])
	assert.Equal(t, []string{
		"LockAccountSeq(7) inTx=true [BEGIN]",
		"FindForUpdate(prov-live) inTx=true [BEGIN]",
		"ReplacePayload(1) inTx=true [BEGIN]",
		"LockAccountSeq(8) inTx=true [BEGIN COMMIT BEGIN]",
		"FindForUpdate(prov-deleted) inTx=true [BEGIN COMMIT BEGIN]",
		"ReplacePayload(3) inTx=true [BEGIN COMMIT BEGIN]",
	}, s.trace.recorded())
	assert.Empty(t, s.messages(logStillInUse))
	s.assertNothingSecretLogged("sk-live", "sk-current", "sk-deleted")
}

func TestResealProviderKeys_GivenMoreRowsThanOnePage_ThenEveryPageIsReencrypted(t *testing.T) {
	var rows []*sync_entity.SyncObject
	for i := range 2*providerKeyScanBatch + 1 {
		rows = append(rows, providerRow(t, oldKey, 7, fmt.Sprintf("prov-%d", i), "sk-live"))
	}
	s := setupKeyStore(t, key(t, newKey, oldKey), rows...)

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Len(t, s.writes, len(rows))
	for _, row := range s.rows {
		require.True(t, opensWith(row, key(t, newKey)), row.SyncID)
	}
	for _, n := range s.pages {
		assert.LessOrEqual(t, n, providerKeyScanBatch)
	}
}

// 没配旧密钥就没有轮换这回事：只检查，不写入。
func TestCheckProviderKeys_GivenNoOldKeysConfigured_ThenOnlyChecks(t *testing.T) {
	s := setupKeyStore(t, key(t, newKey), providerRow(t, newKey, 7, "prov-1", "sk-live"))

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Empty(t, s.trace.recorded())
	assert.Empty(t, s.logs.All())
}

// 换完之后（或别的副本已经换完）再启动：没有可写的，报告 usesOld=false。
func TestCheckProviderKeys_GivenNothingUsesTheOldKey_ThenNoWritesAndReportsNoOldKey(t *testing.T) {
	s := setupKeyStore(t, key(t, newKey, oldKey), providerRow(t, newKey, 7, "prov-1", "sk-live"))

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Empty(t, s.trace.recorded())
}

// 扫描之后、加锁之前这一行被改过：以锁住之后读到的为准，绝不拿扫描时的旧内容覆盖。
func TestResealProviderKeys_GivenTheRowChangedAfterTheScan_ThenWorksFromTheLockedRow(t *testing.T) {
	replaceWith := func(next *sync_entity.SyncObject) func(*sync_entity.SyncObject) {
		return func(row *sync_entity.SyncObject) { row.Payload, row.Version = next.Payload, 9 }
	}
	t.Run("rewritten by another replica still on the old key", func(t *testing.T) {
		s := setupKeyStore(t, key(t, newKey, oldKey), providerRow(t, oldKey, 7, "prov-1", "sk-stale"))
		s.beforeLock = replaceWith(providerRow(t, oldKey, 7, "prov-1", "sk-fresh"))

		stillOld, err := runProviderKeyCheck(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)

		assert.Equal(t, "sk-fresh", payloadString(t, openedWith(t, s.rows[0], key(t, newKey)), "api_key"))
		assert.Equal(t, int64(9), s.rows[0].Version)
	})
	for name, next := range map[string]*sync_entity.SyncObject{
		"rewritten with the current key":        providerRow(t, newKey, 7, "prov-1", "sk-fresh"),
		"key cleared":                           {Payload: `{"name":"x","api_key":""}`},
		"re-encrypted first by another replica": providerRow(t, newKey, 7, "prov-1", "sk-stale"),
	} {
		t.Run(name, func(t *testing.T) {
			s := setupKeyStore(t, key(t, newKey, oldKey), providerRow(t, oldKey, 7, "prov-1", "sk-stale"))
			s.beforeLock = replaceWith(next)

			stillOld, err := runProviderKeyCheck(s.ctx)
			require.NoError(t, err)
			assert.False(t, stillOld)

			assert.Empty(t, s.writes)
			assert.Equal(t, next.Payload, s.rows[0].Payload)
		})
	}
	t.Run("purged", func(t *testing.T) {
		s := setupKeyStore(t, key(t, newKey, oldKey), providerRow(t, oldKey, 7, "prov-1", "sk-stale"))
		s.beforeLock = func(*sync_entity.SyncObject) { s.rows = nil }

		stillOld, err := runProviderKeyCheck(s.ctx)
		require.NoError(t, err)
		assert.False(t, stillOld)

		assert.Empty(t, s.writes)
	})
}

func openedWith(t *testing.T, row *sync_entity.SyncObject, c *providerkey.Cipher) string {
	t.Helper()
	out, err := providerkey.OpenPayload(c, providerkey.Ref{UserID: row.UserID, SyncID: row.SyncID}, row.Payload)
	require.NoError(t, err)
	return out
}

// 处理期间有别的写入又留下了旧密钥的内容（而且在已经走过的那一段）：最后的确认看得到它，
// 报告仍在使用旧密钥；下次启动接着换。
func TestResealProviderKeys_GivenOldContentAppearsBehindTheScan_ThenReportsStillInUse(t *testing.T) {
	s := setupKeyStore(t, key(t, newKey, oldKey),
		providerRow(t, newKey, 7, "prov-early", "sk-early"),
		providerRow(t, oldKey, 7, "prov-late", "sk-late"),
	)
	s.beforeLock = func(*sync_entity.SyncObject) {
		s.beforeLock = nil
		s.rows[0].Payload = providerRow(t, oldKey, 7, "prov-early", "sk-again").Payload
	}

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.True(t, stillOld)
	assert.Len(t, s.messages(logStillInUse), 1)

	stillOld, err = runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)
	assert.Equal(t, "sk-again", payloadString(t, openedWith(t, s.rows[0], key(t, newKey)), "api_key"))
}

// 处理期间出现了一段没有配置的密钥写下的密文：确认那一遍照样让启动失败，它原样留着。
func TestResealProviderKeys_GivenAnUnknownKeyAppearsWhileReencrypting_ThenFails(t *testing.T) {
	s := setupKeyStore(t, key(t, newKey, oldKey),
		providerRow(t, newKey, 7, "prov-early", "sk-early"),
		providerRow(t, oldKey, 7, "prov-late", "sk-late"),
	)
	foreign := providerRow(t, strangerKey, 7, "prov-early", "sk-foreign").Payload
	s.beforeLock = func(*sync_entity.SyncObject) { s.rows[0].Payload = foreign }

	_, err := runProviderKeyCheck(s.ctx)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.encryption_key")
	assert.Equal(t, foreign, s.rows[0].Payload)
}

// 中途写库失败：那一行回滚、启动失败；已经换过的留着，重启只做剩下的。
func TestResealProviderKeys_GivenInterrupted_ThenTheNextStartContinues(t *testing.T) {
	s := setupKeyStore(t, key(t, newKey, oldKey),
		providerRow(t, oldKey, 7, "prov-1", "sk-1"),
		providerRow(t, oldKey, 7, "prov-2", "sk-2"),
		providerRow(t, oldKey, 7, "prov-3", "sk-3"),
	)
	boom := errors.New("connection lost")
	s.replaceErr = func(id int64) error {
		if id == 2 {
			return boom
		}
		return nil
	}

	_, err := runProviderKeyCheck(s.ctx)
	require.ErrorIs(t, err, boom)

	assert.Equal(t, []int64{1}, s.writes)
	assert.Equal(t, []string{"BEGIN", "COMMIT", "BEGIN", "ROLLBACK"}, s.trace.txLog.Events())

	s.replaceErr = nil
	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)
	assert.Equal(t, []int64{1, 2, 3}, s.writes, "第一行不再重写")
}

// 不是密文的值、信封残缺的值、编号认得却打不开的密文：都不挡启动、原样保留，日志里只有
// 账号与供应商标识。没有一行用着旧密钥时报告 usesOld=false。
func TestCheckProviderKeys_GivenDamagedValues_ThenStartsKeepsThemAndLogsOnlyIdentifiers(t *testing.T) {
	moved := providerRow(t, newKey, 8, "prov-moved", "sk-moved")
	moved.UserID = 7
	s := setupKeyStore(t, key(t, newKey, oldKey),
		&sync_entity.SyncObject{UserID: 7, SyncID: "prov-plain", Payload: checkPlain("sk-plain")},
		&sync_entity.SyncObject{UserID: 7, SyncID: "prov-noid", Payload: checkPlain("enc:v1:AAAA")},
		corrupted(t, providerRow(t, newKey, 8, "prov-corrupt", "sk-corrupt")),
		moved,
		providerRow(t, newKey, 8, "prov-ok", "sk-ok"),
	)
	before := snapshotRows(s.rows)

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Equal(t, before, snapshotRows(s.rows))
	assert.Empty(t, s.trace.recorded())
	var logged []map[string]any
	for _, entry := range s.messages(logDamaged) {
		assert.Equal(t, zapcore.WarnLevel, entry.Level)
		logged = append(logged, entry.ContextMap())
	}
	assert.Equal(t, []map[string]any{
		{"userId": int64(7), "syncId": "prov-plain"},
		{"userId": int64(7), "syncId": "prov-noid"},
		{"userId": int64(8), "syncId": "prov-corrupt"},
		{"userId": int64(7), "syncId": "prov-moved"},
	}, logged)
	s.assertNothingSecretLogged("sk-plain", "sk-corrupt", "sk-moved", "sk-ok", "AAAA")
}

// 不是密文的值也不挡「没配密钥」的启动。
func TestCheckProviderKeys_GivenOnlyDamagedValuesAndNoKeyConfigured_ThenStarts(t *testing.T) {
	s := setupKeyStore(t, nil, &sync_entity.SyncObject{UserID: 7, SyncID: "prov-plain", Payload: checkPlain("sk-plain")})

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.False(t, stillOld)

	assert.Len(t, s.messages(logDamaged), 1)
}

// 用着旧密钥、却已经打不开的密文换不了：其余照换，但旧密钥不能移除——移除之后它就是
// 「密钥没有配置」，下次启动会失败。墓碑也算。
func TestResealProviderKeys_GivenCorruptOldCiphertextOnADeletedRow_ThenKeepsItAndReportsStillInUse(t *testing.T) {
	stuck := corrupted(t, providerRow(t, oldKey, 8, "prov-stuck", "sk-stuck"))
	stuck.DeletedAt = 1700
	s := setupKeyStore(t, key(t, newKey, oldKey), stuck, providerRow(t, oldKey, 7, "prov-1", "sk-1"))
	before := *s.rows[0]

	stillOld, err := runProviderKeyCheck(s.ctx)
	require.NoError(t, err)
	assert.True(t, stillOld)

	assert.Equal(t, before, *s.rows[0])
	assert.True(t, opensWith(s.rows[1], key(t, newKey)))
	still := s.messages(logStillInUse)
	require.Len(t, still, 1)
	assert.Equal(t, map[string]any{"userId": int64(8), "syncId": "prov-stuck"}, still[0].ContextMap())
	s.assertNothingSecretLogged("sk-stuck", "sk-1")

	providerkey.SetDefault(key(t, newKey))
	_, err = runProviderKeyCheck(s.ctx)
	assert.Error(t, err, "此时移除旧密钥，启动就会失败")
}

// 读表失败不能当成「没有密文」放过去。
func TestCheckProviderKeys_GivenTheScanFails_ThenFails(t *testing.T) {
	providerkey.SetDefault(nil)
	t.Cleanup(func() { providerkey.SetDefault(mustKeys(testEncryptionKey)) })
	objects := mock_sync_repo.NewMockSyncObjectRepo(gomock.NewController(t))
	sync_repo.RegisterSyncObject(objects)
	boom := errors.New("connection refused")
	objects.EXPECT().ListAllByKindAfter(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, boom)

	_, err := CheckProviderKeys(context.Background())
	assert.ErrorIs(t, err, boom)
}

const mismatchMessage = "the encryption key does not match the one this database was created with; " +
	"restore it or put the old one in server.encryption_old_keys"

func masterCheckValue(t *testing.T, encoded string) string {
	t.Helper()
	keys, err := providerkey.ParseKeys(encoded)
	require.NoError(t, err)
	return keys.CheckValue()
}

// setupMasterKey 清空进程内的默认 Cipher 与来源，并把校验值仓储换成 mock。
func setupMasterKey(t *testing.T) (*mock_keycheck_repo.MockKeyCheckRepo, context.Context) {
	t.Helper()
	repo := mock_keycheck_repo.NewMockKeyCheckRepo(gomock.NewController(t))
	keycheck_repo.RegisterKeyCheck(repo)
	providerkey.SetDefault(nil)
	providerkey.SetDefaultSource(providerkey.Source{})
	t.Cleanup(func() {
		keycheck_repo.RegisterKeyCheck(nil)
		providerkey.SetDefault(mustKeys(testEncryptionKey))
		providerkey.SetDefaultSource(providerkey.Source{})
	})
	return repo, context.Background()
}

func readKeyFile(t *testing.T, dataDir string) *providerkey.Keys {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, "secret.key"))
	require.NoError(t, err, "没配密钥且没有校验值时自动生成 data/secret.key")
	keys, err := providerkey.ParseKeys(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return keys
}

func assertCipherSealsWith(t *testing.T, key string) {
	t.Helper()
	installed := providerkey.Default()
	require.NotNil(t, installed, "校验通过之后才装上供应商 key 的 Cipher")
	wantKeys, err := providerkey.ParseKeys(key)
	require.NoError(t, err)
	want := wantKeys.Cipher(providerkey.PurposeProviderAPIKey)
	ref := providerkey.Ref{UserID: 7, SyncID: "prov-1"}
	sealed, err := installed.Seal(ref, "sk-secret")
	require.NoError(t, err)
	opened, err := want.Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened)

	hookCipher := providerkey.CipherFor(providerkey.PurposeAutomationWebhook)
	require.NotNil(t, hookCipher, "同一套已校验主密钥同时供 Webhook 用途派生")
	hookRef := providerkey.Ref{UserID: 7, SyncID: "auto-1", Object: providerkey.RefObjectAutomationWebhook}
	hookSealed, err := hookCipher.Seal(hookRef, "hook-token")
	require.NoError(t, err)
	hookOpened, err := wantKeys.Cipher(providerkey.PurposeAutomationWebhook).Open(hookRef, hookSealed)
	require.NoError(t, err)
	assert.Equal(t, "hook-token", hookOpened)
}

// 首次启动、哪里都没配密钥、库里也没有校验值：生成 data/secret.key，写入校验值，
// 装上供应商 key 的 Cipher，来源是自动生成的密钥文件。
func TestInstallMasterKey_GivenNothingConfiguredAndNoCheck_ThenGeneratesFileInsertsCheckAndInstallsCipher(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(nil, nil)
	var inserted *keycheck_entity.KeyCheck
	repo.EXPECT().Insert(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, row *keycheck_entity.KeyCheck) error {
		inserted = row
		return nil
	})

	require.NoError(t, InstallMasterKey(ctx, "", "", dataDir))

	require.NotNil(t, inserted, "首次使用要把校验值写进库")
	assert.Equal(t, keycheck_entity.PurposeMaster, inserted.Purpose)
	keys := readKeyFile(t, dataDir)
	assert.Equal(t, keys.CheckValue(), inserted.CheckValue)

	source := providerkey.DefaultSource()
	assert.Equal(t, providerkey.SourceFile, source.Kind)
	assert.Equal(t, filepath.Join(dataDir, "secret.key"), source.Path)
	assertCipherSealsWith(t, string(mustReadTrimmed(t, filepath.Join(dataDir, "secret.key"))))
}

// 配了密钥、库里还没有校验值：不生成文件，写入配置密钥算出的校验值，来源是部署配置。
func TestInstallMasterKey_GivenConfiguredKeyAndNoCheck_ThenInsertsTheCheckAndUsesConfig(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(nil, nil)
	repo.EXPECT().Insert(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, row *keycheck_entity.KeyCheck) error {
		assert.Equal(t, masterCheckValue(t, testEncryptionKey), row.CheckValue)
		return nil
	})

	require.NoError(t, InstallMasterKey(ctx, testEncryptionKey, "", dataDir))

	assert.Equal(t, providerkey.Source{Kind: providerkey.SourceConfig}, providerkey.DefaultSource())
	_, err := os.Stat(filepath.Join(dataDir, "secret.key"))
	assert.ErrorIs(t, err, os.ErrNotExist, "显式配置优先，不生成密钥文件")
	assertCipherSealsWith(t, testEncryptionKey)
}

// 库里的校验值与文件里的密钥一致：什么都不写，照常装上 Cipher。
func TestInstallMasterKey_GivenMatchingFileKeyAndCheck_ThenWritesNothing(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "secret.key"), []byte(testEncryptionKey+"\n"), 0o600))
	row := &keycheck_entity.KeyCheck{ID: 9, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, testEncryptionKey)}
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(row, nil)

	require.NoError(t, InstallMasterKey(ctx, "", "", dataDir))

	assert.Equal(t, masterCheckValue(t, testEncryptionKey), row.CheckValue, "发起比对时不改写手里的行")
	assert.Equal(t, providerkey.SourceFile, providerkey.DefaultSource().Kind)
	assertCipherSealsWith(t, testEncryptionKey)
}

// 库里的校验值与当前密钥不符：拒绝启动、一个字节都不写、也不装 Cipher。
func TestInstallMasterKey_GivenADifferentKeyAndCheck_ThenFailsWithoutWritingOrInstalling(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	row := &keycheck_entity.KeyCheck{ID: 9, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, otherEncryptionKey)}
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(row, nil)

	err := InstallMasterKey(ctx, testEncryptionKey, "", dataDir)

	require.Error(t, err)
	assert.Contains(t, err.Error(), mismatchMessage)
	assert.Nil(t, providerkey.Default(), "校验不通过就不装 Cipher")
	assert.Nil(t, providerkey.CipherFor(providerkey.PurposeAutomationWebhook), "校验不通过就不装主密钥集")
	assert.Equal(t, providerkey.Source{}, providerkey.DefaultSource())
	_, statErr := os.Stat(filepath.Join(dataDir, "secret.key"))
	assert.ErrorIs(t, statErr, os.ErrNotExist)
	assert.Equal(t, masterCheckValue(t, otherEncryptionKey), row.CheckValue, "库里的值原样保留")
}

// 库里有校验值而配置和文件都找不到密钥：拒绝启动，绝不生成新密钥。
func TestInstallMasterKey_GivenACheckButNoKeyAnywhere_ThenRefusesAndGeneratesNothing(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	row := &keycheck_entity.KeyCheck{ID: 9, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, otherEncryptionKey)}
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(row, nil)

	err := InstallMasterKey(ctx, "", "", dataDir)

	require.ErrorIs(t, err, providerkey.ErrKeyMissing)
	assert.Nil(t, providerkey.Default())
	_, statErr := os.Stat(filepath.Join(dataDir, "secret.key"))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "已有校验值时绝不生成新密钥")
}

// 轮换：当前是新密钥、旧密钥配在 encryption_old_keys，库里的校验值属于旧密钥——
// 把校验值换成新密钥算出的值，之后的密文只由新密钥写。
func TestInstallMasterKey_GivenRotation_ThenUpdatesTheCheckToTheCurrentKey(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	row := &keycheck_entity.KeyCheck{ID: 9, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, oldKey)}
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(row, nil)
	repo.EXPECT().Update(ctx, int64(9), masterCheckValue(t, newKey)).Return(nil)

	require.NoError(t, InstallMasterKey(ctx, newKey, oldKey, dataDir))

	assert.Equal(t, providerkey.Source{Kind: providerkey.SourceConfig}, providerkey.DefaultSource())
	assertCipherSealsWith(t, newKey)
}

// 写校验值失败就不要装 Cipher：否则服务会带着一把「库里没记下」的密钥开始收请求。
func TestInstallMasterKey_GivenTheCheckWriteFails_ThenFailsWithoutInstalling(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(nil, nil)
	boom := errors.New("connection lost")
	repo.EXPECT().Insert(ctx, gomock.Any()).Return(boom)

	err := InstallMasterKey(ctx, testEncryptionKey, "", dataDir)

	assert.ErrorIs(t, err, boom)
	assert.Nil(t, providerkey.Default())
}

// dupCheckValue 是另一个副本先写下校验值时 Insert 撞上唯一键的那个错。
func dupCheckValue() error {
	return &mysql.MySQLError{Number: 1062,
		Message: "Duplicate entry 'master' for key 'server_key_checks.uk_server_key_checks_purpose'"}
}

// 两个副本同时首次启动：都读到「没有校验值」，后写的那个撞上唯一键。它要回读别人刚写下的
// 那一行再比对——同一把密钥就照常启动，而不是失败一次、等重启才好。
func TestInstallMasterKey_GivenAnotherReplicaInsertedTheSameKeyFirst_ThenStartsNormally(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	winner := &keycheck_entity.KeyCheck{ID: 3, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, testEncryptionKey)}
	gomock.InOrder(
		repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(nil, nil),
		repo.EXPECT().Insert(ctx, gomock.Any()).Return(dupCheckValue()),
		repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(winner, nil),
	)

	require.NoError(t, InstallMasterKey(ctx, testEncryptionKey, "", dataDir))

	assertCipherSealsWith(t, testEncryptionKey)
}

// 撞键之后回读到的是另一把密钥的校验值（两个副本各自生成了密钥文件）：照常按不符拒绝启动。
func TestInstallMasterKey_GivenAnotherReplicaInsertedADifferentKeyFirst_ThenRefuses(t *testing.T) {
	repo, ctx := setupMasterKey(t)
	dataDir := t.TempDir()
	winner := &keycheck_entity.KeyCheck{ID: 3, Purpose: keycheck_entity.PurposeMaster, CheckValue: masterCheckValue(t, otherEncryptionKey)}
	gomock.InOrder(
		repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(nil, nil),
		repo.EXPECT().Insert(ctx, gomock.Any()).Return(dupCheckValue()),
		repo.EXPECT().Get(ctx, keycheck_entity.PurposeMaster).Return(winner, nil),
	)

	err := InstallMasterKey(ctx, testEncryptionKey, "", dataDir)

	require.Error(t, err)
	assert.Contains(t, err.Error(), mismatchMessage)
	assert.Nil(t, providerkey.Default())
}

func mustReadTrimmed(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	return []byte(strings.TrimSpace(string(raw)))
}
