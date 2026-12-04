package portforward_link_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const wantAdminLinkColumns = "port_forward_links.id, port_forward_links.prefix, " +
	"port_forward_links.user_id, port_forward_links.device_id, port_forward_links.createtime, " +
	"COALESCE(users.display_name,'') AS owner_name, COALESCE(users.email,'') AS owner_email, " +
	"COALESCE(devices.name,'') AS device_name, " +
	"COALESCE(devices.display_name,'') AS device_display_name, " +
	"COALESCE(devices.fingerprint,'') AS device_fingerprint"

const wantAdminLinkFrom = " FROM `port_forward_links`" +
	" LEFT JOIN users ON users.id = port_forward_links.user_id" +
	" LEFT JOIN devices ON devices.id = port_forward_links.device_id"

const adminLinkCountSQL = "SELECT count(*)" + wantAdminLinkFrom

const adminLinkListSQL = "SELECT " + wantAdminLinkColumns + wantAdminLinkFrom +
	" ORDER BY port_forward_links.createtime DESC, port_forward_links.id DESC LIMIT ? OFFSET ?"

// 后台端口转发清单：所属账号与设备在同一条 SQL 里 JOIN 出来（不按行回查），创建
// 时间倒序；total 与取行走同一段 FROM，是整张表的条数而不是本页条数。
func TestListAll_JoinsOwnerAndDeviceAndPagesNewestFirst(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminLinkCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(42)))
	mock.ExpectQuery(regexp.QuoteMeta(adminLinkListSQL)).
		WithArgs(10, 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "prefix", "user_id", "device_id", "createtime",
			"owner_name", "owner_email", "device_name", "device_display_name", "device_fingerprint",
		}).AddRow(int64(5), "abcdefghijkl", int64(9), int64(12), int64(1700000000000),
			"Bob", "bob@example.com", "studio", "工位机", "sha256:abc"))

	rows, total, err := NewLink().ListAll(ctx, AdminLinkQuery{Offset: 20, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(42), total)
	require.Len(t, rows, 1)
	assert.Equal(t, AdminLink{
		ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12, Createtime: 1700000000000,
		OwnerName: "Bob", OwnerEmail: "bob@example.com",
		DeviceName: "studio", DeviceDisplayName: "工位机", DeviceFingerprint: "sha256:abc",
	}, *rows[0])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有分页窗口时（服务层永远会给，但仓储不为 0 编一个上限）不拼 LIMIT/OFFSET。
func TestListAll_GivenNoWindow_ThenNoLimitOffset(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminLinkCountSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + wantAdminLinkColumns + wantAdminLinkFrom +
		" ORDER BY port_forward_links.createtime DESC, port_forward_links.id DESC")).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	rows, total, err := NewLink().ListAll(ctx, AdminLinkQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), total)
	assert.Empty(t, rows)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 关闭链接时先按主键读回那一行：前缀要进审计的对象名，行不在就是 404。
func TestFindByID_ReturnsTheRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `port_forward_links` WHERE id=?")).
		WithArgs(int64(5), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "prefix", "user_id", "device_id", "mapping_id"}).
			AddRow(int64(5), "abcdefghijkl", int64(9), int64(12), int64(3)))

	got, err := NewLink().FindByID(ctx, 5)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "abcdefghijkl", got.Prefix)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindByID_MissingRowIsNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `port_forward_links` WHERE id=?")).
		WithArgs(int64(404), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := NewLink().FindByID(ctx, 404)
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// DeleteByID 交回「真的删到了没有」：并发的另一次关闭已经删掉时是 false，调用方据此
// 回滚审计（不能为一次没发生的删除留下记录）。
func TestDeleteByID_ReportsWhetherARowWasDeleted(t *testing.T) {
	cases := []struct {
		name     string
		affected int64
		want     bool
	}{
		{name: "删到一行", affected: 1, want: true},
		{name: "已经没有这一行", affected: 0, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _, mock := hubtest.Database(t)

			mock.ExpectBegin()
			mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `port_forward_links` WHERE id=?")).
				WithArgs(int64(5)).
				WillReturnResult(sqlmock.NewResult(0, tc.affected))
			mock.ExpectCommit()

			deleted, err := NewLink().DeleteByID(ctx, 5)
			require.NoError(t, err)
			assert.Equal(t, tc.want, deleted)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// 删除之后前缀再也解析不出链接：转发域上的每一次请求都走 FindByPrefix，所以已经打开
// 的转发页在下一个请求上就失效（这里没有缓存要失效）。
func TestDeleteByID_ThenThePrefixNoLongerResolves(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewLink()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `port_forward_links` WHERE id=?")).
		WithArgs(int64(5)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `port_forward_links` WHERE prefix=?")).
		WithArgs("abcdefghijkl", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	deleted, err := r.DeleteByID(ctx, 5)
	require.NoError(t, err)
	require.True(t, deleted)

	link, err := r.FindByPrefix(ctx, "abcdefghijkl")
	require.NoError(t, err)
	assert.Nil(t, link)
	assert.NoError(t, mock.ExpectationsWereMet())
}

const adminLinkCountAllSQL = "SELECT count(*) FROM `port_forward_links`"

// 概览的「端口转发」一格只要条数：不为它把整张表读进内存。
func TestCountAll_CountsEveryLink(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminLinkCountAllSQL)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(7)))

	got, err := NewLink().CountAll(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(7), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountAll_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(adminLinkCountAllSQL)).WillReturnError(broken)

	got, err := NewLink().CountAll(ctx)
	assert.ErrorIs(t, err, broken)
	assert.Equal(t, int64(0), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
