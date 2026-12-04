package admin_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo/mock_personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo/mock_user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/webauthn_credential_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/webauthn_credential_repo/mock_webauthn_credential_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// fakePresence 只实现后台要的那一格：跨账号一批机器的在线态。
type fakePresence struct {
	relay_svc.RelaySvc
	online map[int64]map[string]bool
	calls  int
}

// DaemonsOnlineAcross 是跨账号的那一批；calls 数一共问了几次中继。
func (f *fakePresence) DaemonsOnlineAcross(_ context.Context, refs []relay_svc.DaemonRef) ([]bool, error) {
	f.calls++
	out := make([]bool, len(refs))
	for i, ref := range refs {
		out[i] = f.online[ref.AccountID][ref.Fingerprint]
	}
	return out, nil
}

type accountRepos struct {
	users       *mock_user_repo.MockUserRepo
	admins      *mock_user_repo.MockAdminRepo
	devices     *mock_device_repo.MockDeviceRepo
	syncs       *mock_sync_repo.MockSyncObjectRepo
	durables    *mock_agent_session_repo.MockDurableFrameRepo
	saves       *mock_agent_session_repo.MockSaveRepo
	tokens      *mock_personal_token_repo.MockPersonalTokenRepo
	credentials *mock_webauthn_credential_repo.MockWebAuthnCredentialRepo
	identities  *mock_user_identity_repo.MockUserIdentityRepo
}

// accountFixture 装配账号清单用到的全部仓储桩，并在用例结束后还原单例。
func accountFixture(t *testing.T) *accountRepos {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	r := &accountRepos{
		users:       mock_user_repo.NewMockUserRepo(ctrl),
		admins:      mock_user_repo.NewMockAdminRepo(ctrl),
		devices:     mock_device_repo.NewMockDeviceRepo(ctrl),
		syncs:       mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		durables:    mock_agent_session_repo.NewMockDurableFrameRepo(ctrl),
		saves:       mock_agent_session_repo.NewMockSaveRepo(ctrl),
		tokens:      mock_personal_token_repo.NewMockPersonalTokenRepo(ctrl),
		credentials: mock_webauthn_credential_repo.NewMockWebAuthnCredentialRepo(ctrl),
		identities:  mock_user_identity_repo.NewMockUserIdentityRepo(ctrl),
	}
	user_repo.RegisterUser(r.users)
	user_repo.RegisterAdmin(r.admins)
	device_repo.RegisterDevice(r.devices)
	sync_repo.RegisterSyncObject(r.syncs)
	agent_session_repo.RegisterDurableFrame(r.durables)
	agent_session_repo.RegisterSave(r.saves)
	personal_token_repo.RegisterPersonalToken(r.tokens)
	webauthn_credential_repo.RegisterWebAuthnCredential(r.credentials)
	user_identity_repo.RegisterUserIdentity(r.identities)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
		device_repo.RegisterDevice(nil)
		sync_repo.RegisterSyncObject(nil)
		agent_session_repo.RegisterDurableFrame(nil)
		agent_session_repo.RegisterSave(nil)
		personal_token_repo.RegisterPersonalToken(nil)
		webauthn_credential_repo.RegisterWebAuthnCredential(nil)
		user_identity_repo.RegisterUserIdentity(nil)
		relay_svc.SetDefault(nil)
	})
	return r
}

