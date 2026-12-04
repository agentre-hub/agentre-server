package audit_repo

import (
	"database/sql/driver"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/audit_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// detail 排在末尾：它带 default（NULL），gorm 把有默认值的列放到列表最后。
const insertSQL = "INSERT INTO `admin_audit_logs` (`actor_id`,`actor_name`,`actor_email`,`ip`,`action`," +
	"`object_type`,`object_id`,`object_name`,`createtime`,`detail`) VALUES (?,?,?,?,?,?,?,?,?,?)"

// insertWithoutDetailSQL 是没有详情时的写法：detail 整列不写，交给 schema 的 NULL。
const insertWithoutDetailSQL = "INSERT INTO `admin_audit_logs` (`actor_id`,`actor_name`,`actor_email`,`ip`,`action`," +
	"`object_type`,`object_id`,`object_name`,`createtime`) VALUES (?,?,?,?,?,?,?,?,?)"

const countSQL = "SELECT count(*) FROM `admin_audit_logs`"

const selectSQL = "SELECT * FROM `admin_audit_logs`"

func auditRows() *sqlmock.Rows {
	return sqlmock.NewRows([]string{
		"id", "actor_id", "actor_name", "actor_email", "ip", "action",
		"object_type", "object_id", "object_name", "detail", "createtime",
	})
}

// detail 是 json 列，参数必须是 string：开着 interpolateParams 时 []byte 会被插值成
// `_binary'…'`，MySQL 以 Error 3144 拒收（sqlmock 按类型严格比对，[]byte 对不上）。
func TestCreate_WritesTheWholeRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).
		WithArgs(int64(7), "Ada", "ada@example.com", "203.0.113.9", "ban",
			"account", "42", "bob@example.com", int64(1_700_000_000_000), `{"reason":"spam"}`).
		WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()

	e := &audit_entity.Entry{
		ActorID: 7, ActorName: "Ada", ActorEmail: "ada@example.com", IP: "203.0.113.9",
		Action: audit_entity.ActionBan, ObjectType: audit_entity.ObjectAccount,
		ObjectID: "42", ObjectName: "bob@example.com",
		Detail:     `{"reason":"spam"}`,
		Createtime: 1_700_000_000_000,
	}
	require.NoError(t, NewAudit().Create(ctx, e))
	assert.Equal(t, int64(11), e.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreate_PropagatesTheErrorUnchanged(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertSQL)).
		WithArgs(int64(7), "Ada", "ada@example.com", "203.0.113.9", "ban",
			"account", "42", "bob@example.com", int64(1), `{"reason":"spam"}`).
		WillReturnError(assert.AnError)
	mock.ExpectRollback()

	e := &audit_entity.Entry{
		ActorID: 7, ActorName: "Ada", ActorEmail: "ada@example.com", IP: "203.0.113.9",
		Action: audit_entity.ActionBan, ObjectType: audit_entity.ObjectAccount,
		ObjectID: "42", ObjectName: "bob@example.com",
		Detail: `{"reason":"spam"}`, Createtime: 1,
	}
	assert.ErrorIs(t, NewAudit().Create(ctx, e), assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有详情的记录 detail 落 NULL：整列不写，而不是绑一个空串（空串不是合法 JSON）。
func TestCreate_GivenNoDetail_ThenLeavesTheColumnNull(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(insertWithoutDetailSQL)).
		WithArgs(int64(7), "Ada", "ada@example.com", "", "grant_admin",
			"account", "42", "bob@example.com", int64(1)).
		WillReturnResult(sqlmock.NewResult(12, 1))
	mock.ExpectCommit()

	e := &audit_entity.Entry{
		ActorID: 7, ActorName: "Ada", ActorEmail: "ada@example.com",
		Action: audit_entity.ActionGrantAdmin, ObjectType: audit_entity.ObjectAccount,
		ObjectID: "42", ObjectName: "bob@example.com", Createtime: 1,
	}
	require.NoError(t, NewAudit().Create(ctx, e))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestList_NoFilterOrdersNewestFirstAndPages(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(countSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(42))
	mock.ExpectQuery(regexp.QuoteMeta(selectSQL+" ORDER BY createtime DESC, id DESC LIMIT ? OFFSET ?")).
		WithArgs(10, 20).
		WillReturnRows(auditRows().
			AddRow(int64(3), int64(7), "Ada", "ada@example.com", "203.0.113.9", "ban",
				"account", "42", "bob@example.com", []byte(`{"reason":"spam"}`), int64(300)).
			AddRow(int64(2), int64(7), "Ada", "ada@example.com", "", "unban",
				"account", "42", "", nil, int64(200)))

	got, total, err := NewAudit().List(ctx, ListQuery{Offset: 20, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(42), total, "total 是过滤后的总数，不是这一页的条数")
	require.Len(t, got, 2)
	assert.Equal(t, int64(3), got[0].ID)
	assert.Equal(t, "bob@example.com", got[0].ObjectName)
	assert.JSONEq(t, `{"reason":"spam"}`, got[0].Detail)
	assert.Empty(t, got[1].Detail, "NULL 读回来是空串")
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestList_EveryFilterNarrowsTheSameWhere(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	where := " WHERE actor_id = ? AND action = ? AND createtime >= ? " +
		"AND (object_name LIKE ? OR object_id LIKE ?)"
	args := []driver.Value{int64(7), "ban", int64(1_000), "%bob%", "%bob%"}

	mock.ExpectQuery(regexp.QuoteMeta(countSQL + where)).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(regexp.QuoteMeta(selectSQL + where + " ORDER BY createtime DESC, id DESC LIMIT ?")).
		WithArgs(append(args, 50)...).WillReturnRows(auditRows())

	got, total, err := NewAudit().List(ctx, ListQuery{
		ActorID: 7, Action: "ban", SinceMs: 1_000, Q: "bob", Limit: 50,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 搜索框里的 % 与 _ 是字面量，不是通配符；反斜杠本身也要转义，否则 "50%_off\" 会被
// 解释成一个三字符的 pattern，搜出一条本不该命中的记录。
func TestList_EscapesLikeWildcards(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	want := `%50\%\_off\\%`
	mock.ExpectQuery(regexp.QuoteMeta(countSQL+" WHERE object_name LIKE ? OR object_id LIKE ?")).
		WithArgs(want, want).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(regexp.QuoteMeta(selectSQL+" WHERE object_name LIKE ? OR object_id LIKE ?"+
		" ORDER BY createtime DESC, id DESC LIMIT ?")).
		WithArgs(want, want, 50).
		WillReturnRows(auditRows())

	_, _, err := NewAudit().List(ctx, ListQuery{Q: `50%_off\`, Limit: 50})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 筛选下拉的操作者清单：一个账号一行，名字取最后一次写入的那个。
func TestActors_OneRowPerActor(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT actor_id, MAX(actor_name) AS actor_name FROM `admin_audit_logs` GROUP BY `actor_id` ORDER BY actor_id")).
		WillReturnRows(sqlmock.NewRows([]string{"actor_id", "actor_name"}).
			AddRow(int64(7), "Ada").AddRow(int64(9), "Grace"))

	got, err := NewAudit().Actors(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Actor{{ID: 7, Name: "Ada"}, {ID: 9, Name: "Grace"}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
