package setting_repo

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const insertSQL = "INSERT INTO `server_settings` (`section`,`value`,`updated_by`,`updatetime`) " +
	"VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE `value`=VALUES(`value`)," +
	"`updated_by`=VALUES(`updated_by`),`updatetime`=VALUES(`updatetime`)"

// ListAll 交回全部行：没有行不是错误——「一行都没有」正是首次部署、全部取缺省值。
func TestListAll_GivenNoRows_ThenAnEmptySlice(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `server_settings` ORDER BY id")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "section", "value", "updated_by", "updatetime"}))

	rows, err := NewSetting().ListAll(ctx)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListAll_GivenRows_ThenTheyComeBackWithTheirRawJSON(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `server_settings` ORDER BY id")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "section", "value", "updated_by", "updatetime"}).
			AddRow(int64(1), "network", []byte(`{"port_forward_domain":"fw.example.com"}`), int64(7), int64(1000)).
			AddRow(int64(2), "release", []byte(`{"release_enabled":true}`), int64(7), int64(2000)))

	rows, err := NewSetting().ListAll(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, "network", rows[0].Section)
	assert.JSONEq(t, `{"port_forward_domain":"fw.example.com"}`, rows[0].Value)
	assert.Equal(t, int64(7), rows[0].UpdatedBy)
	assert.Equal(t, int64(2000), rows[1].Updatetime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Upsert 是一条按 section 唯一键原子裁决的 INSERT … ON DUPLICATE KEY UPDATE：一个分节一行，
// 与审计记录一起写在调用方的事务里。value 是 json 列，参数必须是 string：开着
// interpolateParams 时 []byte 会被插值成 `_binary'…'`，MySQL 以 Error 3144 拒收
// （sqlmock 按类型严格比对，[]byte 对不上）。
func TestUpsert_GivenASection_ThenItReplacesTheRowInOneStatement(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).
		WithArgs("network", `{"port_forward_domain":"fw.example.com"}`, int64(7), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewSetting().Upsert(ctx, "network", json.RawMessage(`{"port_forward_domain":"fw.example.com"}`), 7)
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestUpsert_GivenTheWriteFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := NewSetting().Upsert(ctx, "network", json.RawMessage(`{}`), 7)
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}
