package sync_repo

import (
	"context"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

// PurgeAccount 按账号删同步数据。实体表走 dbutil.DeleteBatched（与 DeleteTombstonesBefore
// 同一形状，DELETE 语句里没有载荷）；本文件不自己取 gorm 会话，守卫据此放行
// sync_objects / sync_avatars。分批不缩短调用方事务持锁的时间，管的是单条语句扫过的范围。
func (r *stateRepo) PurgeAccount(ctx context.Context, userID int64) error {
	for _, entity := range []any{&sync_entity.SyncObject{}, &sync_entity.SyncAvatar{}, &sync_entity.DeviceSyncState{}} {
		if _, err := dbutil.DeleteBatched(ctx, entity, "user_id=?", userID); err != nil {
			return err
		}
	}
	if err := deleteAccountSeq(ctx, userID); err != nil {
		return err
	}
	_, err := dbutil.DeleteBatched(ctx, &sync_entity.DeviceLocalPath{}, "user_id=?", userID)
	return err
}
