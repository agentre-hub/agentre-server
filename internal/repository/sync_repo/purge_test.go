package sync_repo

import (
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// wantAccountPurgeExecs 是一个账号名下同步数据的五张表，逐条写死，不从实现里读。
// sync_account_seqs 没有实体、单行表，直删；其余分批删（参数是「账号、批大小」）。
var wantAccountPurgeExecs = []struct {
	sql  string
	args []driver.Value
}{
	{"DELETE FROM `sync_objects` WHERE user_id=? LIMIT ?", []driver.Value{int64(7), int64(dbutil.CleanupBatchSize)}},
	{"DELETE FROM `sync_avatars` WHERE user_id=? LIMIT ?", []driver.Value{int64(7), int64(dbutil.CleanupBatchSize)}},
	{"DELETE FROM `sync_device_states` WHERE user_id=? LIMIT ?", []driver.Value{int64(7), int64(dbutil.CleanupBatchSize)}},
	{"DELETE FROM sync_account_seqs WHERE user_id = ?", []driver.Value{int64(7)}},
	{"DELETE FROM `device_local_paths` WHERE user_id=? LIMIT ?", []driver.Value{int64(7), int64(dbutil.CleanupBatchSize)}},
}

// 五张表各一条 DELETE，跑在调用方给的那条事务里，不自开事务。
func TestPurgeAccount_DeletesTheAccountsSyncRowsInsideTheCallersTransaction(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectBegin()
	for _, want := range wantAccountPurgeExecs {
		mock.ExpectExec(regexp.QuoteMeta(want.sql)).
			WithArgs(want.args...).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectCommit()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewSyncState().PurgeAccount(db.WithContextDB(ctx, tx), 7)
	})

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet(), "表、条件或顺序不对")
}

// 中途一条失败就带着错误回去，后面的表不再删：调用方的事务整体回滚。
func TestPurgeAccount_GivenADeleteFails_ThenItStopsAndReturnsTheError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	boom := errors.New("connection reset")

	mock.ExpectBegin()
	for _, want := range wantAccountPurgeExecs[:3] {
		mock.ExpectExec(regexp.QuoteMeta(want.sql)).
			WithArgs(want.args...).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectExec(regexp.QuoteMeta(wantAccountPurgeExecs[3].sql)).
		WithArgs(wantAccountPurgeExecs[3].args...).
		WillReturnError(boom)
	mock.ExpectRollback()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewSyncState().PurgeAccount(db.WithContextDB(ctx, tx), 7)
	})

	assert.ErrorIs(t, err, boom)
	assert.NoError(t, mock.ExpectationsWereMet(), "失败之后不该继续删后面的表")
}
