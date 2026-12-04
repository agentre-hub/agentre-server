// Package sqllog 让全部 SQL 在日志与 trace 的语句里只剩占位符，并清掉日志里 MySQL 报错的数据值。
//
// cago 的 gorm logger 在语句失败或超过慢查询阈值时会把参数拼进 SQL 打出来，gorm 的
// opentelemetry 插件也按同样的方式把它记进 span——两条出口取的都是 Dialector.Explain 的结果。
// 启动时（internal/bootstrap.InstallSQLLogging）给默认库和 dbs 里的每个库换一个只回占位符的
// Dialector，一处同时盖住日志与 span，而语句、结果、错误值与锁都不变（Explain 只决定
// 「打出来给人看的那份 SQL」长什么样）。
//
// 报错正文也会带数据值（MySQL 1062 带重复键值、1366 带内容开头几个字节，读列失败带读到的
// 值），所以日志器只保留键名/列名与位置；调用方拿到的仍是原来那个错误对象。
//
// sync_repo 仍经 Session 取会话：除了上面这些，它还给日志补 table / userId / syncId 等字段。
package sqllog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	mysqldriver "github.com/go-sql-driver/mysql"
	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/utils"
)

// 这两张表的表名就是日志里的 table 字段，与 TableName() 同值。
const (
	TableSyncObjects = "sync_objects"
	TableSyncAvatars = "sync_avatars"
)

// Row 是「这条语句动的是哪一行/哪一批」：只进日志字段，不进 SQL。
// SyncID 是单行的同步标识；批量写入只知道类型时用 Kind；只认主键的写入（墓碑）用 RowID；
// Hash 是 sync_avatars 的内容哈希（它自己的主键，哈希不是正文，可以进日志）。
// 账号与主键的零值不落进字段——账号自增，0 不是一行，写出来反而误导。
type Row struct {
	Table  string
	UserID int64
	RowID  int64
	SyncID string
	Kind   string
	Hash   string
}

func (r Row) fields() []zap.Field {
	fields := make([]zap.Field, 0, 6)
	if r.Table != "" {
		fields = append(fields, zap.String("table", r.Table))
	}
	if r.UserID > 0 {
		fields = append(fields, zap.Int64("userId", r.UserID))
	}
	if r.RowID > 0 {
		fields = append(fields, zap.Int64("rowId", r.RowID))
	}
	if r.SyncID != "" {
		fields = append(fields, zap.String("syncId", r.SyncID))
	}
	if r.Kind != "" {
		fields = append(fields, zap.String("kind", r.Kind))
	}
	if r.Hash != "" {
		fields = append(fields, zap.String("contentHash", r.Hash))
	}
	return fields
}

// Install 给一个已经打开的数据库装上保护：所有语句只打占位符，报错里的数据值被清掉。
// 必须在任何语句（包括迁移）之前调用；重复调用无害。只认 MySQL 方言，装不上就返回错误
// 让启动失败，此时什么都不改。
func Install(gormDB *gorm.DB) error {
	if gormDB == nil || gormDB.Config == nil || gormDB.Dialector == nil || gormDB.Logger == nil {
		return errors.New("sqllog: database is not open")
	}
	switch dialector := gormDB.Dialector.(type) {
	case redactedDialector:
	case *mysql.Dialector:
		gormDB.Dialector = redactedDialector{Dialector: dialector}
	default:
		return fmt.Errorf("sqllog: unsupported dialector %T", dialector)
	}
	if !isRedactedLogger(gormDB.Logger) {
		gormDB.Logger = redactedLogger{Interface: gormDB.Logger, driver: gormDB.Name()}
	}
	return nil
}

// Session 返回 sync_objects / sync_avatars 的 gorm 会话：除全局的占位符与报错清理外，
// 账号与对象作为字段跟着日志走。默认库启动时已经装过保护，这里不会重复包装；没装过时只装在
// 这个会话自己的那份配置上。
//
// 装不上就 panic，不能只返回一个带错误的会话：那样语句虽然不执行，gorm 仍会把它连同参数
// 写进日志和 span。启动时装不上就起不来，所以正常运行走不到这里。
func Session(ctx context.Context, row Row) *gorm.DB {
	sess := db.Ctx(logger.WithContextField(ctx, row.fields()...))
	if err := Install(sess); err != nil {
		panic(err)
	}
	return sess
}

