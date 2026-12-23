package plugin_preinstall_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_preinstall_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestPreinstallRepo_FindAndCreate(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewPreinstall()

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_preinstalls` WHERE user_id=? AND plugin_key=? ORDER BY `plugin_preinstalls`.`id` LIMIT ?",
	)).WithArgs(int64(7), "demo-widget", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "plugin_key", "createtime"}).
			AddRow(int64(3), int64(7), "demo-widget", int64(1700000000000)))

	got, err := r.Find(ctx, 7, "demo-widget")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "demo-widget", got.PluginKey)
	assert.Equal(t, int64(1700000000000), got.Createtime)

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `plugin_preinstalls` WHERE user_id=? AND plugin_key=? ORDER BY `plugin_preinstalls`.`id` LIMIT ?",
	)).WithArgs(int64(7), "missing", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err = r.Find(ctx, 7, "missing")
	require.NoError(t, err)
	assert.Nil(t, got)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `plugin_preinstalls` (`user_id`,`plugin_key`,`createtime`) VALUES (?,?,?) ON DUPLICATE KEY UPDATE `id`=`id`",
	)).WithArgs(int64(7), "demo-widget", int64(1700000000000)).
		WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectCommit()

	require.NoError(t, r.Create(ctx, &plugin_preinstall_entity.PluginPreinstall{
		UserID: 7, PluginKey: "demo-widget", Createtime: 1700000000000,
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPreinstallRepo_CreateIsIdempotentOnUniqueKey(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewPreinstall()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("ON DUPLICATE KEY UPDATE `id`=`id`")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, r.Create(ctx, &plugin_preinstall_entity.PluginPreinstall{
		UserID: 7, PluginKey: "demo-widget", Createtime: 1,
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPreinstallRepo_ListActiveUserIDsMissingByKeySet(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewPreinstall()

	wantSQL := "SELECT u.id FROM users u WHERE u.status=? AND u.id>? AND (" +
		"NOT EXISTS (SELECT 1 FROM plugin_preinstalls p WHERE p.user_id=u.id AND p.plugin_key=?) OR " +
		"NOT EXISTS (SELECT 1 FROM plugin_preinstalls p WHERE p.user_id=u.id AND p.plugin_key=?)" +
		") ORDER BY u.id ASC LIMIT ?"
	mock.ExpectQuery(regexp.QuoteMeta(wantSQL)).
		WithArgs(int64(1), int64(10), "demo-widget", "demo-panel", 200).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(12)).AddRow(int64(15)))

	got, err := r.ListActiveUserIDsMissing(ctx, []string{"demo-widget", "demo-panel"}, 10, 200)
	require.NoError(t, err)
	assert.Equal(t, []int64{12, 15}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestPreinstallRepo_ListActiveUserIDsMissingWithoutKeysSkipsQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewPreinstall()

	got, err := r.ListActiveUserIDsMissing(ctx, nil, 0, 200)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
