package admin_svc

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/portforward_link_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo/mock_portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// forwardFixture 装配后台端口转发清单要的那一份链接仓储，并给出一个开了转发域的
// 运行设置（空域另有用例覆盖）。
type forwardFixture struct {
	links *mock_portforward_link_repo.MockPortForwardLinkRepo
	audit *recordingAudit
}

func newForwardFixture(t *testing.T, domain string) *forwardFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &forwardFixture{
		links: mock_portforward_link_repo.NewMockPortForwardLinkRepo(ctrl),
		audit: &recordingAudit{},
	}
	portforward_link_repo.RegisterLink(f.links)
	t.Cleanup(func() { portforward_link_repo.RegisterLink(nil) })
	v := runtimesettings.Current()
	v.PortForwardDomain = domain
	useSettings(t, v)
	return f
}

// Given 一页链接；Then 每一行按契约映射：账号是三格身份事实，设备是生效的显示名
// （备注名 → 自报名 → 指纹缩写，与设备页同一回落），时间来自 createtime。
func TestPortForwards_MapsRowsAndBaseDomain(t *testing.T) {
	f := newForwardFixture(t, "Fw.agentre.docker.local.")
	f.links.EXPECT().ListAll(gomock.Any(), portforward_link_repo.AdminLinkQuery{Offset: 0, Limit: 50}).
		Return([]*portforward_link_repo.AdminLink{{
			ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12,
			Createtime: 1700000000000,
			OwnerName:  "Bob", OwnerEmail: "bob@example.com",
			DeviceName: "studio", DeviceDisplayName: "工位机", DeviceFingerprint: "sha256:abc",
		}, {
			ID: 6, Prefix: "mnopqrstuvwx", UserID: 7, DeviceID: 13,
			Createtime: 1700000001000,
			OwnerName:  "Ada", OwnerEmail: "ada@example.com",
			DeviceName: "build-01", DeviceFingerprint: "sha256:def456789",
		}}, int64(2), nil)

	page, err := Admin().PortForwards(context.Background(), PortForwardQuery{})
	require.NoError(t, err)
	assert.True(t, page.Enabled)
	assert.Equal(t, "fw.agentre.docker.local", page.BaseDomain)
	assert.Equal(t, int64(2), page.Total)
	require.Len(t, page.Items, 2)
	assert.Equal(t, AdminPortForwardItem{
		ID: 5, Prefix: "abcdefghijkl",
		Account:   PortForwardAccount{ID: 9, Name: "Bob", Email: "bob@example.com"},
		Device:    PortForwardDevice{ID: 12, Name: "工位机"},
		CreatedAt: 1700000000000,
	}, page.Items[0])
	// 没有备注名时回落到自报名；只有指纹时回落到指纹缩写（先剥 sha256: 前缀）。
	assert.Equal(t, "build-01", page.Items[1].Device.Name)
}

// 端口转发域名没设置：这一页答「未开启」，base_domain 是空串，条目照实交回（页面
// 据此显示「端口转发未开启」而不是编一页空表）。
func TestPortForwards_GivenNoDomain_ThenDisabled(t *testing.T) {
	f := newForwardFixture(t, "")
	f.links.EXPECT().ListAll(gomock.Any(), portforward_link_repo.AdminLinkQuery{Offset: 0, Limit: 50}).
		Return([]*portforward_link_repo.AdminLink{{
			ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12,
			OwnerName: "Bob", OwnerEmail: "bob@example.com", DeviceName: "studio",
		}}, int64(1), nil)

	page, err := Admin().PortForwards(context.Background(), PortForwardQuery{})
	require.NoError(t, err)
	assert.False(t, page.Enabled)
	assert.Empty(t, page.BaseDomain)
	assert.Equal(t, int64(1), page.Total)
}

// 分页窗口按同一套缺省与上限夹好：page 至少 1，size 缺省 50、上限 100。
func TestPortForwards_ClampsThePagingWindow(t *testing.T) {
	f := newForwardFixture(t, "fw.example.com")
	f.links.EXPECT().ListAll(gomock.Any(), portforward_link_repo.AdminLinkQuery{Offset: 200, Limit: 100}).
		Return(nil, int64(0), nil)

	page, err := Admin().PortForwards(context.Background(), PortForwardQuery{Page: 3, Size: 500})
	require.NoError(t, err)
	assert.Equal(t, int64(0), page.Total)
	assert.NotNil(t, page.Items, "空页是空切片而不是 nil")
}