func isRedactedLogger(l gormlogger.Interface) bool {
	switch l.(type) {
	case redactedLogger, *redactedLogger:
		return true
	default:
		return false
	}
}

// redactedDialector 只改「打出来给人看的那份 SQL」：Explain 原样交回（占位符齐全、
// 参数一个不留），其余方法全部来自内嵌的 MySQL 方言。
//
// 内嵌具体类型而不是 gorm.Dialector 接口：gorm 靠类型断言取可选能力（保存点、错误翻译），
// 内嵌接口会丢掉它们；手写转发又会多一层栈，保存点日志的调用位置就变成本文件。
type redactedDialector struct {
	*mysql.Dialector
}

func (d redactedDialector) Explain(sql string, _ ...interface{}) string {
	return sql
}

// redactedLogger 是第二道保险：滤掉参数，并清理报错里的数据值。
//
// Trace 没有转给 cago，而是照它重写了一份：utils.FileWithLineNum 按固定的栈深度找调用方，
// 外面多包一层，每条日志的位置都会变成本文件。install_test.go 拿 cago 的真实输出逐条对照，
// cago 升级后格式或判断变了，测试会失败。
type redactedLogger struct {
	gormlogger.Interface
	driver string
}

func (l redactedLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	return redactedLogger{Interface: l.Interface.LogMode(level), driver: l.driver}
}

func (l redactedLogger) ParamsFilter(ctx context.Context, sql string, _ ...interface{}) (string, []interface{}) {
	return sql, nil
}

// cago 的格式串。颜色只在 debug 模式打开，保持与 cago.Logger 相同的输出形状。
const (
	traceStr     = "%s\n[%.3fms] [rows:%v] %s"
	traceWarnStr = "%s %s\n[%.3fms] [rows:%v] %s"
	traceErrStr  = "%s %s\n[%.3fms] [rows:%v] %s"
)

func (l redactedLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	cagoLogger, ok := l.Interface.(*db.Logger)
	if !ok {
		// 不是 cago 的日志器（只有测试会这样）：照样清掉报错里的值，只是行号会落到本包。
		l.Interface.Trace(ctx, begin, fc, sanitizeError(err))
		return
	}
	cfg := cagoLogger.Config
	if cfg.LogLevel <= gormlogger.Silent {
		return
	}

	elapsed := time.Since(begin)
	infoStr, warnStr, errStr := traceFormats(cfg.Colorful)
	switch {
	case err != nil && cfg.LogLevel >= gormlogger.Error &&
		(!errors.Is(err, gormlogger.ErrRecordNotFound) || !cfg.IgnoreRecordNotFoundError):
		sql, rows := fc()
		clean := sanitizeError(err)
		logger.Ctx(ctx).Error(
			fmt.Sprintf(errStr, utils.FileWithLineNum(), clean, milliseconds(elapsed), rowsOrDash(rows), sql),
			l.fields(clean)...,
		)
	case elapsed > cfg.SlowThreshold && cfg.SlowThreshold != 0 && cfg.LogLevel >= gormlogger.Warn:
		sql, rows := fc()
		logger.Ctx(ctx).Warn(
			fmt.Sprintf(warnStr, utils.FileWithLineNum(), fmt.Sprintf("SLOW SQL >= %v", cfg.SlowThreshold),
				milliseconds(elapsed), rowsOrDash(rows), sql),
			l.fields(nil)...,
		)
	case cfg.LogLevel == gormlogger.Info:
		sql, rows := fc()
		logger.Ctx(ctx).Info(
			fmt.Sprintf(infoStr, utils.FileWithLineNum(), milliseconds(elapsed), rowsOrDash(rows), sql),
			l.fields(nil)...,
		)
	}
}

func (l redactedLogger) fields(err error) []zap.Field {
	fields := []zap.Field{zap.String("db.driver", l.driver)}
	if err != nil {
		fields = append(fields, zap.Error(err))
	}
	return fields
}

