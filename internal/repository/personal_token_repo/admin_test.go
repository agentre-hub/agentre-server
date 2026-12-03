package personal_token_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 后台个人令牌清单只取展示用的事实：密钥摘要与范围不在这一份形状里，也就不可能
// 顺着答复漏出去（Hard invariant）。
const wantAdminTokenColumns = "personal_tokens.id, personal_tokens.name, " +
	"personal_tokens.user_id, personal_tokens.createtime, " +
	"personal_tokens.last_used_at, personal_tokens.expires_at, " +
	"COALESCE(users.display_name,'') AS owner_name, " +
	"COALESCE(users.email,'') AS owner_email"

const wantAdminTokenFrom = " FROM `personal_tokens`" +
	" LEFT JOIN users ON users.id = personal_tokens.user_id"

const adminTokenCountSQL = "SELECT count(*)" + wantAdminTokenFrom

const adminTokenListSQL = "SELECT " + wantAdminTokenColumns + wantAdminTokenFrom +
	" ORDER BY personal_tokens.createtime DESC, personal_tokens.id DESC LIMIT ? OFFSET ?"

// 后台个人令牌清单：所属账号在同一条 SQL 里 JOIN 出来（不按行回查），创建时间倒序；
// total 与取行走同一段 FROM，是整张表的条数而不是本页条数。
func TestListForAdmin_JoinsOwnerAndPagesNewestFirst(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminTokenCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(42)))
	mock.ExpectQuery(regexp.QuoteMeta(adminTokenListSQL)).
		WithArgs(10, 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "user_id", "createtime", "last_used_at", "expires_at",
			"owner_name", "owner_email",
		}).AddRow(int64(5), "ci", int64(9), int64(1700000000000), int64(0), int64(1800000000000),
			"Bob", "bob@example.com"))

	rows, total, err := NewPersonalToken().ListForAdmin(ctx, AdminTokenQuery{Offset: 20, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	require.Len(t, rows, 1)
	assert.Equal(t, AdminToken{
		ID: 5, Name: "ci", UserID: 9, Createtime: 1700000000000,
		LastUsedAt: 0, ExpiresAt: 1800000000000,
		OwnerName: "Bob", OwnerEmail: "bob@example.com",
	}, *rows[0])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有分页窗口时（服务层永远会给，但仓储不为 0 编一个上限）不拼 LIMIT/OFFSET。
func TestListForAdmin_GivenNoWindow_ThenNoLimitOffset(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminTokenCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + wantAdminTokenColumns + wantAdminTokenFrom +
		" ORDER BY personal_tokens.createtime DESC, personal_tokens.id DESC")).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	rows, total, err := NewPersonalToken().ListForAdmin(ctx, AdminTokenQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}
