package admin_svc

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo/mock_personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// tokenFixture 装配后台个人令牌清单与吊销要的两份仓储（令牌与账号），审计用记一笔的
// 替身。
type tokenFixture struct {
	tokens *mock_personal_token_repo.MockPersonalTokenRepo
	users  *mock_user_repo.MockUserRepo
	audit  *recordingAudit
}

func newTokenFixture(t *testing.T) *tokenFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	f := &tokenFixture{
		tokens: mock_personal_token_repo.NewMockPersonalTokenRepo(ctrl),
		users:  mock_user_repo.NewMockUserRepo(ctrl),
		audit:  &recordingAudit{},
	}
	personal_token_repo.RegisterPersonalToken(f.tokens)
	user_repo.RegisterUser(f.users)
	t.Cleanup(func() {
		personal_token_repo.RegisterPersonalToken(nil)
		user_repo.RegisterUser(nil)
	})
	return f
}

func (f *tokenFixture) svc() AdminSvc { return New(f.audit, nil) }

func tokenRow() *personal_token_entity.PersonalToken {
	return &personal_token_entity.PersonalToken{
		ID: 11, UserID: 9, Name: "ci", TokenHash: "digest-must-not-leak",
		Scopes: "read,chat", ExpiresAt: 1800000000000, Createtime: 1700000000000,
	}
}

// Given 一页令牌；Then 每一行按契约映射（令牌名 + 所属账号三格身份事实 + 三个时间），
// 形状里没有密钥摘要，也没有范围。
func TestTokens_MapsRowsAndAccount(t *testing.T) {
	f := newTokenFixture(t)
	f.tokens.EXPECT().ListForAdmin(gomock.Any(), personal_token_repo.AdminTokenQuery{Offset: 0, Limit: 50}).
		Return([]*personal_token_repo.AdminToken{{
			ID: 11, Name: "ci", UserID: 9, Createtime: 1700000000000,
			LastUsedAt: 1750000000000, ExpiresAt: 1800000000000,
			OwnerName: "Bob", OwnerEmail: "bob@example.com",
		}}, int64(1), nil)

	page, err := f.svc().Tokens(context.Background(), TokenQuery{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), page.Total)
	require.Len(t, page.Items, 1)
	assert.Equal(t, AdminTokenItem{
		ID: 11, Name: "ci",
		Account:   TokenAccount{ID: 9, Name: "Bob", Email: "bob@example.com"},
		CreatedAt: 1700000000000, LastUsedAt: 1750000000000, ExpiresAt: 1800000000000,
	}, page.Items[0])
}

// 分页窗口按同一套缺省与上限夹好：page 至少 1，size 缺省 50、上限 100；空页是空切片
// 而不是 nil。
func TestTokens_ClampsThePagingWindow(t *testing.T) {
	f := newTokenFixture(t)
	f.tokens.EXPECT().ListForAdmin(gomock.Any(), personal_token_repo.AdminTokenQuery{Offset: 200, Limit: 100}).
		Return(nil, int64(0), nil)

	page, err := f.svc().Tokens(context.Background(), TokenQuery{Page: 3, Size: 500})
	require.NoError(t, err)
	assert.Equal(t, int64(0), page.Total)
	assert.NotNil(t, page.Items, "空页是空切片而不是 nil")
}

// 吊销一枚令牌：审计与删除在同一个事务里，对象名是「令牌名 · 所有者邮箱」，对象 id 是
// 令牌主键。删除走所有者那条吊销的同一个结果——删掉那一行（ResolveBearer 的下一次
// 查询就查不到它）。
func TestRevokeToken_AuditsAndRevokesInTheSameTransaction(t *testing.T) {
	f := newTokenFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.tokens.EXPECT().Find(gomock.Any(), int64(11)).Return(tokenRow(), nil)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, DisplayName: "Bob", Email: "bob@example.com"}, nil)
	f.tokens.EXPECT().Find(gomock.Any(), int64(11)).Return(tokenRow(), nil)
	f.tokens.EXPECT().DeleteByID(gomock.Any(), int64(11)).Return(true, nil)

	require.NoError(t, f.svc().RevokeToken(ctx, adminActor(), 11))

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, f.audit.entries, 1)
	assert.True(t, f.audit.inTx[0], "审计必须在删除所在的那个事务里写")
	entry := f.audit.entries[0]
	assert.Equal(t, int64(7), entry.ActorID)
	assert.Equal(t, "ada@example.com", entry.ActorEmail)
	assert.Equal(t, "203.0.113.9", entry.IP)
	assert.Equal(t, audit_svc.ActionRevokeToken, entry.Action)
	assert.Equal(t, audit_svc.ObjectToken, entry.ObjectType)
	assert.Equal(t, "11", entry.ObjectID)
	assert.Equal(t, "ci · bob@example.com", entry.ObjectName)
}

// 不存在的令牌是 404，不开事务、不写审计、不删。
func TestRevokeToken_GivenUnknownToken_Then404AndNoSideEffects(t *testing.T) {
	f := newTokenFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.tokens.EXPECT().Find(gomock.Any(), int64(404)).Return(nil, nil)

	err := f.svc().RevokeToken(ctx, adminActor(), 404)

	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	assert.Empty(t, txlog.Events(), "被拒绝的操作不该开事务")
	assert.Empty(t, f.audit.entries)
}

// 并发的另一次吊销已经删掉了这一行：这一次删除是 0 行，事务回滚，审计不留下——不能为
// 一次没有发生的吊销记一条日志。
func TestRevokeToken_GivenAlreadyRevoked_Then404AndTheAuditRollsBack(t *testing.T) {
	f := newTokenFixture(t)
	ctx, txlog := hubtest.TxDatabase(t)
	f.tokens.EXPECT().Find(gomock.Any(), int64(11)).Return(tokenRow(), nil)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, DisplayName: "Bob", Email: "bob@example.com"}, nil)
	f.tokens.EXPECT().Find(gomock.Any(), int64(11)).Return(nil, nil)

	err := f.svc().RevokeToken(ctx, adminActor(), 11)

	requireHTTPError(t, err, http.StatusNotFound, code.NotFound)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
}

// 审计写不进去就整笔回滚：那一行必须还在（决策 17）。
func TestRevokeToken_GivenAuditFails_ThenNothingIsRevoked(t *testing.T) {
	f := newTokenFixture(t)
	f.audit.err = assert.AnError
	ctx, txlog := hubtest.TxDatabase(t)
	f.tokens.EXPECT().Find(gomock.Any(), int64(11)).Return(tokenRow(), nil)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, DisplayName: "Bob", Email: "bob@example.com"}, nil)

	err := f.svc().RevokeToken(ctx, adminActor(), 11)

	require.ErrorIs(t, err, assert.AnError)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
}
