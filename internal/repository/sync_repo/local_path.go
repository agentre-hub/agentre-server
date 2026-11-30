package sync_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

//go:generate mockgen -source local_path.go -destination mock_sync_repo/mock_local_path.go

type SyncLocalPathRepo interface {
	// ReplaceSnapshot 用整份快照替换某台设备的本机路径清单：上报组没有删除时间，
	// 删除靠「这次快照里没有它」生效。它**不自己开事务**，落在 ctx 里那条连接上：
	// 调用方（sync_svc.ReportLocalPaths）把路径替换与默认设备清除放在同一个事务里，
	// 两者要么都生效要么都不生效。
	ReplaceSnapshot(ctx context.Context, userID, deviceID int64, items []*sync_entity.DeviceLocalPath) error
	// DeleteByDevice 删除某台设备名下全部本机路径记录（R18：设备记录被删除时，
	// 它的上报清单一并消失）。device_id 是全局自增主键，天然只属于一个账号，
	// 不需要再传 user_id 校验归属。
	DeleteByDevice(ctx context.Context, deviceID int64) error
	// ListByDevice 取某台设备上报的整份本机路径清单，供设备展开页判断
	// 「这台机器上哪些项目已配置」——只看归属，不对外暴露路径正文（R19）。
	ListByDevice(ctx context.Context, userID, deviceID int64) ([]*sync_entity.DeviceLocalPath, error)
}

var defaultLocalPath SyncLocalPathRepo

func SyncLocalPath() SyncLocalPathRepo          { return defaultLocalPath }
func RegisterSyncLocalPath(i SyncLocalPathRepo) { defaultLocalPath = i }
func NewSyncLocalPath() SyncLocalPathRepo       { return &localPathRepo{} }

type localPathRepo struct{}

// ReplaceSnapshot 的清空与重写必须同处一个事务：中途失败会让服务端的清单空掉，而
// 上报组没有版本号可以判断「这份清单是不是残缺的」。这个事务由调用方开——它同时要
// 清默认设备，两件事全有或全无；加锁次序也归调用方（orgwrite.WithTx 先锁账号序列那一
// 行）。这里若再调 Transaction，gorm 只在已开的事务里套一个 SAVEPOINT，那既不是另一个
// 事务边界，也不是这段代码想要的「独立提交或回滚」。
func (r *localPathRepo) ReplaceSnapshot(
	ctx context.Context, userID, deviceID int64, items []*sync_entity.DeviceLocalPath,
) error {
	if err := db.Ctx(ctx).Where("user_id=? AND device_id=?", userID, deviceID).
		Delete(&sync_entity.DeviceLocalPath{}).Error; err != nil {
		return err
	}
	if len(items) == 0 {
		return nil
	}
	return db.Ctx(ctx).Create(items).Error
}

func (r *localPathRepo) DeleteByDevice(ctx context.Context, deviceID int64) error {
	return db.Ctx(ctx).Where("device_id=?", deviceID).Delete(&sync_entity.DeviceLocalPath{}).Error
}

func (r *localPathRepo) ListByDevice(ctx context.Context, userID, deviceID int64) ([]*sync_entity.DeviceLocalPath, error) {
	var out []*sync_entity.DeviceLocalPath
	if err := db.Ctx(ctx).Where("user_id=? AND device_id=?", userID, deviceID).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}