// Given 一页两个账号、其中一个管理员自己在线；Then 每一行都按契约映射，存储是
// 同步数据 + 保存的对话之和，自己的那一行带 self。
func TestAccounts_MapsRowsAndOnlineRules(t *testing.T) {
	r := accountFixture(t)
	relay_svc.SetDefault(&fakePresence{online: map[int64]map[string]bool{
		7: {"fp-a": false, "fp-b": true},
	}})

	r.users.EXPECT().ListForAdmin(gomock.Any(), user_repo.ListQuery{Offset: 0, Limit: 50}).
		Return([]*user_entity.User{
			{ID: 7, DisplayName: "Ada", Email: "ada@example.com", AvatarURL: "https://a", Status: consts.ACTIVE, Createtime: 200},
			{ID: 9, DisplayName: "Bob", Email: "bob@example.com", Status: consts.BAN, Createtime: 100},
		}, int64(2), nil)
	r.admins.EXPECT().ListIDs(gomock.Any()).Return([]int64{7}, nil)
	r.devices.EXPECT().StatsByUsers(gomock.Any(), []int64{7, 9}).Return(map[int64]device_repo.DeviceStats{
		7: {Count: 2, MaxLastSeenAt: 500},
		9: {Count: 0},
	}, nil)
	r.devices.EXPECT().FingerprintsByUsers(gomock.Any(), []int64{7, 9}).
		Return(map[int64][]string{7: {"fp-a", "fp-b"}}, nil)
	r.syncs.EXPECT().StorageBytesByUsers(gomock.Any(), []int64{7, 9}).
		Return(map[int64]int64{7: 1300, 9: 2000}, nil)
	r.durables.EXPECT().SavedSessionBytesByUsers(gomock.Any(), []int64{7, 9}).
		Return(map[int64]int64{7: 500}, nil)

	page, err := New(nil, nil).Accounts(context.Background(), 7, AccountQuery{})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)

	ada := page.Items[0]
	assert.Equal(t, int64(7), ada.ID)
	assert.Equal(t, "Ada", ada.Name)
	assert.Equal(t, "ada@example.com", ada.Email)
	assert.Equal(t, "https://a", ada.AvatarURL)
	assert.Equal(t, "active", ada.Status)
	assert.True(t, ada.IsAdmin)
	assert.True(t, ada.Self)
	assert.Equal(t, int64(2), ada.DeviceCount)
	assert.Equal(t, int64(1800), ada.StorageBytes, "同步数据 + 保存的对话")
	assert.Equal(t, AccountLastOnline{Online: true}, ada.LastOnline, "有一台在线就是在线，此时 at 为 nil")
	assert.Equal(t, int64(200), ada.CreatedAt)

	bob := page.Items[1]
	assert.Equal(t, "banned", bob.Status)
	assert.False(t, bob.IsAdmin)
	assert.False(t, bob.Self)
	assert.Equal(t, int64(0), bob.DeviceCount)
	assert.Equal(t, int64(2000), bob.StorageBytes)
	assert.Equal(t, AccountLastOnline{}, bob.LastOnline, "没有设备：不在线、at 为 nil")
}

// 全部离线时取设备 last_seen_at 的最大值；这就是「设备最后在线」。
func TestAccounts_GivenAllDevicesOffline_ThenLastOnlineIsTheMaxLastSeen(t *testing.T) {
	r := accountFixture(t)
	relay_svc.SetDefault(&fakePresence{})

	r.users.EXPECT().ListForAdmin(gomock.Any(), user_repo.ListQuery{Offset: 0, Limit: 50}).
		Return([]*user_entity.User{{ID: 7, Status: consts.ACTIVE}}, int64(1), nil)
	r.admins.EXPECT().ListIDs(gomock.Any()).Return(nil, nil)
	r.devices.EXPECT().StatsByUsers(gomock.Any(), []int64{7}).
		Return(map[int64]device_repo.DeviceStats{7: {Count: 2, MaxLastSeenAt: 500}}, nil)
	r.devices.EXPECT().FingerprintsByUsers(gomock.Any(), []int64{7}).
		Return(map[int64][]string{7: {"fp-a", "fp-b"}}, nil)
	r.syncs.EXPECT().StorageBytesByUsers(gomock.Any(), []int64{7}).Return(map[int64]int64{}, nil)
	r.durables.EXPECT().SavedSessionBytesByUsers(gomock.Any(), []int64{7}).Return(map[int64]int64{}, nil)

	page, err := New(nil, nil).Accounts(context.Background(), 7, AccountQuery{})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.NotNil(t, page.Items[0].LastOnline.At)
	assert.False(t, page.Items[0].LastOnline.Online)
	assert.Equal(t, int64(500), *page.Items[0].LastOnline.At)
}

// 分页缺省 1/50，上限 100；筛选原样交给仓储，状态与角色在这一层翻成仓储的谓词。
func TestAccounts_DefaultsPageCapsSizeAndPassesFilters(t *testing.T) {
	for _, c := range []struct {
		name string
		q    AccountQuery
		want user_repo.ListQuery
	}{
		{"缺省", AccountQuery{}, user_repo.ListQuery{Offset: 0, Limit: 50}},
		{"筛选与上限", AccountQuery{Q: "bob", Status: "banned", Role: "admin", Size: 500},
			user_repo.ListQuery{Q: "bob", Status: consts.BAN, AdminOnly: true, Offset: 0, Limit: 100}},
		{"第三页", AccountQuery{Page: 3, Size: 10}, user_repo.ListQuery{Offset: 20, Limit: 10}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := accountFixture(t)
			r.users.EXPECT().ListForAdmin(gomock.Any(), c.want).Return(nil, int64(0), nil)

			page, err := New(nil, nil).Accounts(context.Background(), 7, c.q)
			require.NoError(t, err)
			assert.NotNil(t, page.Items, "空结果也必须是空切片而不是 nil")
			assert.Empty(t, page.Items)
			assert.Equal(t, int64(0), page.Total)
		})
	}
}

func TestAccounts_PropagatesRepositoryErrors(t *testing.T) {
	broken := errors.New("db down")
	r := accountFixture(t)
	r.users.EXPECT().ListForAdmin(gomock.Any(), gomock.Any()).Return(nil, int64(0), broken)

	_, err := New(nil, nil).Accounts(context.Background(), 7, AccountQuery{})
	assert.ErrorIs(t, err, broken)
}
