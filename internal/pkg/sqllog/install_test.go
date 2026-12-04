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
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/plugin/opentelemetry/tracing"

	"github.com/agentre-hub/agentre-server/internal/pkg/sqllog"
)

const (
	nameMarker  = "NAME-MARKER-install-1"
	emailMarker = "EMAIL-MARKER-install-2"
	noteMarker  = "NOTE-MARKER-install-3"
)

// gadget 是普通表：这里每一列都可能是个人数据或凭据，图上保护后都不许进日志。
type gadget struct {
	ID    int64
	Name  string
	Email string
	Note  string
}

func (gadget) TableName() string { return "gadgets" }

func installedDB(t *testing.T, level gormlogger.LogLevel, prepareStmt bool) (context.Context, *gorm.DB, sqlmock.Sqlmock, *observer.ObservedLogs) {
	t.Helper()
	ctx, gormDB, mock, logs := newDB(t, level, prepareStmt)
	require.NoError(t, sqllog.Install(gormDB))
	return ctx, gormDB, mock, logs
}

func assertNoLeak(t *testing.T, logs *observer.ObservedLogs, markers ...string) {
	t.Helper()
	require.NotEmpty(t, logs.All(), "失败或变慢的语句必须留下日志")
	for _, entry := range logs.All() {
		for _, marker := range markers {
			assert.NotContains(t, entry.Message, marker, "日志正文里不许有数据值")
			for key, value := range entry.ContextMap() {
				assert.NotContains(t, fmt.Sprint(value), marker, "字段 %s 里不许有数据值", key)
			}
		}
	}
}

func failingInsert(t *testing.T) (context.Context, sqlmock.Sqlmock, *observer.ObservedLogs) {
	t.Helper()
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()
	require.Error(t, db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker, Note: noteMarker}).Error)
	return ctx, mock, logs
}

