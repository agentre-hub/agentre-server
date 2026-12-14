package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
)

// 后台「用量」页（规格 2026-12-03「用量」）：全站合计与占用最多的账号，按需计算，
// 结果最多缓存 10 分钟，页面上显示统计时间。

const (
	// usageCacheKey 是全站用量的唯一缓存键：合计与排行来自同一次计算，不能分开缓存
	// 成两份互相矛盾的数字。键里的 v3 是审阅附件与仓库合并计入同一存储桶时换的。
	usageCacheKey = "admin_usage:totals:v3"
	// usageCacheTTL 是缓存能活多久的上界（规格：最多 10 分钟）。
	usageCacheTTL = 10 * time.Minute
	// usageTopAccounts 是「占用最多的账号」表的大小。
	usageTopAccounts = 20
)

// UsageIdentity 是排行里账号的三格身份事实。
type UsageIdentity struct {
	ID    int64
	Name  string
	Email string
}

// UsageAccount 是排行的一行：账号、三类字节（同步数据、保存的对话、托管仓库）与保存
// 的对话条数。数字口径与账号清单相同（同步数据 = 对象载荷 + 头像正文；保存的对话 =
// 已保存名单里的帧载荷；仓库 = 各托管仓库已核算的 size_bytes 之和）。
type UsageAccount struct {
	Account           UsageIdentity
	SyncBytes         int64
	SavedSessions     int64
	SavedSessionBytes int64
	GitBytes          int64
	TotalBytes        int64
}

// UsageView 是用量页的全部内容。ComputedAt 是这份数字算出来的时刻；命中缓存时保留
// 原值，页面据此显示「统计时间」。
type UsageView struct {
	ComputedAt        int64
	SyncBytes         int64
	SavedSessions     int64
	SavedSessionBytes int64
	GitBytes          int64
	TotalBytes        int64
	Top               []UsageAccount
}

// Usage 交出全站用量。先读缓存；读不到、读失败或内容解不开时现算，再把结果写回
// 缓存（写失败只记日志，不影响这次答复）。
func (s *adminSvc) Usage(ctx context.Context) (UsageView, error) {
	if cached, ok := cachedUsage(ctx); ok {
		return cached, nil
	}
	view, err := computeUsage(ctx)
	if err != nil {
		return UsageView{}, err
	}
	cacheUsage(ctx, view)
	return view, nil
}

// cachedUsage 读缓存。任何失败都当作未命中（ok=false），由调用方现算：缓存只是加速，
// 不能变成唯一数据源。
func cachedUsage(ctx context.Context) (UsageView, bool) {
	client := redis.Default()
	if client == nil {
		return UsageView{}, false
	}
	raw, err := client.Get(ctx, usageCacheKey).Bytes()
	if errors.Is(err, goredis.Nil) {
		return UsageView{}, false
	}
	if err != nil {
		logger.Ctx(ctx).Warn("admin_svc.Usage: 读用量缓存失败，改为现算", zap.Error(err))
		return UsageView{}, false
	}
	var view UsageView
	if err := json.Unmarshal(raw, &view); err != nil {
		logger.Ctx(ctx).Warn("admin_svc.Usage: 用量缓存内容解不开，改为现算", zap.Error(err))
		return UsageView{}, false
	}
	return view, true
}

// cacheUsage 把现算结果写回缓存；失败只记日志，这次答复照常。
func cacheUsage(ctx context.Context, view UsageView) {
	client := redis.Default()
	if client == nil {
		return
	}
	raw, err := json.Marshal(view)
	if err != nil {
		logger.Ctx(ctx).Warn("admin_svc.Usage: 用量结果编码失败，未写缓存", zap.Error(err))
		return
	}
	if err := client.Set(ctx, usageCacheKey, raw, usageCacheTTL).Err(); err != nil {
		logger.Ctx(ctx).Warn("admin_svc.Usage: 写用量缓存失败，不影响本次答复", zap.Error(err))
	}
}

