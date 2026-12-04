package bootstrap

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/configs/memory"
	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// startCagoDatabases 走 cago 真实的打开流程（默认库、dbs 分组、debug 会话都由它决定），
// 只把驱动换成 sqlmock。
func startCagoDatabases(t *testing.T, section string, value map[string]interface{}) *configs.Config {
	t.Helper()
	const driver = db.Driver("sqllog-test")
	db.RegisterDriver(driver, func(*db.Config) gorm.Dialector {
		conn, _, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true})
	})
	cfg, err := configs.NewConfig("test", configs.WithSource(memory.NewSource(map[string]interface{}{section: value})))
	require.NoError(t, err)
	require.NoError(t, db.Database().Start(context.Background(), cfg))
	return cfg
}

func assertPlaceholdersOnly(t *testing.T, gormDB *gorm.DB) {
	t.Helper()
	require.NotNil(t, gormDB)
	for name, session := range map[string]*gorm.DB{
		"db":      gormDB,
		"context": gormDB.WithContext(context.Background()),
		"debug":   gormDB.Debug(),
	} {
		assert.Equal(t, "SELECT ?", session.Explain("SELECT ?", "secret"), name)
		filter, ok := session.Logger.(gorm.ParamsFilter)
		require.True(t, ok, name)
		_, params := filter.ParamsFilter(context.Background(), "SELECT ?", "secret")
		assert.Empty(t, params, name)
	}
}

func TestInstallSQLLogging_GivenOneDatabase_ThenItLogsPlaceholdersOnly(t *testing.T) {
	for name, debug := range map[string]bool{"plain": false, "debug": true} {
		t.Run(name, func(t *testing.T) {
			cfg := startCagoDatabases(t, "db", map[string]interface{}{"driver": "sqllog-test", "debug": debug})
			require.NoError(t, InstallSQLLogging(context.Background(), cfg))
			assertPlaceholdersOnly(t, db.Default())
		})
	}
}

func TestInstallSQLLogging_GivenSeveralDatabases_ThenEveryOneLogsPlaceholdersOnly(t *testing.T) {
	cfg := startCagoDatabases(t, "dbs", map[string]interface{}{
		"default":   map[string]interface{}{"driver": "sqllog-test"},
		"reporting": map[string]interface{}{"driver": "sqllog-test", "debug": true},
	})
	require.NoError(t, InstallSQLLogging(context.Background(), cfg))
	assertPlaceholdersOnly(t, db.Default())
	assertPlaceholdersOnly(t, db.Use("reporting"))
}

// 装不上就让启动失败，不能静默跳过：这里配置了第二个库，却拿不到它的实例。
func TestInstallSQLLogging_GivenADatabaseThatIsNotOpen_ThenStartupFails(t *testing.T) {
	startCagoDatabases(t, "db", map[string]interface{}{"driver": "sqllog-test"})
	missing, err := configs.NewConfig("test", configs.WithSource(memory.NewSource(map[string]interface{}{
		"dbs": map[string]interface{}{
			"default":   map[string]interface{}{"driver": "sqllog-test"},
			"reporting": map[string]interface{}{"driver": "sqllog-test"},
		},
	})))
	require.NoError(t, err)

	err = InstallSQLLogging(context.Background(), missing)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `database "reporting"`)
}
