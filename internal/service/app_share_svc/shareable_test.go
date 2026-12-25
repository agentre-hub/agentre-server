package app_share_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/crypto/bcrypt"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo/mock_app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	shareableUser   = int64(7)
	shareableDevice = int64(9)
	shareableID     = int64(55)
	shareablePrefix = "s-abcdefghijklmnopqrst"
)

var errLookup = errors.New("database is down")

// shareableFixture 里只有应用自己的那份事实会变：设备在用、分享记录与网页内容都在。
type shareableFixture struct {
	ctx     context.Context
	svc     *Shares
	shares  *mock_app_share_repo.MockAppShareRepo
	devices *mock_device_repo.MockDeviceRepo
	facts   *mock_device_facts_repo.MockDeviceFactsRepo
	objects *mock_sync_repo.MockSyncObjectRepo
	sql     sqlmock.Sqlmock
}

func newShareableFixture(t *testing.T) *shareableFixture {
	t.Helper()
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	f := &shareableFixture{
		ctx:     ctx,
		sql:     sqlMock,
		shares:  mock_app_share_repo.NewMockAppShareRepo(ctrl),
		devices: mock_device_repo.NewMockDeviceRepo(ctrl),
		facts:   mock_device_facts_repo.NewMockDeviceFactsRepo(ctrl),
		objects: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
	}
	device_repo.RegisterDevice(f.devices)
	device_facts_repo.RegisterDeviceFacts(f.facts)
	sync_repo.RegisterSyncObject(f.objects)
	t.Cleanup(func() {
		device_repo.RegisterDevice(nil)
		device_facts_repo.RegisterDeviceFacts(nil)
		sync_repo.RegisterSyncObject(nil)
	})
	f.svc = New(Config{PublicURL: "https://console.example.com"}, f.shares, redis.Default())
	f.svc.now = func() int64 { return 1_700_000_000_000 }
	f.svc.bcryptCost = bcrypt.MinCost
	f.devices.EXPECT().FindByFingerprint(gomock.Any(), shareableUser, "fp-1").Return(&device_entity.Device{
		ID: shareableDevice, UserID: shareableUser, Fingerprint: "fp-1", Status: consts.ACTIVE,
	}, nil).AnyTimes()
	return f
}

func shareRow(kind, status string) *app_share_entity.AppShare {
	row := &app_share_entity.AppShare{
		ID: shareableID, UserID: shareableUser, Kind: kind, Ref: "app-1",
		Prefix: shareablePrefix, Status: status, VisitorAware: true,
	}
	if kind == app_share_entity.KindProgram {
		row.DeviceFingerprint, row.MappingID = "fp-1", 3
	}
	return row
}

func factsRow(t *testing.T, apps ...syncwire.DeviceApp) *device_facts_entity.DeviceFacts {
	t.Helper()
	raw, err := json.Marshal(syncwire.DeviceFactsReport{Apps: apps})
	require.NoError(t, err)
	return &device_facts_entity.DeviceFacts{UserID: shareableUser, DeviceID: shareableDevice, Report: string(raw)}
}

func programApp(id, kind string, shareable bool) syncwire.DeviceApp {
	return syncwire.DeviceApp{ID: id, Name: "机密应用", Kind: kind, Shareable: shareable}
}

func webAppObject(payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		UserID: shareableUser, SyncID: "app-1", Kind: sync_entity.KindWebApp, Payload: payload,
	}
}

// appFact 是 server 手上关于一个应用的那份事实，以及它该得出的结论。
type appFact struct {
	kind    string
	setup   func(t *testing.T, f *shareableFixture)
	allowed bool
}