// computeUsage 现算全站用量：合计与排行都来自按账号分组的全站查询，不逐个账号查。
func computeUsage(ctx context.Context) (UsageView, error) {
	usageRepo, ok := agent_session_repo.DurableFrame().(agent_session_repo.UsageRepo)
	if !ok {
		return UsageView{}, errors.New("admin_svc.Usage: 会话仓储不支持全站用量读取")
	}
	syncBytes, err := sync_repo.SyncObject().StorageBytesByAllUsers(ctx)
	if err != nil {
		return UsageView{}, err
	}
	savedBytes, err := usageRepo.SavedSessionBytesByAllUsers(ctx)
	if err != nil {
		return UsageView{}, err
	}
	savedSessions, err := usageRepo.SavedSessionCountAll(ctx)
	if err != nil {
		return UsageView{}, err
	}
	gitBytes, err := git_repo_repo.Usage().StorageBytesByAllUsers(ctx)
	if err != nil {
		return UsageView{}, err
	}
	if attUsage := attachment_repo.Usage(); attUsage != nil {
		attBytes, err := attUsage.StorageBytesByAllAccounts(ctx)
		if err != nil {
			return UsageView{}, err
		}
		for uid, b := range attBytes {
			gitBytes[uid] += b
		}
	}
	view := UsageView{
		ComputedAt:        time.Now().UnixMilli(),
		SyncBytes:         sumBytes(syncBytes),
		SavedSessions:     savedSessions,
		SavedSessionBytes: sumBytes(savedBytes),
		GitBytes:          sumBytes(gitBytes),
	}
	view.TotalBytes = view.SyncBytes + view.SavedSessionBytes + view.GitBytes
	top, err := topUsageAccounts(ctx, syncBytes, savedBytes, gitBytes)
	if err != nil {
		return UsageView{}, err
	}
	// 保存的对话是「条数与大小」（规格「用量」）：条数只按排行里这至多 20 个账号问。
	ids := make([]int64, len(top))
	for i, item := range top {
		ids[i] = item.Account.ID
	}
	counts, err := usageRepo.SavedSessionCountsByUsers(ctx, ids)
	if err != nil {
		return UsageView{}, err
	}
	for i := range top {
		top[i].SavedSessions = counts[top[i].Account.ID]
	}
	view.Top = top
	return view, nil
}

// topUsageAccounts 合并三份按账号分组的结果，按合计降序取前 20（同额按 id 升序，
// 两次计算的顺序不会飘），身份只按这至多 20 个账号读。
func topUsageAccounts(
	ctx context.Context, syncBytes, savedBytes, gitBytes map[int64]int64,
) ([]UsageAccount, error) {
	ids := make(map[int64]struct{}, len(syncBytes)+len(savedBytes)+len(gitBytes))
	for id := range syncBytes {
		ids[id] = struct{}{}
	}
	for id := range savedBytes {
		ids[id] = struct{}{}
	}
	for id := range gitBytes {
		ids[id] = struct{}{}
	}
	items := make([]UsageAccount, 0, len(ids))
	for id := range ids {
		syncB, savedB, gitB := syncBytes[id], savedBytes[id], gitBytes[id]
		if syncB == 0 && savedB == 0 && gitB == 0 {
			continue
		}
		items = append(items, UsageAccount{
			Account:           UsageIdentity{ID: id},
			SyncBytes:         syncB,
			SavedSessionBytes: savedB,
			GitBytes:          gitB,
			TotalBytes:        syncB + savedB + gitB,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].TotalBytes != items[j].TotalBytes {
			return items[i].TotalBytes > items[j].TotalBytes
		}
		return items[i].Account.ID < items[j].Account.ID
	})

	out := make([]UsageAccount, 0, usageTopAccounts)
	for _, item := range items {
		if len(out) == usageTopAccounts {
			break
		}
		u, err := user_repo.User().FindIgnoreStatus(ctx, item.Account.ID)
		if err != nil {
			return nil, err
		}
		if u == nil {
			continue
		}
		item.Account.Name = u.DisplayName
		item.Account.Email = u.Email
		out = append(out, item)
	}
	return out, nil
}

// sumBytes 把按账号分组的字节收成一个合计。
func sumBytes(byUser map[int64]int64) int64 {
	var total int64
	for _, bytes := range byUser {
		total += bytes
	}
	return total
}
