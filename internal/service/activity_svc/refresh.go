package activity_svc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

const (
	// refreshInterval 是同一个账号两轮之间的最短间隔，各副本合计。
	refreshInterval = time.Minute
	// refreshBudget 是一轮的预算，短于间隔：同一个账号的两轮不会重叠。
	refreshBudget = 50 * time.Second
	// refreshGrace 是愿意等上一轮满一分钟的时长。开着的页面每分钟读一次，请求早到一点就
	// 放弃的话，它要两分钟才更新一次。
	refreshGrace = 5 * time.Second
	// refreshMachines 是这个副本同时在拉的机器数上限，refreshPerAccount 是其中一个账号能
	// 占的：一个账号的机器全卡住时，别的账号还排得上。
	refreshMachines   = 16
	refreshPerAccount = 4
	// notifyTimeout 是发一次通知的预算。
	notifyTimeout = 5 * time.Second
)

// refreshKeyPrefix 之后是账号 id。键在 = 这个账号这一分钟的一轮已经有副本认领。
const refreshKeyPrefix = "activity:usage_refresh:"

// UsageRefresher 在有人看用量时，到后台向账号的在线机器拉一轮 token 用量（规格
// 2026-12-22-token-usage「即时更新」）。
type UsageRefresher interface {
	// Trigger 立刻返回；同一个账号一分钟内各副本合计只拉一轮，多余的触发什么都不做。
	// 有机器的数字变了就通知这个账号打开着的页面。调用方先判过活跃统计开着。
	Trigger(ctx context.Context, userID int64)
	// Stop 取消正在跑的并等它们收尾，此后不再开新的。
	Stop(ctx context.Context)
}

type usageRefresher struct {
	puller func() (MachinePuller, bool)
	budget time.Duration
	slots  chan struct{}

	stopCtx context.Context
	cancel  context.CancelFunc
	rounds  sync.WaitGroup

	mu      sync.Mutex
	stopped bool
	// running 是这个副本上正在跑（或正在认领）的账号。
	running map[int64]struct{}
}

func newUsageRefresher(puller func() (MachinePuller, bool)) *usageRefresher {
	ctx, cancel := context.WithCancel(context.Background())
	return &usageRefresher{
		puller: puller, budget: refreshBudget, slots: make(chan struct{}, refreshMachines),
		stopCtx: ctx, cancel: cancel, running: map[int64]struct{}{},
	}
}

var defaultRefresher UsageRefresher = newUsageRefresher(DefaultMachinePuller)

// Refresher 取本进程那一份。
func Refresher() UsageRefresher { return defaultRefresher }

// SetRefresher 换掉默认实现，供测试注入。
func SetRefresher(r UsageRefresher) { defaultRefresher = r }

func (r *usageRefresher) Trigger(ctx context.Context, userID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, busy := r.running[userID]; busy || r.stopped {
		return
	}
	r.running[userID] = struct{}{}
	r.rounds.Go(func() {
		defer func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.running, userID)
		}()
		// 触发它的请求马上就结束：脱开它的取消与期限，只留日志上下文。
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.budget)
		defer cancel()
		defer context.AfterFunc(r.stopCtx, cancel)()
		if err := r.round(ctx, userID); err != nil {
			logger.Ctx(ctx).Warn("refresh token usage", zap.Int64("userId", userID), zap.Error(err))
		}
	})
}

func (r *usageRefresher) Stop(ctx context.Context) {
	r.mu.Lock()
	r.stopped = true
	r.mu.Unlock()
	r.cancel()
	done := make(chan struct{})
	go func() {
		r.rounds.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (r *usageRefresher) round(ctx context.Context, userID int64) error {
	puller, ok := r.puller()
	if !ok {
		return nil
	}
	if won, err := claimRefresh(ctx, userID); err != nil || !won {
		return err
	}
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}
	var (
		changed atomic.Bool
		mu      sync.Mutex
		errs    []error
		eg      errgroup.Group
	)
	eg.SetLimit(refreshPerAccount)
	for _, d := range devices {
		eg.Go(func() error {
			result, err := r.pull(ctx, puller, userID, d.Fingerprint)
			if result.TokensChanged {
				changed.Store(true)
			}
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, fmt.Errorf("machine %s: %w", d.Fingerprint, err))
			}
			return nil
		})
	}
	_ = eg.Wait() // 一台出错不影响其他机器，错误都收在 errs 里。
	if changed.Load() {
		NotifyUsageUpdated(ctx, userID)
	}
	return errors.Join(errs...)
}

// pull 等到一个名额再拉这台机器。
func (r *usageRefresher) pull(
	ctx context.Context, puller MachinePuller, userID int64, fingerprint string,
) (MachineResult, error) {
	select {
	case r.slots <- struct{}{}:
		defer func() { <-r.slots }()
	case <-ctx.Done():
		return MachineResult{}, ctx.Err()
	}
	return puller.PullTokens(ctx, userID, fingerprint)
}

// claimRefresh 认领这个账号的一轮。键不主动删，到期即下一分钟；上一轮只差 refreshGrace
// 以内就满一分钟时，等它满了再试一次。
func claimRefresh(ctx context.Context, userID int64) (bool, error) {
	key := fmt.Sprintf("%s%d", refreshKeyPrefix, userID)
	won, err := redis.Default().SetNX(ctx, key, "1", refreshInterval).Result()
	if err != nil || won {
		return won, err
	}
	left, err := redis.Default().PTTL(ctx, key).Result()
	if err != nil || left > refreshGrace {
		return false, err
	}
	select {
	case <-time.After(left + 10*time.Millisecond):
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return redis.Default().SetNX(ctx, key, "1", refreshInterval).Result()
}

// NotifyUsageUpdated 告诉这个账号打开着的控制台与桌面端：有新的 token 用量，重新来读。数字
// 已经落库，所以一轮的预算用完、或进程正在退出时也照发。
func NotifyUsageUpdated(ctx context.Context, userID int64) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notifyTimeout)
	defer cancel()
	accountchan_svc.BroadcastSignalBestEffort(ctx, userID, accountchan_svc.FrameTypeUsageUpdated)
}
