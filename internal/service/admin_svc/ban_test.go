package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type recordingAudit struct {
	audit_svc.AuditSvc
	entries []audit_svc.Entry
	inTx    []bool
	err     error
}

func (a *recordingAudit) Record(ctx context.Context, e audit_svc.Entry) error {
	a.entries = append(a.entries, e)
	a.inTx = append(a.inTx, hubtest.InTransaction(ctx))
	return a.err
}

// banGate 是闸门的替身：除了只读判定，还记下每一次主动撤销。
type banGate struct {
	invalidated []int64
	err         error
}

func (g *banGate) Check(context.Context, int64) error { return nil }

func (g *banGate) Invalidate(_ context.Context, userID int64) error {
	g.invalidated = append(g.invalidated, userID)
	return g.err
}

type banSessions struct {
	auth_svc.AuthSvc
	ended   []int64
	current []string
	count   int
	err     error
}

func (s *banSessions) EndOtherSessions(_ context.Context, userID int64, currentSID string) (int, error) {
	s.ended = append(s.ended, userID)
	s.current = append(s.current, currentSID)
	return s.count, s.err
}

type banDevices struct {
	device_svc.DeviceSvc
	revoked []int64
	err     error
}

func (d *banDevices) RevokeAllTokens(_ context.Context, userID int64) error {
	d.revoked = append(d.revoked, userID)
	return d.err
}

// banSignals 是账号通道的替身：记下每一次广播，并记下广播那一刻闸门缓存是否已经清掉
// ——各副本收到信号就去问闸门，问到的必须是封禁之后的结论。
type banSignals struct {
	accountchan_svc.AccountChanSvc
	gate        *banGate
	accounts    []int64
	frames      []accountchan_svc.Frame
	gateCleared []bool
	err         error
}

func (s *banSignals) Broadcast(_ context.Context, accountID int64, frame accountchan_svc.Frame) error {
	s.accounts = append(s.accounts, accountID)
	s.frames = append(s.frames, frame)
	cleared := false
	for _, id := range s.gate.invalidated {
		cleared = cleared || id == accountID
	}
	s.gateCleared = append(s.gateCleared, cleared)
	return s.err
}

type banFixture struct {
	users   *mock_user_repo.MockUserRepo
	admins  *mock_user_repo.MockAdminRepo
	audit   *recordingAudit
	gate    *banGate
	auth    *banSessions
	devices *banDevices
	signals *banSignals
}

func newBanFixture(t *testing.T) *banFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &banFixture{
		users:   mock_user_repo.NewMockUserRepo(ctrl),
		admins:  mock_user_repo.NewMockAdminRepo(ctrl),
		audit:   &recordingAudit{},
		gate:    &banGate{},
		auth:    &banSessions{},
		devices: &banDevices{},
	}
	f.signals = &banSignals{gate: f.gate}
	user_repo.RegisterUser(f.users)
	user_repo.RegisterAdmin(f.admins)
	prevGate, prevAuth, prevDevices := user_svc.Gate(), auth_svc.Default(), device_svc.Default()
	user_svc.SetGate(f.gate)
	auth_svc.SetDefault(f.auth)
	device_svc.SetDefault(f.devices)
	accountchan_svc.SetDefault(f.signals)
	t.Cleanup(func() {
		accountchan_svc.SetDefault(nil)
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
		user_svc.SetGate(prevGate)
		auth_svc.SetDefault(prevAuth)
		device_svc.SetDefault(prevDevices)
	})
	return f
}

func (f *banFixture) svc() AdminSvc { return New(f.audit, nil) }

