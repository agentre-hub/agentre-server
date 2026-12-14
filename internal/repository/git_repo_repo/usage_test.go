package git_repo_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// Given 两个账号各有两个仓库；Then 一条按账号分组的聚合语句交出每个账号的字节合计。
func TestUsage_StorageBytesByAllUsersGroupsOnce(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT user_id, COALESCE(SUM(size_bytes),0) AS bytes FROM git_repos GROUP BY user_id",
	)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
		AddRow(int64(7), int64(1300)).
		AddRow(int64(9), int64(42)))

	got, err := Usage().StorageBytesByAllUsers(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{7: 1300, 9: 42}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Given 没有任何仓库；Then 结果为空 map（调用方按 0 处理），不是错误。
func TestUsage_StorageBytesByAllUsersEmpty(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT user_id, COALESCE(SUM(size_bytes),0) AS bytes FROM git_repos GROUP BY user_id",
	)).WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}))

	got, err := Usage().StorageBytesByAllUsers(ctx)
	require.NoError(t, err)
	assert.Empty(t, got)
}
