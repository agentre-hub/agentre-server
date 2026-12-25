package plugin_ui_repo

import (
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestFileRepo_CreateFindAndSum(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewFile()
	hash := strings.Repeat("a", 64)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `plugin_ui_files` (`user_id`,`sha256`,`size`,`last_referenced_at`,`createtime`) VALUES (?,?,?,?,?)",
	)).WithArgs(int64(7), hash, int64(2048), int64(1000), int64(1000)).
		WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	row := &plugin_ui_entity.PluginUIFile{
		UserID:           7,
		SHA256:           hash,
		Size:             2048,
		LastReferencedAt: 1000,
		Createtime:       1000,
	}
	require.NoError(t, r.Create(ctx, row))
	assert.Equal(t, int64(11), row.ID)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_ui_files` WHERE user_id=? AND sha256=? ORDER BY `plugin_ui_files`.`id` LIMIT ?",
	)).WithArgs(int64(7), hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(11, 7, hash, 2048, 1000, 1000))

	got, err := r.Find(ctx, 7, hash)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(11), got.ID)
	assert.Equal(t, int64(2048), got.Size)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT COALESCE(SUM(size), 0) FROM `plugin_ui_files` WHERE user_id=?",
	)).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(2048))

	total, err := r.SumSizeByUser(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(2048), total)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFileRepo_FindNotFoundReturnsNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewFile()
	hash := strings.Repeat("b", 64)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_ui_files` WHERE user_id=? AND sha256=? ORDER BY `plugin_ui_files`.`id` LIMIT ?",
	)).WithArgs(int64(7), hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.Find(ctx, 7, hash)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFileRepo_FindBatch(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewFile()
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)

	empty, err := r.FindBatch(ctx, 7, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_ui_files` WHERE user_id=? AND sha256 IN (?,?)",
	)).WithArgs(int64(7), h1, h2).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(11, 7, h1, 2048, 1000, 1000))

	got, err := r.FindBatch(ctx, 7, []string{h1, h2})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(2048), got[h1].Size)
	assert.Nil(t, got[h2])
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFileRepo_TouchListStaleAndDelete(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewFile()
	h1 := strings.Repeat("1", 64)
	h2 := strings.Repeat("2", 64)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `plugin_ui_files` SET `last_referenced_at`=? WHERE user_id=? AND sha256=? AND last_referenced_at<?",
	)).WithArgs(int64(4000), int64(7), h1, int64(4000)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, r.TouchReferenced(ctx, 7, h1, 4000))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `plugin_ui_files` SET `last_referenced_at`=? WHERE user_id=? AND sha256 IN (?,?) AND last_referenced_at<?",
	)).WithArgs(int64(5000), int64(7), h1, h2, int64(5000)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, r.TouchReferencedBatch(ctx, 7, []string{h1, h2}, 5000))

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_ui_files` WHERE id>? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?) ORDER BY id ASC LIMIT ?",
	)).WithArgs(int64(0), int64(2000), int64(2000), 100).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(5, 7, h1, 512, 0, 1000))

	stale, err := r.ListStaleAfter(ctx, 2000, 0, 100)
	require.NoError(t, err)
	require.Len(t, stale, 1)
	assert.Equal(t, int64(5), stale[0].ID)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `plugin_ui_files` WHERE id=? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?)",
	)).WithArgs(int64(5), int64(2000), int64(2000)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	deleted, err := r.DeleteIfStale(ctx, 5, 2000)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}