func appFacts() map[string]appFact {
	device := func(row func(t *testing.T) *device_facts_entity.DeviceFacts) func(*testing.T, *shareableFixture) {
		return func(t *testing.T, f *shareableFixture) {
			f.facts.EXPECT().FindByDevice(gomock.Any(), shareableDevice).Return(row(t), nil).AnyTimes()
		}
	}
	object := func(obj *sync_entity.SyncObject) func(*testing.T, *shareableFixture) {
		return func(_ *testing.T, f *shareableFixture) {
			f.objects.EXPECT().Find(gomock.Any(), shareableUser, "app-1").Return(obj, nil).AnyTimes()
		}
	}
	deleted := webAppObject(`{"name":"n","html":"<p>","shareable":true}`)
	deleted.DeletedAt = 1
	project := webAppObject(`{"name":"n"}`)
	project.Kind = sync_entity.KindProject
	return map[string]appFact{
		"程序:设备报可以分享": {app_share_entity.KindProgram, device(func(t *testing.T) *device_facts_entity.DeviceFacts {
			return factsRow(t, programApp("other", syncwire.AppKindProgram, false), programApp("app-1", syncwire.AppKindProgram, true))
		}), true},
		"程序:设备报不能分享": {app_share_entity.KindProgram, device(func(t *testing.T) *device_facts_entity.DeviceFacts {
			return factsRow(t, programApp("other", syncwire.AppKindProgram, true), programApp("app-1", syncwire.AppKindProgram, false))
		}), false},
		"程序:上报里没写": {app_share_entity.KindProgram, device(func(*testing.T) *device_facts_entity.DeviceFacts {
			return &device_facts_entity.DeviceFacts{Report: `{"apps":[{"id":"app-1","name":"n","kind":"program"}]}`}
		}), false},
		"程序:上报里没有这个应用": {app_share_entity.KindProgram, device(func(t *testing.T) *device_facts_entity.DeviceFacts {
			return factsRow(t, programApp("other", syncwire.AppKindProgram, true))
		}), false},
		"程序:同号的是网页应用": {app_share_entity.KindProgram, device(func(t *testing.T) *device_facts_entity.DeviceFacts {
			return factsRow(t, programApp("app-1", syncwire.AppKindWeb, true))
		}), false},
		"程序:设备从没上报": {app_share_entity.KindProgram, device(func(*testing.T) *device_facts_entity.DeviceFacts { return nil }), false},
		"程序:上报读不懂": {app_share_entity.KindProgram, device(func(*testing.T) *device_facts_entity.DeviceFacts {
			return &device_facts_entity.DeviceFacts{Report: `{not json`}
		}), false},
		"网页:没写":       {app_share_entity.KindWeb, object(webAppObject(`{"name":"n","html":"<p>"}`)), true},
		"网页:可以分享":     {app_share_entity.KindWeb, object(webAppObject(`{"name":"n","html":"<p>","shareable":true}`)), true},
		"网页:不能分享":     {app_share_entity.KindWeb, object(webAppObject(`{"name":"n","html":"<p>","shareable":false}`)), false},
		"网页:还没有同步记录":  {app_share_entity.KindWeb, object(nil), true},
		"网页:已经删除":     {app_share_entity.KindWeb, object(deleted), false},
		"网页:读不懂":      {app_share_entity.KindWeb, object(webAppObject(`{not json`)), false},
		"网页:这个号是别的东西": {app_share_entity.KindWeb, object(project), false},
	}
}

// 访客这一侧：不能分享的应用与不存在的链接得到同一个结果，值变回来之后同一条记录照常可用。
func TestResolvePublic_FollowsWhetherTheAppAllowsSharing(t *testing.T) {
	for name, fact := range appFacts() {
		t.Run(name, func(t *testing.T) {
			f := newShareableFixture(t)
			fact.setup(t, f)
			f.shares.EXPECT().FindByPrefix(gomock.Any(), shareablePrefix).
				Return(shareRow(fact.kind, app_share_entity.StatusOn), nil).AnyTimes()
			f.shares.EXPECT().FindContent(gomock.Any(), shareableID).
				Return(&app_share_entity.AppShareContent{HTML: "<p>"}, nil).AnyTimes()

			got, err := f.svc.ResolvePublic(f.ctx, shareablePrefix)
			if fact.allowed {
				require.NoError(t, err)
				require.NotNil(t, got)
				assert.NoError(t, f.svc.CheckAvailable(f.ctx, shareablePrefix))
				return
			}
			assert.Nil(t, got)
			assert.Equal(t, ErrPublicUnavailable, err)
			assert.Equal(t, ErrPublicUnavailable, f.svc.CheckAvailable(f.ctx, shareablePrefix))
		})
	}
}

