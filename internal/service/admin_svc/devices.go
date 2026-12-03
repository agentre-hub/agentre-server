package admin_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/release_svc"
)

// DeviceQuery 是后台设备清单的筛选条件与分页窗口（规格 2026-12-03「设备」）。Page 从
// 1 开始；Size 为 0 取缺省（50），超过上限（100）按上限。Kind/Status 是 HTTP 的取值，
// 空串表示全部。
type DeviceQuery struct {
	Q       string
	Kind    string
	Status  string
	Version string
	Page    int
	Size    int
}

// DeviceOwner 是设备所属账号的三格身份事实。
type DeviceOwner struct {
	ID    int64
	Name  string
	Email string
}

// AdminDeviceItem 是设备清单的一行。Name 与账号详情里那台设备同一个回落（备注名 →
// 自报名 → 指纹缩写）；Online 与账号详情同一判定（中继在线态）。
type AdminDeviceItem struct {
	ID         int64
	Name       string
	Kind       string
	Platform   string
	Version    string
	Owner      DeviceOwner
	Online     bool
	LastSeenAt int64
	CreatedAt  int64
}

// DeviceVersionCount 是一种设备类型下一个版本的台数。
type DeviceVersionCount struct {
	Kind    string
	Version string
	Count   int64
}

// LatestRelease 是最新发布版本。Known=false 涵盖「没开版本检查」「还没有过一次成功
// 拉取」「读缓存失败」——三种情形都不标旧版本（规格 2026-12-03「概览」）。
type LatestRelease struct {
	Known   bool
	Version string
}

// DevicePage 是设备清单的一页、筛选后的总数，以及整页共用的版本分布与最新发布。
type DevicePage struct {
	Items    []AdminDeviceItem
	Total    int64
	Versions []DeviceVersionCount
	Latest   LatestRelease
}

const (
	defaultDevicePageSize = 50
	maxDevicePageSize     = 100
	// adminDevicePresenceCap 是带在线态筛选时一次读进内存的设备行数硬上限。在线态在
	// Redis 里，SQL 筛不了，只能把其余筛选条件的行读出来、解析在线态后再筛；不封顶
	// 就等于一次请求把一个部署的全部设备读进内存。超过就回 400 让管理员先缩小范围，
	// 而不是悄悄只筛前几千行、给一个看着正常的错答案。
	adminDevicePresenceCap = 5000
)

// Devices 交出后台设备清单的一页（规格 2026-12-03「设备」）。版本分布与最新发布不
// 跟着筛选条件走：页面上要用完整的版本列表做筛选项，标旧版本也要看全站的最新发布。
func (s *adminSvc) Devices(ctx context.Context, q DeviceQuery) (DevicePage, error) {
	page, size := devicePaging(q.Page, q.Size)
	versions, err := device_repo.Device().VersionCountsForAdmin(ctx)
	if err != nil {
		return DevicePage{}, err
	}
	out := DevicePage{
		Items:    []AdminDeviceItem{},
		Versions: make([]DeviceVersionCount, 0, len(versions)),
		Latest:   latestRelease(ctx),
	}
	for _, v := range versions {
		out.Versions = append(out.Versions, DeviceVersionCount{
			Kind: v.Kind, Version: v.Version, Count: v.Count,
		})
	}

	repoQuery := device_repo.AdminDeviceQuery{Q: q.Q, Kind: q.Kind, Version: q.Version}
	if q.Status == "" {
		total, err := device_repo.Device().CountForAdmin(ctx, repoQuery)
		if err != nil {
			return DevicePage{}, err
		}
		repoQuery.Offset = (page - 1) * size
		repoQuery.Limit = size
		rows, err := device_repo.Device().ListForAdmin(ctx, repoQuery)
		if err != nil {
			return DevicePage{}, err
		}
		out.Total = total
		out.Items = adminDeviceItems(ctx, rows)
		return out, nil
	}

	// 在线/离线筛选：见 adminDevicePresenceCap，整批读入后内存里筛与分页。
	repoQuery.Limit = adminDevicePresenceCap + 1
	rows, err := device_repo.Device().ListForAdmin(ctx, repoQuery)
	if err != nil {
		return DevicePage{}, err
	}
	if len(rows) > adminDevicePresenceCap {
		return DevicePage{}, i18n.NewError(ctx, code.AdminDeviceFilterTooWide)
	}
	wantOnline := q.Status == "online"
	kept := make([]AdminDeviceItem, 0, len(rows))
	for _, item := range adminDeviceItems(ctx, rows) {
		if item.Online == wantOnline {
			kept = append(kept, item)
		}
	}
	out.Total = int64(len(kept))
	out.Items = deviceWindow(kept, page, size)
	return out, nil
}

// adminDeviceItems 把仓储行映射成清单行，并按账号批量问一次中继在线态（与账号详情
// 同一口径：一个账号一批指纹，往返次数与台数无关）。
func adminDeviceItems(ctx context.Context, rows []*device_repo.AdminDevice) []AdminDeviceItem {
	byUser := make(map[int64][]string, len(rows))
	for _, row := range rows {
		byUser[row.UserID] = append(byUser[row.UserID], row.Fingerprint)
	}
	online := make(map[int64][]bool, len(byUser))
	for userID, fingerprints := range byUser {
		online[userID] = daemonsOnlineFlags(ctx, userID, fingerprints)
	}
	seen := make(map[int64]int, len(byUser))
	out := make([]AdminDeviceItem, 0, len(rows))
	for _, row := range rows {
		i := seen[row.UserID]
		seen[row.UserID] = i + 1
		out = append(out, AdminDeviceItem{
			ID: row.ID,
			// 显示名只有一条回落规则（实体上的 EffectiveName），这里不重写一遍。
			Name: (&device_entity.Device{
				Name: row.Name, DisplayName: row.DisplayName, Fingerprint: row.Fingerprint,
			}).EffectiveName(),
			Kind:       row.Kind,
			Platform:   row.Platform,
			Version:    row.Version,
			Owner:      DeviceOwner{ID: row.UserID, Name: row.OwnerName, Email: row.OwnerEmail},
			Online:     i < len(online[row.UserID]) && online[row.UserID][i],
			LastSeenAt: row.LastSeenAt,
			CreatedAt:  row.Createtime,
		})
	}
	return out
}

// latestRelease 读最新发布；未装配、没开版本检查、读失败都折成 known=false——这一列
// 只是标旧版本用的，不该拖垮整页（与在线态同一条 fail-open 习惯）。
func latestRelease(ctx context.Context) LatestRelease {
	svc := release_svc.Release()
	if svc == nil {
		return LatestRelease{}
	}
	latest, found, err := svc.Latest(ctx)
	if err != nil || !found {
		return LatestRelease{}
	}
	return LatestRelease{Known: true, Version: latest.Version}
}

func devicePaging(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = defaultDevicePageSize
	}
	if size > maxDevicePageSize {
		size = maxDevicePageSize
	}
	return page, size
}

// deviceWindow 在内存里取一页；越界时是空切片而不是 nil（答复里 items 永远是数组）。
func deviceWindow(items []AdminDeviceItem, page, size int) []AdminDeviceItem {
	start := (page - 1) * size
	if start >= len(items) {
		return []AdminDeviceItem{}
	}
	end := start + size
	if end > len(items) {
		end = len(items)
	}
	return items[start:end]
}
