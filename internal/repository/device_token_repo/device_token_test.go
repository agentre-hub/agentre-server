package device_token_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_token_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestRevokeChain(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `device_tokens` SET `revoked_at`=? WHERE device_id=? AND revoked_at=0")).
		WithArgs(int64(1700000000000), int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	assert.NoError(t, r.RevokeChain(ctx, 42, 1700000000000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 封禁一个账号要同时断掉两种凭据：refresh token 靠 revoked_at，已经签发的 access
// token 只看 access_expires_at（revoked_at 不参与判定），所以这一次写入必须把两列
// 都落到同一批行上——只写其中一列都会留下一半还能用的令牌。
func TestRevokeAllForUser_RevokesBothCredentialKinds(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `device_tokens` SET `access_expires_at`=LEAST(access_expires_at, ?),`revoked_at`=? "+
			"WHERE device_id IN (SELECT `id` FROM `devices` WHERE user_id=?)")).
		WithArgs(int64(1700000000000), int64(1700000000000), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 5))
	mock.ExpectCommit()

	assert.NoError(t, r.RevokeAllForUser(ctx, 7, 1700000000000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestDeleteByDevice(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_tokens` WHERE device_id=?")).
		WithArgs(int64(42)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	assert.NoError(t, r.DeleteByDevice(ctx, 42))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestRevoke_RequiresUnrevokedRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `device_tokens` SET `revoked_at`=? WHERE id=? AND revoked_at=0")).
		WithArgs(int64(1700000000000), int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	n, err := r.Revoke(ctx, 11, 1700000000000)
	assert.NoError(t, err)
	assert.Equal(t, int64(1), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 行已被并发请求轮换时 UPDATE 命中 0 行，行数原样透传给 service。
func TestRevoke_ReturnsZeroRowsWhenAlreadyRevoked(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `device_tokens` SET `revoked_at`=? WHERE id=? AND revoked_at=0")).
		WithArgs(int64(1700000000000), int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	n, err := r.Revoke(ctx, 11, 1700000000000)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindByHash_Found(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_tokens` WHERE refresh_token_hash=? ORDER BY `device_tokens`.`id` LIMIT ?")).
		WithArgs("h1", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id"}).AddRow(int64(11), int64(42)))
	got, err := r.FindByHash(ctx, "h1")
	assert.NoError(t, err)
	assert.NotNil(t, got)
	assert.Equal(t, int64(11), got.ID)
}

func TestCreate(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()
	mock.ExpectBegin()
	// Bearer 校验整条链路都挂在 access token 的摘要与它自己的到期时刻真的被写进去上。一串
	// AnyArg 的期望连列名都不看，删掉 AccessTokenHash 字段照样绿，所以这里把列名、摘要与
	// access_expires_at 的值都钉死。
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `device_tokens` (`device_id`,`refresh_token_hash`,`access_token_hash`,`refresh_expires_at`,`access_expires_at`")).
		WithArgs(int64(42), "h", "digest-1", int64(1000), int64(2000),
			sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(99, 1))
	mock.ExpectCommit()
	e := &device_token_entity.DeviceToken{DeviceID: 42, RefreshTokenHash: "h", RefreshExpiresAt: 1000, AccessTokenHash: "digest-1", AccessExpiresAt: 2000}
	assert.NoError(t, r.Create(ctx, e))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Bearer 校验按摘要取行，走 uk_dtokens_access_hash 的等值查找。
func TestFindByAccessHash_Found(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_tokens` WHERE access_token_hash=? ORDER BY `device_tokens`.`id` LIMIT ?")).
		WithArgs("digest-1", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "createtime"}).AddRow(int64(11), int64(42), int64(1000)))
	got, err := r.FindByAccessHash(ctx, "digest-1")
	assert.NoError(t, err)
	if assert.NotNil(t, got) {
		assert.Equal(t, int64(11), got.ID)
		assert.Equal(t, int64(42), got.DeviceID)
		assert.Equal(t, int64(1000), got.Createtime)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindByAccessHash_NotFound(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_tokens` WHERE access_token_hash=? ORDER BY `device_tokens`.`id` LIMIT ?")).
		WithArgs("digest-unknown", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	got, err := r.FindByAccessHash(ctx, "digest-unknown")
	assert.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 每小时一次的令牌清理不能写成一条语句:
//
//	(revoked_at != 0 AND revoked_at < ?) OR refresh_expires_at < ?
//
// OR 只要有一侧定位不了,整条就退化成全表扫;
// 也不能不分批:
// 这张表的增长很快(access TTL 15 分钟、refresh 每次轮换插一行,90 天窗口下稳态几
// 百万行),一次删掉几十万行会把 next-key 锁铺满整张表,期间所有设备都刷不了令牌。
//
// 拆成两条各自带索引的语句:同时满足两侧的行由第一条删走,
// 第二条自然找不到它。
func TestDeleteRevokedBefore_ThenEachSideIsItsOwnBoundedRangeScan(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()

	// 已撤销的那一侧:第一批删满,于是必须再来一批。
	for _, affected := range []int64{dbutil.CleanupBatchSize, 2} {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(
			"DELETE FROM `device_tokens` WHERE revoked_at != 0 AND revoked_at < ?")).
			WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		mock.ExpectCommit()
	}
	// 刷新令牌过期的那一侧。
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `device_tokens` WHERE refresh_expires_at < ?")).
		WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
		WillReturnResult(sqlmock.NewResult(0, 5))
	mock.ExpectCommit()

	assert.NoError(t, r.DeleteRevokedBefore(ctx, 1700))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 按签发时刻找仍在用的那一枚：轮换时新令牌的签发时刻就是旧令牌被撤销的时刻。
func TestFindLiveIssuedAt(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewDeviceToken()
	query := regexp.QuoteMeta("SELECT * FROM `device_tokens` WHERE device_id=? AND revoked_at=0 AND createtime=?")
	mock.ExpectQuery(query).WithArgs(int64(42), int64(1700000000000), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id"}).AddRow(int64(2), int64(42)))
	mock.ExpectQuery(query).WithArgs(int64(42), int64(1700000000001), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.FindLiveIssuedAt(ctx, 42, 1700000000000)
	assert.NoError(t, err)
	assert.Equal(t, int64(2), got.ID)

	got, err = r.FindLiveIssuedAt(ctx, 42, 1700000000001)
	assert.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
