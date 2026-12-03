package user_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestAdminIsAdmin(t *testing.T) {
	t.Run("命中一行返回 true", func(t *testing.T) {
		ctx, _, mock := hubtest.Database(t)
		repo := NewAdmin()

		mock.ExpectQuery(regexp.QuoteMeta("SELECT `user_id` FROM `user_admins` WHERE user_id=? LIMIT ?")).
			WithArgs(int64(7), 1).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)))

		ok, err := repo.IsAdmin(ctx, 7)
		assert.NoError(t, err)
		assert.True(t, ok)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("没有行返回 false", func(t *testing.T) {
		ctx, _, mock := hubtest.Database(t)
		repo := NewAdmin()

		mock.ExpectQuery(regexp.QuoteMeta("SELECT `user_id` FROM `user_admins` WHERE user_id=? LIMIT ?")).
			WithArgs(int64(7), 1).
			WillReturnRows(sqlmock.NewRows([]string{"user_id"}))

		ok, err := repo.IsAdmin(ctx, 7)
		assert.NoError(t, err)
		assert.False(t, ok)
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestAdminCount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	repo := NewAdmin()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT count(*) FROM `user_admins`")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))

	n, err := repo.Count(ctx)
	assert.NoError(t, err)
	assert.Equal(t, int64(3), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminGrantIsIdempotent(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	repo := NewAdmin()

	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO user_admins (user_id, createtime) VALUES (?,?) ON DUPLICATE KEY UPDATE user_id=user_id")).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))

	assert.NoError(t, repo.Grant(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminRevoke(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	repo := NewAdmin()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `user_admins` WHERE user_id=?")).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	assert.NoError(t, repo.Revoke(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminListIDs(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	repo := NewAdmin()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT `user_id` FROM `user_admins`")).
		WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(int64(7)).AddRow(int64(9)))

	ids, err := repo.ListIDs(ctx)
	assert.NoError(t, err)
	assert.Equal(t, []int64{7, 9}, ids)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAdminClaimBootstrap(t *testing.T) {
	t.Run("首次插入一行返回 true", func(t *testing.T) {
		ctx, _, mock := hubtest.Database(t)
		repo := NewAdmin()

		mock.ExpectExec(regexp.QuoteMeta("INSERT IGNORE INTO admin_bootstrap (id,user_id,createtime) VALUES (1,?,?)")).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))

		claimed, err := repo.ClaimBootstrap(ctx, 7)
		assert.NoError(t, err)
		assert.True(t, claimed)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("已有人认领返回 false", func(t *testing.T) {
		ctx, _, mock := hubtest.Database(t)
		repo := NewAdmin()

		mock.ExpectExec(regexp.QuoteMeta("INSERT IGNORE INTO admin_bootstrap (id,user_id,createtime) VALUES (1,?,?)")).
			WithArgs(int64(8), sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(0, 0))

		claimed, err := repo.ClaimBootstrap(ctx, 8)
		assert.NoError(t, err)
		assert.False(t, claimed)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("写库失败如实上抛", func(t *testing.T) {
		ctx, _, mock := hubtest.Database(t)
		repo := NewAdmin()

		boom := errors.New("connection refused")
		mock.ExpectExec(regexp.QuoteMeta("INSERT IGNORE INTO admin_bootstrap (id,user_id,createtime) VALUES (1,?,?)")).
			WithArgs(int64(7), sqlmock.AnyArg()).
			WillReturnError(boom)

		claimed, err := repo.ClaimBootstrap(ctx, 7)
		assert.ErrorIs(t, err, boom)
		assert.False(t, claimed)
	})
}

// 撤销管理员要在同一个事务里做一次加锁计数：两个并发撤销都读到「还有 2 位」时，
// 各自删掉一位，最后一位管理员就被无声地删没了。FOR UPDATE 让后到的那一笔等前一笔
// 提交后再读，读到的就是 1。
func TestAdminCountForUpdate(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	repo := NewAdmin()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT COUNT(*) FROM user_admins FOR UPDATE")).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(2)))

	n, err := repo.CountForUpdate(ctx)
	assert.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}
