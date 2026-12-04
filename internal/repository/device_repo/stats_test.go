package device_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const statsSQL = "SELECT user_id, COUNT(*) AS device_count, MAX(last_seen_at) AS max_last_seen_at " +
	"FROM `devices` WHERE user_id IN (?,?) AND status=? GROUP BY `user_id`"

// 账号清单的设备数 / 最后在线要的是按账号分组的一条查询，而不是每行各查一次。
// 只数在用的设备：已撤销的设备既不算「有几台」，也不该把最后在线顶到撤销前。
func TestStatsByUsers_OneGroupedQueryPerPage(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(statsSQL)).
		WithArgs(int64(7), int64(9), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "device_count", "max_last_seen_at"}).
			AddRow(int64(7), int64(2), int64(500)).
			AddRow(int64(9), int64(1), int64(300)))

	got, err := NewDevice().StatsByUsers(ctx, []int64{7, 9})
	require.NoError(t, err)
	assert.Equal(t, map[int64]DeviceStats{
		7: {Count: 2, MaxLastSeenAt: 500},
		9: {Count: 1, MaxLastSeenAt: 300},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsByUsers_GivenNoAccounts_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	got, err := NewDevice().StatsByUsers(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestStatsByUsers_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(statsSQL)).WillReturnError(broken)

	got, err := NewDevice().StatsByUsers(ctx, []int64{7, 9})
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

const fingerprintsSQL = "SELECT user_id, fingerprint FROM `devices` " +
	"WHERE user_id IN (?,?) AND status=? ORDER BY last_seen_at DESC"

// 在线态按账号一批指纹去问中继：同一页的设备指纹一次读完，不是逐台查。
func TestFingerprintsByUsers_GroupsByAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(fingerprintsSQL)).
		WithArgs(int64(7), int64(9), consts.ACTIVE).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "fingerprint"}).
			AddRow(int64(7), "fp-a").
			AddRow(int64(7), "fp-b").
			AddRow(int64(9), "fp-c"))

	got, err := NewDevice().FingerprintsByUsers(ctx, []int64{7, 9})
	require.NoError(t, err)
	assert.Equal(t, map[int64][]string{7: {"fp-a", "fp-b"}, 9: {"fp-c"}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFingerprintsByUsers_GivenNoAccounts_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	got, err := NewDevice().FingerprintsByUsers(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