// 网页应用先分享、同步记录后到：记录一到且写着不能分享，下一次请求就拒绝；改回来就恢复。
// 期间分享记录与内容都没有被写过（mock 没有放行任何写操作）。
func TestResolvePublic_GivenTheWebAppSyncsAfterItWasShared_ThenItsOwnValueTakesOver(t *testing.T) {
	f := newShareableFixture(t)
	f.shares.EXPECT().FindByPrefix(gomock.Any(), shareablePrefix).
		Return(shareRow(app_share_entity.KindWeb, app_share_entity.StatusOn), nil).AnyTimes()
	f.shares.EXPECT().FindContent(gomock.Any(), shareableID).
		Return(&app_share_entity.AppShareContent{HTML: "<p>"}, nil).AnyTimes()
	var current *sync_entity.SyncObject
	f.objects.EXPECT().Find(gomock.Any(), shareableUser, "app-1").DoAndReturn(
		func(context.Context, int64, string) (*sync_entity.SyncObject, error) { return current, nil }).AnyTimes()

	_, err := f.svc.ResolvePublic(f.ctx, shareablePrefix)
	require.NoError(t, err)

	current = webAppObject(`{"name":"n","html":"<p>","shareable":false}`)
	_, err = f.svc.ResolvePublic(f.ctx, shareablePrefix)
	require.ErrorIs(t, err, ErrPublicUnavailable)
	require.ErrorIs(t, f.svc.CheckAvailable(f.ctx, shareablePrefix), ErrPublicUnavailable, "复查也要当场得出不可用")

	current = webAppObject(`{"name":"n","html":"<p>","shareable":true}`)
	_, err = f.svc.ResolvePublic(f.ctx, shareablePrefix)
	assert.NoError(t, err)
}

// 管理这一侧：不能分享时新建、重新开启、换前缀、更新内容都拒绝，并且一次写库都没有。
func TestManage_GivenAnAppThatDisallowsSharing_ThenEveryWayToShareItIsRefused(t *testing.T) {
	on, off, html := app_share_entity.StatusOn, app_share_entity.StatusOff, "<h1>v2</h1>"
	for name, fact := range appFacts() {
		if fact.allowed {
			continue
		}
		open := func(existing *app_share_entity.AppShare) func(*shareableFixture) error {
			return func(f *shareableFixture) error {
				in := OpenInput{Kind: fact.kind, Ref: "app-1", VisitorAware: true, HTML: "<h1>"}
				fp := ""
				if fact.kind == app_share_entity.KindProgram {
					in.DeviceFingerprint, in.MappingID, in.HTML, fp = "fp-1", 3, "", "fp-1"
				}
				f.shares.EXPECT().FindByTarget(gomock.Any(), shareableUser, fact.kind, "app-1", fp).Return(existing, nil).AnyTimes()
				_, err := f.svc.Open(f.ctx, shareableUser, in)
				return err
			}
		}
		update := func(status string, in UpdateInput) func(*shareableFixture) error {
			return func(f *shareableFixture) error {
				f.shares.EXPECT().FindByID(gomock.Any(), shareableID).Return(shareRow(fact.kind, status), nil)
				f.shares.EXPECT().FindContent(gomock.Any(), shareableID).
					Return(&app_share_entity.AppShareContent{HTML: "<p>"}, nil).AnyTimes()
				_, err := f.svc.Update(f.ctx, shareableUser, shareableID, in)
				return err
			}
		}
		ways := map[string]func(*shareableFixture) error{
			"新建":     open(nil),
			"重新开启":   open(shareRow(fact.kind, off)),
			"切回开启":   update(off, UpdateInput{Status: &on}),
			"换前缀":    update(on, UpdateInput{RotatePrefix: true}),
			"关着时换前缀": update(off, UpdateInput{RotatePrefix: true}),
		}
		if fact.kind == app_share_entity.KindWeb {
			ways["改内容"] = update(on, UpdateInput{HTML: &html})
			ways["更新内容"] = func(f *shareableFixture) error {
				f.shares.EXPECT().FindByID(gomock.Any(), shareableID).Return(shareRow(fact.kind, on), nil)
				_, err := f.svc.UpdateContent(f.ctx, shareableUser, shareableID, html)
				return err
			}
		}
		for way, try := range ways {
			t.Run(name+"/"+way, func(t *testing.T) {
				f := newShareableFixture(t)
				fact.setup(t, f)
				err := try(f)
				requireCode(t, err, http.StatusBadRequest, code.AppShareNotAllowed)
				assert.NoError(t, f.sql.ExpectationsWereMet())
			})
		}
	}
	assert.Equal(t, "这个应用不允许分享", i18n.NewError(context.Background(), code.AppShareNotAllowed).Error())
}

