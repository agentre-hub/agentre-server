package admin_svc

import (
	"net/http"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 退出别的账号的全部登录：审计与副作用分开——审计在事务里，提交之后才结束全部网页
// 登录并作废全部设备令牌（设备本身留在列表里），个人令牌不在这个动作的范围内。
func TestSignOutAll_OtherAccount_EndsEverySessionAndRevokesEveryDeviceToken(t *testing.T) {
	f := newBanFixture(t)
	f.auth.count = 3
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)

	ended, err := f.svc().SignOutAll(ctx, adminActor(), "sid-7", 9)

	require.NoError(t, err)
	assert.Equal(t, 3, ended)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须与被审计的动作同一个事务")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "Ada", entry.ActorName)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionSignOutAll, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "9", entry.ObjectID)
	assert.Equal(t, "bob@example.com", entry.ObjectName)
	assert.Nil(t, entry.Detail, "别人的账号没有 self 标记")
	assert.Equal(t, []int64{9}, f.auth.ended, "必须结束该账号全部网页登录")
	assert.Equal(t, []string{""}, f.auth.current, "currentSID 传空串才是「全部」")
	assert.Equal(t, []int64{9}, f.devices.revoked, "必须作废该账号全部设备令牌")
}

// 自己的账号是「退出其它登录」：只结束自己别的网页登录，当前这次保留，设备令牌
// 一枚都不动。审计详情记下这是自己的账号。
func TestSignOutAll_OwnAccount_KeepsTheCurrentSessionAndLeavesDeviceTokensAlone(t *testing.T) {
	f := newBanFixture(t)
	f.auth.count = 2
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, Email: "ada@example.com", Status: consts.ACTIVE}, nil)

	ended, err := f.svc().SignOutAll(ctx, adminActor(), "sid-7", 7)

	require.NoError(t, err)
	assert.Equal(t, 2, ended)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	entry := f.audit.entries[0]
	assert.Equal(t, audit_svc.ActionSignOutAll, entry.Action)
	assert.Equal(t, audit_svc.ObjectAccount, entry.ObjectType)
	assert.Equal(t, "7", entry.ObjectID)
	assert.JSONEq(t, `{"self":true}`, string(entry.Detail))
	assert.Equal(t, []int64{7}, f.auth.ended)
	assert.Equal(t, []string{"sid-7"}, f.auth.current, "当前这次登录必须保留")
	assert.Empty(t, f.devices.revoked, "自己的账号不能动设备令牌")
}

// 封禁中的账号、别的管理员都可以被退出全部登录：这条动作没有 AdminTarget 规则。
func TestSignOutAll_WorksOnABannedAdminTarget(t *testing.T) {
	f := newBanFixture(t)
	ctx, _ := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.BAN}, nil)

	_, err := f.svc().SignOutAll(ctx, adminActor(), "sid-7", 9)

	require.NoError(t, err)
	assert.Equal(t, []int64{9}, f.auth.ended)
	assert.Equal(t, []int64{9}, f.devices.revoked)
}

// 不存在的账号是 404，并且不开事务、不写审计、不做任何副作用。
func TestSignOutAll_GivenUnknownAccount_Then404AndNoSideEffects(t *testing.T) {
	f := newBanFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)

	_, err := f.svc().SignOutAll(ctx, adminActor(), "sid-7", 404)

	requireHTTPError(t, err, http.StatusNotFound, code.UserNotFound)
	assert.Empty(t, txlog.Events(), "被拒绝的操作不该开事务")
	assert.Empty(t, f.audit.entries)
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.devices.revoked)
}

// 审计写不进去时整个事务回滚，也就没有任何副作用——「记不下就不执行」。
func TestSignOutAll_GivenTheAuditFails_ThenNothingIsEndedOrRevoked(t *testing.T) {
	f := newBanFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, Email: "bob@example.com", Status: consts.ACTIVE}, nil)

	_, err := f.svc().SignOutAll(ctx, adminActor(), "sid-7", 9)

	assert.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	require.Len(t, f.audit.entries, 1, "审计是尝试过的，只是失败了")
	assert.Empty(t, f.auth.ended)
	assert.Empty(t, f.devices.revoked)
}
