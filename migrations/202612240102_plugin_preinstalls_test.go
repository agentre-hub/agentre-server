package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestPluginPreinstallsMigration_IsListedAndMigratesAndRollsBack(t *testing.T) {
	m := migration202612240102PluginPreinstalls()
	assert.Equal(t, "202612240102", m.ID)

	var listed []string
	for _, item := range migrationList() {
		listed = append(listed, item.ID)
	}
	assert.Contains(t, listed, m.ID, "迁移必须留在清单里")

	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectExec("CREATE TABLE plugin_preinstalls").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Migrate(gormDB))

	mock.ExpectExec("DROP TABLE IF EXISTS plugin_preinstalls").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Rollback(gormDB))
	assert.NoError(t, mock.ExpectationsWereMet())
}
