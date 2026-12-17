package app_share_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func shareColumns() []string {
	return []string{
		"id", "user_id", "kind", "ref", "device_fingerprint", "mapping_id",
		"prefix", "status", "password_hash", "password_version", "expires_at",
		"open_count", "visitor_aware", "uses_agents", "agent_ack", "title",
		"content_sha256", "createtime", "updatetime",
	}
}

func TestAppShareRepo_CreateAndFind(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewShare()

	row := &app_share_entity.AppShare{
		UserID:            7,
		Kind:              app_share_entity.KindProgram,
		Ref:               "app-1",
		DeviceFingerprint: "fp-1",
		MappingID:         42,
		Prefix:            "s-abcdefghijklmnopqrst",
		Status:            app_share_entity.StatusOn,
		Title:             "Status",
		Createtime:        1000,
		Updatetime:        1000,
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `app_shares`")).
		WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	require.NoError(t, r.Create(ctx, row))
	assert.Equal(t, int64(11), row.ID)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `app_shares` WHERE prefix=? ORDER BY `app_shares`.`id` LIMIT ?")).
		WithArgs("s-abcdefghijklmnopqrst", 1).
		WillReturnRows(sqlmock.NewRows(shareColumns()).AddRow(
			11, 7, "program", "app-1", "fp-1", 42,
			"s-abcdefghijklmnopqrst", "on", "", 0, 0,
			0, false, false, false, "Status", "", 1000, 1000,
		))

	got, err := r.FindByPrefix(ctx, "s-abcdefghijklmnopqrst")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(11), got.ID)
	assert.Equal(t, int64(42), got.MappingID)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `app_shares` WHERE user_id=? AND kind=? AND ref=? AND device_fingerprint=? ORDER BY `app_shares`.`id` LIMIT ?")).
		WithArgs(int64(7), "program", "app-1", "fp-1", 1).
		WillReturnRows(sqlmock.NewRows(shareColumns()))

	missing, err := r.FindByTarget(ctx, 7, "program", "app-1", "fp-1")
	require.NoError(t, err)
	assert.Nil(t, missing)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAppShareRepo_ListUpdateIncrementDelete(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewShare()

	const webDigest = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `app_shares` WHERE user_id=? ORDER BY createtime DESC, id DESC")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows(shareColumns()).AddRow(
			11, 7, "web", "sync-1", "", 0,
			"s-abcdefghijklmnopqrst", "on", "", 0, 0,
			3, false, false, false, "Calc", webDigest, 1000, 2000,
		))
	list, err := r.ListByUser(ctx, 7)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, int64(3), list[0].OpenCount)
	assert.Equal(t, webDigest, list[0].ContentSHA256)

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `app_shares` SET .*`content_sha256`=\\?.* WHERE id=\\?").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.Update(ctx, &app_share_entity.AppShare{
		ID:            11,
		Status:        app_share_entity.StatusOn,
		ContentSHA256: webDigest,
		Updatetime:    2500,
	}))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `app_shares` SET `open_count`=open_count + 1 WHERE id=?")).
		WithArgs(int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.IncrementOpenCount(ctx, 11))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `app_shares` WHERE user_id=? AND kind=? AND device_fingerprint=?")).
		WithArgs(int64(7), "program", "fp-1").
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	require.NoError(t, r.DeleteByDevice(ctx, 7, "fp-1"))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `app_shares` WHERE id=?")).
		WithArgs(int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.Delete(ctx, 11))

	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestAppShareRepo_ContentCRUD(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewShare()

	content := &app_share_entity.AppShareContent{
		ShareID:    11,
		UserID:     7,
		HTML:       "<h1>Hi</h1>",
		Updatetime: 3000,
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `app_share_contents` (`share_id`,`user_id`,`html`,`updatetime`) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE `html`=VALUES(`html`),`updatetime`=VALUES(`updatetime`)")).
		WithArgs(int64(11), int64(7), "<h1>Hi</h1>", int64(3000)).
		WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpsertContent(ctx, content))

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `app_share_contents` WHERE share_id=? ORDER BY `app_share_contents`.`id` LIMIT ?")).
		WithArgs(int64(11), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "share_id", "user_id", "html", "updatetime"}).
			AddRow(5, 11, 7, "<h1>Hi</h1>", 3000))
	got, err := r.FindContent(ctx, 11)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "<h1>Hi</h1>", got.HTML)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `app_share_contents` WHERE share_id=?")).
		WithArgs(int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.DeleteContent(ctx, 11))

	assert.NoError(t, mock.ExpectationsWereMet())
}
