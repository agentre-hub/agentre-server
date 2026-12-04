package admin_svc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/buildinfo"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo/mock_portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/release_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 概览（规格 2026-12-03「概览」）：四个统计、客户端版本分布、服务状态。三块各自
// 取数，某一块失败只影响那一块。

type overviewRepos struct {
	*accountRepos
	links *mock_portforward_link_repo.MockPortForwardLinkRepo
}

// overviewFixture 在账号清单那份桩之上补上端口转发链接仓储。
func overviewFixture(t *testing.T) *overviewRepos {
	t.Helper()
	r := accountFixture(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	links := mock_portforward_link_repo.NewMockPortForwardLinkRepo(ctrl)
	portforward_link_repo.RegisterLink(links)
	t.Cleanup(func() { portforward_link_repo.RegisterLink(nil) })
	return &overviewRepos{accountRepos: r, links: links}
}

// setReleaseEnabled 换掉运行设置里的版本检查开关，用例结束后还原。
func setReleaseEnabled(t *testing.T, enabled bool) {
	t.Helper()
	prev := runtimesettings.Current()
	next := prev
	next.ReleaseEnabled = enabled
	runtimesettings.Set(next)
	t.Cleanup(func() { runtimesettings.Set(prev) })
}

// healthyDependencies 装配一台连得上的库（sqlmock）与 Redis（miniredis），并把库设成
// 进程默认：概览的 db / redis 两格与 /v1/healthz 是同一判据，直接探这两个默认单例。
func healthyDependencies(t *testing.T) (*miniredis.Miniredis, sqlmock.Sqlmock) {
	t.Helper()
	mini := testutils.Redis(t)
	_, gormDB, mock := testutils.Database(t)
	db.SetDefault(gormDB)
	return mini, mock
}

// testKey 造一把 32 字节的 base64 主密钥。
func testKey(b byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(b), 32)))
}

// setEncryptionKeys 把一套真的主密钥装进进程（概览要报「已配置 / 来源 / 旧密钥把数」），
// 用例结束后还原成用例开始前的那份。
func setEncryptionKeys(t *testing.T, current string, old ...string) *providerkey.Keys {
	t.Helper()
	keys, err := providerkey.ParseKeys(current, old...)
	require.NoError(t, err)
	prevCipher, prevSource := providerkey.Default(), providerkey.DefaultSource()
	providerkey.SetDefault(keys.Cipher(providerkey.PurposeProviderAPIKey))
	t.Cleanup(func() {
		providerkey.SetDefault(prevCipher)
		providerkey.SetDefaultSource(prevSource)
	})
	return keys
}

// Given 两个账号共三台在线机器；Then 账号三格、设备在线/总数、端口转发条数与封禁数
// 都来自各自的读，7 天边界是「现在 - 7×24 小时」的毫秒。
func TestStats_CountsAccountsDevicesForwardsAndBanned(t *testing.T) {
	r := overviewFixture(t)
	presence := &fakePresence{online: map[int64]map[string]bool{
		7: {"fp-a": true, "fp-b": false},
		9: {"fp-c": true},
	}}
	relay_svc.SetDefault(presence)

	before := time.Now().Add(-7 * 24 * time.Hour).UnixMilli()
	var gotSince int64
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, sinceMs int64) (user_repo.AdminUserCounts, error) {
			gotSince = sinceMs
			return user_repo.AdminUserCounts{Total: 120, New7d: 9, Banned: 4}, nil
		})
	r.devices.EXPECT().MachineFingerprints(gomock.Any()).Return(map[int64][]string{
		7: {"fp-a", "fp-b"},
		9: {"fp-c"},
	}, nil)
	r.links.EXPECT().CountAll(gomock.Any()).Return(int64(5), nil)

	got, err := Admin().Stats(context.Background())
	require.NoError(t, err)
	after := time.Now().Add(-7 * 24 * time.Hour).UnixMilli()
	assert.Equal(t, OverviewStats{
		Accounts: AccountCounts{Total: 120, New7d: 9},
		Devices:  DeviceCounts{Online: 2, Total: 3},
		Forwards: 5,
		Banned:   4,
	}, got)
	assert.Equal(t, 1, presence.calls, "全站在线态一次问完，往返次数与账号数无关")
	assert.GreaterOrEqual(t, gotSince, before, "7 天边界不该比「现在 - 7 天」更早")
	assert.LessOrEqual(t, gotSince, after, "7 天边界不该比「现在 - 7 天」更晚")
}

