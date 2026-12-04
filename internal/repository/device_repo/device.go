package device_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source device.go -destination mock_device_repo/mock_device.go

type DeviceRepo interface {
	Find(ctx context.Context, id int64) (*device_entity.Device, error)
	FindByFingerprint(ctx context.Context, userID int64, fingerprint string) (*device_entity.Device, error)
	Upsert(ctx context.Context, d *device_entity.Device) error
	Touch(ctx context.Context, id, nowMs int64) error
	// TouchLastSeen 把 last_seen_at 推进到 nowMs，只进不退（WHERE last_seen_at < nowMs）：
	// 多副本各自在连接连上 / 断开时写，迟到的旧时间戳不会把较新的值写回去。命中 0 行
	// （护栏挡下、或设备已不存在）不是错误。
	TouchLastSeen(ctx context.Context, id, nowMs int64) error
	// UpdateVersion 按新值刷新这台设备的 version。调用方（mirror_svc，镜像握手成功后）
	// 自己先比过当前值才决定要不要调它——这条方法本身不做条件判断，直接写。
	UpdateVersion(ctx context.Context, id int64, version string, nowMs int64) error
	// UpdateDisplayName 写这台设备的账号级备注名（空串 = 清空，回落到设备自报名）。
	// 归属由调用方（device_svc.Rename）判过才落到这里；这条 UPDATE 只按 id 写。
	UpdateDisplayName(ctx context.Context, id int64, displayName string, nowMs int64) error
	Revoke(ctx context.Context, id, nowMs int64) error
	// ListActiveChildren 列出由 parentID 这台桌面代签、仍在用的 cli 子设备。
	ListActiveChildren(ctx context.Context, parentID int64) ([]*device_entity.Device, error)
	ListByUser(ctx context.Context, userID int64) ([]*device_entity.Device, error)
	// ListActiveByUsers 一次查一批账号的在用设备，含义与逐个调用 ListByUser 相同
	// （同样的 status=ACTIVE 过滤、同样按 last_seen_at DESC 排序），只是把发往数据库
	// 的往返次数从「账号数」摊平成「每 listByUsersBatchSize 个账号一条 SELECT」——
	// activity 定时任务按批读取账号名单时用它，不再为每个账号各发一条 SELECT。任一块
	// 失败整批返回错误。
	ListActiveByUsers(ctx context.Context, userIDs []int64) (map[int64][]*device_entity.Device, error)
	// StatsByUsers 一次给出这些账号各自的在用设备数与最后在线时间（按账号分组的
	// 一条查询）。账号清单不能为每一行各查一次。
	StatsByUsers(ctx context.Context, userIDs []int64) (map[int64]DeviceStats, error)
	// FingerprintsByUsers 一次给出这些账号各自在用设备的指纹，供账号清单按账号问
	// 中继在线态。与 StatsByUsers 同一口径（status=ACTIVE）。
	FingerprintsByUsers(ctx context.Context, userIDs []int64) (map[int64][]string, error)
	// ListForAdmin 交出后台设备清单的一页：只列用户认得的机器设备（desktop /
	// agentred），带所属账号，最新在线在前（规格 2026-12-03「设备」）。
	ListForAdmin(ctx context.Context, q AdminDeviceQuery) ([]*AdminDevice, error)
	// CountForAdmin 与 ListForAdmin 同一段筛选条件下的总台数（不带分页窗口）。
	CountForAdmin(ctx context.Context, q AdminDeviceQuery) (int64, error)
	// VersionCountsForAdmin 交出全站在用机器设备按 (kind, version) 分组的台数，供
	// 设备页与概览标出旧版本。
	VersionCountsForAdmin(ctx context.Context) ([]AdminVersionCount, error)
	// MachineFingerprints 一次交出全站在用机器设备的指纹，按账号分组。概览要数「在线
	// 几台」，而在线态在中继（Redis）里、只能按账号一批一批问，所以先把这层分组做好。
	MachineFingerprints(ctx context.Context) (map[int64][]string, error)
}

// DeviceStats 是一个账号的设备聚合：在用设备数与最后在线时间（Unix 毫秒）。
type DeviceStats struct {
	Count         int64 `gorm:"column:device_count"`
	MaxLastSeenAt int64 `gorm:"column:max_last_seen_at"`
}

var defaultRepo DeviceRepo

func Device() DeviceRepo          { return defaultRepo }
func RegisterDevice(i DeviceRepo) { defaultRepo = i }
func NewDevice() DeviceRepo       { return &repo{} }

type repo struct{}

func (r *repo) Find(ctx context.Context, id int64) (*device_entity.Device, error) {
	return dbutil.FindOne[device_entity.Device](db.Ctx(ctx).Where("id=?", id))
}

// FindByFingerprint 按 (user_id, fingerprint) 查一台设备，查不到返回 (nil, nil)。
func (r *repo) FindByFingerprint(ctx context.Context, userID int64, fp string) (*device_entity.Device, error) {
	return dbutil.FindOne[device_entity.Device](db.Ctx(ctx).Where("user_id=? AND fingerprint=?", userID, fp))
}

