package attachment_repo

import (
	"regexp"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestAttachmentRepo_CreateFindAndSum(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewAttachment()
	hash := strings.Repeat("a", 64)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `review_attachments` (`account_id`,`sha256`,`size`,`last_referenced_at`,`createtime`) VALUES (?,?,?,?,?)",
	)).WithArgs(int64(7), hash, int64(2048), int64(1000), int64(1000)).
		WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	row := &attachment_entity.ReviewAttachment{
		AccountID:        7,
		SHA256:           hash,
		Size:             2048,
		LastReferencedAt: 1000,
		Createtime:       1000,
	}
	require.NoError(t, r.Create(ctx, row))
	assert.Equal(t, int64(11), row.ID)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `review_attachments` WHERE account_id=? AND sha256=? ORDER BY `review_attachments`.`id` LIMIT ?",
	)).WithArgs(int64(7), hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "account_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(11, 7, hash, 2048, 1000, 1000))

	got, err := r.Find(ctx, 7, hash)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(11), got.ID)
	assert.Equal(t, int64(2048), got.Size)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT COALESCE(SUM(size), 0) FROM `review_attachments` WHERE account_id=?",
	)).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(2048))

	total, err := r.SumSizeByAccount(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(2048), total)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAttachmentRepo_FindNotFoundReturnsNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewAttachment()
	hash := strings.Repeat("b", 64)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `review_attachments` WHERE account_id=? AND sha256=? ORDER BY `review_attachments`.`id` LIMIT ?",
	)).WithArgs(int64(7), hash, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.Find(ctx, 7, hash)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAttachmentRepo_TouchListStaleDeleteAndUsage(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewAttachment()
	h1 := strings.Repeat("1", 64)
	h2 := strings.Repeat("2", 64)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `review_attachments` SET `last_referenced_at`=? WHERE account_id=? AND sha256 IN (?,?) AND last_referenced_at<?",
	)).WithArgs(int64(5000), int64(7), h1, h2, int64(5000)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	require.NoError(t, r.TouchReferencedBatch(ctx, 7, []string{h1, h2}, 5000))

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `review_attachments` WHERE id>? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?) ORDER BY id ASC LIMIT ?",
	)).WithArgs(int64(0), int64(2000), int64(2000), 100).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "account_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(5, 7, h1, 512, 0, 1000))

	stale, err := r.ListStaleAfter(ctx, 2000, 0, 100)
	require.NoError(t, err)
	require.Len(t, stale, 1)
	assert.Equal(t, int64(5), stale[0].ID)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `review_attachments` WHERE id=? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?)",
	)).WithArgs(int64(5), int64(2000), int64(2000)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	deleted, err := r.DeleteIfStale(ctx, 5, 2000)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT account_id, COALESCE(SUM(size),0) AS bytes FROM review_attachments GROUP BY account_id",
	)).WillReturnRows(sqlmock.NewRows([]string{"account_id", "bytes"}).AddRow(7, 4096).AddRow(9, 1024))

	byAcc, err := r.StorageBytesByAllAccounts(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{7: 4096, 9: 1024}, byAcc)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAttachmentRepo_FindBatch(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewAttachment()
	h1 := strings.Repeat("a", 64)
	h2 := strings.Repeat("b", 64)

	empty, err := r.FindBatch(ctx, 7, nil)
	require.NoError(t, err)
	assert.Empty(t, empty)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `review_attachments` WHERE account_id=? AND sha256 IN (?,?)",
	)).WithArgs(int64(7), h1, h2).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "account_id", "sha256", "size", "last_referenced_at", "createtime",
		}).AddRow(11, 7, h1, 2048, 1000, 1000))

	got, err := r.FindBatch(ctx, 7, []string{h1, h2})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, int64(2048), got[h1].Size)
	assert.Nil(t, got[h2])
	assert.NoError(t, mock.ExpectationsWereMet())
}