// 中继没装配（或 Redis 抖动）时在线态一律答离线：在线数只是概览的一格，不该让整块失败。
func TestStats_GivenRelayUnavailable_ThenNobodyOnline(t *testing.T) {
	r := overviewFixture(t)
	relay_svc.SetDefault(nil)
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).
		Return(user_repo.AdminUserCounts{Total: 3}, nil)
	r.devices.EXPECT().MachineFingerprints(gomock.Any()).
		Return(map[int64][]string{7: {"fp-a", "fp-b"}}, nil)
	r.links.EXPECT().CountAll(gomock.Any()).Return(int64(0), nil)

	got, err := Admin().Stats(context.Background())
	require.NoError(t, err)
	assert.Equal(t, DeviceCounts{Online: 0, Total: 2}, got.Devices)
}

// 没有设备时在线与总数都是 0，不是「没读到」。
func TestStats_GivenNoDevices_ThenZero(t *testing.T) {
	r := overviewFixture(t)
	relay_svc.SetDefault(&fakePresence{})
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).Return(user_repo.AdminUserCounts{}, nil)
	r.devices.EXPECT().MachineFingerprints(gomock.Any()).Return(nil, nil)
	r.links.EXPECT().CountAll(gomock.Any()).Return(int64(0), nil)

	got, err := Admin().Stats(context.Background())
	require.NoError(t, err)
	assert.Equal(t, OverviewStats{}, got)
}

// 某一块的读失败就把错误交上去（控制器据此只让那一块显示错误与重试）。
func TestStats_GivenRepoError_ThenFails(t *testing.T) {
	broken := errors.New("库读不出来")

	r := overviewFixture(t)
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).Return(user_repo.AdminUserCounts{}, broken)
	_, err := Admin().Stats(context.Background())
	assert.ErrorIs(t, err, broken)

	r = overviewFixture(t)
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).Return(user_repo.AdminUserCounts{}, nil)
	r.devices.EXPECT().MachineFingerprints(gomock.Any()).Return(nil, broken)
	_, err = Admin().Stats(context.Background())
	assert.ErrorIs(t, err, broken)

	r = overviewFixture(t)
	r.users.EXPECT().CountsForAdmin(gomock.Any(), gomock.Any()).Return(user_repo.AdminUserCounts{}, nil)
	r.devices.EXPECT().MachineFingerprints(gomock.Any()).Return(nil, nil)
	r.links.EXPECT().CountAll(gomock.Any()).Return(int64(0), broken)
	_, err = Admin().Stats(context.Background())
	assert.ErrorIs(t, err, broken)
}

// Given 开了版本检查、有一份已知的最新发布；Then 版本分布按 kind/version 原样带出，
// release_check 与 latest 都报出来。
func TestVersions_GroupsAndLatestRelease(t *testing.T) {
	r := overviewFixture(t)
	setReleaseEnabled(t, true)
	setRelease(t, &fakeRelease{latest: release_svc.Latest{Version: "0.9.5"}, found: true})
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return([]device_repo.AdminVersionCount{
		{Kind: "desktop", Version: "0.9.4", Count: 2},
		{Kind: "agentred", Version: "0.9.5", Count: 3},
	}, nil)

	got, err := Admin().Versions(context.Background())
	require.NoError(t, err)
	assert.True(t, got.ReleaseCheck)
	assert.Equal(t, LatestRelease{Known: true, Version: "0.9.5"}, got.Latest)
	assert.Equal(t, []DeviceVersionCount{
		{Kind: "desktop", Version: "0.9.4", Count: 2},
		{Kind: "agentred", Version: "0.9.5", Count: 3},
	}, got.Groups)
}

// 没开版本检查时不标旧版本：release_check=false、latest 是未知（发布服务把「关着」
// 折成 found=false），版本分布照常列出。
func TestVersions_GivenReleaseCheckOff_ThenLatestUnknown(t *testing.T) {
	r := overviewFixture(t)
	setReleaseEnabled(t, false)
	setRelease(t, &fakeRelease{found: false})
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, nil)

	got, err := Admin().Versions(context.Background())
	require.NoError(t, err)
	assert.False(t, got.ReleaseCheck)
	assert.Equal(t, LatestRelease{}, got.Latest)
	assert.NotNil(t, got.Groups, "没有设备时 groups 是 []，不是 null")
}

func TestVersions_GivenRepoError_ThenFails(t *testing.T) {
	r := overviewFixture(t)
	broken := errors.New("库读不出来")
	r.devices.EXPECT().VersionCountsForAdmin(gomock.Any()).Return(nil, broken)

	_, err := Admin().Versions(context.Background())
	assert.ErrorIs(t, err, broken)
}

