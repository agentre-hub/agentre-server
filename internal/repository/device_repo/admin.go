package device_repo

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
)

// AdminDeviceQuery 是后台设备清单的筛选条件与分页窗口（规格 2026-12-03「设备」）。
// 空串表示不按这一格过滤；Offset/Limit 由服务层夹好，仓储按收到的值原样下推。
type AdminDeviceQuery struct {
	// Q 匹配设备自报名、账号级备注名或所属账号邮箱（LIKE，通配符会被转义成字面量）。
	Q string
	// Kind 是设备类型（desktop / agentred）。
	Kind string
	// Version 是客户端版本，精确匹配。
	Version string
	Offset  int
	Limit   int
}

// AdminDevice 是后台设备清单的一行：设备本身加上所属账号的两格身份事实。
type AdminDevice struct {
	ID          int64
	UserID      int64
	Name        string
	DisplayName string
	Kind        string
	Platform    string
	Version     string
	Fingerprint string
	LastSeenAt  int64
	Createtime  int64
	OwnerName   string
	OwnerEmail  string
}

// AdminVersionCount 是一种设备类型下一个版本的台数。
type AdminVersionCount struct {
	Kind    string `gorm:"column:kind"`
	Version string `gorm:"column:version"`
	Count   int64  `gorm:"column:device_count"`
}

// machineKinds 是用户认得的机器设备，与 device_entity.RunsSessions 同一组（那一份是
// 判定，这里只是把它翻成 SQL 的 IN 列表；加一种能跑会话的 kind 时两处一起改）。
var machineKinds = []string{device_entity.KindDesktop, device_entity.KindAgentred}

const adminDeviceColumns = "devices.id, devices.user_id, devices.name, devices.display_name, " +
	"devices.kind, devices.platform, devices.version, devices.fingerprint, " +
	"devices.last_seen_at, devices.createtime, users.display_name AS owner_name, " +
	"users.email AS owner_email"

// adminScoped 把清单与总数共用的筛选条件拼成同一段 WHERE：只数在用的机器设备，
// 已撤销的设备与 cli 子设备都不进后台清单。
func adminScoped(ctx context.Context, q AdminDeviceQuery) *gorm.DB {
	tx := db.Ctx(ctx).Model(&device_entity.Device{}).
		Joins("JOIN users ON users.id = devices.user_id").
		Where("devices.status=? AND devices.kind IN ?", consts.ACTIVE, machineKinds)
	if q.Q != "" {
		// MySQL 的 LIKE 默认以反斜杠为转义符：先把用户输入里的 \ % _ 变成字面量，
		// 搜索框里敲的 % 才是「百分号」而不是「匹配任何东西」。
		pattern := "%" + escapeLike(q.Q) + "%"
		tx = tx.Where("(devices.name LIKE ? OR devices.display_name LIKE ? OR users.email LIKE ?)",
			pattern, pattern, pattern)
	}
	if q.Kind != "" {
		tx = tx.Where("devices.kind=?", q.Kind)
	}
	if q.Version != "" {
		tx = tx.Where("devices.version=?", q.Version)
	}
	return tx
}

// ListForAdmin 按 last_seen_at 倒序交出后台设备清单的一页；id 是次级排序，同一时刻
// 的最后在线不会让分页在两次请求间换行。
func (r *repo) ListForAdmin(ctx context.Context, q AdminDeviceQuery) ([]*AdminDevice, error) {
	tx := adminScoped(ctx, q).
		Select(adminDeviceColumns).
		Order("devices.last_seen_at DESC, devices.id DESC")
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var out []*AdminDevice
	if err := tx.Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) CountForAdmin(ctx context.Context, q AdminDeviceQuery) (int64, error) {
	var total int64
	if err := adminScoped(ctx, q).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// VersionCountsForAdmin 一条 GROUP BY 读完版本分布。已撤销的设备不算，cli 子设备也
// 不算：它们不是用户升级的那台机器。
func (r *repo) VersionCountsForAdmin(ctx context.Context) ([]AdminVersionCount, error) {
	var out []AdminVersionCount
	if err := db.Ctx(ctx).Model(&device_entity.Device{}).
		Select("kind, version, COUNT(*) AS device_count").
		Where("status=? AND kind IN ?", consts.ACTIVE, machineKinds).
		Group("kind, version").
		Order("kind, version").
		Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// MachineFingerprints 一条查询取出全站在用机器设备的 (账号, 指纹)。与 VersionCountsForAdmin
// 同一口径：已撤销的设备与 cli 子设备都不算——它们不是用户升级、也不常驻中继的那台机器。
func (r *repo) MachineFingerprints(ctx context.Context) (map[int64][]string, error) {
	var rows []struct {
		UserID      int64  `gorm:"column:user_id"`
		Fingerprint string `gorm:"column:fingerprint"`
	}
	if err := db.Ctx(ctx).Model(&device_entity.Device{}).
		Select("user_id, fingerprint").
		Where("status=? AND kind IN ?", consts.ACTIVE, machineKinds).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64][]string, len(rows))
	for _, row := range rows {
		out[row.UserID] = append(out[row.UserID], row.Fingerprint)
	}
	return out, nil
}

// escapeLike 转义 LIKE 里三个有特殊含义的字符；反斜杠必须先转，否则会把后面刚加上
// 的转义符再转一遍。
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
