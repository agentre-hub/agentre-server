package model_catalog_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	insertSQL = "INSERT INTO `model_catalog_adjustments` (`name`,`vendor`,`prices`,`context_length`," +
		"`context_source_url`,`context_checked_on`,`version`,`updated_by`,`createtime`,`updatetime`) " +
		"VALUES (?,?,?,?,?,?,?,?,?,?)"
	updateSQL = "UPDATE `model_catalog_adjustments` SET `context_checked_on`=?,`context_length`=?," +
		"`context_source_url`=?,`prices`=?,`updated_by`=?,`updatetime`=?,`vendor`=?,`version`=? " +
		"WHERE id=? AND version=?"
	deleteSQL = "DELETE FROM `model_catalog_adjustments` WHERE id=? AND version=?"
)

func ptr[T any](v T) *T { return &v }

// 没动过的一半（NULL）读回来仍是 nil，不会变成空串或 0——那两个值另有含义。
func TestListAll_KeepsUntouchedColumnsNil(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `model_catalog_adjustments` ORDER BY id")).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "prices", "context_length", "version"}).
			AddRow(int64(1), "gpt-*-astra", []byte(`[]`), nil, int64(3)).
			AddRow(int64(2), "glm-5.4", nil, int64(0), int64(1)))

	rows, err := NewAdjustment().ListAll(ctx)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, ptr("[]"), rows[0].Prices)
	assert.Nil(t, rows[0].ContextLength)
	assert.Equal(t, int64(3), rows[0].Version)
	assert.Nil(t, rows[1].Prices)
	assert.Equal(t, ptr(0), rows[1].ContextLength)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreate_WritesNullForUntouchedColumnsAndFillsTheID(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).
		WithArgs("glm-6", "zhipu", nil, 1000, "https://example.com", "2026-12-23", int64(1), int64(7), int64(5), int64(5)).
		WillReturnResult(sqlmock.NewResult(9, 1))
	mock.ExpectCommit()

	a := &model_catalog_entity.Adjustment{
		Name: "glm-6", Vendor: "zhipu", ContextLength: ptr(1000), ContextSourceURL: "https://example.com",
		ContextCheckedOn: "2026-12-23", Version: 1, UpdatedBy: 7, Createtime: 5, Updatetime: 5,
	}
	require.NoError(t, NewAdjustment().Create(ctx, a))
	assert.Equal(t, int64(9), a.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreate_GivenTheNameExists_ThenErrNameTaken(t *testing.T) {
	ctx, _, mock := testutils.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).WillReturnError(&mysql.MySQLError{
		Number:  1062,
		Message: "Duplicate entry 'glm-6' for key 'model_catalog_adjustments.uk_model_catalog_adjustments_name'",
	})
	mock.ExpectRollback()

	err := NewAdjustment().Create(ctx, &model_catalog_entity.Adjustment{Name: "glm-6"})
	assert.ErrorIs(t, err, ErrNameTaken)
}

// 版本号在 WHERE 里：别人先保存过时一行也不改，由调用方据此拒绝。
func TestUpdate_IsConditionalOnTheVersionReadEarlier(t *testing.T) {
	for name, affected := range map[string]int64{"仍是读到的版本": 1, "别人先保存了": 0} {
		t.Run(name, func(t *testing.T) {
			ctx, _, mock := testutils.Database(t)
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(updateSQL)).
				WithArgs("", nil, "", "[]", int64(7), int64(6), "zhipu", int64(4), int64(9), int64(3)).
				WillReturnResult(sqlmock.NewResult(0, affected))
			mock.ExpectCommit()

			ok, err := NewAdjustment().Update(ctx, &model_catalog_entity.Adjustment{
				ID: 9, Name: "glm-6", Vendor: "zhipu", Prices: ptr("[]"), Version: 3, UpdatedBy: 7, Updatetime: 6,
			})
			require.NoError(t, err)
			assert.Equal(t, affected == 1, ok)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestDelete_IsConditionalOnTheVersionReadEarlier(t *testing.T) {
	for name, affected := range map[string]int64{"仍是读到的版本": 1, "别人先保存了": 0} {
		t.Run(name, func(t *testing.T) {
			ctx, _, mock := testutils.Database(t)
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta(deleteSQL)).WithArgs(int64(9), int64(3)).
				WillReturnResult(sqlmock.NewResult(0, affected))
			mock.ExpectCommit()

			ok, err := NewAdjustment().Delete(ctx, 9, 3)
			require.NoError(t, err)
			assert.Equal(t, affected == 1, ok)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