func TestInstall_GivenAFailedInsertIntoAnotherTable_ThenOnlyPlaceholdersAreLogged(t *testing.T) {
	_, mock, logs := failingInsert(t)

	assertNoLeak(t, logs, nameMarker, emailMarker, noteMarker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "gadgets")
	assert.Contains(t, entry.Message, "boom")
	assert.Contains(t, entry.Message, "?")
	assert.NotContains(t, entry.Message, "NAME-MARKER")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenASlowInsertIntoAnotherTable_ThenOnlyPlaceholdersAreLogged(t *testing.T) {
	ctx, gormDB, mock, logs := newDBConfig(t, gormlogger.Config{
		SlowThreshold:             1 * time.Millisecond,
		IgnoreRecordNotFoundError: true,
		LogLevel:                  gormlogger.Warn,
	}, false)
	require.NoError(t, sqllog.Install(gormDB))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).
		WillDelayFor(10 * time.Millisecond).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	require.NoError(t, db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker, Note: noteMarker}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker, noteMarker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "SLOW SQL")
	assert.Contains(t, entry.Message, "?")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenAFailedReadWithAValueInWhere_ThenOnlyPlaceholdersAreLogged(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `gadgets` WHERE name = ?")).
		WithArgs(nameMarker, sqlmock.AnyArg()).
		WillReturnError(errors.New("connection refused"))

	var out gadget
	require.Error(t, db.Ctx(ctx).Where("name = ?", nameMarker).First(&out).Error)

	assertNoLeak(t, logs, nameMarker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "connection refused")
	assert.Contains(t, entry.Message, "?")
	assert.NotContains(t, entry.Message, nameMarker)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenRawExecAndRaw_ThenOnlyPlaceholdersAreLogged(t *testing.T) {
	t.Run("Exec", func(t *testing.T) {
		ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
		mock.ExpectExec(regexp.QuoteMeta("UPDATE gadgets SET note=? WHERE name=?")).
			WithArgs(noteMarker, nameMarker).
			WillReturnError(errors.New("locked"))

		require.Error(t, db.Ctx(ctx).Exec("UPDATE gadgets SET note=? WHERE name=?", noteMarker, nameMarker).Error)

		assertNoLeak(t, logs, nameMarker, noteMarker)
		assert.Contains(t, logs.All()[0].Message, "?")
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("Raw", func(t *testing.T) {
		ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
		mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM gadgets WHERE name=?")).
			WithArgs(nameMarker).
			WillReturnError(errors.New("connection refused"))

		var out gadget
		require.Error(t, db.Ctx(ctx).Raw("SELECT * FROM gadgets WHERE name=?", nameMarker).Scan(&out).Error)

		assertNoLeak(t, logs, nameMarker)
		assert.Contains(t, logs.All()[0].Message, "?")
		assert.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestInstall_GivenABatchInsertFails_ThenEveryValueIsGone(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("duplicate entry"))
	mock.ExpectRollback()

	require.Error(t, db.Ctx(ctx).Create(&[]gadget{
		{Name: nameMarker, Email: emailMarker, Note: noteMarker},
		{Name: nameMarker, Email: emailMarker, Note: noteMarker},
	}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker, noteMarker)
	assert.Contains(t, logs.All()[0].Message, "?")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenTransactionsAndNestedTransactions_ThenSavepointsStillWork(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)

	mock.ExpectBegin()
	mock.ExpectExec(`^SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("inner failed"))
	mock.ExpectExec(`^ROLLBACK TO SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		require.Error(t, tx.Transaction(func(inner *gorm.DB) error {
			return inner.Create(&gadget{Name: nameMarker}).Error
		}))
		return tx.Create(&gadget{Name: nameMarker, Email: emailMarker}).Error
	}))

	assertNoLeak(t, logs, nameMarker, emailMarker)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenPreparedStatements_ThenOnlyPlaceholdersAreLogged(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, true)

	mock.MatchExpectationsInOrder(false)
	mock.ExpectBegin()
	mock.ExpectPrepare(regexp.QuoteMeta("INSERT INTO `gadgets`"))
	mock.ExpectPrepare(regexp.QuoteMeta("INSERT INTO `gadgets`"))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("duplicate entry"))
	mock.ExpectRollback()
	require.Error(t, db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker)
	assert.Contains(t, logs.All()[0].Message, "?")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenDebugMode_ThenSuccessfulStatementsAreAlsoPlaceholders(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	require.NoError(t, db.Ctx(ctx).Debug().Create(&gadget{Name: nameMarker, Email: emailMarker}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "gadgets")
	assert.Contains(t, entry.Message, "?")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenTracing_ThenTheSpanStatementHasPlaceholders(t *testing.T) {
	ctx, gormDB, mock, logs := newDB(t, gormlogger.Warn, false)
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	require.NoError(t, gormDB.Use(tracing.NewPlugin(
		tracing.WithTracerProvider(tp), tracing.WithoutMetrics())))
	require.NoError(t, sqllog.Install(gormDB))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()
	require.Error(t, db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker)
	var statements []string
	for _, span := range exporter.GetSpans() {
		assert.Equal(t, codes.Error, span.Status.Code)
		for _, attr := range span.Attributes {
			value := attr.Value.AsString()
			assert.NotContains(t, value, nameMarker, "span 属性 %s 里不许有语句值", attr.Key)
			if strings.Contains(value, "INSERT INTO `gadgets`") {
				statements = append(statements, value)
			}
		}
	}
	require.NotEmpty(t, statements, "语句要记进 span，只是不带参数")
	assert.Contains(t, statements[0], "VALUES (?,?,?)")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenAMySQLError_ThenValuesAreCleanedButNamesStay(t *testing.T) {
	state := [5]byte{'2', '3', '0', '0', '0'}
	cases := []struct {
		name    string
		number  uint16
		state   [5]byte
		message string
		inValue string
		want    []string
	}{
		{
			name: "1062", number: 1062, state: state,
			message: "Duplicate entry '" + nameMarker + "' for key 'gadgets.uk_gadgets_name'",
			inValue: nameMarker,
			want:    []string{"1062", "23000", "gadgets.uk_gadgets_name"},
		},
		{
			name: "1366", number: 1366, state: state,
			message: "Incorrect string value: '" + nameMarker + "' for column 'name' at row 1",
			inValue: nameMarker,
			want:    []string{"1366", "23000", "for column 'name' at row 1"},
		},
		{
			name: "1366 integer", number: 1366, state: state,
			message: "Incorrect integer value: '" + nameMarker + "' for column 'count' at row 2",
			inValue: nameMarker,
			want:    []string{"1366", "Incorrect integer value", "for column 'count' at row 2"},
		},
		{
			name: "1062 with a forged key in the value", number: 1062, state: state,
			message: "Duplicate entry 'x' for key '" + nameMarker + "' for key 'gadgets.uk_gadgets_name'",
			inValue: nameMarker,
			want:    []string{"Duplicate entry '<redacted>' for key 'gadgets.uk_gadgets_name'"},
		},
		{
			name: "1062 cut off inside the value", number: 1062, state: state,
			message: "Duplicate entry 'x' for key '" + emailMarker + " and more",
			inValue: emailMarker,
			want:    []string{"1062", "23000"},
		},
		{
			name: "1062 with line breaks", number: 1062, state: state,
			message: "Duplicate entry 'a\n" + noteMarker + "\nb' for key 'gadgets.uk_gadgets_name'",
			inValue: noteMarker,
			want:    []string{"for key 'gadgets.uk_gadgets_name'"},
		},
		{
			name: "1406 with unexpected text", number: 1406, state: state,
			message: "Data too long for column 'note' at row 1 ('" + noteMarker + "')",
			inValue: noteMarker,
			want:    []string{"1406", "23000"},
		},
		{
			name: "1406", number: 1406, state: state,
			message: "Data too long for column 'note' at row 1",
			inValue: "note",
			want:    []string{"1406", "23000", "for column 'note' at row 1"},
		},
		{
			name: "3140", number: 3140, state: state,
			message: `Invalid JSON text: "` + noteMarker + `" at position 3 in value for column 'payload'.`,
			inValue: noteMarker,
			want:    []string{"3140", "23000", "payload", "position 3"},
		},
		{
			name: "unknown", number: 9999, state: [5]byte{'H', 'Y', '0', '0', '0'},
			message: "Unknown failure near '" + nameMarker + "'",
			inValue: nameMarker,
			want:    []string{"9999", "HY000"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
			mysqlErr := &mysqldriver.MySQLError{Number: tc.number, SQLState: tc.state, Message: tc.message}
			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(mysqlErr)
			mock.ExpectRollback()

			got := db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker, Note: noteMarker}).Error
			require.Error(t, got)
			assert.Same(t, mysqlErr, got, "调用方拿到的错误值不变")
			var raw *mysqldriver.MySQLError
			require.ErrorAs(t, got, &raw)
			assert.Equal(t, tc.number, raw.Number)
			assert.Contains(t, got.Error(), tc.inValue, "错误值本身没有被改写")

			assertNoLeak(t, logs, nameMarker, emailMarker, noteMarker)
			entry := logs.All()[0]
			for _, want := range tc.want {
				assert.Contains(t, entry.Message, want)
			}
			assert.NotContains(t, entry.ContextMap()["error"], nameMarker)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestInstall_GivenAWrappedMySQLError_ThenItsValuesAreCleaned(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	mysqlErr := &mysqldriver.MySQLError{
		Number: 1062, SQLState: [5]byte{'2', '3', '0', '0', '0'},
		Message: "Duplicate entry '" + nameMarker + "' for key 'gadgets.uk_gadgets_name'",
	}
	wrapped := fmt.Errorf("save gadget: %w", mysqlErr)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(wrapped)
	mock.ExpectRollback()

	got := db.Ctx(ctx).Create(&gadget{Name: nameMarker}).Error
	require.Error(t, got)
	assert.ErrorIs(t, got, mysqlErr)
	var raw *mysqldriver.MySQLError
	require.ErrorAs(t, got, &raw)
	assert.Equal(t, uint16(1062), raw.Number)
	assert.Contains(t, got.Error(), nameMarker)

	assertNoLeak(t, logs, nameMarker)
	entry := logs.All()[0]
	assert.Contains(t, entry.Message, "1062")
	assert.Contains(t, entry.Message, "23000")
	assert.Contains(t, entry.Message, "gadgets.uk_gadgets_name")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestInstall_GivenANonMySQLError_ThenItsTextStays(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	boom := errors.New("context deadline exceeded while saving gadget")
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(boom)
	mock.ExpectRollback()

	got := db.Ctx(ctx).Create(&gadget{Name: nameMarker}).Error
	require.ErrorIs(t, got, boom)

	assertNoLeak(t, logs, nameMarker)
	assert.Contains(t, logs.All()[0].Message, boom.Error())
	assert.NoError(t, mock.ExpectationsWereMet())
}

// database/sql 读列失败时把读到的值写进错误正文：日志只留列的位置与名字。
func TestInstall_GivenAColumnThatCannotBeRead_ThenItsValueIsNotLogged(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Warn, false)
	mock.ExpectQuery("SELECT").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(nameMarker))

	var ids []int64
	got := db.Ctx(ctx).Raw("SELECT id FROM gadgets").Scan(&ids).Error
	require.Error(t, got)
	require.Contains(t, got.Error(), nameMarker, "前提：真实错误里带着值，调用方拿到的不变")

	assertNoLeak(t, logs, nameMarker)
	assert.Contains(t, logs.All()[0].Message, `sql: Scan error on column index 0, name "id": <redacted>`)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// gorm 给字段赋值失败时用 %#v 打出值，外面包没包一层都不许进日志。
func TestInstall_GivenAFieldThatCannotBeSet_ThenItsValueIsNotLogged(t *testing.T) {
	setErr := fmt.Errorf("failed to set value %#v to field %s", nameMarker, "ID")
	for name, err := range map[string]error{"plain": setErr, "wrapped": fmt.Errorf("save %s: %w", emailMarker, setErr)} {
		t.Run(name, func(t *testing.T) {
			ctx, gormDB, _, logs := installedDB(t, gormlogger.Warn, false)
			gormDB.Logger.Trace(ctx, time.Now(), func() (string, int64) { return "SELECT ?", 0 }, err)

			assertNoLeak(t, logs, nameMarker, emailMarker)
			assert.Contains(t, logs.All()[0].Message, "failed to set value <redacted>")
		})
	}
}

// Trace 是照 cago 重写的（原因见 redactedLogger）：同样的输入必须与 cago 的真实输出一致，
// 只有耗时和调用行号可以不同。cago 升级后格式、级别或判断变了，这里会失败。
func TestInstall_GivenTheSameTrace_ThenTheOutputMatchesCago(t *testing.T) {
	volatile := regexp.MustCompile(`install_test\.go:\d+|\d+\.\d{3}ms`)
	boom := errors.New("boom")
	for _, level := range []gormlogger.LogLevel{gormlogger.Silent, gormlogger.Error, gormlogger.Warn, gormlogger.Info} {
		for _, colorful := range []bool{false, true} {
			for _, ignoreNotFound := range []bool{false, true} {
				for _, slow := range []time.Duration{0, time.Millisecond, time.Hour} {
					for _, rows := range []int64{-1, 3} {
						for _, traced := range []error{nil, boom, gorm.ErrRecordNotFound} {
							cfg := gormlogger.Config{
								SlowThreshold: slow, LogLevel: level,
								IgnoreRecordNotFoundError: ignoreNotFound, Colorful: colorful,
							}
							name := fmt.Sprintf("%+v rows=%d err=%v", cfg, rows, traced)
							emit := func(l gormlogger.Interface, ctx context.Context) {
								l.Trace(ctx, time.Now().Add(-time.Second), func() (string, int64) { return "SELECT ?", rows }, traced)
							}
							ctx, gormDB, _, want := newDBConfig(t, cfg, false)
							emit(gormDB.Logger, ctx)
							ctx, gormDB, _, got := newDBConfig(t, cfg, false)
							require.NoError(t, sqllog.Install(gormDB))
							emit(gormDB.Logger, ctx)

							require.Equal(t, want.Len(), got.Len(), name)
							for i, entry := range got.All() {
								expected := want.All()[i]
								assert.Equal(t, expected.Level, entry.Level, name)
								assert.Equal(t, expected.ContextMap(), entry.ContextMap(), name)
								assert.Equal(t, volatile.ReplaceAllString(expected.Message, "~"),
									volatile.ReplaceAllString(entry.Message, "~"), name)
							}
						}
					}
				}
			}
		}
	}
}

func TestInstall_GivenInstalledTwice_ThenTheProtectionStillHolds(t *testing.T) {
	ctx, gormDB, mock, logs := installedDB(t, gormlogger.Warn, false)
	require.NoError(t, sqllog.Install(gormDB))
	require.NoError(t, sqllog.Install(gormDB))

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `gadgets`")).WillReturnError(errors.New("boom"))
	mock.ExpectRollback()
	require.Error(t, db.Ctx(ctx).Create(&gadget{Name: nameMarker, Email: emailMarker}).Error)

	assertNoLeak(t, logs, nameMarker, emailMarker)
	assert.Contains(t, logs.All()[0].Message, "?")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 装不上保护就不交出会话：带着错误的会话也会让 gorm 把参数写进日志，所以必须在语句生成之前停下。
func TestSession_GivenAnUnknownDialector_ThenNothingIsExecutedOrLogged(t *testing.T) {
	ctx, gormDB, mock, logs := newDB(t, gormlogger.Info, false)
	gormDB.Dialector = struct{ gorm.Dialector }{gormDB.Dialector}

	assert.PanicsWithError(t, "sqllog: unsupported dialector struct { gorm.Dialector }", func() {
		sqllog.Session(ctx, sqllog.Row{Table: "gadgets"}).Exec("UPDATE gadgets SET note=?", noteMarker)
	})
	assert.Empty(t, logs.All())
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 保存点由方言自己发语句：脱敏层不能多出一层栈，否则这两条日志的位置会变成 sqllog.go。
func TestInstall_GivenSavepointsInDebugMode_ThenTheirCallerStays(t *testing.T) {
	ctx, _, mock, logs := installedDB(t, gormlogger.Info, false)
	mock.ExpectBegin()
	mock.ExpectExec(`^SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`^ROLLBACK TO SAVEPOINT `).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	require.NoError(t, db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		require.Error(t, tx.Transaction(func(*gorm.DB) error { return errors.New("inner failed") }))
		return nil
	}))

	require.Len(t, logs.All(), 2)
	for _, entry := range logs.All() {
		assert.Regexp(t, `^\S*install_test\.go:\d+`, entry.Message)
		assert.NotContains(t, entry.Message, "sqllog.go:")
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 只认得 MySQL 方言：换成别的就报错，让启动失败，而不是装一半。
func TestInstall_GivenAnUnknownDialector_ThenItFailsAndChangesNothing(t *testing.T) {
	_, gormDB, _, _ := newDB(t, gormlogger.Warn, false)
	other := struct{ gorm.Dialector }{gormDB.Dialector}
	gormDB.Dialector = other
	before := gormDB.Logger

	require.Error(t, sqllog.Install(gormDB))
	assert.Equal(t, other, gormDB.Dialector)
	assert.Same(t, before, gormDB.Logger)
}

func TestInstall_GivenAFailedStatement_ThenTheCallerFileAndLineStay(t *testing.T) {
	_, _, logs := failingInsert(t)

	require.NotEmpty(t, logs.All())
	assert.Regexp(t, `install_test\.go:\d+`, logs.All()[0].Message, "日志里是真实调用方")
	assert.NotContains(t, logs.All()[0].Message, "sqllog.go:")
}
