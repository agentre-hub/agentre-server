package admin_svc

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// fakeSessions 只回答账号详情要的那一格：这个账号现在有哪些网页登录。其余方法都由
// 嵌入的接口兜着（详情不该调到它们）。
type fakeSessions struct {
	auth_svc.AuthSvc
	infos []session.Info
	err   error
}

func (f *fakeSessions) ListSessions(context.Context, int64) ([]session.Info, error) {
	return f.infos, f.err
}

// setSessions 把网页登录清单换成本次的桩，用例结束后还原。
func setSessions(t *testing.T, f *fakeSessions) *fakeSessions {
	t.Helper()
	prev := auth_svc.Default()
	auth_svc.SetDefault(f)
	t.Cleanup(func() { auth_svc.SetDefault(prev) })
	return f
}

// expectPassiveTarget 是「这个账号本身没有要断言的取值」的那些读：不是管理员、
// 没绑 GitHub、没有通行密钥、没有设备。只给这些用例用，映射用例自己逐条期望。
func expectPassiveTarget(r *accountRepos, userID int64) {
	r.admins.EXPECT().IsAdmin(gomock.Any(), userID).Return(false, nil)
	r.admins.EXPECT().Count(gomock.Any()).Return(int64(1), nil)
	r.identities.EXPECT().FindByUserAndProvider(gomock.Any(), userID,
		user_identity_entity.ProviderGithub).Return(nil, nil)
	r.credentials.EXPECT().CountByUser(gomock.Any(), userID).Return(int64(0), nil)
	r.devices.EXPECT().ListByUser(gomock.Any(), userID).Return(nil, nil)
	r.tokens.EXPECT().ListByUser(gomock.Any(), userID).Return(nil, nil)
}

// Given 一个被封禁的账号、两台设备、两条网页登录、一枚令牌与一些数据；Then 详情逐项
// 映射：封禁的账号照样读得到，设备名按备注名回落，网页登录只报句柄、只有这次请求
// 自己那一条带 current。
func TestAccountDetail_MapsEverySection(t *testing.T) {
	r := accountFixture(t)
	sessions := setSessions(t, &fakeSessions{})
	relay_svc.SetDefault(&fakePresence{online: map[int64]map[string]bool{
		42: {"fp-desktop": true, "fp-agentred": false, "fp-cli": true},
	}})

	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(42)).Return(&user_entity.User{
		ID: 42, DisplayName: "Ada", Email: "ada@example.com", AvatarURL: "https://a",
		Status: consts.BAN, Createtime: 200,
	}, nil)
	r.admins.EXPECT().IsAdmin(gomock.Any(), int64(42)).Return(true, nil)
	r.admins.EXPECT().Count(gomock.Any()).Return(int64(3), nil)
	r.identities.EXPECT().FindByUserAndProvider(gomock.Any(), int64(42),
		user_identity_entity.ProviderGithub).
		Return(&user_identity_entity.UserIdentity{ProviderLogin: "octocat"}, nil)
	r.credentials.EXPECT().CountByUser(gomock.Any(), int64(42)).Return(int64(2), nil)
	r.devices.EXPECT().ListByUser(gomock.Any(), int64(42)).Return([]*device_entity.Device{
		{ID: 51, Name: "mac", Kind: device_entity.KindDesktop, Version: "1.2.3",
			Fingerprint: "fp-desktop", LastSeenAt: 900},
		{ID: 53, Name: "build", Kind: device_entity.KindAgentred, Version: "2.0.0",
			Fingerprint: "fp-agentred", LastSeenAt: 850},
		{ID: 52, DisplayName: "构建机", Name: "builder", Kind: device_entity.KindCLI,
			Version: "0.4.1", Fingerprint: "fp-cli", LastSeenAt: 800},
	}, nil)
	sessions.infos = []session.Info{
		{SID: "sid-current", UserAgent: "Firefox/120", IP: "203.0.113.9",
			CreatedAt: 100, LastActiveAt: 500},
		{SID: "sid-other", UserAgent: "Safari/17", IP: "198.51.100.7",
			CreatedAt: 90, LastActiveAt: 400},
	}
	r.tokens.EXPECT().ListByUser(gomock.Any(), int64(42)).Return([]*personal_token_entity.PersonalToken{
		{ID: 61, Name: "ci", Createtime: 300, LastUsedAt: 700, ExpiresAt: 900},
	}, nil)
	r.syncs.EXPECT().StorageBytesByUsers(gomock.Any(), []int64{42}).Return(map[int64]int64{42: 1000}, nil)
	r.syncs.EXPECT().CountLiveByKind(gomock.Any(), int64(42), sync_entity.KindLLMProvider).Return(int64(2), nil)
	r.saves.EXPECT().CountByUser(gomock.Any(), int64(42)).Return(int64(5), nil)
	r.durables.EXPECT().SavedSessionBytesByUsers(gomock.Any(), []int64{42}).Return(map[int64]int64{42: 400}, nil)

	detail, err := New(nil, nil).AccountDetail(context.Background(), AccountDetailQuery{
		ID: 42, ActorID: 42, CurrentSID: "sid-current",
	})
	require.NoError(t, err)

	assert.Equal(t, int64(42), detail.Account.ID)
	assert.Equal(t, "Ada", detail.Account.Name)
	assert.Equal(t, "ada@example.com", detail.Account.Email)
	assert.Equal(t, "https://a", detail.Account.AvatarURL)
	assert.Equal(t, "banned", detail.Account.Status, "封禁的账号照样看得到详情")
	assert.True(t, detail.Account.IsAdmin)
	assert.True(t, detail.Account.Self)
	assert.Equal(t, int64(200), detail.Account.CreatedAt)
	assert.Equal(t, int64(3), detail.AdminCount)
	assert.Equal(t, "octocat", detail.GithubLogin)
	assert.Equal(t, int64(2), detail.PasskeyCount)

	require.Len(t, detail.Devices, 3)
	assert.Equal(t, AccountDevice{ID: 51, Name: "mac", Kind: device_entity.KindDesktop,
		Version: "1.2.3", Online: true, LastSeenAt: 900}, detail.Devices[0])
	assert.Equal(t, AccountDevice{ID: 53, Name: "build", Kind: device_entity.KindAgentred,
		Version: "2.0.0", Online: false, LastSeenAt: 850}, detail.Devices[1],
		"中继上不在线就是离线，last_seen_at 原样给出")
	assert.Equal(t, AccountDevice{ID: 52, Name: "构建机", Kind: device_entity.KindCLI,
		Version: "0.4.1", Online: false, LastSeenAt: 800}, detail.Devices[2],
		"cli 不连中继：备注名优先，在线列恒为 false")

	require.Len(t, detail.Sessions, 2)
	assert.Equal(t, AccountSession{
		Handle: session.Handle("sid-current"), UserAgent: "Firefox/120", IP: "203.0.113.9",
		CreatedAt: 100, LastActiveAt: 500, Current: true,
	}, detail.Sessions[0])
	assert.Equal(t, AccountSession{
		Handle: session.Handle("sid-other"), UserAgent: "Safari/17", IP: "198.51.100.7",
		CreatedAt: 90, LastActiveAt: 400, Current: false,
	}, detail.Sessions[1])

	require.Len(t, detail.Tokens, 1)
	assert.Equal(t, AccountToken{ID: 61, Name: "ci", CreatedAt: 300, LastUsedAt: 700, ExpiresAt: 900},
		detail.Tokens[0])

	assert.Equal(t, AccountData{SyncBytes: 1000, SavedSessions: 5, SavedSessionBytes: 400, Providers: 2},
		detail.Data)
}