// Upsert 按 (user_id, fingerprint) 落库：走 uk_devices_user_fingerprint 的
// ON DUPLICATE KEY UPDATE 由数据库原子裁决。devices 上只有这一个唯一键，所以这条
// 语句命中的必然是它——多唯一键的表不能这么写（见 sync_repo.Save）。
//
// MySQL 没有 RETURNING，所以写入后在同一事务内读回最终行来填充 d：命中已有设备时
// 拿到的是它原来的 id 与 createtime。
//
// 不写成「先按 (user_id, fingerprint) 查、再 Save/Create」：那是先查后写，两个已授权的
// device_code 共用同一 (user_id, fingerprint) 并发换取时会双双查空、双双 INSERT，
// 竞败方撞唯一索引，拿到的是一个唯一约束错误（映射成 500）而不是任何约定的 OAuth 错误。
//
// createtime 不在赋值列里：命中已有设备时保留它首次注册的时间。
func (r *repo) Upsert(ctx context.Context, d *device_entity.Device) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "fingerprint"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"name", "kind", "platform", "version", "parent_device_id",
				"last_seen_at", "status", "updatetime",
			}),
		}).Create(d).Error; err != nil {
			return err
		}
		final := &device_entity.Device{}
		if err := tx.Where("user_id=? AND fingerprint=?", d.UserID, d.Fingerprint).First(final).Error; err != nil {
			return err
		}
		*d = *final
		return nil
	})
}

func (r *repo) Touch(ctx context.Context, id, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_entity.Device{}).Where("id=?", id).
		Updates(map[string]interface{}{"last_seen_at": nowMs, "updatetime": nowMs}).Error
}

func (r *repo) TouchLastSeen(ctx context.Context, id, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_entity.Device{}).Where("id=? AND last_seen_at < ?", id, nowMs).
		Updates(map[string]interface{}{"last_seen_at": nowMs, "updatetime": nowMs}).Error
}

func (r *repo) UpdateVersion(ctx context.Context, id int64, version string, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_entity.Device{}).Where("id=?", id).
		Updates(map[string]interface{}{"version": version, "updatetime": nowMs}).Error
}

// UpdateDisplayName 只动 display_name 与 updatetime：name 是那台机器下一次 claim 要
// 覆盖的自报名，改备注名不能碰它；last_seen_at 同理——改个名字不是一次「它刚刚还在」。
func (r *repo) UpdateDisplayName(ctx context.Context, id int64, displayName string, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_entity.Device{}).Where("id=?", id).
		Updates(map[string]interface{}{"display_name": displayName, "updatetime": nowMs}).Error
}

func (r *repo) Revoke(ctx context.Context, id, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_entity.Device{}).Where("id=?", id).
		Updates(map[string]interface{}{"status": consts.DELETE, "updatetime": nowMs}).Error
}

func (r *repo) ListByUser(ctx context.Context, userID int64) ([]*device_entity.Device, error) {
	var out []*device_entity.Device
	if err := db.Ctx(ctx).Where("user_id=? AND status=?", userID, consts.ACTIVE).
		Order("last_seen_at DESC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// listByUsersBatchSize 是 ListActiveByUsers 一条 IN 里的账号数上限。账号清单没有上限，
// 占位符数量要封顶；与 sync_repo 批量读写同一个块大小。
const listByUsersBatchSize = 500

// ListActiveByUsers 按块发 `user_id IN`。同一个账号只落在一块里，块内按 last_seen_at
// 排序因此就是它的完整排序。
func (r *repo) ListActiveByUsers(ctx context.Context, userIDs []int64) (map[int64][]*device_entity.Device, error) {
	out := make(map[int64][]*device_entity.Device, len(userIDs))
	for start := 0; start < len(userIDs); start += listByUsersBatchSize {
		var rows []*device_entity.Device
		if err := db.Ctx(ctx).Where("user_id IN ? AND status=?",
			userIDs[start:min(start+listByUsersBatchSize, len(userIDs))], consts.ACTIVE).
			Order("last_seen_at DESC").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, d := range rows {
			out[d.UserID] = append(out[d.UserID], d)
		}
	}
	return out, nil
}

func (r *repo) ListActiveChildren(ctx context.Context, parentID int64) ([]*device_entity.Device, error) {
	var out []*device_entity.Device
	if err := db.Ctx(ctx).Where("parent_device_id=? AND status=?", parentID, consts.ACTIVE).
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// StatsByUsers 一条 GROUP BY 读完一页账号的设备数与最后在线。已撤销的设备不算：
// 它们既不该计进「有几台」，也不该把最后在线顶到撤销之前。
func (r *repo) StatsByUsers(ctx context.Context, userIDs []int64) (map[int64]DeviceStats, error) {
	if len(userIDs) == 0 {
		return map[int64]DeviceStats{}, nil
	}
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		DeviceStats
	}
	if err := db.Ctx(ctx).Model(&device_entity.Device{}).
		Select("user_id, COUNT(*) AS device_count, MAX(last_seen_at) AS max_last_seen_at").
		Where("user_id IN ? AND status=?", userIDs, consts.ACTIVE).
		Group("user_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]DeviceStats, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.DeviceStats
	}
	return out, nil
}

// FingerprintsByUsers 一条按账号取指纹，在线态由调用方按账号一次问中继。
func (r *repo) FingerprintsByUsers(ctx context.Context, userIDs []int64) (map[int64][]string, error) {
	if len(userIDs) == 0 {
		return map[int64][]string{}, nil
	}
	var rows []struct {
		UserID      int64  `gorm:"column:user_id"`
		Fingerprint string `gorm:"column:fingerprint"`
	}
	if err := db.Ctx(ctx).Model(&device_entity.Device{}).
		Select("user_id, fingerprint").
		Where("user_id IN ? AND status=?", userIDs, consts.ACTIVE).
		Order("last_seen_at DESC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64][]string, len(rows))
	for _, row := range rows {
		out[row.UserID] = append(out[row.UserID], row.Fingerprint)
	}
	return out, nil
}
