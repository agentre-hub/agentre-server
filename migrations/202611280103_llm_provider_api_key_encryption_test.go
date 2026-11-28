package migrations

import (
	"database/sql/driver"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 迁移 202611280103（规格 2026-11-25「迁移」规则 9）：server 上已有的明文供应商 key 原地
// 加密。已是密文的行不动（重跑结果相同），没有 key 的行不动；库里有明文 key 却没配加密
// 密钥时迁移失败——启动因此失败，而不是留着明文接着跑。

const migrationTestKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64("0123456789abcdef0123456789abcdef")

const plainProviderPayload = `{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[]}`

// payloadArg 把 UPDATE 写下的载荷收进 *got，同时放行。
type payloadArg struct{ got *string }

func (a payloadArg) Match(v driver.Value) bool {
	s, ok := v.(string)
	if ok {
		*a.got = s
	}
	return ok
}

func migrationKeys(t *testing.T) *providerkey.Cipher {
	t.Helper()
	c, err := providerkey.ParseKey(migrationTestKey)
	require.NoError(t, err)
	return c
}

func providerRows(rows ...[]driver.Value) *sqlmock.Rows {
	out := sqlmock.NewRows([]string{"id", "user_id", "sync_id", "payload"})
	for _, r := range rows {
		out.AddRow(r...)
	}
	return out
}

var selectProviders = regexp.QuoteMeta("SELECT id, user_id, sync_id, payload FROM sync_objects WHERE kind = ?")

func TestSealProviderAPIKeys_GivenPlaintextKeys_ThenEncryptsOnlyThoseInPlace(t *testing.T) {
	keys := migrationKeys(t)
	alreadySealed, err := providerkey.SealPayload(keys, providerkey.Ref{UserID: 8, SyncID: "prov-b"}, plainProviderPayload)
	require.NoError(t, err)
	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectQuery(selectProviders).WithArgs("llm_provider").WillReturnRows(providerRows(
		[]driver.Value{int64(1), int64(7), "prov-a", plainProviderPayload},
		[]driver.Value{int64(2), int64(8), "prov-b", alreadySealed},
		[]driver.Value{int64(3), int64(7), "prov-gone", `{}`},
		[]driver.Value{int64(4), int64(7), "prov-nokey", `{"name":"y","api_key":""}`},
	))
	var written string
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_objects SET payload = ? WHERE id = ?")).
		WithArgs(payloadArg{got: &written}, int64(1)).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, sealProviderAPIKeys(gormDB, keys))

	require.NoError(t, mock.ExpectationsWereMet(), "只改写还是明文的那一行")
	assert.NotContains(t, written, "sk-secret")
	opened, err := providerkey.OpenPayload(keys, providerkey.Ref{UserID: 7, SyncID: "prov-a"}, written)
	require.NoError(t, err)
	assert.JSONEq(t, plainProviderPayload, opened, "解开就是迁移之前那份正文")
}

func TestSealProviderAPIKeys_GivenPlaintextKeyButNoEncryptionKey_ThenFailsWithoutWriting(t *testing.T) {
	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectQuery(selectProviders).WithArgs("llm_provider").WillReturnRows(providerRows(
		[]driver.Value{int64(1), int64(7), "prov-a", plainProviderPayload},
	))

	err := sealProviderAPIKeys(gormDB, nil)

	assert.ErrorIs(t, err, providerkey.ErrNotConfigured)
	assert.Contains(t, err.Error(), "provider_key_encryption_key", "错误要说出该配哪一项")
	assert.NotContains(t, err.Error(), "sk-secret")
	require.NoError(t, mock.ExpectationsWereMet(), "一行都不写")
}

// 没有任何明文 key（全新库、e2e 库）时不需要加密密钥。
func TestSealProviderAPIKeys_GivenNothingToSeal_ThenSucceedsWithoutEncryptionKey(t *testing.T) {
	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectQuery(selectProviders).WithArgs("llm_provider").WillReturnRows(providerRows(
		[]driver.Value{int64(3), int64(7), "prov-gone", `{}`},
	))

	require.NoError(t, sealProviderAPIKeys(gormDB, nil))
	require.NoError(t, mock.ExpectationsWereMet())
}
