// Package accountchan_ctr 把账号级实时信号编成线上帧，交给中继客户端连接上的
// 保留通道运送（决策 13）。
//
// 它不是一个 websocket 端点：账号信号与 RPC 共用同一条多路复用连接。合并的是传输，
// 不是总线——每副本一份 Redis Pub/Sub 订阅的 accountchan_svc 照常存在，这里只负责
// 「一份订阅 → 一条已编码的帧流」。
package accountchan_ctr

import (
	"context"
	"slices"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

// Signals 是保留通道的信号来源。它实现 relay_ctr.AccountSignals，两个包因此
// 互不 import：中继那侧只认「订阅一个账号，拿一条帧流」这一小块能力（ISP）。
type Signals struct {
	svc accountchan_svc.AccountChanSvc
}

func New(svc accountchan_svc.AccountChanSvc) *Signals { return &Signals{svc: svc} }

// SubscribeSignals 为一条中继客户端连接开一份账号订阅。
//
// 调用点刻意排在 upgrade **之前**：一来订阅建不起来时还来得及决定怎么作答，二来
// upgrade 成功之后发生的每一次广播都必然落在这份订阅上，不留「刚连上就漏掉一条」
// 的窗口——通道不保存未送达的信号，也不需要保存。
//
// 交回的帧已经是线上字节：保留通道只运送，不解释内容。流关闭意味着这份订阅没了
// （Redis 订阅彻底失败，或正在收尾），中继那侧据此只关掉那一条保留通道。
//
// daemonFingerprint 是这条连接所属机器的指纹（daemon 连接），客户端连接传空串：带作用域
// 的信号（供应商租约吊销）只交给被点名的 daemon 连接，客户端连接永远收不到。
func (s *Signals) SubscribeSignals(
	ctx context.Context, accountID int64, daemonFingerprint string,
) (<-chan []byte, func(), error) {
	subscription, err := s.svc.Subscribe(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	frames := make(chan []byte)
	go encodeSignals(ctx, subscription, frames, daemonFingerprint)
	return frames, subscription.Close, nil
}

// encodeSignals 把信号逐条编成线上帧。编不出来的一条**丢掉但不断流**：那是本副本
// 认不出的信号种类（先发后收），为它掐掉整条信号路等于把一次可加的协议变更升级成
// 一次故障。
func encodeSignals(
	ctx context.Context, subscription accountchan_svc.Subscription, frames chan<- []byte, daemonFingerprint string,
) {
	defer close(frames)
	for signal := range subscription.Signals() {
		if !addressedTo(signal, daemonFingerprint) {
			continue
		}
		payload, err := encodeNotification(signal)
		if err != nil {
			logger.Ctx(ctx).Warn("encode account signal", zap.Error(err), zap.String("type", signal.Type))
			continue
		}
		select {
		case frames <- payload:
		case <-ctx.Done():
			return
		}
	}
}

// addressedTo 判一条信号该不该交给这条连接：租约吊销只给 daemon 连接，且只给被点名的那几台
// （Devices 为空 = 账号下每一台）；其余信号是账号级的，每条连接都收。
func addressedTo(signal accountchan_svc.Frame, daemonFingerprint string) bool {
	if signal.Type != accountchan_svc.FrameTypeLeaseRevoked {
		return true
	}
	if daemonFingerprint == "" {
		return false
	}
	return len(signal.Devices) == 0 || slices.Contains(signal.Devices, daemonFingerprint)
}