// 关闭一条链接：审计与删除在同一个事务里，对象名是完整地址 <前缀>.<转发域>；事务
// 提交之后前缀就再也解析不出链接（每一次转发请求都走 FindByPrefix，没有缓存要失效）。
func TestClosePortForward_AuditsAndDeletesInTheSameTransaction(t *testing.T) {
	f := newForwardFixture(t, "fw.agentre.docker.local")
	ctx, txlog := hubtest.TxDatabase(t)
	f.links.EXPECT().FindByID(gomock.Any(), int64(5)).Return(&portforward_link_entity.PortForwardLink{
		ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12, MappingID: 3,
	}, nil)
	f.links.EXPECT().DeleteByID(gomock.Any(), int64(5)).Return(true, nil)

	require.NoError(t, New(f.audit, nil).ClosePortForward(ctx, adminActor(), 5))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须在删除所在的那个事务里写")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionCloseForward, entry.Action)
	assert.Equal(t, audit_svc.ObjectPortForward, entry.ObjectType)
	assert.Equal(t, "5", entry.ObjectID)
	assert.Equal(t, "abcdefghijkl.fw.agentre.docker.local", entry.ObjectName)
}

// 转发域没设置时对象名退回前缀本身：审计里不该出现 "abcdefghijkl." 这样的半截地址。
func TestClosePortForward_GivenNoDomain_ThenTheObjectNameIsThePrefix(t *testing.T) {
	f := newForwardFixture(t, "")
	ctx, _ := hubtest.TxDatabase(t)
	f.links.EXPECT().FindByID(gomock.Any(), int64(5)).Return(&portforward_link_entity.PortForwardLink{
		ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12,
	}, nil)
	f.links.EXPECT().DeleteByID(gomock.Any(), int64(5)).Return(true, nil)

	require.NoError(t, New(f.audit, nil).ClosePortForward(ctx, adminActor(), 5))

	require.Len(t, f.audit.entries, 1)
	assert.Equal(t, "abcdefghijkl", f.audit.entries[0].ObjectName)
}

// 不存在的链接是 404，不开事务、不写审计、不删。
func TestClosePortForward_GivenUnknownLink_Then404AndNoSideEffects(t *testing.T) {
	f := newForwardFixture(t, "fw.example.com")
	ctx, txlog := hubtest.TxDatabase(t)
	f.links.EXPECT().FindByID(gomock.Any(), int64(404)).Return(nil, nil)

	err := New(f.audit, nil).ClosePortForward(ctx, adminActor(), 404)

	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	assert.Empty(t, txlog.Events(), "被拒绝的操作不该开事务")
	assert.Empty(t, f.audit.entries)
}

// 并发的另一次关闭已经删掉了这一行：这一次的删除是 0 行，事务回滚，审计不留下——
// 不能为一次没有发生的删除记一条日志。
func TestClosePortForward_GivenAlreadyClosed_Then404AndTheAuditRollsBack(t *testing.T) {
	f := newForwardFixture(t, "fw.example.com")
	ctx, txlog := hubtest.TxDatabase(t)
	f.links.EXPECT().FindByID(gomock.Any(), int64(5)).Return(&portforward_link_entity.PortForwardLink{
		ID: 5, Prefix: "abcdefghijkl", UserID: 9, DeviceID: 12,
	}, nil)
	f.links.EXPECT().DeleteByID(gomock.Any(), int64(5)).Return(false, nil)

	err := New(f.audit, nil).ClosePortForward(ctx, adminActor(), 5)

	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
}

func TestForwardAddress_GivenSameLabelPattern(t *testing.T) {
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := prev
	v.PortForwardDomain = "*-fw.example.com"
	runtimesettings.Set(v)
	assert.Equal(t, "abcdefghijkl-fw.example.com", forwardAddress("abcdefghijkl"))
}
