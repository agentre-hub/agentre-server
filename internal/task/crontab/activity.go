package crontab

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/activity_svc"
)

// roundBudget 是整轮的预算，必须早于 task.go 里 9 分钟的周期锁到期：即使有机器卡在
// 自己的预算上不肯让出来，这一轮也要先于下一轮的锁到期返回——否则 cago 的
// cron.New() 没有 SkipIfStillRunning，超期的这一轮会跟下一轮同时在跑，重复拨同一批
// 机器。var 而不是 const：测试要把它压到毫秒级去逼出「预算到期就不再拨号」这件事。
var roundBudget = 8 * time.Minute

// machineConcurrency 是同时在拨的机器数上限。中继和握手都不是免费的，拨号次数不该
// 随账号数、设备数无限堆叠；八台之外的机器排队等一个名额释放。var 而不是 const：
// 测试要把它压到 1 去做出「预算耗尽后排在后面的那台一次都不被拨」这个确定的时序。
var machineConcurrency = 8

// PullActivityRollups 周期性地从每台在线机器拉一份日滚存（规格 2026-08-28，RPC 56）。
//
// 「拉谁」在这里：开着活跃统计开关的账号，名下每一台还没被撤销的机器。「拉什么、
// 落哪儿、从哪一天开始」全在 activity_svc.Pull 里——包括再判一次开关，因为这一轮的
// 名单是在轮子开头读的，用户可能在中途关掉它。
//
// 没装配镜像的部署直接跳过：那不是故障，日志里也不该每个周期留一条（同
// ReconcileSessionMirrors）。
func PullActivityRollups(ctx context.Context) error {
	puller, ok := activity_svc.DefaultMachinePuller()
	if !ok {
		return nil
	}
	if err := (activityRound{puller: puller, notify: activity_svc.NotifyUsageUpdated}).run(ctx); err != nil {
		logger.Ctx(ctx).Error("pull activity rollups", zap.Error(err))
		return err
	}
	return nil
}

// activityRound 是一轮拉取。
type activityRound struct {
	puller activity_svc.MachinePuller
	// notify 告诉一个账号打开着的页面：用量有新数字。
	notify func(ctx context.Context, userID int64)
}

// run 跑一轮：开着开关的账号，名下每一台在线的机器各拉一次，最多 machineConcurrency
// 台同时在途，整轮不超过 roundBudget。
//
// 一台机器出错不打断整轮：错误逐台收集、一并上交，由调用方记一条日志（照
// mirror_svc.Reconciler.Reconcile）。离线**不算错误**——它回来时下一轮自然被拉到，
// 而这段时间的历史一直躺在它自己机器上，不会因为这一轮没问到就丢。
//
// 设备清单按这一整批账号一次批量读取（要求 13；仓储内按块分条发 IN）：批量之后「这个
// 账号的名单单独读不出来，其他账号照跑」这件事不再成立——任一块失败，这一批就整体读
// 不出来，因此清单读取本身出错时函数提前返回，不再进入拨号阶段。
//
// token 用量变了的账号，在整轮结束时各通知一次。
func (r activityRound) run(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, roundBudget)
	defer cancel()

	userIDs, err := user_repo.Settings().ListEnabledUserIDs(ctx)
	if err != nil {
		return fmt.Errorf("list accounts with activity stats enabled: %w", err)
	}
	if len(userIDs) == 0 {
		// 一个账号都没开：这是默认状态，日志里不该每个周期留一条。
		return nil
	}
	devicesByUser, err := device_repo.Device().ListActiveByUsers(ctx, userIDs)
	if err != nil {
		return fmt.Errorf("list machines: %w", err)
	}

	var (
		mu       sync.Mutex
		errs     []error
		machines int
		pulled   int
		offline  int
		changed  = map[int64]struct{}{}
	)
	eg, egCtx := errgroup.WithContext(ctx)
	eg.SetLimit(machineConcurrency)

outer:
	for _, userID := range userIDs {
		for _, d := range devicesByUser[userID] {
			if !d.IsActive() {
				// 撤销的意思正是「这台机器不再代表这个账号」。
				continue
			}
			select {
			case <-egCtx.Done():
				// 整轮预算已经到期：排在后面、还没轮到的机器一次都不拨。
				break outer
			default:
			}
			userID, fingerprint := userID, d.Fingerprint
			eg.Go(func() error {
				if egCtx.Err() != nil {
					// 等这个名额释放的这段时间里预算到期了：宁可不拨，也不要用一个
					// 已经过期的截止时间去拨一台新机器。
					return nil
				}
				mu.Lock()
				machines++
				mu.Unlock()
				result, err := r.puller.PullAll(egCtx, userID, fingerprint)
				mu.Lock()
				if result.TokensChanged {
					changed[userID] = struct{}{}
				}
				switch {
				case err != nil:
					errs = append(errs, fmt.Errorf("account %d machine %s: %w", userID, fingerprint, err))
				case result.Offline:
					offline++
				default:
					pulled++
				}
				mu.Unlock()
				return nil
			})
		}
	}
	_ = eg.Wait() // 收集的错误都在 errs 里，各机器的 goroutine 本身从不回错误。
	for userID := range changed {
		r.notify(ctx, userID)
	}

	logger.Ctx(ctx).Info("crontab.PullActivityRollups: pass finished",
		zap.Int("accounts", len(userIDs)), zap.Int("machines", machines),
		zap.Int("pulled", pulled), zap.Int("offline", offline),
		zap.Int("failed", len(errs)))
	return errors.Join(errs...)
}
