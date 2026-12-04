package user_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const adminUserCountsSQL = "SELECT COUNT(*) AS total, " +
	"COALESCE(SUM(createtime >= ?),0) AS new_7d, " +
	"COALESCE(SUM(status = ?),0) AS banned FROM users"

// 概览的账号三格来自同一条查询：总数、7 天新增（createtime 是毫秒，边界由调用方算好
// 传进来）与已封禁数。
func TestCountsForAdmin_OneQueryReturnsTotalNewAndBanned(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminUserCountsSQL)).
		WithArgs(int64(1700000000000), consts.BAN).
		WillReturnRows(sqlmock.NewRows([]string{"total", "new_7d", "banned"}).
			AddRow(int64(120), int64(9), int64(4)))

	got, err := NewUser().CountsForAdmin(ctx, 1700000000000)
	require.NoError(t, err)
	assert.Equal(t, AdminUserCounts{Total: 120, New7d: 9, Banned: 4}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 空表时 SUM 是 NULL，COALESCE 把它折成 0：三格永远是数字，不是 NULL。
func TestCountsForAdmin_GivenEmptyTable_ThenZeros(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminUserCountsSQL)).
		WithArgs(int64(1700000000000), consts.BAN).
		WillReturnRows(sqlmock.NewRows([]string{"total", "new_7d", "banned"}).
			AddRow(int64(0), int64(0), int64(0)))

	got, err := NewUser().CountsForAdmin(ctx, 1700000000000)
	require.NoError(t, err)
	assert.Equal(t, AdminUserCounts{}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountsForAdmin_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(adminUserCountsSQL)).WillReturnError(broken)

	got, err := NewUser().CountsForAdmin(ctx, 1700000000000)
	assert.ErrorIs(t, err, broken)
	assert.Equal(t, AdminUserCounts{}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