// 没有登录、令牌、设备时四个清单都是空切片而不是 nil：JSON 里必须是 []。
func TestAccountDetail_GivenNothingElse_ThenListsAreEmpty(t *testing.T) {
	r := accountFixture(t)
	setSessions(t, &fakeSessions{})

	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(42)).
		Return(&user_entity.User{ID: 42, Status: consts.ACTIVE}, nil)
	expectPassiveTarget(r, 42)
	r.syncs.EXPECT().StorageBytesByUsers(gomock.Any(), []int64{42}).Return(map[int64]int64{}, nil)
	r.syncs.EXPECT().CountLiveByKind(gomock.Any(), int64(42), sync_entity.KindLLMProvider).
		Return(int64(0), nil)
	r.saves.EXPECT().CountByUser(gomock.Any(), int64(42)).Return(int64(0), nil)
	r.durables.EXPECT().SavedSessionBytesByUsers(gomock.Any(), []int64{42}).
		Return(map[int64]int64{}, nil)

	detail, err := New(nil, nil).AccountDetail(context.Background(), AccountDetailQuery{ID: 42, ActorID: 7})
	require.NoError(t, err)
	assert.NotNil(t, detail.Devices)
	assert.NotNil(t, detail.Sessions)
	assert.NotNil(t, detail.Tokens)
	assert.Empty(t, detail.Devices)
	assert.Empty(t, detail.Sessions)
	assert.Empty(t, detail.Tokens)
	assert.False(t, detail.Account.Self)
	assert.Equal(t, AccountData{}, detail.Data)
}

// 不存在的 id 是 404 而不是空详情：后台点开一个已经被删掉的账号要看到「账号不存在」。
func TestAccountDetail_GivenUnknownID_ThenNotFound(t *testing.T) {
	r := accountFixture(t)
	setSessions(t, &fakeSessions{})
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(404)).Return(nil, nil)

	_, err := New(nil, nil).AccountDetail(context.Background(), AccountDetailQuery{ID: 404, ActorID: 7})

	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusNotFound, httpErr.Status)
	assert.Equal(t, code.UserNotFound, httpErr.Code)
}

// 仓储读不出来如实上抛（500），不把它说成「账号不存在」。
func TestAccountDetail_PropagatesRepositoryErrors(t *testing.T) {
	broken := errors.New("db down")
	r := accountFixture(t)
	setSessions(t, &fakeSessions{})
	r.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(42)).Return(nil, broken)

	_, err := New(nil, nil).AccountDetail(context.Background(), AccountDetailQuery{ID: 42, ActorID: 7})
	assert.ErrorIs(t, err, broken)
}
