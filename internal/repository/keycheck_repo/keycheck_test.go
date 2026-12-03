package keycheck_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/keycheck_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 库里没有校验值是首次启动的正常状态，交回 (nil, nil)，不是错误。
func TestGet_GivenNoRow_ThenNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("SELECT \\* FROM `server_key_checks` WHERE purpose=\\? ORDER BY `server_key_checks`\\.`id` LIMIT \\?").
		WithArgs(keycheck_entity.PurposeMaster, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "purpose", "check_value", "createtime", "updatetime"}))

	row, err := NewKeyCheck().Get(ctx, keycheck_entity.PurposeMaster)

	require.NoError(t, err)
	assert.Nil(t, row)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGet_GivenARow_ThenItComesBack(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("SELECT \\* FROM `server_key_checks` WHERE purpose=\\? ORDER BY `server_key_checks`\\.`id` LIMIT \\?").
		WithArgs(keycheck_entity.PurposeMaster, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "purpose", "check_value", "createtime", "updatetime"}).
			AddRow(int64(3), keycheck_entity.PurposeMaster, "deadbeef", int64(1000), int64(2000)))

	row, err := NewKeyCheck().Get(ctx, keycheck_entity.PurposeMaster)

	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, int64(3), row.ID)
	assert.Equal(t, "deadbeef", row.CheckValue)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGet_GivenTheQueryFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	boom := errors.New("connection refused")
	mock.ExpectQuery("SELECT \\* FROM `server_key_checks` WHERE purpose=\\? ORDER BY `server_key_checks`\\.`id` LIMIT \\?").WillReturnError(boom)

	row, err := NewKeyCheck().Get(ctx, keycheck_entity.PurposeMaster)

	assert.ErrorIs(t, err, boom)
	assert.Nil(t, row)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 首次使用写一行校验值；第一次写入即行身份与时间的来源。
func TestInsert_GivenAKeyCheck_ThenItWritesOneRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	row := &keycheck_entity.KeyCheck{Purpose: keycheck_entity.PurposeMaster, CheckValue: "abc123"}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `server_key_checks` (`purpose`,`check_value`,`createtime`,`updatetime`) VALUES (?,?,?,?)")).
		WithArgs(keycheck_entity.PurposeMaster, "abc123", sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewKeyCheck().Insert(ctx, row)

	require.NoError(t, err)
	assert.Equal(t, int64(1), row.ID)
	assert.Positive(t, row.Createtime)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInsert_GivenTheWriteFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `server_key_checks`").WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := NewKeyCheck().Insert(ctx, &keycheck_entity.KeyCheck{Purpose: keycheck_entity.PurposeMaster, CheckValue: "abc123"})

	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 换密钥时只改校验值与更新时间，purpose 与创建时间不动。
func TestUpdate_GivenANewCheckValue_ThenItUpdatesThatRowOnly(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `server_key_checks` SET `check_value`=?,`updatetime`=? WHERE id=?")).
		WithArgs("new-check", sqlmock.AnyArg(), int64(3)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := NewKeyCheck().Update(ctx, 3, "new-check")

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestUpdate_GivenTheWriteFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `server_key_checks`").WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := NewKeyCheck().Update(ctx, 3, "new-check")

	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}