func adminActor() Actor {
	return Actor{ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.9"}
}

func requireHTTPError(t *testing.T, err error, status, businessCode int) {
	t.Helper()
	var he *httputils.Error
	require.True(t, errors.As(err, &he), "必须是成形的 httputils.Error，实际 %T: %v", err, err)
	assert.Equal(t, status, he.Status)
	assert.Equal(t, businessCode, he.Code)
}

// 自己、别的管理员、不存在的账号都不能被封禁/解封：前两者是防止锁死与误操作，后者
// 要能和「成功」区分开。
func TestBanUnban_RefusesSelfAdminAndUnknownAccounts(t *testing.T) {
	cases := []struct {
		name   string
		target int64
		setup  func(*banFixture)
		status int
		code   int
	}{
		{"自己", 7, func(f *banFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
				Return(&user_entity.User{ID: 7, Status: consts.ACTIVE}, nil).Times(2)
		}, http.StatusForbidden, code.AdminSelf},
		{"别的管理员", 9, func(f *banFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
				Return(&user_entity.User{ID: 9, Status: consts.ACTIVE}, nil).Times(2)
			f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil).Times(2)
		}, http.StatusForbidden, code.AdminTarget},
		{"不存在的账号", 404, func(f *banFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil).Times(2)
		}, http.StatusNotFound, code.UserNotFound},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			f := newBanFixture(t)
			c.setup(f)
			ctx, txlog := hubtest.TxDatabase(t)

			requireHTTPError(t, f.svc().Ban(ctx, adminActor(), c.target, "spam"), c.status, c.code)
			requireHTTPError(t, f.svc().Unban(ctx, adminActor(), c.target), c.status, c.code)

			assert.Empty(t, txlog.Events(), "被拒绝的操作不该开事务")
			assert.Empty(t, f.audit.entries)
			assert.Empty(t, f.gate.invalidated)
		})
	}
}

// 原因只进审计，空白要裁掉；超过 500 个字符当场 400，不拿一次注定失败的封禁去打库。
func TestBan_RejectsAReasonLongerThanFiveHundredCharacters(t *testing.T) {
	f := newBanFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)

	err := f.svc().Ban(ctx, adminActor(), 9, strings.Repeat("字", 501))

	requireHTTPError(t, err, http.StatusBadRequest, code.InvalidParameter)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 封禁：状态与审计在同一个事务里，提交之后才做三件立即生效的事（清闸门缓存、结束
// 全部网页登录、作废全部设备令牌）。原因裁掉两侧空白后原样进审计。
func TestBan_WritesStatusAndAuditInOneTransactionThenRevokesEverything(t *testing.T) {
	f := newBanFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(&user_entity.User{
		ID: 9, Email: "bob@example.com", Status: consts.ACTIVE,
	}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).
		DoAndReturn(func(ctx context.Context, id int64, status int) error {
			assert.True(t, hubtest.InTransaction(ctx), "状态变更必须在审计所在的那个事务里")
			return nil
		})

	require.NoError(t, f.svc().Ban(ctx, adminActor(), 9, "  spam  "))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须与被审计的改动同一个事务")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionBan, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName)
	assert.JSONEq(t, `{"reason":"spam"}`, entry.Detail)

	assert.Equal(t, []int64{9}, f.gate.invalidated, "封禁后必须清掉闸门缓存")
	assert.Equal(t, []int64{9}, f.auth.ended, "封禁后必须结束该账号全部网页登录")
	assert.Equal(t, []string{""}, f.auth.current, "currentSID 传空串才是「全部」")
	assert.Equal(t, []int64{9}, f.devices.revoked, "封禁后必须作废该账号全部设备令牌")
}

// 没填原因时审计详情是 NULL，不是一个空对象或空串。
func TestBan_GivenNoReason_ThenTheAuditDetailIsNull(t *testing.T) {
	f := newBanFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	require.NoError(t, f.svc().Ban(ctx, adminActor(), 9, "   "))

	require.Len(t, f.audit.entries, 1)
	assert.Empty(t, f.audit.entries[0].Detail)
}

// 再封一次已经封禁的账号不是错误：状态照写、审计照记、三件撤销再做一遍（幂等）。
func TestBan_IsIdempotentAndRepeatsTheSideEffects(t *testing.T) {
	f := newBanFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.BAN}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	require.NoError(t, f.svc().Ban(ctx, adminActor(), 9, "still spam"))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.Equal(t, audit_svc.ActionBan, f.audit.entries[0].Action)
	assert.Equal(t, []int64{9}, f.gate.invalidated)
	assert.Equal(t, []int64{9}, f.auth.ended)
	assert.Equal(t, []int64{9}, f.devices.revoked)
}

