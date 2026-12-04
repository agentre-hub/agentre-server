package admin_svc

import (
	"context"
	"net/http"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/admin_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/admin_repo/mock_admin_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// deleteGate 记下每一次主动撤销以及它**不在**事务里这件事：闸门是提交之后才清的，
// 跟着回滚的事务一起清等于把「已删除」的结论提前写进缓存。
type deleteGate struct {
	invalidated []int64
	inTx        []bool
	err         error
}

func (g *deleteGate) Check(context.Context, int64) error { return nil }

func (g *deleteGate) Invalidate(ctx context.Context, userID int64) error {
	g.invalidated = append(g.invalidated, userID)
	g.inTx = append(g.inTx, hubtest.InTransaction(ctx))
	return g.err
}

// deleteSessions 记下结束网页登录的入参：删除账号要结束它的**全部**登录，currentSID
// 必须是空串。
type deleteSessions struct {
	auth_svc.AuthSvc
	ended   []int64
	current []string
	inTx    []bool
	err     error
}

func (s *deleteSessions) EndOtherSessions(ctx context.Context, userID int64, currentSID string) (int, error) {
	s.ended = append(s.ended, userID)
	s.current = append(s.current, currentSID)
	s.inTx = append(s.inTx, hubtest.InTransaction(ctx))
	return 0, s.err
}

type deleteFixture struct {
	users  *mock_user_repo.MockUserRepo
	admins *mock_user_repo.MockAdminRepo
	purge  *mock_admin_repo.MockAccountRepo
	audit  *recordingAudit
	gate   *deleteGate
	auth   *deleteSessions
}

func newDeleteFixture(t *testing.T) *deleteFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &deleteFixture{
		users:  mock_user_repo.NewMockUserRepo(ctrl),
		admins: mock_user_repo.NewMockAdminRepo(ctrl),
		purge:  mock_admin_repo.NewMockAccountRepo(ctrl),
		audit:  &recordingAudit{},
		gate:   &deleteGate{},
		auth:   &deleteSessions{},
	}
	user_repo.RegisterUser(f.users)
	user_repo.RegisterAdmin(f.admins)
	admin_repo.RegisterAccount(f.purge)
	prevGate, prevAuth := user_svc.Gate(), auth_svc.Default()
	user_svc.SetGate(f.gate)
	auth_svc.SetDefault(f.auth)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
		admin_repo.RegisterAccount(nil)
		user_svc.SetGate(prevGate)
		auth_svc.SetDefault(prevAuth)
	})
	return f
}

func (f *deleteFixture) svc() AdminSvc { return New(f.audit, nil) }

// 自己、别的管理员、不存在的账号都不能删——即使确认邮箱是对的：前两者是防锁死与
// 误操作，后者要能与「成功」区分开。被拒绝时不开事务、不写审计、不删任何东西。
func TestDeleteAccount_RefusesSelfAdminAndUnknownAccounts(t *testing.T) {
	cases := []struct {
		name    string
		target  int64
		confirm string
		setup   func(*deleteFixture)
		status  int
		code    int
	}{
		{"自己", 7, "ada@example.com", func(f *deleteFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
				Return(&user_entity.User{ID: 7, Email: "ada@example.com", Status: consts.ACTIVE}, nil)
		}, http.StatusForbidden, code.AdminSelf},
		{"别的管理员", 9, "bob@example.com", func(f *deleteFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
				Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)
			f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)
		}, http.StatusForbidden, code.AdminTarget},
		{"不存在的账号", 404, "nobody@example.com", func(f *deleteFixture) {
			f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)
		}, http.StatusNotFound, code.UserNotFound},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			f := newDeleteFixture(t)
			c.setup(f)
			ctx, txlog := hubtest.TxDatabase(t)

			err := f.svc().DeleteAccount(ctx, adminActor(), c.target, c.confirm)

			requireHTTPError(t, err, c.status, c.code)
			assert.Empty(t, txlog.Events(), "被拒绝的删除不该开事务")
			assert.Empty(t, f.audit.entries)
			assert.Empty(t, f.auth.ended)
			assert.Empty(t, f.gate.invalidated)
		})
	}
}