func milliseconds(d time.Duration) float64 {
	return float64(d.Nanoseconds()) / 1e6
}

func rowsOrDash(rows int64) any {
	if rows == -1 {
		return "-"
	}
	return rows
}

func traceFormats(colorful bool) (string, string, string) {
	if !colorful {
		return traceStr, traceWarnStr, traceErrStr
	}
	return gormlogger.Green + "%s\n" + gormlogger.Reset + gormlogger.Yellow + "[%.3fms] " +
			gormlogger.BlueBold + "[rows:%v]" + gormlogger.Reset + " %s",
		gormlogger.Green + "%s " + gormlogger.Yellow + "%s\n" + gormlogger.Reset + gormlogger.RedBold +
			"[%.3fms] " + gormlogger.Yellow + "[rows:%v]" + gormlogger.Magenta + " %s" + gormlogger.Reset,
		gormlogger.RedBold + "%s " + gormlogger.MagentaBold + "%s\n" + gormlogger.Reset + gormlogger.Yellow +
			"[%.3fms] " + gormlogger.BlueBold + "[rows:%v]" + gormlogger.Reset + " %s"
}

// sanitizeError 只给日志看：返回一份清掉数据值的错误，调用方的错误对象一个字节都不动。
// 包在别的错误里时只留认得的那一段，丢掉可能带值的外层文字。其余错误（超时、断连、
// context 等）原样保留。
func sanitizeError(err error) error {
	if err == nil {
		return nil
	}
	var mysqlErr *mysqldriver.MySQLError
	if errors.As(err, &mysqlErr) {
		return &mysqldriver.MySQLError{
			Number:   mysqlErr.Number,
			SQLState: mysqlErr.SQLState,
			Message:  cleanMySQLMessage(mysqlErr.Number, mysqlErr.Message),
		}
	}
	if scan := scanErrorPrefix.FindString(err.Error()); scan != "" {
		return errors.New(scan + ": " + redacted)
	}
	if strings.Contains(err.Error(), setValueError) {
		return errors.New(setValueError + redacted)
	}
	return err
}

const (
	redacted = "<redacted>"
	// gorm 给字段赋值失败时的错误，后面紧跟 %#v 打出来的值。
	setValueError = "failed to set value "
)

// scanErrorPrefix 是 database/sql 读列失败时不带值的那一段；列名之后的原因会引用值本身
// （converting driver.Value type … ("值") to a …）。
var scanErrorPrefix = regexp.MustCompile(`sql: Scan error on column index \d+, name "(?:[^"\\]|\\.)*"`)

// mysqlMessages 是白名单：每个错误号只认一种完整的正文，只把键名/列名、行号与位置填回去。
// 正则首尾都锚定，名字只许标识符字符，所以值里伪造的「' for key '…」也混不进来。
// 没列出或对不上的（包括被截断的）正文整段丢掉，日志里只剩错误号与 SQLSTATE。
// 3140 引用的是解析器给出的原因，不是数据，但没有必要留。
var mysqlMessages = map[uint16]struct {
	pattern  *regexp.Regexp
	template string
}{
	1062: {regexp.MustCompile(`(?s)^Duplicate entry '.*' for key '([\w.$]+)'$`),
		"Duplicate entry '" + redacted + "' for key '$1'"},
	1366: {regexp.MustCompile(`(?s)^Incorrect ([a-z]+) value: '.*' for column '([\w.$]+)' at row (\d+)$`),
		"Incorrect $1 value: '" + redacted + "' for column '$2' at row $3"},
	1406: {regexp.MustCompile(`^Data too long for column '([\w.$]+)' at row (\d+)$`),
		"Data too long for column '$1' at row $2"},
	3140: {regexp.MustCompile(`(?s)^Invalid JSON text: .* at position (\d+) in value for column '([\w.$]+)'\.$`),
		"Invalid JSON text: " + redacted + " at position $1 in value for column '$2'."},
}

func cleanMySQLMessage(number uint16, msg string) string {
	known, ok := mysqlMessages[number]
	if !ok || !known.pattern.MatchString(msg) {
		return ""
	}
	return known.pattern.ReplaceAllString(msg, known.template)
}
