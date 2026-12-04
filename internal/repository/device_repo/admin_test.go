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

const wantAdminDeviceColumns = "devices.id, devices.user_id, devices.name, devices.display_name, " +
	"devices.kind, devices.platform, devices.version, devices.fingerprint, " +
	"devices.last_seen_at, devices.createtime, users.display_name AS owner_name, " +
	"users.email AS owner_email"

const wantAdminDeviceFrom = " FROM `devices` JOIN users ON users.id = devices.user_id " +
	"WHERE devices.status=? AND devices.kind IN (?,?)"

const adminListSQL = "SELECT " + wantAdminDeviceColumns +
	" FROM `devices` JOIN users ON users.id = devices.user_id " +
	"WHERE (devices.status=? AND devices.kind IN (?,?))" +
	" AND ((devices.name LIKE ? OR devices.display_name LIKE ? OR users.email LIKE ?))" +
	" AND devices.kind=? AND devices.version=?" +
	" ORDER BY devices.last_seen_at DESC, devices.id DESC LIMIT ? OFFSET ?"

// 后台设备清单：只列用户认得的机器（desktop / agentred），q 同时搜设备自报名、
// 备注名与所属账号邮箱；筛选条件与分页窗口原样下推，最新在线在前。
func TestListForAdmin_FiltersMachineKindsAndPages(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminListSQL)).
		WithArgs(consts.ACTIVE, "desktop", "agentred", "%bob%", "%bob%", "%bob%",
			"agentred", "0.9.5", 10, 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "name", "display_name", "kind", "platform", "version",
			"fingerprint", "last_seen_at", "createtime", "owner_name", "owner_email",
		}).AddRow(int64(3), int64(9), "studio", "工位机", "agentred", "darwin/arm64", "0.9.5",
			"sha256:abc", int64(500), int64(100), "Bob", "bob@example.com"))

	got, err := NewDevice().ListForAdmin(ctx, AdminDeviceQuery{
		Q: "bob", Kind: "agentred", Version: "0.9.5", Offset: 20, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, AdminDevice{
		ID: 3, UserID: 9, Name: "studio", DisplayName: "工位机", Kind: "agentred",
		Platform: "darwin/arm64", Version: "0.9.5", Fingerprint: "sha256:abc",
		LastSeenAt: 500, Createtime: 100, OwnerName: "Bob", OwnerEmail: "bob@example.com",
	}, *got[0])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有筛选条件时不拼那些谓词；没有分页窗口时也不加 LIMIT/OFFSET。
func TestListForAdmin_GivenNoFilters_ThenOnlyMachineKinds(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+wantAdminDeviceColumns+wantAdminDeviceFrom+
		" ORDER BY devices.last_seen_at DESC, devices.id DESC")).
		WithArgs(consts.ACTIVE, "desktop", "agentred").
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := NewDevice().ListForAdmin(ctx, AdminDeviceQuery{})
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListForAdmin_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + wantAdminDeviceColumns + wantAdminDeviceFrom +
		" ORDER BY devices.last_seen_at DESC, devices.id DESC")).WillReturnError(broken)

	got, err := NewDevice().ListForAdmin(ctx, AdminDeviceQuery{})
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

const adminCountSQL = "SELECT count(*) FROM `devices` JOIN users ON users.id = devices.user_id " +
	"WHERE (devices.status=? AND devices.kind IN (?,?))" +
	" AND ((devices.name LIKE ? OR devices.display_name LIKE ? OR users.email LIKE ?))" +
	" AND devices.kind=?"

// 总数与取行走同一段 WHERE（只是不带分页窗口），所以 total 是「这批筛选条件下有多少
// 台」而不是本页条数。
func TestCountForAdmin_SharesTheListFilters(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminCountSQL)).
		WithArgs(consts.ACTIVE, "desktop", "agentred", "%bo%", "%bo%", "%bo%", "desktop").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(42)))

	got, err := NewDevice().CountForAdmin(ctx, AdminDeviceQuery{Q: "bo", Kind: "desktop"})
	require.NoError(t, err)
	assert.Equal(t, int64(42), got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

const adminVersionCountsSQL = "SELECT kind, version, COUNT(*) AS device_count FROM `devices` " +
	"WHERE status=? AND kind IN (?,?) GROUP BY kind, version ORDER BY kind, version"

// 版本分布按 (kind, version) 分组，只数在用的机器设备：与清单同一口径。
func TestVersionCountsForAdmin_GroupsByKindAndVersion(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminVersionCountsSQL)).
		WithArgs(consts.ACTIVE, "desktop", "agentred").
		WillReturnRows(sqlmock.NewRows([]string{"kind", "version", "device_count"}).
			AddRow("desktop", "0.9.4", int64(2)).
			AddRow("agentred", "0.9.5", int64(3)))

	got, err := NewDevice().VersionCountsForAdmin(ctx)
	require.NoError(t, err)
	assert.Equal(t, []AdminVersionCount{
		{Kind: "desktop", Version: "0.9.4", Count: 2},
		{Kind: "agentred", Version: "0.9.5", Count: 3},
	}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestVersionCountsForAdmin_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(adminVersionCountsSQL)).WillReturnError(broken)

	got, err := NewDevice().VersionCountsForAdmin(ctx)
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

const adminMachineFingerprintsSQL = "SELECT user_id, fingerprint FROM `devices` WHERE status=? AND kind IN (?,?)"

// 概览要数全站「在线几台」：在线态在 Redis 里，只能按账号一批一批问中继，所以这里一次
// 交出全站在用机器设备的指纹并按账号分组（与清单、版本分布同一口径）。
func TestMachineFingerprints_GroupsEveryActiveMachineByAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(adminMachineFingerprintsSQL)).
		WithArgs(consts.ACTIVE, "desktop", "agentred").
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "fingerprint"}).
			AddRow(int64(7), "fp-a").
			AddRow(int64(7), "fp-b").
			AddRow(int64(9), "fp-c"))

	got, err := NewDevice().MachineFingerprints(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[int64][]string{7: {"fp-a", "fp-b"}, 9: {"fp-c"}}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestMachineFingerprints_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(adminMachineFingerprintsSQL)).WillReturnError(broken)

	got, err := NewDevice().MachineFingerprints(ctx)
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
