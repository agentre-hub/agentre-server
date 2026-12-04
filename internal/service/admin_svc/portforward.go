package admin_svc

import (
	"context"
	"strconv"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/portforward_link_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
)

// 后台「连接 · 端口转发」两件事（规格 2026-12-03「连接」）：全站前缀的一页清单，以及
// 关闭一条链接。关闭就是删掉那一行——转发域上的每一次请求都按前缀回查这一行
// （portforward_ctr.Host → portforward_svc.Links.FindByPrefix），所以已经打开的转发页在
// 下一个请求上就失效，没有缓存需要失效。

// PortForwardQuery 是后台端口转发清单的分页窗口。Page 从 1 开始；Size 为 0 取缺省
// （50），超过上限（100）按上限。
type PortForwardQuery struct {
	Page int
	Size int
}

// PortForwardAccount 是链接所属账号的三格身份事实。
type PortForwardAccount struct {
	ID    int64
	Name  string
	Email string
}

// PortForwardDevice 是链接所在的设备；Name 是生效的显示名（备注名 → 自报名 → 指纹
// 缩写），与设备页同一回落。
type PortForwardDevice struct {
	ID   int64
	Name string
}

// AdminPortForwardItem 是端口转发清单的一行：地址由 Prefix 与 BaseDomain 拼成，与
// portforward_svc.ForwardURL 同一口径。
type AdminPortForwardItem struct {
	ID        int64
	Prefix    string
	Account   PortForwardAccount
	Device    PortForwardDevice
	CreatedAt int64
}

// PortForwardPage 是清单的一页与整张表的条数。Enabled 为假时这个部署没有设置端口转发
// 域名，页面据此显示「端口转发未开启」；条目照实交回，页面自己决定是否渲染。
type PortForwardPage struct {
	Enabled    bool
	BaseDomain string
	Items      []AdminPortForwardItem
	Total      int64
}

const (
	defaultPortForwardPageSize = 50
	maxPortForwardPageSize     = 100
)

// PortForwards 交出后台端口转发清单的一页（规格 2026-12-03「连接 · 端口转发」）。
func (s *adminSvc) PortForwards(ctx context.Context, q PortForwardQuery) (PortForwardPage, error) {
	page, size := portForwardPaging(q.Page, q.Size)
	rows, total, err := portforward_link_repo.Link().ListAll(ctx, portforward_link_repo.AdminLinkQuery{
		Offset: (page - 1) * size,
		Limit:  size,
	})
	if err != nil {
		return PortForwardPage{}, err
	}
	domain := portforward_svc.PortForwardDomain()
	out := PortForwardPage{
		Enabled:    domain != "",
		BaseDomain: domain,
		Items:      make([]AdminPortForwardItem, 0, len(rows)),
		Total:      total,
	}
	for _, row := range rows {
		out.Items = append(out.Items, AdminPortForwardItem{
			ID:     row.ID,
			Prefix: row.Prefix,
			Account: PortForwardAccount{
				ID: row.UserID, Name: row.OwnerName, Email: row.OwnerEmail,
			},
			Device: PortForwardDevice{
				ID: row.DeviceID,
				// 显示名只有一条回落规则（实体上的 EffectiveName），这里不重写一遍。
				Name: (&device_entity.Device{
					Name: row.DeviceName, DisplayName: row.DeviceDisplayName,
					Fingerprint: row.DeviceFingerprint,
				}).EffectiveName(),
			},
			CreatedAt: row.Createtime,
		})
	}
	return out, nil
}

// ClosePortForward 关闭一条端口转发链接：删掉那一行，审计与删除在同一个事务里（决策
// 17：记不下就不删）。并发下另一次关闭已经把行删掉时删除是 0 行，事务回滚、这次答
// 404——不为一次没有发生的删除留一条日志。
func (s *adminSvc) ClosePortForward(ctx context.Context, actor Actor, linkID int64) error {
	link, err := portforward_link_repo.Link().FindByID(ctx, linkID)
	if err != nil {
		return err
	}
	if link == nil {
		return i18n.NewNotFoundError(ctx, code.NotFound)
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.audit.Record(txCtx, audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionCloseForward,
			ObjectType: audit_svc.ObjectPortForward,
			ObjectID:   strconv.FormatInt(link.ID, 10),
			ObjectName: forwardAddress(link.Prefix),
		}); err != nil {
			return err
		}
		deleted, err := portforward_link_repo.Link().DeleteByID(txCtx, linkID)
		if err != nil {
			return err
		}
		if !deleted {
			return i18n.NewNotFoundError(ctx, code.NotFound)
		}
		return nil
	})
}

// forwardAddress 拼出审计对象名：有转发域时是完整地址 <前缀>.<转发域>，没有时退回前缀
// 本身（不写一个半截地址）。
func forwardAddress(prefix string) string {
	if domain := portforward_svc.PortForwardDomain(); domain != "" {
		return prefix + "." + domain
	}
	return prefix
}

func portForwardPaging(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = defaultPortForwardPageSize
	}
	if size > maxPortForwardPageSize {
		size = maxPortForwardPageSize
	}
	return page, size
}