// 审计写不进去时整个事务回滚，状态没变，也就没有任何副作用——「记不下就不执行」。
func TestBan_GivenTheAuditFails_ThenTheTransactionRollsBackAndNothingIsRevoked(t *testing.T) {
	f := newBanFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	err := f.svc().Ban(ctx, adminActor(), 9, "spam")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, f.audit.entries, 1, "审计是尝试过的，只是失败了")
	assert.Empty(t, f.gate.invalidated, "回滚之后不能做任何「已封禁」的收尾")
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.devices.revoked)
	assert.Empty(t, f.signals.accounts, "回滚之后不能叫各副本去断这个账号的连接")
}

// 封禁提交之后叫每个副本立即复查这个账号已经建好的连接（中继、端口转发），不等下一次
// 心跳（决策 15「断开它的中继与端口转发」）。信号必须排在清闸门缓存之后：各副本收到就去
// 问闸门，先发信号的话问到的还是缓存里那条「可用」。
func TestBan_GivenItCommits_ThenEveryReplicaIsToldToRecheckTheAccountsConnections(t *testing.T) {
	f := newBanFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	require.NoError(t, f.svc().Ban(ctx, adminActor(), 9, "spam"))

	assert.Equal(t, []int64{9}, f.signals.accounts)
	assert.Equal(t, []accountchan_svc.Frame{{Type: accountchan_svc.FrameTypeConnectionRecheck}}, f.signals.frames)
	assert.Equal(t, []bool{true}, f.signals.gateCleared, "信号必须排在清闸门缓存之后")
}

// 信号发不出去不让封禁失败：状态已经落库，各副本的心跳复查照样会在一个心跳内断开那些
// 连接，这一路只是让它更快。
func TestBan_GivenTheRecheckSignalCannotBePublished_ThenTheBanStillSucceeds(t *testing.T) {
	f := newBanFixture(t)
	f.signals.err = assert.AnError
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	require.NoError(t, f.svc().Ban(ctx, adminActor(), 9, "spam"))

	assert.Equal(t, []int64{9}, f.signals.accounts, "尝试过发信号")
	assert.Equal(t, []int64{9}, f.gate.invalidated)
	assert.Equal(t, []int64{9}, f.auth.ended)
	assert.Equal(t, []int64{9}, f.devices.revoked)
}

// 副作用失败要把错误交回管理员（状态已经是封禁，他重试即可），但三件都要尽力做完：
// 停在第一件失败上会留下还能用的 refresh token。
func TestBan_GivenASideEffectFails_ThenItStillAttemptsTheOthersAndReturnsTheError(t *testing.T) {
	f := newBanFixture(t)
	f.auth.err = assert.AnError
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.BAN).Return(nil)

	err := f.svc().Ban(ctx, adminActor(), 9, "spam")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []int64{9}, f.gate.invalidated)
	assert.Equal(t, []int64{9}, f.auth.ended)
	assert.Equal(t, []int64{9}, f.devices.revoked)
}

// 解封：状态与审计同一个事务；解封只需要恢复登录能力，所以只清闸门缓存，不碰设备
// 令牌与网页登录（设备要自己重新登录）。
func TestUnban_WritesStatusAndAuditThenInvalidatesTheGate(t *testing.T) {
	f := newBanFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.BAN}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.ACTIVE).
		DoAndReturn(func(ctx context.Context, id int64, status int) error {
			assert.True(t, hubtest.InTransaction(ctx))
			return nil
		})

	require.NoError(t, f.svc().Unban(ctx, adminActor(), 9))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	entry := f.audit.entries[0]
	assert.Equal(t, audit_svc.ActionUnban, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName)
	assert.Empty(t, entry.Detail)
	assert.Equal(t, []int64{9}, f.gate.invalidated)
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.devices.revoked)
}

// detail 字段在解封那条里保持 NULL 而不是一个空 JSON。
func TestUnban_DoesNotWriteABanReason(t *testing.T) {
	f := newBanFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.BAN}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.users.EXPECT().SetStatus(gomock.Any(), int64(9), consts.ACTIVE).Return(nil)

	require.NoError(t, f.svc().Unban(ctx, adminActor(), 9))

	require.Len(t, f.audit.entries, 1)
	assert.Empty(t, f.audit.entries[0].Detail)
	assert.False(t, json.Valid([]byte(f.audit.entries[0].Detail)) && len(f.audit.entries[0].Detail) > 0)
}
