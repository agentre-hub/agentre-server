package user_repo

import (
	"database/sql/driver"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const listCountSQL = "SELECT count(*) FROM `users`"

const listSelectSQL = "SELECT * FROM `users`"

func userRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "email", "display_name", "avatar_url", "status", "createtime"})
}

// 后台账号清单：没有筛选时按注册时间倒序（新的在前），分页窗口原样下推。
func TestListForAdmin_NoFilterOrdersNewestFirstAndPages(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(listCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))
	mock.ExpectQuery(regexp.QuoteMeta(listSelectSQL+" ORDER BY createtime DESC, id DESC LIMIT ? OFFSET ?")).
		WithArgs(10, 20).
		WillReturnRows(userRows().
			AddRow(int64(9), "b@example.com", "Bob", "", consts.ACTIVE, int64(200)).
			AddRow(int64(7), "a@example.com", "Ada", "", consts.BAN, int64(100)))

	got, total, err := NewUser().ListForAdmin(ctx, ListQuery{Offset: 20, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	require.Len(t, got, 2)
	assert.Equal(t, int64(9), got[0].ID)
	assert.Equal(t, int64(7), got[1].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 搜索、状态、管理员三个筛选落在同一段 WHERE 上：计数与取行看的是同一批行。
func TestListForAdmin_EveryFilterNarrowsTheSameWhere(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	where := " WHERE (display_name LIKE ? OR email LIKE ?) AND status=? " +
		"AND EXISTS (SELECT 1 FROM user_admins WHERE user_admins.user_id = users.id)"
	args := []driver.Value{"%bob%", "%bob%", consts.BAN}

	mock.ExpectQuery(regexp.QuoteMeta(listCountSQL + where)).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta(listSelectSQL + where + " ORDER BY createtime DESC, id DESC LIMIT ?")).
		WithArgs(append(args, 50)...).WillReturnRows(userRows())

	got, total, err := NewUser().ListForAdmin(ctx, ListQuery{
		Q: "bob", Status: consts.BAN, AdminOnly: true, Limit: 50,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 搜索框里的 % 与 _ 是字面量，不是通配符；反斜杠本身也要先转义。
func TestListForAdmin_EscapesLikeWildcards(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	want := `%50\%\_off\\%`

	mock.ExpectQuery(regexp.QuoteMeta(listCountSQL+" WHERE display_name LIKE ? OR email LIKE ?")).
		WithArgs(want, want).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(listSelectSQL+" WHERE display_name LIKE ? OR email LIKE ?"+
		" ORDER BY createtime DESC, id DESC LIMIT ?")).
		WithArgs(want, want, 50).
		WillReturnRows(userRows())

	_, _, err := NewUser().ListForAdmin(ctx, ListQuery{Q: `50%_off\`, Limit: 50})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 第一页不带 OFFSET：窗口从 0 开始，语句里就不该多出一段。
func TestListForAdmin_GivenFirstPage_ThenNoOffsetClause(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(listCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(listSelectSQL + " ORDER BY createtime DESC, id DESC LIMIT ?")).
		WithArgs(50).
		WillReturnRows(userRows())

	_, _, err := NewUser().ListForAdmin(ctx, ListQuery{Limit: 50})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}
