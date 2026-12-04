package admin_svc

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/release_svc"
)

// fakeRelease 只实现设备页要的那一格：缓存的「最新发布」与是否知道。
type fakeRelease struct {
	release_svc.ReleaseSvc
	latest release_svc.Latest
	found  bool
	err    error
}

func (f *fakeRelease) Latest(context.Context) (release_svc.Latest, bool, error) {
	return f.latest, f.found, f.err
}

// setRelease 装配一份发布服务桩，用例结束后还原（其它用例不该继承它）。
func setRelease(t *testing.T, svc release_svc.ReleaseSvc) {
	t.Helper()
	release_svc.SetDefault(svc)
	t.Cleanup(func() { release_svc.SetDefault(nil) })
}

func adminDevice(id, userID int64, name, kind, version, fp string, lastSeen int64) *device_repo.AdminDevice {
	return &device_repo.AdminDevice{
		ID: id, UserID: userID, Name: name, Kind: kind, Platform: "darwin/arm64",
		Version: version, Fingerprint: fp, LastSeenAt: lastSeen, Createtime: 100,
		OwnerName: "Ada", OwnerEmail: "ada@example.com",
	}
}

// Given 一页设备、版本分布与已知的最新发布；Then 每一行按契约映射（生效名、所属账号、
// 在线态），versions 与 latest 原样带出，total 来自同一段筛选条件的计数。
func TestDevices_MapsRowsOwnersAndOnline(t *testing.T) {
	r := accountFixture(t)
	setRelease(t, &fakeRelease{latest: release_svc.Latest{Version: "0.9.5"}, found: true})
	presence := &fakePresence{online: map[int64]map[string]bool{
		7: {"fp-a": true, "fp-b": false},
	}}
	relay_svc.SetDefault(presence)

	old := adminDevice(1, 7, "studio", "desktop", "0.9.4", "fp-a", 500)
	old.DisplayName = "工位机"
	unnamed := adminDevice(2, 7, "", "agentred", "0.9.5", "sha256:abcdef123456", 400)
	unnamed.DisplayName = ""
	other := adminDevice(3, 9, "build-01", "agentred", "0.9.5", "fp-c", 300)
	other.OwnerName, other.OwnerEmail = "Bob", "bob@example.com"

	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return([]device_repo.AdminVersionCount{
		{Kind: "desktop", Version: "0.9.4", Count: 1},
		{Kind: "agentred", Version: "0.9.5", Count: 2},
	}, nil)
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{
		Q: "ada", Kind: "desktop", Version: "0.9.5", Offset: 0, Limit: 50,
	}).Return([]*device_repo.AdminDevice{old, unnamed, other}, nil)
	r.devices.EXPECT().CountForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{
		Q: "ada", Kind: "desktop", Version: "0.9.5",
	}).Return(int64(42), nil)

	page, err := Admin().Devices(context.Background(), DeviceQuery{
		Q: "ada", Kind: "desktop", Version: "0.9.5",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(42), page.Total)
	assert.Equal(t, []DeviceVersionCount{
		{Kind: "desktop", Version: "0.9.4", Count: 1},
		{Kind: "agentred", Version: "0.9.5", Count: 2},
	}, page.Versions)
	assert.Equal(t, LatestRelease{Known: true, Version: "0.9.5"}, page.Latest)
	require.Len(t, page.Items, 3)

	assert.Equal(t, AdminDeviceItem{
		ID: 1, Name: "工位机", Kind: "desktop", Platform: "darwin/arm64", Version: "0.9.4",
		Owner:      DeviceOwner{ID: 7, Name: "Ada", Email: "ada@example.com"},
		Online:     true,
		LastSeenAt: 500, CreatedAt: 100,
	}, page.Items[0])
	// 备注名与自报名都空时回落到指纹缩写（先剥 sha256: 前缀）。
	assert.Equal(t, "abcdef12", page.Items[1].Name)
	assert.False(t, page.Items[1].Online)
	assert.Equal(t, "Bob", page.Items[2].Owner.Name)
	assert.Equal(t, "bob@example.com", page.Items[2].Owner.Email)
	assert.False(t, page.Items[2].Online)
	assert.Equal(t, 1, presence.calls, "一页里两个账号的机器一次问完")
}

