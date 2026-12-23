package plugin_ui_svc

import (
	"context"
	"strconv"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/google/uuid"
	goredis "github.com/redis/go-redis/v9"
)

const (
	accountLockKeyPrefix = "plugin:source_lock:"
	accountLockPollEvery = 200 * time.Millisecond
	// accountLockGrace 覆盖时间上限到期后结束子进程与清理临时文件的时间。
	accountLockGrace = 30 * time.Second
)

var releaseAccountLock = goredis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	return redis.call("del", KEYS[1])
end
return 0
`)

// lockAccount 跨副本取得账号的独占权，一直等到 ctx 结束。持有者最多用 maxHold，锁的寿命
// 比它长，因此不需要续期；副本中途退出时锁自行过期。
func lockAccount(ctx context.Context, userID int64, maxHold time.Duration) (unlock func(), err error) {
	rc := redis.Default()
	key := accountLockKeyPrefix + strconv.FormatInt(userID, 10)
	owner := uuid.NewString()
	for {
		ok, err := rc.SetNX(ctx, key, owner, maxHold+accountLockGrace).Result()
		if err != nil {
			return nil, err
		}
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(accountLockPollEvery):
		}
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = releaseAccountLock.Run(ctx, rc, []string{key}, owner).Err()
	}, nil
}
