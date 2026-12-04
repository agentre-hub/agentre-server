package device_facts_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// Given 一台设备的新一份上报，When 落库，Then 是一条按 device_id 唯一键原子裁决的
// INSERT … ON DUPLICATE KEY UPDATE：整份替换 report 与收到时刻，createtime 与所属账号
// 留着首次那一份。先查后写在两份上报并发到达时会双双 INSERT、竞败方撞唯一键。
func TestUpsert_GivenANewReport_ThenItReplacesTheDevicesRowInOneStatement(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `device_facts` (`user_id`,`device_id`,`report`,`reported_at`,`createtime`,`updatetime`) VALUES (?,?,?,?,?,?) ON DUPLICATE KEY UPDATE `report`=VALUES(`report`),`reported_at`=VALUES(`reported_at`),`updatetime`=VALUES(`updatetime`)")).
		WithArgs(int64(7), int64(42), `{"collected_at":1}`, int64(5000), int64(5000), int64(5000)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := NewDeviceFacts().Upsert(ctx, &device_facts_entity.DeviceFacts{
		UserID: 7, DeviceID: 42, Report: `{"collected_at":1}`, ReportedAt: 5000, Createtime: 5000, Updatetime: 5000,
	})
	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestUpsert_GivenTheWriteFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `device_facts`")).WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := NewDeviceFacts().Upsert(ctx, &device_facts_entity.DeviceFacts{UserID: 7, DeviceID: 42, Report: `{}`})
	assert.ErrorIs(t, err, assert.AnError)
}

func TestFindByDevice_GivenARow_ThenItIsReturned(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_facts` WHERE device_id=? ORDER BY `device_facts`.`id` LIMIT ?")).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "device_id", "report", "reported_at"}).
			AddRow(int64(1), int64(7), int64(42), `{"collected_at":1}`, int64(5000)))

	got, err := NewDeviceFacts().FindByDevice(ctx, 42)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(7), got.UserID)
	assert.Equal(t, `{"collected_at":1}`, got.Report)
	assert.Equal(t, int64(5000), got.ReportedAt)
}

// 还没上报过的设备没有这一行：查不到不是错误（本仓 FindXxx 的既有约定）。
func TestFindByDevice_GivenNoRow_ThenNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_facts` WHERE device_id=?")).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := NewDeviceFacts().FindByDevice(ctx, 42)
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestListByUser_ReturnsTheAccountsRows(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_facts` WHERE user_id=?")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "device_id", "report", "reported_at"}).
			AddRow(int64(1), int64(7), int64(42), `{}`, int64(5000)).
			AddRow(int64(2), int64(7), int64(43), `{}`, int64(6000)))

	got, err := NewDeviceFacts().ListByUser(ctx, 7)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, int64(43), got[1].DeviceID)
}

func TestListByUser_GivenTheQueryFails_ThenTheErrorSurfaces(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_facts`")).WillReturnError(assert.AnError)

	_, err := NewDeviceFacts().ListByUser(ctx, 7)
	assert.ErrorIs(t, err, assert.AnError)
}

// 撤销设备时它的情况跟着消失：device_id 是全局自增主键，天然只属于一个账号。
func TestDeleteByDevice_DeletesOnlyThatDevicesRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_facts` WHERE device_id=?")).
		WithArgs(int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewDeviceFacts().DeleteByDevice(ctx, 42))
	assert.NoError(t, mock.ExpectationsWereMet())
}
