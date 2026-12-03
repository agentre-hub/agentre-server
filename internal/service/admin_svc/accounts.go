package admin_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/consts"

	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// AccountQuery 是后台账号清单的筛选条件与分页窗口。Page 从 1 开始；Size 为 0 取
// 缺省（50），超过上限（100）按上限。Status/Role 是 HTTP 的取值，空串表示全部。
type AccountQuery struct {
	Q      string
	Status string
	Role   string
	Page   int
	Size   int
}

// AccountLastOnline 是账号的「设备最后在线」（规格 2026-12-03 决策 16）：有设备在中继
// 上就是在线（此时 At 为 nil，因为在线期间 last_seen_at 不刷新）；否则是各设备
// last_seen_at 的最大值；没有设备时两者都是零值。
type AccountLastOnline struct {
	Online bool
	At     *int64
}

// AccountItem 是账号清单的一行，服务层自己的形状。
type AccountItem struct {
	ID           int64
	Name         string
	Email        string
	AvatarURL    string
	Status       string
	IsAdmin      bool
	Self         bool
	DeviceCount  int64
	StorageBytes int64
	LastOnline   AccountLastOnline
	CreatedAt    int64
}

// AccountPage 是账号清单的一页与过滤后的总数。
type AccountPage struct {
	Items []AccountItem
	Total int64
}

// daemonPresenceBatch 是账号清单对中继在线态的全部需要：一个账号一批指纹。与设备
// 列表同一个窄接口，只有真实实现答得了批量。
type daemonPresenceBatch interface {
	DaemonsOnline(ctx context.Context, accountID int64, fingerprints []string) ([]bool, error)
}

// Accounts 交出后台账号清单的一页（规格 2026-12-03「账号」）。计数、字节与在线态都是
// 按页批量读的：每页至多一次用户查询、一次管理员名单、两条设备聚合、两条存储聚合，
// 外加每个有设备的账号一次在线态读取。
func (s *adminSvc) Accounts(ctx context.Context, actorID int64, q AccountQuery) (AccountPage, error) {
	page, size := q.Page, q.Size
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = defaultAccountPageSize
	}
	if size > maxAccountPageSize {
		size = maxAccountPageSize
	}
	users, total, err := user_repo.User().ListForAdmin(ctx, user_repo.ListQuery{
		Q:         q.Q,
		Status:    accountStatusFilter(q.Status),
		AdminOnly: q.Role == "admin",
		Offset:    (page - 1) * size,
		Limit:     size,
	})
	if err != nil {
		return AccountPage{}, err
	}
	out := AccountPage{Items: make([]AccountItem, 0, len(users)), Total: total}
	if len(users) == 0 {
		return out, nil
	}

	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	adminIDs, err := user_repo.Admin().ListIDs(ctx)
	if err != nil {
		return AccountPage{}, err
	}
	admins := make(map[int64]bool, len(adminIDs))
	for _, id := range adminIDs {
		admins[id] = true
	}
	stats, err := device_repo.Device().StatsByUsers(ctx, ids)
	if err != nil {
		return AccountPage{}, err
	}
	fingerprints, err := device_repo.Device().FingerprintsByUsers(ctx, ids)
	if err != nil {
		return AccountPage{}, err
	}
	syncBytes, err := sync_repo.SyncObject().StorageBytesByUsers(ctx, ids)
	if err != nil {
		return AccountPage{}, err
	}
	savedBytes, err := agent_session_repo.DurableFrame().SavedSessionBytesByUsers(ctx, ids)
	if err != nil {
		return AccountPage{}, err
	}

	for _, u := range users {
		st := stats[u.ID]
		last := AccountLastOnline{}
		if accountOnline(ctx, u.ID, fingerprints[u.ID]) {
			last.Online = true
		} else if st.Count > 0 {
			at := st.MaxLastSeenAt
			last.At = &at
		}
		out.Items = append(out.Items, AccountItem{
			ID:           u.ID,
			Name:         u.DisplayName,
			Email:        u.Email,
			AvatarURL:    u.AvatarURL,
			Status:       accountStatus(u.Status),
			IsAdmin:      admins[u.ID],
			Self:         u.ID == actorID,
			DeviceCount:  st.Count,
			StorageBytes: syncBytes[u.ID] + savedBytes[u.ID],
			LastOnline:   last,
			CreatedAt:    u.Createtime,
		})
	}
	return out, nil
}

const (
	defaultAccountPageSize = 50
	maxAccountPageSize     = 100
)

// accountStatusFilter 把 HTTP 的状态取值翻成 users.status；不认识的值（绑定已经挡过）
// 当「全部」。
func accountStatusFilter(status string) int {
	switch status {
	case "active":
		return consts.ACTIVE
	case "banned":
		return consts.BAN
	default:
		return 0
	}
}

// accountStatus 把 users.status 翻成 HTTP 的取值。列表只区分正常与已封禁。
func accountStatus(status int) string {
	if status == consts.BAN {
		return "banned"
	}
	return "active"
}

// accountOnline 读一个账号的设备在线态：任一台在线即在线。读不出来按离线对待
// （fail-open），与设备列表同一条习惯——在线态只是列表的增强列。
func accountOnline(ctx context.Context, accountID int64, fingerprints []string) bool {
	if len(fingerprints) == 0 {
		return false
	}
	batch, ok := relay_svc.Default().(daemonPresenceBatch)
	if !ok {
		return false
	}
	online, _ := batch.DaemonsOnline(ctx, accountID, fingerprints)
	for _, ok := range online {
		if ok {
			return true
		}
	}
	return false
}
