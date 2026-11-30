// Package sqllog 让 sync_objects / sync_avatars 的语句在日志与 trace 里只剩占位符。
//
// 这两张表存的是别处不能出现的内容：sync_objects.payload 里有加密的供应商 key，
// 以及明文的 prompt 与环境变量；sync_avatars.content 是头像正文。而 cago 的 gorm logger 在语句失败或
// 超过慢查询阈值时会把参数拼进 SQL 打出来，gorm 的 opentelemetry 插件也按同样的方式把
// 它记进 span——两条出口取的都是 Dialector.Explain 的结果。所以给这两张表的会话换一个
// 只回占位符的 Dialector：一处同时盖住日志与 span，而语句、结果、错误值与锁都不变
// （Explain 只决定「打出来给人看的那份 SQL」长什么样）。
//
// 为什么不逐条语句改成走原生连接：载荷/头像的语句有十来条（单行落库是 UPDATE + INSERT
// 两条、批量新建是分块的多行 INSERT，读路径的谓词以后也可能落到载荷上），逐条绕开 gorm
// 就要逐条重写结果扫描与错误处理；而漏掉一条就是一条泄漏。会话级换一个方言只写一次，
// 新加的语句天然被盖住（守卫用例盯着「新语句有没有经这里」）。
//
// 账号与同步标识是排查要看的另一半：gorm logger 的字段只有 db.driver 与 error，所以把
// 它们放进语句上下文的那份 logger（logger.WithContextField），失败/慢语句那一行日志就
// 带上了 table / userId / syncId / kind / rowId / contentHash。
package sqllog

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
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

// Session 返回这两张表的 gorm 会话：语句失败或变慢时，日志与 span 里只有占位符，
// 账号与对象作为字段跟着日志走。事务、预编译、debug 模式与 tracing 都照旧——
// 换掉的只是「怎么把这条语句打出来」。
func Session(ctx context.Context, row Row) *gorm.DB {
	ctx = logger.WithContextField(ctx, row.fields()...)
	sess := db.Ctx(ctx)
	if _, ok := sess.Dialector.(redactedDialector); ok {
		return sess
	}
	if _, ok := sess.Logger.(redactedLogger); !ok {
		sess.Logger = redactedLogger{Interface: sess.Logger}
	}
	sess.Dialector = redactedDialector{Dialector: sess.Dialector}
	return sess
}

// redactedDialector 只改「打出来给人看的那份 SQL」：Explain 原样交回（占位符齐全、
// 参数一个不留）。SQL 的生成、参数绑定、执行与错误一律转发给真正的方言。
type redactedDialector struct {
	gorm.Dialector
}

func (d redactedDialector) Explain(sql string, _ ...interface{}) string {
	return sql
}

// 下面几个是可选的方言接口（gorm 靠类型断言取）：不转发就等于悄悄改了行为——嵌套事务
// 的 savepoint 会退化成「驱动不支持」，错误也不再翻译成本仓认得的类型。
func (d redactedDialector) SavePoint(tx *gorm.DB, name string) error {
	if sp, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return sp.SavePoint(tx, name)
	}
	return gorm.ErrUnsupportedDriver
}

func (d redactedDialector) RollbackTo(tx *gorm.DB, name string) error {
	if sp, ok := d.Dialector.(gorm.SavePointerDialectorInterface); ok {
		return sp.RollbackTo(tx, name)
	}
	return gorm.ErrUnsupportedDriver
}

func (d redactedDialector) Translate(err error) error {
	if tr, ok := d.Dialector.(gorm.ErrorTranslator); ok {
		return tr.Translate(err)
	}
	return err
}

// redactedLogger 与方言那一层是同一个意思的第二道保险：把参数滤掉，gorm 交给日志的
// 就是占位符版本。级别、慢查询阈值、RecordNotFound 的判断全在装进来的那个 logger 里，
// 这里一个字都不重写——重写一遍就是两套会走样的规则。
type redactedLogger struct {
	gormlogger.Interface
}

func (l redactedLogger) ParamsFilter(ctx context.Context, sql string, _ ...interface{}) (string, []interface{}) {
	return sql, nil
}
