package migrations

import (
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestPluginPreinstallsMigration_IsAppendedAndMigratesAndRollsBack(t *testing.T) {
	m := migration202612230102PluginPreinstalls()
	assert.Equal(t, "202612230102", m.ID)

	list := migrationList()
	require.NotEmpty(t, list)
	assert.Equal(t, m.ID, list[len(list)-1].ID, "新迁移必须追加在清单末尾")

	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectExec("CREATE TABLE plugin_preinstalls").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Migrate(gormDB))

	mock.ExpectExec("DROP TABLE IF EXISTS plugin_preinstalls").WillReturnResult(sqlmock.NewResult(0, 0))
	require.NoError(t, m.Rollback(gormDB))
	assert.NoError(t, mock.ExpectationsWereMet())
}
