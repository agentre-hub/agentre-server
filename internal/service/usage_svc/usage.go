// Package usage_svc 算账号的 token 用量与账单（规格 2026-12-22-token-usage「读取」）。数字来自
// 各台机器上报的日滚存（activity_svc 负责拉取与落库）；答复的形状、次序、折叠与舍入归共享
// 契约 syncwire/usage.go，模型名整理、取价与金额归 usagekit。桌面端算「本机」用同一套规则。
package usage_svc

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/activity_svc"
)

// UsageSvc 只读。每次读取都用已有的数字立刻作答，同时触发一次后台拉取
// （activity_svc.Refresher）。没开启活跃统计时答 UsageNotEnabled，也不触发。
type UsageSvc interface {
	// Overview 的 usageRange 是 syncwire.UsageRange*，认不出时是 InvalidParameter。
	Overview(ctx context.Context, userID int64, usageRange string) (*syncwire.UsageOverviewAnswer, error)
	// Bill 的 month 是 YYYY-MM，空 = 本月；写法不对或晚于本月时是 InvalidParameter。
	Bill(ctx context.Context, userID int64, month string) (*syncwire.UsageBillAnswer, error)
}

type usageSvc struct{ now func() time.Time }

// New 构造默认实现。
func New() UsageSvc { return &usageSvc{now: time.Now} }

var defaultSvc = New()

// Usage 取默认服务。
func Usage() UsageSvc { return defaultSvc }

// SetDefault 换掉默认实现；controller 与路由测试用它注入桩。
func SetDefault(s UsageSvc) { defaultSvc = s }

// today 是 server 时区里的今天，与存着的日界同一套。
func (s *usageSvc) today() string {
	_, loc := activitystats.ServerZone()
	return s.now().In(loc).Format(time.DateOnly)
}

// snapshot 在同一个只读快照里读完一份答复要的全部数字：答复来自几条查询，中间落下的一次
// 拉取会让它们彼此对不上。没开启统计时不调用 read，交回 false。
func snapshot(ctx context.Context, userID int64, read func(ctx context.Context) error) (enabled bool, err error) {
	err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		ctx := db.WithContextDB(ctx, tx)
		settings, err := user_repo.Settings().Get(ctx, userID)
		if err != nil || !settings.ActivityStatsEnabled {
			return err
		}
		enabled = true
		return read(ctx)
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return enabled, err
}

var errTotalTooLarge = errors.New("usage_svc: token total does not fit in int64")

// sumByDims 按维度求和，并确认全部格子的总和装得进 int64：每一格都不是负数，所以此后对它们
// 的任何部分求和都不会溢出。单价最高是每个 token 1 分钱，以分计的金额因此也装得下。
func sumByDims(
	ctx context.Context, q activity_repo.DailyQuery, dims ...activity_repo.Dim,
) ([]*activity_entity.TokenDailyBucket, error) {
	rows, err := activity_repo.TokenDaily().SumByDims(ctx, q, dims...)
	if err != nil {
		return nil, err
	}
	left := int64(math.MaxInt64)
	for _, b := range rows {
		for _, cell := range []int64{
			b.InputTokens, b.OutputTokens, b.CacheReadTokens, b.CacheWrite5mTokens, b.CacheWrite1hTokens,
		} {
			if cell > left {
				return nil, errTotalTooLarge
			}
			left -= cell
		}
	}
	return rows, nil
}

func tokensOf(b *activity_entity.TokenDailyBucket) syncwire.UsageTokens {
	return syncwire.UsageTokens{
		Input: b.InputTokens, Output: b.OutputTokens,
		CacheRead: b.CacheReadTokens, CacheWrite: b.CacheWrite5mTokens + b.CacheWrite1hTokens,
	}
}

func addTokens(a, b syncwire.UsageTokens) syncwire.UsageTokens {
	return syncwire.UsageTokens{
		Input: a.Input + b.Input, Output: a.Output + b.Output,
		CacheRead: a.CacheRead + b.CacheRead, CacheWrite: a.CacheWrite + b.CacheWrite,
	}
}

func totalTokens(t syncwire.UsageTokens) int64 {
	return t.Input + t.Output + t.CacheRead + t.CacheWrite
}

// refresh 触发一次后台拉取：读到的是已有的数字，新的到了会另行通知。
func refresh(ctx context.Context, userID int64) { activity_svc.Refresher().Trigger(ctx, userID) }
