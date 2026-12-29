package app_share_svc

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/crypto/bcrypt"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/hashutil"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo/mock_app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func setForwardDomain(t *testing.T, domain string) {
	t.Helper()
	prev := runtimesettings.Current()
	next := prev
	next.PortForwardDomain = domain
	runtimesettings.Set(next)
	t.Cleanup(func() { runtimesettings.Set(prev) })
}

func requireCode(t *testing.T, err error, wantStatus, wantCode int) {
	t.Helper()
	require.Error(t, err)
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, wantStatus, he.Status)
	assert.Equal(t, wantCode, he.Code)
}

func newTestService(t *testing.T) (context.Context, *Shares, *mock_app_share_repo.MockAppShareRepo, *mock_device_repo.MockDeviceRepo) {
	t.Helper()
	ctx, _, sqlMock := hubtest.Database(t)
	_ = sqlMock
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	app_share_repo.RegisterShare(mShare)
	t.Cleanup(func() { app_share_repo.RegisterShare(nil) })

	mDev := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(mDev)
	t.Cleanup(func() { device_repo.RegisterDevice(nil) })

	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	svc.now = func() int64 { return 1_700_000_000_000 }
	svc.bcryptCost = bcrypt.MinCost
	return ctx, svc, mShare, mDev
}

func TestOpen_MissingPortForwardDomainReturnsCodedError(t *testing.T) {
	setForwardDomain(t, "")
	ctx, svc, _, _ := newTestService(t)

	_, err := svc.Open(ctx, 7, OpenInput{
		Kind: app_share_entity.KindWeb,
		Ref:  "web-sync-1",
		HTML: "<h1>hi</h1>",
	})
	requireCode(t, err, http.StatusServiceUnavailable, code.AppShareDomainNotConfigured)
}

func TestGetByRef_MissingPortForwardDomainReturnsCodedError(t *testing.T) {
	setForwardDomain(t, "")
	ctx, svc, _, _ := newTestService(t)

	_, err := svc.GetByRef(ctx, 7, app_share_entity.KindWeb, "web-sync-1", "")
	requireCode(t, err, http.StatusServiceUnavailable, code.AppShareDomainNotConfigured)
}

