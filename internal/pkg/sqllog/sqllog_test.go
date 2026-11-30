package sqllog_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/plugin/opentelemetry/tracing"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/sqllog"
)

// marker 只可能来自载荷：它出现在日志或 span 里，就说明这条语句的内容被记了下来。
const marker = "SYNC-PAYLOAD-MARKER-9d2e"

// widget 是「别的表」：它的语句不该被这套机制碰到，参数照旧拼进日志的 SQL。
type widget struct {
	ID   int64
	Name string
}

func (widget) TableName() string { return "widgets" }

// newDB 起一个 MySQL 方言的 sqlmock 库，日志用 cago 真实的 gorm logger——
// 断言的就是线上那一套级别与慢查询判断。
func newDB(t *testing.T, level gormlogger.LogLevel, prepareStmt bool) (context.Context, *gorm.DB, sqlmock.Sqlmock, *observer.ObservedLogs) {
	t.Helper()
	return newDBConfig(t, gormlogger.Config{
		SlowThreshold:             200 * time.Millisecond,
		IgnoreRecordNotFoundError: true,
		LogLevel:                  level,
	}, prepareStmt)
}

func newDBConfig(t *testing.T, logCfg gormlogger.Config, prepareStmt bool) (context.Context, *gorm.DB, sqlmock.Sqlmock, *observer.ObservedLogs) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherRegexp))
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	gormDB, err := gorm.Open(mysql.New(mysql.Config{
		Conn:                      sqlDB,
		SkipInitializeWithVersion: true,
	}), &gorm.Config{
		Logger:      db.NewLogger(db.MySQL, logCfg),
		PrepareStmt: prepareStmt,
	})
	require.NoError(t, err)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx := logger.WithContextLogger(context.Background(), zap.New(core))
	return db.WithContextDB(ctx, gormDB), gormDB, mock, logs
}

func object() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		UserID:  7,
		Kind:    sync_entity.KindAgent,
		SyncID:  "agent-1",
		Payload: `{"prompt":"` + marker + `","env":{"API_KEY":"` + marker + `"}}`,
		Version: 9,
	}
}

func assertNoMarker(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()
	require.NotEmpty(t, logs.All(), "失败或变慢的语句必须留下日志")
	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, marker)
		for key, value := range entry.ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), marker, "字段 %s 里不许有载荷", key)
		}
	}
}

