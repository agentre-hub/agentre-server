package admin_svc

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// deviceRevokerStub 只记下后台撤销落到哪台设备上，以及它不在审计所在的事务里：
// 审计先提交，撤销是提交之后的动作。
type deviceRevokerStub struct {
	device_svc.DeviceSvc
	revoked []int64
	inTx    []bool
	err     error
}

func (d *deviceRevokerStub) Revoke(ctx context.Context, deviceID int64) error {
	d.revoked = append(d.revoked, deviceID)
	d.inTx = append(d.inTx, hubtest.InTransaction(ctx))
	return d.err
}

func setDeviceDefault(t *testing.T, d device_svc.DeviceSvc) {
	t.Helper()
	prev := device_svc.Default()
	device_svc.SetDefault(d)
	t.Cleanup(func() { device_svc.SetDefault(prev) })
}

// sessionAdminStub 只回答后台「结束单条网页登录」需要的两格：按句柄找回、按 sid 结束。
type sessionAdminStub struct {
	auth_svc.AuthSvc
	info    session.Info
	found   bool
	findErr error
	ended   []string
	inTx    []bool
	endErr  error
}

func (s *sessionAdminStub) FindSessionByHandle(context.Context, int64, string) (session.Info, bool, error) {
	return s.info, s.found, s.findErr
}

func (s *sessionAdminStub) EndSession(ctx context.Context, sid string) error {
	s.ended = append(s.ended, sid)
	s.inTx = append(s.inTx, hubtest.InTransaction(ctx))
	return s.endErr
}

func setAuthDefault(t *testing.T, a auth_svc.AuthSvc) {
	t.Helper()
	prev := auth_svc.Default()
	auth_svc.SetDefault(a)
	t.Cleanup(func() { auth_svc.SetDefault(prev) })
}

// 撤销一台设备：先在一个事务里写审计，提交之后才真正撤销——审计写不进去就不撤。
// 审计对象是设备，名称是生效的显示名加上当时的账号邮箱。
func TestRevokeDevice_AuditsThenRevokesTheDevice(t *testing.T) {
	r := accountFixture(t)
	devices := &deviceRevokerStub{}
	setDeviceDefault(t, devices)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.devices.EXPECT().Find(gomock.Any(), int64(51)).Return(&device_entity.Device{
		ID: 51, UserID: 9, Name: "MacBook", Fingerprint: "fp-1",
	}, nil)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)

	require.NoError(t, New(audit, nil).RevokeDevice(ctx, adminActor(), 51))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, audit.entries, 1)
	assert.True(t, audit.inTx[0], "审计必须在事务里写")
	entry := audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionRevokeDevice, entry.Action)
	assert.Equal(t, audit_svc.ObjectDevice, entry.ObjectType)
	assert.Equal(t, "51", entry.ObjectID)
	assert.Equal(t, "MacBook · bob@example.com", entry.ObjectName)
	assert.Equal(t, []int64{51}, devices.revoked)
	assert.False(t, devices.inTx[0], "撤销在审计提交之后，不在那个事务里")
}

// 不存在的设备是 404，不开事务、不写审计、不撤销。
func TestRevokeDevice_GivenUnknownDevice_Then404AndNoSideEffects(t *testing.T) {
	r := accountFixture(t)
	devices := &deviceRevokerStub{}
	setDeviceDefault(t, devices)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.devices.EXPECT().Find(gomock.Any(), int64(404)).Return(nil, nil)

	err := New(audit, nil).RevokeDevice(ctx, adminActor(), 404)

	requireHTTPError(t, err, http.StatusNotFound, code.DeviceNotFound)
	assert.Empty(t, txlog.Events(), "被拒绝的操作不该开事务")
	assert.Empty(t, audit.entries)
	assert.Empty(t, devices.revoked)
}

// 审计失败时整笔回滚，设备不撤销——「记不下就不执行」。
func TestRevokeDevice_GivenTheAuditFails_ThenTheDeviceIsNotRevoked(t *testing.T) {
	r := accountFixture(t)
	devices := &deviceRevokerStub{}
	setDeviceDefault(t, devices)
	audit := &recordingAudit{err: assert.AnError}
	ctx, txlog := hubtest.TxDatabase(t)
	r.devices.EXPECT().Find(gomock.Any(), int64(51)).Return(&device_entity.Device{
		ID: 51, UserID: 9, Name: "MacBook",
	}, nil)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)

	err := New(audit, nil).RevokeDevice(ctx, adminActor(), 51)

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, audit.entries, 1, "审计是尝试过的，只是失败了")
	assert.Empty(t, devices.revoked)
}

