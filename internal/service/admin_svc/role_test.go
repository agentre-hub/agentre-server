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
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type roleFixture struct {
	users  *mock_user_repo.MockUserRepo
	admins *mock_user_repo.MockAdminRepo
	audit  *recordingAudit
}

func newRoleFixture(t *testing.T) *roleFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &roleFixture{
		users:  mock_user_repo.NewMockUserRepo(ctrl),
		admins: mock_user_repo.NewMockAdminRepo(ctrl),
		audit:  &recordingAudit{},
	}
	user_repo.RegisterUser(f.users)
	user_repo.RegisterAdmin(f.admins)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
	})
	return f
}

func (f *roleFixture) svc() AdminSvc { return New(f.audit, nil) }

func activeUser(id int64) *user_entity.User {
	return &user_entity.User{ID: id, Email: "bob@example.com", Status: consts.ACTIVE}
}

// 授予管理员：角色与审计同一个事务，审计里记的是当时的名字与邮箱。
func TestGrantAdmin_WritesRoleAndAuditInOneTransaction(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.admins.EXPECT().Grant(gomock.Any(), int64(9)).
		DoAndReturn(func(ctx context.Context, _ int64) error {
			assert.True(t, hubtest.InTransaction(ctx), "授予必须与审计在同一个事务里")
			return nil
		})

	require.NoError(t, f.svc().GrantAdmin(ctx, adminActor(), 9))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须与被审计的改动同一个事务")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionGrantAdmin, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName)
	assert.Empty(t, entry.Detail)
}

// 已经是管理员时再授予一次是空操作：不开事务、不写审计、不动库。
func TestGrantAdmin_GivenAlreadyAnAdmin_ThenItIsANoOp(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)

	require.NoError(t, f.svc().GrantAdmin(ctx, adminActor(), 9))

	assert.Empty(t, txlog.Events(), "空操作不该开事务")
	assert.Empty(t, f.audit.entries, "什么都没改就不该写审计")
}

// 已封禁的账号不能当管理员：先解封。
func TestGrantAdmin_GivenABannedAccount_ThenItIsRefused(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Status: consts.BAN}, nil)

	err := f.svc().GrantAdmin(ctx, adminActor(), 9)

	requireHTTPError(t, err, http.StatusForbidden, code.AdminBannedTarget)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

func TestGrantAdmin_GivenAnUnknownAccount_ThenNotFound(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)

	err := f.svc().GrantAdmin(ctx, adminActor(), 404)

	requireHTTPError(t, err, http.StatusNotFound, code.UserNotFound)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 审计写不进去时整个事务回滚，管理员身份没落下。
func TestGrantAdmin_GivenTheAuditFails_ThenTheTransactionRollsBack(t *testing.T) {
	f := newRoleFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)
	f.admins.EXPECT().Grant(gomock.Any(), int64(9)).Return(nil)

	err := f.svc().GrantAdmin(ctx, adminActor(), 9)

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, f.audit.entries, 1, "审计是尝试过的，只是失败了")
}

// 撤销管理员：先在同一事务里加锁数一遍，确认撤掉之后还有人；再删行、写审计。
func TestRevokeAdmin_GivenAnotherAdminExists_ThenItWritesRoleAndAudit(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).
		DoAndReturn(func(ctx context.Context) (int64, error) {
			assert.True(t, hubtest.InTransaction(ctx), "加锁计数必须在事务里才算数")
			return 2, nil
		})
	f.admins.EXPECT().Revoke(gomock.Any(), int64(9)).
		DoAndReturn(func(ctx context.Context, _ int64) error {
			assert.True(t, hubtest.InTransaction(ctx))
			return nil
		})

	require.NoError(t, f.svc().RevokeAdmin(ctx, adminActor(), 9))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0])
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, audit_svc.ActionRevokeAdmin, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName)
	assert.Empty(t, entry.Detail)
}

// 撤销自己不是最后一位时是允许的（决策 5）：另有管理员就把自己降级。
func TestRevokeAdmin_GivenAnotherAdminExists_ThenRevokingYourselfIsAllowed(t *testing.T) {
	f := newRoleFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, Email: "ada@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).Return(int64(2), nil)
	f.admins.EXPECT().Revoke(gomock.Any(), int64(7)).Return(nil)

	require.NoError(t, f.svc().RevokeAdmin(ctx, adminActor(), 7))

	require.Len(t, f.audit.entries, 1)
	assert.Equal(t, audit_svc.ActionRevokeAdmin, f.audit.entries[0].Action)
	assert.Equal(t, "7", f.audit.entries[0].ObjectID)
}

// 最后一位管理员不能被撤销：删掉之后就没人能再进后台了，管理员的唯一来源是另一个
// 管理员。整笔事务回滚，什么都没改。
func TestRevokeAdmin_GivenTheLastAdmin_ThenItIsRefused(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).Return(int64(1), nil)

	err := f.svc().RevokeAdmin(ctx, adminActor(), 9)

	requireHTTPError(t, err, http.StatusForbidden, code.AdminLastAdmin)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 自己是最后一位时同样拒绝，文案就是「至少要保留一位管理员」。
func TestRevokeAdmin_GivenYourselfAsTheLastAdmin_ThenItIsRefused(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, Email: "ada@example.com", Status: consts.ACTIVE}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).Return(int64(1), nil)

	err := f.svc().RevokeAdmin(ctx, adminActor(), 7)

	requireHTTPError(t, err, http.StatusForbidden, code.AdminLastAdmin)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 本来就不是管理员：空操作成功，不开事务、不写审计。
func TestRevokeAdmin_GivenANonAdmin_ThenItIsANoOp(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(false, nil)

	require.NoError(t, f.svc().RevokeAdmin(ctx, adminActor(), 9))

	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 管理员本来不能被封禁，但万一库里出现了这种行，撤销正是把数据收干净的办法，
// 所以这里不拿「已封禁」当拒绝理由（那条限制只属于授予）。
func TestRevokeAdmin_GivenABannedAdmin_ThenItIsAllowed(t *testing.T) {
	f := newRoleFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.BAN}, nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).Return(int64(2), nil)
	f.admins.EXPECT().Revoke(gomock.Any(), int64(9)).Return(nil)

	require.NoError(t, f.svc().RevokeAdmin(ctx, adminActor(), 9))

	require.Len(t, f.audit.entries, 1)
	assert.Equal(t, audit_svc.ActionRevokeAdmin, f.audit.entries[0].Action)
}

func TestRevokeAdmin_GivenAnUnknownAccount_ThenNotFound(t *testing.T) {
	f := newRoleFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)

	err := f.svc().RevokeAdmin(ctx, adminActor(), 404)

	requireHTTPError(t, err, http.StatusNotFound, code.UserNotFound)
	assert.Empty(t, txlog.Events())
	assert.Empty(t, f.audit.entries)
}

// 审计写不进去就整体回滚：管理员身份还在。
func TestRevokeAdmin_GivenTheAuditFails_ThenTheTransactionRollsBack(t *testing.T) {
	f := newRoleFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).Return(activeUser(9), nil)
	f.admins.EXPECT().IsAdmin(gomock.Any(), int64(9)).Return(true, nil)
	f.admins.EXPECT().CountForUpdate(gomock.Any()).Return(int64(2), nil)
	f.admins.EXPECT().Revoke(gomock.Any(), int64(9)).Return(nil)

	err := f.svc().RevokeAdmin(ctx, adminActor(), 9)

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, f.audit.entries, 1, "审计是尝试过的，只是失败了")
}