// 会话换掉的是「打出来给人看的那份 SQL」：失败的语句在日志里只剩占位符，账号与
// 同步标识作为字段还在。
func TestSession_GivenAFailedInsert_ThenTheLogDropsThePayloadButKeepsTheRow(t *testing.T) {
	ctx, _, mock, logs := newDB(t, gormlogger.Warn, false)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(errors.New("duplicate entry"))
	mock.ExpectRollback()

	err := sqllog.Session(ctx, sqllog.Row{
		Table: sqllog.TableSyncObjects, UserID: 7, SyncID: "agent-1",
	}).Create(object()).Error
	require.Error(t, err)

	assertNoMarker(t, logs)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "duplicate entry")
	assert.Contains(t, entry.Message, "sync_objects")
	assert.Contains(t, entry.Message, "?")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.Equal(t, sqllog.TableSyncObjects, entry.ContextMap()["table"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// span 也取同一份 SQL：载荷不许出现在 db.statement 里。
func TestSession_GivenAFailedInsert_ThenTheSpanRecordsPlaceholdersNotThePayload(t *testing.T) {
	ctx, gormDB, mock, logs := newDB(t, gormlogger.Warn, false)
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	require.NoError(t, gormDB.Use(tracing.NewPlugin(
		tracing.WithTracerProvider(tp), tracing.WithoutMetrics())))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(errors.New("duplicate entry"))
	mock.ExpectRollback()

	require.Error(t, sqllog.Session(ctx, sqllog.Row{
		Table: sqllog.TableSyncObjects, UserID: 7, SyncID: "agent-1",
	}).Create(object()).Error)
	require.NoError(t, mock.ExpectationsWereMet())

	var statements []string
	for _, span := range exporter.GetSpans() {
		assert.Equal(t, codes.Error, span.Status.Code, "失败要记进 span 的状态")
		for _, attr := range span.Attributes {
			value := attr.Value.AsString()
			assert.NotContains(t, value, marker, "span 属性 %s 里不许有载荷", attr.Key)
			// 语句属性的键名跟着 semconv 版本走（db.query.text / db.statement），
			// 认值比认键稳。
			if strings.Contains(value, "INSERT INTO `sync_objects`") {
				statements = append(statements, value)
			}
		}
	}
	require.NotEmpty(t, statements, "语句要记进 span，只是不带参数")
	assert.Contains(t, statements[0], "VALUES (?,?,?,?,?,?,?,?,?,?,?,?)")
	assertNoMarker(t, logs)
}

// 装上全局保护后，别的表的语句同样只有占位符，也不带同步字段。
func TestInstalledSession_GivenAnotherTablesFailure_ThenItsValuesAreNotLogged(t *testing.T) {
	ctx, gormDB, mock, logs := newDB(t, gormlogger.Warn, false)
	require.NoError(t, sqllog.Install(gormDB))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `widgets`")).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()

	require.Error(t, db.Ctx(ctx).Create(&widget{Name: marker}).Error)

	assertNoLeak(t, logs, marker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "widgets")
	assert.Contains(t, entry.Message, "?")
	assert.NotContains(t, entry.ContextMap(), "userId", "账号字段只属于同步语句")
	assert.NotContains(t, entry.ContextMap(), "syncId", "同步标识只属于同步语句")
	assert.NotContains(t, entry.ContextMap(), "table")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 同一个事务里先用过同步会话，别的表也只剩占位符，且不会被加上同步字段。
func TestInstalledSession_GivenTheSameTransaction_ThenOtherTablesLoseValuesButGainNoSyncFields(t *testing.T) {
	ctx, gormDB, mock, logs := newDB(t, gormlogger.Warn, false)
	require.NoError(t, sqllog.Install(gormDB))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `widgets`")).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()

	require.Error(t, gormDB.Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := sqllog.Session(txCtx, sqllog.Row{
			Table: sqllog.TableSyncObjects, UserID: 7, SyncID: "agent-1",
		}).Create(object()).Error; err != nil {
			return err
		}
		return db.Ctx(txCtx).Create(&widget{Name: marker}).Error
	}))

	require.Len(t, logs.All(), 1)
	assertNoLeak(t, logs, marker)
	assert.Contains(t, logs.All()[0].Message, "widgets")
	assert.NotContains(t, logs.All()[0].ContextMap(), "userId", "账号字段只属于那条同步语句")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 在已有事务里从脱敏会话再开事务，仍然用保存点：包装方言不转发这一步，gorm 会报「驱动不支持」。
func TestSession_GivenANestedTransaction_ThenSavepointsStillWork(t *testing.T) {
	ctx, gormDB, mock, _ := newDB(t, gormlogger.Warn, false)

	mock.ExpectBegin()
	mock.ExpectExec(`^SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`^ROLLBACK TO SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	inner := errors.New("inner failed")
	require.NoError(t, gormDB.Transaction(func(tx *gorm.DB) error {
		sess := sqllog.Session(db.WithContextDB(ctx, tx), sqllog.Row{Table: sqllog.TableSyncObjects})
		assert.ErrorIs(t, sess.Transaction(func(*gorm.DB) error { return inner }), inner)
		return nil
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 预编译开着时，参数在 driver 层才绑上去，但 Explain 这一层走的是同一条路。
func TestSession_GivenPreparedStatements_ThenTheLogStillDropsThePayload(t *testing.T) {
	ctx, _, mock, logs := newDB(t, gormlogger.Warn, true)

	mock.ExpectBegin()
	mock.ExpectPrepare(regexp.QuoteMeta("INSERT INTO `sync_objects`")).
		ExpectExec().WillReturnError(errors.New("duplicate entry"))
	mock.ExpectRollback()

	require.Error(t, sqllog.Session(ctx, sqllog.Row{
		Table: sqllog.TableSyncObjects, UserID: 7, SyncID: "agent-1",
	}).Create(object()).Error)

	assertNoMarker(t, logs)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "duplicate entry")
	assert.Contains(t, entry.Message, "?")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
}

// 读路径同样经这里：失败时日志里有账号与表，也没有把载荷谓词的值拼出来。
func TestSession_GivenAFailedRead_ThenTheLogCarriesTheRowAndNoValues(t *testing.T) {
	ctx, _, mock, logs := newDB(t, gormlogger.Warn, false)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_objects`")).WillReturnError(errors.New("connection refused"))

	var out sync_entity.SyncObject
	require.Error(t, sqllog.Session(ctx, sqllog.Row{
		Table: sqllog.TableSyncObjects, UserID: 7,
	}).Where("payload->>\"$.prompt\"=?", marker).First(&out).Error)

	assertNoMarker(t, logs)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "connection refused")
	assert.Contains(t, entry.Message, "sync_objects")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
}
