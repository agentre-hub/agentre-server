package git_repo_svc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	pushLockKeyPrefix         = "git:push_lock:"
	accountQuotaLockKeyPrefix = "storage:quota_lock:"
	pushLockTTL               = 30 * time.Second
	pushLockRenewEvery        = 10 * time.Second
	pushLockPollEvery         = 80 * time.Millisecond
	pushLockMaxWait           = 30 * time.Second
)

var (
	// ErrPushLockTimeout 表示等待同一仓库的并发推送锁超时。
	ErrPushLockTimeout = errors.New("git push lock timeout")

	luaRenewLock = goredis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	return redis.call("pexpire", KEYS[1], ARGV[2])
end
return 0
`)

	luaReleaseLock = goredis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	return redis.call("del", KEYS[1])
end
return 0
`)
)

// PushLocker 跨副本串行化同一个仓库的 push 操作；读操作不加锁。
type PushLocker interface {
	Lock(ctx context.Context, repoID int64) (unlock func(), err error)
}

// AccountQuotaLocker 跨副本串行化同一账号的配额写入操作（附件上传与清理等）。
type AccountQuotaLocker interface {
	LockAccount(ctx context.Context, accountID int64) (unlock func(), err error)
}

type noopPushLocker struct{}

func (noopPushLocker) Lock(_ context.Context, _ int64) (func(), error) {
	return func() {}, nil
}

type redisPushLocker struct {
	rc *goredis.Client
}

func newRedisPushLocker(rc *goredis.Client) PushLocker {
	return &redisPushLocker{rc: rc}
}

func (l *redisPushLocker) Lock(ctx context.Context, repoID int64) (func(), error) {
	return l.lockKey(ctx, pushLockKeyPrefix+strconv.FormatInt(repoID, 10))
}

func (l *redisPushLocker) LockAccount(ctx context.Context, accountID int64) (func(), error) {
	return l.lockKey(ctx, accountQuotaLockKeyPrefix+strconv.FormatInt(accountID, 10))
}

func (l *redisPushLocker) lockKey(ctx context.Context, key string) (func(), error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	owner := hex.EncodeToString(buf)

	deadline := time.Now().Add(pushLockMaxWait)
	for {
		ok, err := l.rc.SetNX(ctx, key, owner, pushLockTTL).Result()
		if err != nil {
			return nil, err
		}
		if ok {
			break
		}
		if !time.Now().Before(deadline) {
			return nil, ErrPushLockTimeout
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(pushLockPollEvery):
		}
	}

	renewCtx, cancelRenew := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(pushLockRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-renewCtx.Done():
				return
			case <-ticker.C:
				if err := luaRenewLock.Run(renewCtx, l.rc, []string{key}, owner, pushLockTTL.Milliseconds()).Err(); err != nil {
					if renewCtx.Err() == nil {
						logger.Ctx(renewCtx).Warn("git_repo_svc: renew lock failed",
							zap.String("key", key), zap.Error(err))
					}
				}
			}
		}
	}()

	return func() {
		cancelRenew()
		<-done
		relCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = luaReleaseLock.Run(relCtx, l.rc, []string{key}, owner).Err()
	}, nil
}

func (s *gitRepoSvc) LockPush(ctx context.Context, repoID int64) (func(), error) {
	if s.locker == nil {
		return func() {}, nil
	}
	return s.locker.Lock(ctx, repoID)
}

// LockAccountQuota 串行化同一账号下消耗共享存储配额的并发写操作（例如并发上传多个附件）。
// 配置了 Redis 时跨副本加锁；无 Redis（单机或单测）时退回进程内按账号互斥锁。
func (s *gitRepoSvc) LockAccountQuota(ctx context.Context, accountID int64) (func(), error) {
	if al, ok := s.locker.(AccountQuotaLocker); ok {
		return al.LockAccount(ctx, accountID)
	}
	s.accountLocksMu.Lock()
	if s.accountLocks == nil {
		s.accountLocks = make(map[int64]*sync.Mutex)
	}
	mu, ok := s.accountLocks[accountID]
	if !ok {
		mu = &sync.Mutex{}
		s.accountLocks[accountID] = mu
	}
	s.accountLocksMu.Unlock()

	mu.Lock()
	return mu.Unlock, nil
}