func activeTarget(accountID int64, email string) *user_entity.User {
	return &user_entity.User{ID: accountID, Email: email, DisplayName: "Bob", Status: consts.ACTIVE}
}

// 确认邮箱必须是这个账号的邮箱：写错就 400，不拿一次注定失败的删除去打库。
func TestDeleteAccount_GivenAMismatchedConfirmEmail_ThenBadRequestAndNothingHappens(t *testing.T) {
	f := newDeleteFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeTarget(9, "bob@example.com"), nil).Times(2)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil).Times(2)

	err := f.svc().DeleteAccount(ctx, adminActor(), 9, "bob@example.org")
	requireHTTPError(t, err, http.StatusBadRequest, code.AdminConfirmMismatch)

	err = f.svc().DeleteAccount(ctx, adminActor(), 9, "")
	requireHTTPError(t, err, http.StatusBadRequest, code.AdminConfirmMismatch)

	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.gate.invalidated)
}

// 审计与删除在同一事务里，提交之后才结束网页登录、清闸门缓存；审计保留邮箱作为
// 对象名，详情是 NULL。
func TestDeleteAccount_WritesTheAuditAndPurgesInOneTransactionThenEndsSessions(t *testing.T) {
	f := newDeleteFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeTarget(9, "bob@example.com"), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.purge.EXPECT().PurgeAccount(gomock.Any(), int64(9)).
		DoAndReturn(func(ctx context.Context, userID int64) error {
			assert.True(t, hubtest.InTransaction(ctx), "删除必须与审计同一个事务")
			return nil
		})

	require.NoError(t, f.svc().DeleteAccount(ctx, adminActor(), 9, "  BOB@Example.com  "))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须与被审计的删除同一个事务")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionDeleteAccount, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName, "审计保留当时的邮箱作为对象名")
	assert.Empty(t, entry.Detail)

	assert.Equal(t, []int64{9}, f.auth.ended, "删除之后必须结束该账号全部网页登录")
	assert.Equal(t, []string{""}, f.auth.current, "currentSID 传空串才是「全部」")
	assert.Equal(t, []bool{false}, f.auth.inTx, "结束登录是提交之后的收尾，不在事务里")
	assert.Equal(t, []int64{9}, f.gate.invalidated, "删除之后必须清掉闸门缓存")
	assert.Equal(t, []bool{false}, f.gate.inTx)
}

// 审计写不进去就整个回滚，账号一行都不删，也没有任何「已删除」的收尾。
func TestDeleteAccount_GivenTheAuditFails_ThenNothingIsPurged(t *testing.T) {
	f := newDeleteFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeTarget(9, "bob@example.com"), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)

	err := f.svc().DeleteAccount(ctx, adminActor(), 9, "bob@example.com")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.gate.invalidated)
}

// 删除中途失败（purge 返回错误）同样是整体回滚：审计与已删的行一起没了，不做收尾。
func TestDeleteAccount_GivenThePurgeFails_ThenTheTransactionRollsBack(t *testing.T) {
	f := newDeleteFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeTarget(9, "bob@example.com"), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.purge.EXPECT().PurgeAccount(gomock.Any(), int64(9)).Return(assert.AnError)

	err := f.svc().DeleteAccount(ctx, adminActor(), 9, "bob@example.com")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	assert.Empty(t, f.auth.ended, "回滚之后不能做任何「已删除」的收尾")
	assert.Empty(t, f.gate.invalidated)
}

// 收尾失败要把错误交回管理员（账号已经删了，他重试即可），但另一件仍要尽力做完：
// 停在第一件失败上会让已经删掉的账号还留着能用的网页登录。
func TestDeleteAccount_GivenASideEffectFails_ThenItStillAttemptsTheOther(t *testing.T) {
	f := newDeleteFixture(t)
	f.auth.err = assert.AnError
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeTarget(9, "bob@example.com"), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.purge.EXPECT().PurgeAccount(gomock.Any(), int64(9)).Return(nil)

	err := f.svc().DeleteAccount(ctx, adminActor(), 9, "bob@example.com")

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []int64{9}, f.auth.ended)
	assert.Equal(t, []int64{9}, f.gate.invalidated)
}