// 结束一条网页登录：先按句柄找回 sid，审计提交之后才删掉那一条。审计对象是会话，
// 名称是 User-Agent 截到 120 个字符加上当时的账号邮箱。
func TestEndSession_AuditsThenEndsTheSession(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{
		found: true,
		info:  session.Info{SID: "sid-other", UserAgent: strings.Repeat("字", 130)},
	}
	setAuthDefault(t, auth)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)
	handle := session.Handle("sid-other")

	require.NoError(t, New(audit, nil).EndSession(ctx, adminActor(), "sid-current", 9, handle))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, audit.entries, 1)
	assert.True(t, audit.inTx[0], "审计必须在事务里写")
	entry := audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionEndSession, entry.Action)
	assert.Equal(t, audit_svc.ObjectSession, entry.ObjectType)
	assert.Equal(t, handle, entry.ObjectID)
	assert.Equal(t, strings.Repeat("字", 120)+" · bob@example.com", entry.ObjectName)
	assert.Equal(t, []string{"sid-other"}, auth.ended)
	assert.False(t, auth.inTx[0], "结束会话在审计提交之后，不在那个事务里")
}

// 不存在的账号是 404，不写审计、不结束任何会话。
func TestEndSession_GivenUnknownAccount_Then404AndNoSideEffects(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{}
	setAuthDefault(t, auth)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)

	err := New(audit, nil).EndSession(ctx, adminActor(), "sid-current", 404, "0123456789abcdef")

	requireHTTPError(t, err, http.StatusNotFound, code.UserNotFound)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, audit.entries)
	assert.Empty(t, auth.ended)
}

// 账号在、句柄对不上是 404：不能把「这一条已经过期」当成成功。
func TestEndSession_GivenNoSessionWithThatHandle_Then404AndNoSideEffects(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{}
	setAuthDefault(t, auth)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)

	err := New(audit, nil).EndSession(ctx, adminActor(), "sid-current", 9, "0123456789abcdef")

	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, audit.entries)
	assert.Empty(t, auth.ended)
}

// 管理员不能结束自己正在用的这一条：那等于当场把自己登出后台。拒绝时不开事务、
// 不写审计、不删会话。
func TestEndSession_GivenTheAdminsOwnCurrentSession_ThenRefused(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{found: true, info: session.Info{SID: "sid-current"}}
	setAuthDefault(t, auth)
	audit := &recordingAudit{}
	ctx, txlog := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).Return(&user_entity.User{
		ID: 7, Email: "ada@example.com", Status: consts.ACTIVE,
	}, nil)

	err := New(audit, nil).EndSession(ctx, adminActor(), "sid-current", 7, session.Handle("sid-current"))

	requireHTTPError(t, err, http.StatusBadRequest, code.AdminCurrentSession)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, audit.entries)
	assert.Empty(t, auth.ended)
}

// 自己的别的登录照常可以结束：只有「正在用的这一条」被拒绝。
func TestEndSession_GivenTheAdminsOtherSession_ThenAllowed(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{found: true, info: session.Info{SID: "sid-other"}}
	setAuthDefault(t, auth)
	audit := &recordingAudit{}
	ctx, _ := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).Return(&user_entity.User{
		ID: 7, Email: "ada@example.com", Status: consts.ACTIVE,
	}, nil)

	require.NoError(t, New(audit, nil).EndSession(
		ctx, adminActor(), "sid-current", 7, session.Handle("sid-other")))

	require.Len(t, audit.entries, 1)
	assert.Equal(t, []string{"sid-other"}, auth.ended)
}

// 审计失败时整笔回滚，会话不结束——「记不下就不执行」。
func TestEndSession_GivenTheAuditFails_ThenTheSessionIsNotEnded(t *testing.T) {
	r := accountFixture(t)
	auth := &sessionAdminStub{found: true, info: session.Info{SID: "sid-other"}}
	setAuthDefault(t, auth)
	audit := &recordingAudit{err: assert.AnError}
	ctx, txlog := hubtest.TxDatabase(t)
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)

	err := New(audit, nil).EndSession(ctx, adminActor(), "sid-current", 9, session.Handle("sid-other"))

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, audit.entries, 1, "审计是尝试过的，只是失败了")
	assert.Empty(t, auth.ended)
}
