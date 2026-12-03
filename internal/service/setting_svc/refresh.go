package setting_svc

import (
	"context"
	"errors"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	// versionKey 是「设置被改过几次」的版本号；轮询它就能发现别的副本的保存，
	// 不依赖通知有没有送到。
	versionKey = "runtime_settings:version"
	// settingsChannel 是保存后立即广播的频道，让其它副本不用等下一次轮询。
	settingsChannel = "runtime_settings"
)

// Refresh 在后台保持设置最新：收到通知就重载，同时每个轮询周期比一次版本号
// （通知丢失、Redis 重连都靠它兜住）。ctx 取消时退出。
func (s *settingSvc) Refresh(ctx context.Context) {
	client := redis.Default()
	if client == nil {
		logger.Ctx(ctx).Warn("setting_svc: refresh loop not started, redis is not configured")
		return
	}
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	last, err := s.readVersion(ctx)
	if err != nil {
		logger.Ctx(ctx).Warn("setting_svc: read runtime settings version failed", zap.Error(err))
		last = -1
	}
	// 启动装载与这里读版本之间有一个窗口：先读版本、再装一次，保证版本号对应的
	// 那一份已经是本地值；装失败就留下 -1，让下一个周期重试。
	if err := s.Load(ctx); err != nil {
		logger.Ctx(ctx).Warn("setting_svc: initial runtime settings reload failed", zap.Error(err))
		last = -1
	}
	pubsub := client.Subscribe(ctx, settingsChannel)
	defer func() { _ = pubsub.Close() }()

	s.loop(ctx, ticker.C, pubsub.Channel(), last)
}

// loop 是刷新循环的主体；tick 与通知通道都可注入，测试因此不靠真实时钟。
func (s *settingSvc) loop(
	ctx context.Context, ticks <-chan time.Time, messages <-chan *goredis.Message, last int64,
) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-messages:
			if !ok {
				// 订阅断了：轮询还在，下一轮版本号变化仍会把值带进来。
				messages = nil
				continue
			}
			if err := s.Load(ctx); err != nil {
				logger.Ctx(ctx).Warn("setting_svc: reload runtime settings failed", zap.Error(err))
				continue
			}
			if version, err := s.readVersion(ctx); err == nil {
				last = version
			} else {
				logger.Ctx(ctx).Warn("setting_svc: read runtime settings version failed", zap.Error(err))
			}
		case <-ticks:
			version, err := s.readVersion(ctx)
			if err != nil {
				logger.Ctx(ctx).Warn("setting_svc: read runtime settings version failed", zap.Error(err))
				continue
			}
			if version == last {
				continue
			}
			if err := s.Load(ctx); err != nil {
				// 保留当前值，不推进 last：下一个周期再试。
				logger.Ctx(ctx).Warn("setting_svc: reload runtime settings failed", zap.Error(err))
				continue
			}
			last = version
		}
	}
}

func (s *settingSvc) readVersion(ctx context.Context) (int64, error) {
	version, err := redis.Default().Get(ctx, versionKey).Int64()
	if errors.Is(err, goredis.Nil) {
		return 0, nil
	}
	return version, err
}
