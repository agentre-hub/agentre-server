package sync_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 账号同步数据占用 = 对象载荷字节 + 头像正文字节（规格 2026-12-03「账号」「用量」）。
// 两个 SUM 各一条按账号分组的查询；口径在这里定一次，用量页复用同一个方法。
const objectBytesSQL = "SELECT user_id, COALESCE(SUM(LENGTH(payload)),0) AS bytes " +
	"FROM sync_objects WHERE user_id IN (?,?) GROUP BY user_id"

const avatarBytesSQL = "SELECT user_id, COALESCE(SUM(LENGTH(content)),0) AS bytes " +
	"FROM sync_avatars WHERE user_id IN (?,?) GROUP BY user_id"

func TestStorageBytesByUsers_SumsObjectsAndAvatarsPerAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(objectBytesSQL)).
		WithArgs(int64(7), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
			AddRow(int64(7), int64(1000)).
			AddRow(int64(9), int64(2000)))
	mock.ExpectQuery(regexp.QuoteMeta(avatarBytesSQL)).
		WithArgs(int64(7), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
			AddRow(int64(7), int64(300)))

	got, err := NewSyncObject().StorageBytesByUsers(ctx, []int64{7, 9})
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{7: 1300, 9: 2000}, got,
		"一个账号只有头像、另一个只有对象时也都要有数")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStorageBytesByUsers_GivenNoAccounts_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	got, err := NewSyncObject().StorageBytesByUsers(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStorageBytesByUsers_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(objectBytesSQL)).WillReturnError(broken)

	got, err := NewSyncObject().StorageBytesByUsers(ctx, []int64{7, 9})
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 用量页要的是全站合计与「占用最多的账号」：同两条聚合语句去掉账号名单，
// 一条语句读出所有账号的字节数（不按账号逐条查）。
const wantObjectBytesAllUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(payload)),0) AS bytes " +
	"FROM sync_objects GROUP BY user_id"

const wantAvatarBytesAllUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(content)),0) AS bytes " +
	"FROM sync_avatars GROUP BY user_id"

func TestStorageBytesByAllUsers_SumsEveryAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(wantObjectBytesAllUsersSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
			AddRow(int64(7), int64(1000)).
			AddRow(int64(9), int64(2000)).
			AddRow(int64(11), int64(50)))
	mock.ExpectQuery(regexp.QuoteMeta(wantAvatarBytesAllUsersSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
			AddRow(int64(7), int64(300)).
			AddRow(int64(11), int64(10)))

	got, err := NewSyncObject().StorageBytesByAllUsers(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{7: 1300, 9: 2000, 11: 60}, got,
		"只有对象、只有头像、两者都有，都要按账号相加")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStorageBytesByAllUsers_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(wantObjectBytesAllUsersSQL)).WillReturnError(broken)

	got, err := NewSyncObject().StorageBytesByAllUsers(ctx)
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
