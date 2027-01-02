package device_token_repo

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_token_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source device_token.go -destination mock_device_token_repo/mock_device_token.go

type DeviceTokenRepo interface {
	Create(ctx context.Context, e *device_token_entity.DeviceToken) error
	FindByHash(ctx context.Context, hash string) (*device_token_entity.DeviceToken, error)
	// FindByAccessHash 按 access token 摘要取行，查不到返回 (nil, nil)。
	FindByAccessHash(ctx context.Context, hash string) (*device_token_entity.DeviceToken, error)
	// FindLiveIssuedAt 取这台设备在 issuedAt 那一刻签发、还没被轮换或撤销的那一枚，查不到
	// 返回 (nil, nil)。
	FindLiveIssuedAt(ctx context.Context, deviceID, issuedAt int64) (*device_token_entity.DeviceToken, error)
	// Revoke 返回受影响行数，由 service 判读竞态结果。
	Revoke(ctx context.Context, id, nowMs int64) (int64, error)
	RevokeChain(ctx context.Context, deviceID, nowMs int64) error
	// RevokeAllForUser 作废该账号全部设备名下的令牌：refresh 的 revoked_at 与 access 的
	// access_expires_at 都要落，access 判定只看后者（封禁要立即断掉两种凭据）。
	RevokeAllForUser(ctx context.Context, userID, nowMs int64) error
	// DeleteByDevice 删掉一台设备名下的全部令牌行。
	DeleteByDevice(ctx context.Context, deviceID int64) error
	DeleteRevokedBefore(ctx context.Context, cutoffMs int64) error
}

var defaultRepo DeviceTokenRepo

func DeviceToken() DeviceTokenRepo          { return defaultRepo }
func RegisterDeviceToken(i DeviceTokenRepo) { defaultRepo = i }
func NewDeviceToken() DeviceTokenRepo       { return &repo{} }

type repo struct{}

func (r *repo) Create(ctx context.Context, e *device_token_entity.DeviceToken) error {
	if e.Createtime == 0 {
		e.Createtime = time.Now().UnixMilli()
	}
	return db.Ctx(ctx).Create(e).Error
}

func (r *repo) FindByHash(ctx context.Context, hash string) (*device_token_entity.DeviceToken, error) {
	return dbutil.FindOne[device_token_entity.DeviceToken](db.Ctx(ctx).Where("refresh_token_hash=?", hash))
}

// FindByAccessHash 走 uk_dtokens_access_hash 的等值查找。
func (r *repo) FindByAccessHash(ctx context.Context, hash string) (*device_token_entity.DeviceToken, error) {
	return dbutil.FindOne[device_token_entity.DeviceToken](db.Ctx(ctx).Where("access_token_hash=?", hash))
}

// FindLiveIssuedAt 走 idx_dtokens_device_active：一台设备未撤销的令牌只有寥寥几行。
func (r *repo) FindLiveIssuedAt(ctx context.Context, deviceID, issuedAt int64) (*device_token_entity.DeviceToken, error) {
	return dbutil.FindOne[device_token_entity.DeviceToken](
		db.Ctx(ctx).Where("device_id=? AND revoked_at=0 AND createtime=?", deviceID, issuedAt))
}

// Revoke 的 revoked_at=0 条件让并发轮换只有一个请求改到行。
func (r *repo) Revoke(ctx context.Context, id, nowMs int64) (int64, error) {
	res := db.Ctx(ctx).Model(&device_token_entity.DeviceToken{}).
		Where("id=? AND revoked_at=0", id).
		Update("revoked_at", nowMs)
	return res.RowsAffected, res.Error
}

func (r *repo) RevokeChain(ctx context.Context, deviceID, nowMs int64) error {
	return db.Ctx(ctx).Model(&device_token_entity.DeviceToken{}).
		Where("device_id=? AND revoked_at=0", deviceID).
		Update("revoked_at", nowMs).Error
}

// RevokeAllForUser 按设备归属圈定一个账号的全部令牌行。access_expires_at 取
// LEAST(原值, now)：已经过期的行不会被这一次写入延长，没过期的当场失效。
func (r *repo) RevokeAllForUser(ctx context.Context, userID, nowMs int64) error {
	devices := db.Ctx(ctx).Model(&device_entity.Device{}).Select("id").Where("user_id=?", userID)
	return db.Ctx(ctx).Model(&device_token_entity.DeviceToken{}).
		Where("device_id IN (?)", devices).
		UpdateColumns(map[string]any{
			"revoked_at":        nowMs,
			"access_expires_at": gorm.Expr("LEAST(access_expires_at, ?)", nowMs),
		}).Error
}

// DeleteByDevice 删掉一台设备名下的全部令牌行：重新激活一台已撤销的设备时，撤销前签发的
// access / refresh token 不得随设备复活。一台设备的行数只是它自己的轮换链，不必分批。
func (r *repo) DeleteByDevice(ctx context.Context, deviceID int64) error {
	return db.Ctx(ctx).Where("device_id=?", deviceID).Delete(&device_token_entity.DeviceToken{}).Error
}

// DeleteRevokedBefore 删掉满足
//
//	(revoked_at != 0 AND revoked_at < ?) OR refresh_expires_at < ?
//
// 的行,但拆成两条各自带索引的语句:OR 只要有一侧定位不了,整条就退化成全表扫;拆开之后
// 每一侧都是自己那条索引上的范围扫描(idx_dtokens_revoked 与 idx_dtokens_refresh_expiry)。
//
// 行集合与单条 OR 语句完全相同:同时满足两侧的行由第一条删走,第二条自然就找不到它了。
func (r *repo) DeleteRevokedBefore(ctx context.Context, cutoffMs int64) error {
	if _, err := dbutil.DeleteBatched(ctx, &device_token_entity.DeviceToken{}, "revoked_at != 0 AND revoked_at < ?", cutoffMs); err != nil {
		return err
	}
	_, err := dbutil.DeleteBatched(ctx, &device_token_entity.DeviceToken{}, "refresh_expires_at < ?", cutoffMs)
	return err
}