// 不能分享之后，关掉与删掉分享照常可以。
func TestManage_GivenAnAppThatDisallowsSharing_ThenItsShareCanStillBeClosedAndDeleted(t *testing.T) {
	off := app_share_entity.StatusOff
	for _, name := range []string{"程序:设备报不能分享", "网页:不能分享"} {
		fact := appFacts()[name]
		t.Run(name, func(t *testing.T) {
			f := newShareableFixture(t)
			fact.setup(t, f)
			f.shares.EXPECT().FindByID(gomock.Any(), shareableID).
				Return(shareRow(fact.kind, app_share_entity.StatusOn), nil).Times(2)
			f.shares.EXPECT().DeleteContent(gomock.Any(), shareableID).Return(nil).AnyTimes()
			f.sql.ExpectBegin()
			f.shares.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, row *app_share_entity.AppShare) error {
					assert.Equal(t, off, row.Status)
					return nil
				})
			f.sql.ExpectCommit()
			_, err := f.svc.Update(f.ctx, shareableUser, shareableID, UpdateInput{Status: &off})
			require.NoError(t, err)

			f.sql.ExpectBegin()
			f.shares.EXPECT().Delete(gomock.Any(), shareableID).Return(nil)
			f.sql.ExpectCommit()
			require.NoError(t, f.svc.Delete(f.ctx, shareableUser, shareableID))
			assert.NoError(t, f.sql.ExpectationsWereMet())
		})
	}
}

// 查不到结论的时候：新请求照样拒绝；复查要能分清「确实不可用」与「这一次没查成」。
func TestCheckAvailable_TellsAFailedLookupFromAnUnavailableShare(t *testing.T) {
	program := shareRow(app_share_entity.KindProgram, app_share_entity.StatusOn)
	web := shareRow(app_share_entity.KindWeb, app_share_entity.StatusOn)
	found := func(f *shareableFixture, row *app_share_entity.AppShare) {
		f.shares.EXPECT().FindByPrefix(gomock.Any(), shareablePrefix).Return(row, nil).AnyTimes()
	}
	for name, tc := range map[string]struct {
		setup func(t *testing.T, f *shareableFixture)
		gate  user_svc.AccountGate
	}{
		"分享记录": {setup: func(_ *testing.T, f *shareableFixture) {
			f.shares.EXPECT().FindByPrefix(gomock.Any(), shareablePrefix).Return(nil, errLookup).AnyTimes()
		}},
		"账号状态": {
			setup: func(_ *testing.T, f *shareableFixture) { found(f, program) },
			gate:  stubGate{err: i18n.NewUnauthorizedError(context.Background(), code.Unauthorized)},
		},
		"设备情况": {setup: func(_ *testing.T, f *shareableFixture) {
			found(f, program)
			f.facts.EXPECT().FindByDevice(gomock.Any(), shareableDevice).Return(nil, errLookup).AnyTimes()
		}},
		"同步记录": {setup: func(_ *testing.T, f *shareableFixture) {
			found(f, web)
			f.objects.EXPECT().Find(gomock.Any(), shareableUser, "app-1").Return(nil, errLookup).AnyTimes()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newShareableFixture(t)
			tc.setup(t, f)
			previous := user_svc.Gate()
			user_svc.SetGate(tc.gate)
			t.Cleanup(func() { user_svc.SetGate(previous) })

			_, err := f.svc.ResolvePublic(f.ctx, shareablePrefix)
			require.Equal(t, ErrPublicUnavailable, err)
			err = f.svc.CheckAvailable(f.ctx, shareablePrefix)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrPublicUnavailable)
		})
	}

	t.Run("账号被停用", func(t *testing.T) {
		f := newShareableFixture(t)
		found(f, program)
		previous := user_svc.Gate()
		user_svc.SetGate(stubGate{err: i18n.NewUnauthorizedError(context.Background(), code.UserBanned)})
		t.Cleanup(func() { user_svc.SetGate(previous) })
		assert.ErrorIs(t, f.svc.CheckAvailable(f.ctx, shareablePrefix), ErrPublicUnavailable)
	})
}
