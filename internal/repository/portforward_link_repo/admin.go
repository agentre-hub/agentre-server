package portforward_link_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/portforward_link_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

// 后台端口转发清单（规格 2026-12-03「连接 · 端口转发」）：管理员要在一页里看到全站
// 每一条前缀的地址、所属账号、设备与创建时间，所以账号与设备的身份事实在同一条 SQL
// 里 JOIN 出来，不按行回查。
//
// 两个 LEFT JOIN 而不是 INNER：清单漏掉一行就等于那条前缀在后台永远关不掉。账号被删
// 时它的链接跟着删（admin_repo 的清理清单），设备也一样；LEFT JOIN 只是让「万一留下
// 了孤儿行」仍然可见、可关，缺的那一侧用 COALESCE 折成空串。

// AdminLinkQuery 是后台端口转发清单的分页窗口。Offset/Limit 由服务层夹好，仓储按收
// 到的值原样下推。
type AdminLinkQuery struct {
	Offset int
	Limit  int
}

// AdminLink 是后台端口转发清单的一行：链接本身加上所属账号与设备的名字。设备名是
// 原始列（自报名、备注名、指纹），生效名由调用方按 device_entity.EffectiveName 折出来
// ——那条回落规则只有一份。
type AdminLink struct {
	ID                int64
	Prefix            string
	UserID            int64
	DeviceID          int64
	Createtime        int64
	OwnerName         string
	OwnerEmail        string
	DeviceName        string
	DeviceDisplayName string
	DeviceFingerprint string
}

const adminLinkColumns = "port_forward_links.id, port_forward_links.prefix, " +
	"port_forward_links.user_id, port_forward_links.device_id, port_forward_links.createtime, " +
	"COALESCE(users.display_name,'') AS owner_name, COALESCE(users.email,'') AS owner_email, " +
	"COALESCE(devices.name,'') AS device_name, " +
	"COALESCE(devices.display_name,'') AS device_display_name, " +
	"COALESCE(devices.fingerprint,'') AS device_fingerprint"

func adminLinkScoped(ctx context.Context) *gorm.DB {
	return db.Ctx(ctx).Model(&portforward_link_entity.PortForwardLink{}).
		Joins("LEFT JOIN users ON users.id = port_forward_links.user_id").
		Joins("LEFT JOIN devices ON devices.id = port_forward_links.device_id")
}

// ListAll 按创建时间倒序交出后台端口转发清单的一页与整张表的条数。id 是次级排序，
// 同一毫秒创建的两条不会让分页在两次请求间换行。
func (r *repo) ListAll(ctx context.Context, q AdminLinkQuery) ([]*AdminLink, int64, error) {
	var total int64
	if err := adminLinkScoped(ctx).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	tx := adminLinkScoped(ctx).
		Select(adminLinkColumns).
		Order("port_forward_links.createtime DESC, port_forward_links.id DESC")
	if q.Limit > 0 {
		tx = tx.Limit(q.Limit)
	}
	if q.Offset > 0 {
		tx = tx.Offset(q.Offset)
	}
	var out []*AdminLink
	if err := tx.Scan(&out).Error; err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// CountAll 只数条数：概览的「端口转发」一格不需要任何一行的内容。
func (r *repo) CountAll(ctx context.Context) (int64, error) {
	var total int64
	if err := db.Ctx(ctx).Model(&portforward_link_entity.PortForwardLink{}).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// FindByID 按主键查一行，查不到返回 (nil, nil)。关闭链接时先用它取前缀（审计的对象名）。
func (r *repo) FindByID(ctx context.Context, id int64) (*portforward_link_entity.PortForwardLink, error) {
	return dbutil.FindOne[portforward_link_entity.PortForwardLink](db.Ctx(ctx).Where("id=?", id))
}

// DeleteByID 删掉一行，交回是否真的删到了。并发下另一次关闭可能已经删掉这一行，调用
// 方据此回滚同一事务里的审计——不为一次没发生的删除留下记录。
func (r *repo) DeleteByID(ctx context.Context, id int64) (bool, error) {
	res := db.Ctx(ctx).Where("id=?", id).Delete(&portforward_link_entity.PortForwardLink{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}