func TestDeleteByTarget_DeletesEvenWhenPortForwardDomainUnconfigured(t *testing.T) {
	setForwardDomain(t, "")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())

	row := &app_share_entity.AppShare{ID: 42, UserID: 7, Kind: app_share_entity.KindWeb, Ref: "web-1"}
	mShare.EXPECT().FindByTarget(gomock.Any(), int64(7), app_share_entity.KindWeb, "web-1", "").Return(row, nil)
	mShare.EXPECT().FindByID(gomock.Any(), int64(42)).Return(row, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().DeleteContent(gomock.Any(), int64(42)).Return(nil)
	mShare.EXPECT().Delete(gomock.Any(), int64(42)).Return(nil)
	sqlMock.ExpectCommit()

	require.NoError(t, svc.DeleteByTarget(ctx, 7, app_share_entity.KindWeb, "web-1", ""))
	require.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestOpen_ProgramRequiresAgentAckWhenNotVisitorAwareAndUsesAgents(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	f := newShareableFixture(t)
	ctx, svc := f.ctx, f.svc
	f.facts.EXPECT().FindByDevice(gomock.Any(), shareableDevice).
		Return(factsRow(t, programApp("app-1", syncwire.AppKindProgram, true)), nil)

	_, err := svc.Open(ctx, 7, OpenInput{
		Kind:              app_share_entity.KindProgram,
		Ref:               "app-1",
		DeviceFingerprint: "fp-1",
		MappingID:         9,
		VisitorAware:      false,
		UsesAgents:        true,
		AgentAck:          false,
	})
	requireCode(t, err, http.StatusBadRequest, code.AppShareAgentAckRequired)
}

func TestOpen_PasswordLengthValidation(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	svc.now = func() int64 { return 1_700_000_000_000 }
	svc.bcryptCost = bcrypt.MinCost

	// 少于 6 个字符（按 rune 计，5 个中文字符 = 15 字节仍算太短）
	_, err := svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-pw",
		Password: "中文密码五",
		HTML:     "<h1>hi</h1>",
	})
	requireCode(t, err, http.StatusBadRequest, code.AppSharePasswordTooShort)

	// 超过 72 字节（ASCII 73 字节）必须返回编码错误而非 bcrypt 原始 500
	_, err = svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-pw",
		Password: strings.Repeat("a", 73),
		HTML:     "<h1>hi</h1>",
	})
	requireCode(t, err, http.StatusBadRequest, code.AppSharePasswordTooLong)

	// 超过 72 字节（多字节 UTF-8：25 个中文字符 = 75 字节）同样返回 AppSharePasswordTooLong
	_, err = svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-pw",
		Password: strings.Repeat("密", 25),
		HTML:     "<h1>hi</h1>",
	})
	requireCode(t, err, http.StatusBadRequest, code.AppSharePasswordTooLong)

	// 恰好 6 个中文字符（18 字节）与 24 个中文字符（72 字节）都合法
	mShare.EXPECT().FindByTarget(gomock.Any(), int64(7), "web", "web-pw-6", "").Return(nil, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).Return(nil)
	sqlMock.ExpectCommit()
	_, err = svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-pw-6",
		Password: "中文密码六位",
		HTML:     "<h1>hi</h1>",
	})
	require.NoError(t, err)

	mShare.EXPECT().FindByTarget(gomock.Any(), int64(7), "web", "web-pw-72", "").Return(nil, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).Return(nil)
	sqlMock.ExpectCommit()
	_, err = svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-pw-72",
		Password: strings.Repeat("密", 24),
		HTML:     "<h1>hi</h1>",
	})
	require.NoError(t, err)
	assert.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestOpen_WebContentSizeLimitAndCreate(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	svc.now = func() int64 { return 1_700_000_000_000 }
	svc.bcryptCost = bcrypt.MinCost

	// 超过 1 MiB 被拒
	_, err := svc.Open(ctx, 7, OpenInput{
		Kind: app_share_entity.KindWeb,
		Ref:  "web-1",
		HTML: strings.Repeat("a", app_share_entity.MaxContentBytes+1),
	})
	requireCode(t, err, http.StatusRequestEntityTooLarge, code.AppShareContentTooLarge)

	// 正常创建
	mShare.EXPECT().FindByTarget(gomock.Any(), int64(7), "web", "web-1", "").Return(nil, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.True(t, app_share_entity.IsValidPrefix(s.Prefix))
		assert.Equal(t, app_share_entity.StatusOn, s.Status)
		assert.NotEmpty(t, s.PasswordHash)
		assert.Equal(t, int64(1), s.PasswordVersion)
		assert.Equal(t, int64(1_700_000_000_000)+(7*24*time.Hour).Milliseconds(), s.ExpiresAt)
		s.ID = 101
		return nil
	})
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c *app_share_entity.AppShareContent) error {
		assert.Equal(t, int64(101), c.ShareID)
		assert.Equal(t, int64(7), c.UserID)
		assert.Equal(t, "<h1>hello</h1>", c.HTML)
		return nil
	})
	sqlMock.ExpectCommit()

	view, err := svc.Open(ctx, 7, OpenInput{
		Kind:     app_share_entity.KindWeb,
		Ref:      "web-1",
		Title:    "Demo",
		Password: "secret!",
		Expiry:   app_share_entity.Expiry7d,
		HTML:     "<h1>hello</h1>",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(101), view.ID)
	assert.True(t, app_share_entity.IsValidPrefix(view.Prefix))
	assert.Equal(t, "https://"+view.Prefix+".apps.example.com/", view.URL)
	assert.True(t, view.HasPassword)
	assert.Equal(t, hashutil.SHA256Hex("<h1>hello</h1>"), view.ContentSHA256)
	assert.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestUpdate_CloseDeletesWebContent_ReopenReusesPrefix_RotateChangesPrefix_PasswordBumpsVersion(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	svc.now = func() int64 { return 1_700_000_000_000 }
	svc.bcryptCost = bcrypt.MinCost

	origPrefix := "s-abcdefghijklmnopqrst"
	existing := &app_share_entity.AppShare{
		ID:              55,
		UserID:          7,
		Kind:            app_share_entity.KindWeb,
		Ref:             "web-1",
		Prefix:          origPrefix,
		Status:          app_share_entity.StatusOn,
		PasswordHash:    "oldhash",
		PasswordVersion: 1,
	}

	// 关闭：状态改 off 且删掉 server 上的网页内容，同时清空摘要
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(existing, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.Equal(t, app_share_entity.StatusOff, s.Status)
		assert.Equal(t, origPrefix, s.Prefix)
		assert.Empty(t, s.ContentSHA256)
		return nil
	})
	mShare.EXPECT().DeleteContent(gomock.Any(), int64(55)).Return(nil)
	sqlMock.ExpectCommit()

	off := app_share_entity.StatusOff
	v, err := svc.Update(ctx, 7, 55, UpdateInput{Status: &off})
	require.NoError(t, err)
	assert.Equal(t, app_share_entity.StatusOff, v.Status)
	assert.Equal(t, origPrefix, v.Prefix)
	assert.Empty(t, v.ContentSHA256)

	// 重新打开：沿用原地址，同时改密码递增 password_version 并支持换地址
	closed := *existing
	closed.Status = app_share_entity.StatusOff
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(&closed, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.Equal(t, app_share_entity.StatusOn, s.Status)
		assert.Equal(t, origPrefix, s.Prefix)
		assert.Equal(t, int64(2), s.PasswordVersion)
		assert.Empty(t, s.PasswordHash)
		assert.Equal(t, hashutil.SHA256Hex("<h1>v2</h1>"), s.ContentSHA256)
		return nil
	})
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).Return(nil)
	sqlMock.ExpectCommit()

	on := app_share_entity.StatusOn
	clearPW := ""
	html := "<h1>v2</h1>"
	v, err = svc.Update(ctx, 7, 55, UpdateInput{Status: &on, Password: &clearPW, HTML: &html})
	require.NoError(t, err)
	assert.Equal(t, origPrefix, v.Prefix)
	assert.False(t, v.HasPassword)
	assert.Equal(t, hashutil.SHA256Hex("<h1>v2</h1>"), v.ContentSHA256)

	// 换地址：生成新前缀
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(&closed, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.True(t, app_share_entity.IsValidPrefix(s.Prefix))
		assert.NotEqual(t, origPrefix, s.Prefix)
		return nil
	})
	sqlMock.ExpectCommit()

	v, err = svc.Update(ctx, 7, 55, UpdateInput{RotatePrefix: true})
	require.NoError(t, err)
	assert.NotEqual(t, origPrefix, v.Prefix)
	assert.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestUpdateContentAndDelete(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	svc.now = func() int64 { return 1_700_000_000_500 }

	row := &app_share_entity.AppShare{
		ID:     55,
		UserID: 7,
		Kind:   app_share_entity.KindWeb,
		Ref:    "web-1",
		Prefix: "s-abcdefghijklmnopqrst",
		Status: app_share_entity.StatusOn,
	}

	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(row, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).Return(nil)
	mShare.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.Equal(t, hashutil.SHA256Hex("<h1>updated</h1>"), s.ContentSHA256)
		return nil
	})
	sqlMock.ExpectCommit()

	v, err := svc.UpdateContent(ctx, 7, 55, "<h1>updated</h1>")
	require.NoError(t, err)
	assert.Equal(t, row.Prefix, v.Prefix)
	assert.Equal(t, hashutil.SHA256Hex("<h1>updated</h1>"), v.ContentSHA256)

	// 列表与按引用查询直接返回持久化列，绝不读取 app_share_contents，且程序应用为空串。
	mShare.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*app_share_entity.AppShare{
		{ID: 55, UserID: 7, Kind: app_share_entity.KindWeb, Ref: "web-1", Prefix: row.Prefix, Status: app_share_entity.StatusOn, ContentSHA256: hashutil.SHA256Hex("<h1>updated</h1>")},
		{ID: 56, UserID: 7, Kind: app_share_entity.KindProgram, Ref: "app-1", DeviceFingerprint: "fp-1", Prefix: "s-bcdefghijklmnopqrstu", Status: app_share_entity.StatusOn, ContentSHA256: "should-be-empty"},
	}, nil)
	views, err := svc.List(ctx, 7)
	require.NoError(t, err)
	require.Len(t, views, 2)
	assert.Equal(t, hashutil.SHA256Hex("<h1>updated</h1>"), views[0].ContentSHA256)
	assert.Empty(t, views[1].ContentSHA256)

	// 别人的分享不能删
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(row, nil)
	requireCode(t, svc.Delete(ctx, 8, 55), http.StatusNotFound, code.AppShareNotFound)

	// 本人删除同时清掉内容和分享行
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(row, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().DeleteContent(gomock.Any(), int64(55)).Return(nil)
	mShare.EXPECT().Delete(gomock.Any(), int64(55)).Return(nil)
	sqlMock.ExpectCommit()
	require.NoError(t, svc.Delete(ctx, 7, 55))
	assert.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestUpdateContent_RejectsClosedShare(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, svc, mShare, _ := newTestService(t)

	closed := &app_share_entity.AppShare{
		ID:     55,
		UserID: 7,
		Kind:   app_share_entity.KindWeb,
		Ref:    "web-1",
		Prefix: "s-abcdefghijklmnopqrst",
		Status: app_share_entity.StatusOff,
	}
	mShare.EXPECT().FindByID(gomock.Any(), int64(55)).Return(closed, nil)

	_, err := svc.UpdateContent(ctx, 7, 55, "<h1>stale</h1>")
	requireCode(t, err, http.StatusBadRequest, code.InvalidParameter)
}

func TestOpen_ReopenExpiredShareWithEmptyExpiryClearsExpiredTimestamp(t *testing.T) {
	setForwardDomain(t, "apps.example.com")
	ctx, _, sqlMock := hubtest.Database(t)
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
	svc := New(Config{PublicURL: "https://console.example.com"}, mShare, redis.Default())
	now := int64(1_700_000_000_000)
	svc.now = func() int64 { return now }

	expired := &app_share_entity.AppShare{
		ID:        66,
		UserID:    7,
		Kind:      app_share_entity.KindWeb,
		Ref:       "web-exp",
		Prefix:    "s-abcdefghijklmnopqrst",
		Status:    app_share_entity.StatusOn,
		ExpiresAt: now - 10_000,
	}
	mShare.EXPECT().FindByTarget(gomock.Any(), int64(7), app_share_entity.KindWeb, "web-exp", "").Return(expired, nil)
	sqlMock.ExpectBegin()
	mShare.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, s *app_share_entity.AppShare) error {
		assert.Equal(t, app_share_entity.StatusOn, s.Status)
		assert.Equal(t, int64(0), s.ExpiresAt, "重新打开已过期分享且未指定有效期时必须清除过期时间")
		return nil
	})
	mShare.EXPECT().UpsertContent(gomock.Any(), gomock.Any()).Return(nil)
	sqlMock.ExpectCommit()

	v, err := svc.Open(ctx, 7, OpenInput{
		Kind: app_share_entity.KindWeb,
		Ref:  "web-exp",
		HTML: "<h1>back</h1>",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(0), v.ExpiresAt)
	assert.NoError(t, sqlMock.ExpectationsWereMet())
}

func TestShareURL_GivenSameLabelPattern(t *testing.T) {
	setForwardDomain(t, "*-fw.example.com")
	svc := New(Config{PublicURL: "https://app.example.com"}, nil, nil)
	assert.Equal(t, "https://s-abc-fw.example.com/", svc.ShareURL("s-abc"))
}