// Given 主密钥来自部署配置、还留着一把旧钥，库与 Redis 都连得上，GitHub 登录配好了；
// Then 服务块逐格报出事实（版本、最新发布、db/redis、公开地址、密钥来源、旧钥把数、
// GitHub），而响应里没有一个字是密钥、校验值或 OAuth 凭据。
func TestService_ReportsDeploymentFactsWithoutAnySecret(t *testing.T) {
	healthyDependencies(t)
	setReleaseEnabled(t, true)
	setRelease(t, &fakeRelease{latest: release_svc.Latest{Version: "0.9.5"}, found: true})
	current, old := testKey('a'), testKey('b')
	keys := setEncryptionKeys(t, current, old)
	providerkey.SetDefaultSource(providerkey.Source{Kind: providerkey.SourceConfig})

	prevVersion := buildinfo.Version
	buildinfo.Version = "1.4.2"
	t.Cleanup(func() { buildinfo.Version = prevVersion })

	got := Admin().Service(context.Background(), ServiceEnv{
		PublicURL: "https://app.example.com", GithubConfigured: true,
	})
	assert.Equal(t, OverviewService{
		Version:      "1.4.2",
		ReleaseCheck: true,
		Latest:       LatestRelease{Known: true, Version: "0.9.5"},
		DB:           "ok",
		Redis:        "ok",
		PublicURL:    "https://app.example.com",
		Key:          ServiceKeyStatus{Configured: true, Source: "config"},
		OldKeys:      1,
		Github:       true,
	}, got)

	// 硬性约束（规格「隐私与安全」）：这一格只有状态，没有密钥、校验值或任何凭据。
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	for name, secret := range map[string]string{
		"当前密钥": current, "旧密钥": old, "密钥校验值": keys.CheckValue(),
	} {
		assert.NotContains(t, string(raw), secret, "服务块不该带出%s", name)
	}
}

// 密钥是首次启动自动生成的文件时，来源报 file 并给出路径；路径之外什么都不给。
func TestService_GivenGeneratedKeyFile_ThenSourceFileWithPath(t *testing.T) {
	healthyDependencies(t)
	setReleaseEnabled(t, false)
	setRelease(t, &fakeRelease{found: false})
	setEncryptionKeys(t, testKey('a'))
	providerkey.SetDefaultSource(providerkey.Source{
		Kind: providerkey.SourceFile, Path: "/var/lib/agentre/data/secret.key",
	})

	got := Admin().Service(context.Background(), ServiceEnv{})
	assert.False(t, got.ReleaseCheck)
	assert.Equal(t, LatestRelease{}, got.Latest)
	assert.Equal(t, ServiceKeyStatus{
		Configured: true, Source: "file", File: "/var/lib/agentre/data/secret.key",
	}, got.Key)
	assert.Equal(t, 0, got.OldKeys)
	assert.False(t, got.Github)
	assert.Empty(t, got.PublicURL)
}

// 没配密钥（也没装 Cipher）时只报「未配置」：残留的来源与路径都不该被当成已配置。
func TestService_GivenNoKeyConfigured_ThenNotConfiguredWithoutSource(t *testing.T) {
	healthyDependencies(t)
	setRelease(t, &fakeRelease{})
	prevCipher, prevSource := providerkey.Default(), providerkey.DefaultSource()
	providerkey.SetDefault(nil)
	providerkey.SetDefaultSource(providerkey.Source{
		Kind: providerkey.SourceFile, Path: "/var/lib/agentre/data/secret.key",
	})
	t.Cleanup(func() {
		providerkey.SetDefault(prevCipher)
		providerkey.SetDefaultSource(prevSource)
	})

	got := Admin().Service(context.Background(), ServiceEnv{})
	assert.Equal(t, ServiceKeyStatus{}, got.Key)
	assert.Equal(t, 0, got.OldKeys)
}

// 库或 Redis 连不上时对应那格是 down，其余照常（与 /v1/healthz 同一判据）。
func TestService_GivenDatabaseAndRedisDown_ThenBothDown(t *testing.T) {
	mini, mock := healthyDependencies(t)
	setRelease(t, &fakeRelease{})
	mini.Close()
	sqlDB, err := db.Default().DB()
	require.NoError(t, err)
	mock.ExpectClose()
	require.NoError(t, sqlDB.Close())

	got := Admin().Service(context.Background(), ServiceEnv{PublicURL: "https://app.example.com"})
	assert.Equal(t, "down", got.DB)
	assert.Equal(t, "down", got.Redis)
	assert.Equal(t, "https://app.example.com", got.PublicURL)
}
