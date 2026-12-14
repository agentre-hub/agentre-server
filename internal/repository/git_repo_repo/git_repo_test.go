package git_repo_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestGitRepo_CreateAndFindByProject(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewGitRepo()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `git_repos` (`user_id`,`project_sync_id`,`default_branch`,`upstream_url`,`upstream_token_enc`,`size_bytes`,`last_sync_at`,`last_sync_ok`,`last_sync_error_code`,`last_sync_error_detail`,`upstream_state`,`pending_push_branch`,`status`,`createtime`,`updatetime`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
	)).WithArgs(
		int64(7), "proj-1", "", "", "", int64(0), int64(0), false, "", "", "", "",
		git_repo_entity.StatusEnabled, sqlmock.AnyArg(), sqlmock.AnyArg(),
	).WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()

	row := &git_repo_entity.GitRepo{
		UserID:        7,
		ProjectSyncID: "proj-1",
		Status:        git_repo_entity.StatusEnabled,
	}
	require.NoError(t, r.Create(ctx, row))
	assert.Equal(t, int64(42), row.ID)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `git_repos` WHERE user_id=? AND project_sync_id=? ORDER BY `git_repos`.`id` LIMIT ?",
	)).WithArgs(int64(7), "proj-1", 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "project_sync_id", "default_branch", "size_bytes", "status", "createtime", "updatetime",
		}).AddRow(42, 7, "proj-1", "main", 1024, git_repo_entity.StatusEnabled, 100, 200))

	got, err := r.FindByProject(ctx, 7, "proj-1")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(42), got.ID)
	assert.Equal(t, "main", got.DefaultBranch)
	assert.Equal(t, int64(1024), got.SizeBytes)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGitRepo_FindByProject_NotFoundReturnsNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewGitRepo()

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `git_repos` WHERE user_id=? AND project_sync_id=? ORDER BY `git_repos`.`id` LIMIT ?",
	)).WithArgs(int64(7), "missing", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.FindByProject(ctx, 7, "missing")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGitRepo_ListUpdateDeleteAndSum(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewGitRepo()

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `git_repos` WHERE user_id=? ORDER BY id",
	)).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "project_sync_id", "default_branch", "size_bytes", "status", "createtime", "updatetime",
		}).AddRow(1, 7, "proj-a", "main", 100, git_repo_entity.StatusEnabled, 10, 20))

	items, err := r.ListByUser(ctx, 7)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "proj-a", items[0].ProjectSyncID)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `git_repos` SET `status`=?,`updatetime`=? WHERE id=?",
	)).WithArgs(git_repo_entity.StatusDisabled, int64(300), int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpdateStatus(ctx, 1, git_repo_entity.StatusDisabled, 300))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `git_repos` SET `default_branch`=?,`size_bytes`=?,`updatetime`=? WHERE id=?",
	)).WithArgs("main", int64(4096), int64(400), int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpdateSizeAndBranch(ctx, 1, 4096, "main", 400))

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT COALESCE(SUM(size_bytes), 0) FROM `git_repos` WHERE user_id=?",
	)).WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"COALESCE(SUM(size_bytes), 0)"}).AddRow(4096))
	total, err := r.SumSizeByUser(ctx, 7)
	require.NoError(t, err)
	assert.Equal(t, int64(4096), total)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `git_repos` WHERE id=?",
	)).WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	deleted, err := r.Delete(ctx, 1)
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestGitRepo_UpstreamMethods(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewGitRepo()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `git_repos` SET `pending_push_branch`=?,`updatetime`=?,`upstream_state`=?,`upstream_token_enc`=?,`upstream_url`=? WHERE id=?",
	)).WithArgs("", int64(500), git_repo_entity.UpstreamStateCloning, "enc:v1:abc", "https://example.com/repo.git", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpdateUpstreamConfig(ctx, 1, "https://example.com/repo.git", "enc:v1:abc", git_repo_entity.UpstreamStateCloning, 500))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `git_repos` SET `last_sync_at`=?,`last_sync_error_code`=?,`last_sync_error_detail`=?,`last_sync_ok`=?,`pending_push_branch`=?,`updatetime`=?,`upstream_state`=? WHERE id=?",
	)).WithArgs(int64(600), "", "", true, "release", int64(600), git_repo_entity.UpstreamStatePendingPush, int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpdateSyncStatus(ctx, 1, 600, true, "", "", git_repo_entity.UpstreamStatePendingPush, "release", 600))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `git_repos` SET `updatetime`=?,`upstream_token_enc`=? WHERE id=?",
	)).WithArgs(int64(700), "enc:v1:def", int64(1)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	require.NoError(t, r.UpdateUpstreamToken(ctx, 1, "enc:v1:def", 700))

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `git_repos` WHERE status=? AND upstream_url<>'' AND id>? ORDER BY id LIMIT ?",
	)).WithArgs(git_repo_entity.StatusEnabled, int64(0), 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "project_sync_id", "upstream_url"}).
			AddRow(1, 7, "proj-a", "https://example.com/repo.git"))
	rows, err := r.ListEnabledWithUpstream(ctx, 0, 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "https://example.com/repo.git", rows[0].UpstreamURL)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `git_repos` WHERE upstream_token_enc<>'' AND id>? ORDER BY id LIMIT ?",
	)).WithArgs(int64(0), 100).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "project_sync_id", "upstream_token_enc"}).
			AddRow(1, 7, "proj-a", "enc:v1:def"))
	tokRows, err := r.ListWithUpstreamToken(ctx, 0, 100)
	require.NoError(t, err)
	require.Len(t, tokRows, 1)
	assert.Equal(t, "enc:v1:def", tokRows[0].UpstreamTokenEnc)

	assert.NoError(t, mock.ExpectationsWereMet())
}