// 在线态在 Redis 里，SQL 筛不了：带 status 筛选时把其余条件的行读进来（硬上限），
// 解析在线态后在内存里筛选与分页，total 是筛选后的台数。
func TestDevices_GivenStatusFilter_ThenFiltersAndPagesInMemory(t *testing.T) {
	r := accountFixture(t)
	setRelease(t, &fakeRelease{found: false})
	relay_svc.SetDefault(&fakePresence{online: map[int64]map[string]bool{
		7: {"fp-a": true, "fp-b": true},
	}})

	rows := []*device_repo.AdminDevice{
		adminDevice(1, 7, "a", "desktop", "0.9.5", "fp-a", 500),
		adminDevice(2, 7, "b", "desktop", "0.9.5", "fp-b", 400),
		adminDevice(3, 9, "c", "desktop", "0.9.5", "fp-c", 300),
	}
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, nil).Times(2)
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{
		Limit: adminDevicePresenceCap + 1,
	}).Return(rows, nil).Times(2)

	page, err := Admin().Devices(context.Background(), DeviceQuery{Status: "online", Page: 2, Size: 1})
	require.NoError(t, err)
	assert.Equal(t, int64(2), page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, int64(2), page.Items[0].ID)
	assert.False(t, page.Latest.Known)

	page, err = Admin().Devices(context.Background(), DeviceQuery{Status: "offline"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, int64(3), page.Items[0].ID)
}

// 带在线态筛选又没别的条件时，行数可能大到没法整批读进内存：超过硬上限就回 400 让
// 管理员先缩小范围，而不是悄悄只筛前几千行。
func TestDevices_GivenMoreRowsThanTheCap_ThenAsksToNarrow(t *testing.T) {
	r := accountFixture(t)
	setRelease(t, &fakeRelease{})
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, nil)
	rows := make([]*device_repo.AdminDevice, adminDevicePresenceCap+1)
	for i := range rows {
		rows[i] = adminDevice(int64(i+1), 7, "m", "desktop", "0.9.5", "fp", 1)
	}
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{
		Limit: adminDevicePresenceCap + 1,
	}).Return(rows, nil)

	_, err := Admin().Devices(context.Background(), DeviceQuery{Status: "online"})
	requireHTTPError(t, err, http.StatusBadRequest, code.AdminDeviceFilterTooWide)
}

// 发布服务未装配、没开版本检查或读缓存失败时，latest 是 known=false：不标旧版本，
// 页面照常出来（与在线态同一条 fail-open 习惯）。
func TestDevices_GivenReleaseUnknownOrBroken_ThenLatestNotKnown(t *testing.T) {
	r := accountFixture(t)
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, nil).Times(3)
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{Offset: 0, Limit: 50}).
		Return(nil, nil).Times(3)
	r.devices.EXPECT().CountForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{}).
		Return(int64(0), nil).Times(3)

	page, err := Admin().Devices(context.Background(), DeviceQuery{})
	require.NoError(t, err)
	assert.False(t, page.Latest.Known)
	assert.NotNil(t, page.Items, "没有结果时 items 是 []，不是 null")
	assert.NotNil(t, page.Versions)

	setRelease(t, &fakeRelease{found: false})
	page, err = Admin().Devices(context.Background(), DeviceQuery{})
	require.NoError(t, err)
	assert.False(t, page.Latest.Known)

	setRelease(t, &fakeRelease{err: errors.New("redis 抖动")})
	page, err = Admin().Devices(context.Background(), DeviceQuery{})
	require.NoError(t, err)
	assert.False(t, page.Latest.Known)
}

// 分页缺省 50、上限 100，页码至少 1：夹好之后才下推给仓储。
func TestDevices_ClampsPaging(t *testing.T) {
	r := accountFixture(t)
	setRelease(t, &fakeRelease{})
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, nil).Times(2)
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{Offset: 0, Limit: 100}).
		Return(nil, nil)
	r.devices.EXPECT().CountForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{}).Return(int64(0), nil)
	r.devices.EXPECT().ListForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{Offset: 50, Limit: 50}).
		Return(nil, nil)
	r.devices.EXPECT().CountForAdmin(gomock.Any(), device_repo.AdminDeviceQuery{}).Return(int64(0), nil)

	_, err := Admin().Devices(context.Background(), DeviceQuery{Page: 0, Size: 500})
	require.NoError(t, err)
	_, err = Admin().Devices(context.Background(), DeviceQuery{Page: 2, Size: 0})
	require.NoError(t, err)
}
