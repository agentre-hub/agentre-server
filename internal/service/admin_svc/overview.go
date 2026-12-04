package admin_svc

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"

	"github.com/agentre-hub/agentre-server/internal/buildinfo"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// 后台概览（规格 2026-12-03「概览」）：四个统计、客户端版本分布、服务状态。三块各读
// 各的数据，某一块取数失败只让那一块显示错误与重试，其余照常。

const (
	// overviewNewAccountWindow 是「7 天新增」的窗口：createtime 是 Unix 毫秒。
	overviewNewAccountWindow = 7 * 24 * time.Hour
	// 服务块里数据库与 Redis 的两格取值。
	overviewOK   = "ok"
	overviewDown = "down"
)

// AccountCounts 是概览「账号」一格：总数与 7 天新增。
type AccountCounts struct {
	Total int64
	New7d int64
}

// DeviceCounts 是概览「在线设备」一格：在线与总数（只数用户认得的机器设备，与控制台
// 设备页同一口径）。
type DeviceCounts struct {
	Online int64
	Total  int64
}

// OverviewStats 是概览第一块：四个统计。
type OverviewStats struct {
	Accounts AccountCounts
	Devices  DeviceCounts
	Forwards int64
	Banned   int64
}

// OverviewVersions 是概览「客户端版本」一块：版本检查开没开、最新发布与按设备类型分组
// 的版本台数（规格 2026-12-03「概览」）。
type OverviewVersions struct {
	ReleaseCheck bool
	Latest       LatestRelease
	Groups       []DeviceVersionCount
}

// ServiceEnv 是服务块要的两格部署期事实：公开地址与 GitHub 登录是否配好。它们留在配置
// 文件里（决策 10），由路由装配时从 ServerConfig 交进来——OAuth 的 client id / secret
// 与密钥本身从不经过这里，也永不进响应。
type ServiceEnv struct {
	PublicURL        string
	GithubConfigured bool
}

// ServiceKeyStatus 是加密密钥的状态：配没配、来自部署配置还是自动生成的文件、后者给出
// 文件路径（规格 2026-12-03「加密密钥」）。密钥与校验值都不在这里。
type ServiceKeyStatus struct {
	Configured bool
	Source     string
	File       string
}

// OverviewService 是概览「服务」一块：服务端版本、版本检查与最新发布、数据库与 Redis
// 状态、公开地址、加密密钥状态、旧密钥把数与 GitHub 登录。只有状态，没有任何密钥、
// 校验值或凭据（规格「隐私与安全」）。
type OverviewService struct {
	Version      string
	ReleaseCheck bool
	Latest       LatestRelease
	DB           string
	Redis        string
	PublicURL    string
	Key          ServiceKeyStatus
	OldKeys      int
	Github       bool
}

// Stats 交出概览的四个统计。在线设备 = 该机器在中继上的在线态，与控制台设备页同一判定。
// 中继的在线登记是按（账号, 指纹）存的，这里把全站机器拼成一批、一次 pipeline 问完，
// 往返次数与账号数无关。中继未装配或读不出时答离线，不让整块失败。
func (s *adminSvc) Stats(ctx context.Context) (OverviewStats, error) {
	sinceMs := time.Now().Add(-overviewNewAccountWindow).UnixMilli()
	counts, err := user_repo.User().CountsForAdmin(ctx, sinceMs)
	if err != nil {
		return OverviewStats{}, err
	}
	fingerprints, err := device_repo.Device().MachineFingerprints(ctx)
	if err != nil {
		return OverviewStats{}, err
	}
	forwards, err := portforward_link_repo.Link().CountAll(ctx)
	if err != nil {
		return OverviewStats{}, err
	}
	out := OverviewStats{
		Accounts: AccountCounts{Total: counts.Total, New7d: counts.New7d},
		Forwards: forwards,
		Banned:   counts.Banned,
	}
	var refs []relay_svc.DaemonRef
	for userID, list := range fingerprints {
		for _, fp := range list {
			refs = append(refs, relay_svc.DaemonRef{AccountID: userID, Fingerprint: fp})
		}
	}
	out.Devices.Total = int64(len(refs))
	for _, online := range daemonsOnline(ctx, refs) {
		if online {
			out.Devices.Online++
		}
	}
	return out, nil
}

// Versions 交出客户端版本分布与最新发布。没开版本检查时 latest 是未知（不标旧版本）。
func (s *adminSvc) Versions(ctx context.Context) (OverviewVersions, error) {
	versions, err := device_repo.Device().VersionCountsForAdmin(ctx)
	if err != nil {
		return OverviewVersions{}, err
	}
	out := OverviewVersions{
		ReleaseCheck: runtimesettings.Current().ReleaseEnabled,
		Latest:       latestRelease(ctx),
		Groups:       make([]DeviceVersionCount, 0, len(versions)),
	}
	for _, v := range versions {
		out.Groups = append(out.Groups, DeviceVersionCount{Kind: v.Kind, Version: v.Version, Count: v.Count})
	}
	return out, nil
}

// Service 交出概览「服务」一块。三样东西永远折成状态：密钥只报「已配置 + 来源 + 路径 +
// 旧钥把数」，GitHub 只报「配没配」，数据库与 Redis 只报连不连得上。
func (s *adminSvc) Service(ctx context.Context, env ServiceEnv) OverviewService {
	key, oldKeys := keyStatus()
	return OverviewService{
		Version:      buildinfo.Version,
		ReleaseCheck: runtimesettings.Current().ReleaseEnabled,
		Latest:       latestRelease(ctx),
		DB:           databaseHealth(ctx),
		Redis:        redisHealth(ctx),
		PublicURL:    env.PublicURL,
		Key:          key,
		OldKeys:      oldKeys,
		Github:       env.GithubConfigured,
	}
}

// keyStatus 把进程里装好的主密钥折成「配没配、来自哪里、旧钥几把」。没装 Cipher 就是
// 未配置——残留的来源与路径不算数（那是上一次启动留下的事实）。
func keyStatus() (ServiceKeyStatus, int) {
	cipher := providerkey.Default()
	if cipher == nil {
		return ServiceKeyStatus{}, 0
	}
	out := ServiceKeyStatus{Configured: true}
	source := providerkey.DefaultSource()
	out.Source = string(source.Kind)
	if source.Kind == providerkey.SourceFile {
		out.File = source.Path
	}
	return out, cipher.OldKeyCount()
}

// databaseHealth 与 /v1/healthz 同一判据（internal/controller/healthz_ctr）：连得上才
// 算 ok。连不上不是错误，是这一格的值。
func databaseHealth(ctx context.Context) string {
	sqlDB, err := db.Default().DB()
	if err != nil || sqlDB.PingContext(ctx) != nil {
		return overviewDown
	}
	return overviewOK
}

// redisHealth 同上，判据是 Redis 的 PING。
func redisHealth(ctx context.Context) string {
	client := redis.Default()
	if client == nil || client.Ping(ctx).Err() != nil {
		return overviewDown
	}
	return overviewOK
}
