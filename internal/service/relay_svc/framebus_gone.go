package relay_svc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

// 「这条 daemon 连接没了」怎么传到附着在它上面的每一条客户端通道。
//
// 通道的死活取决于**一条** daemon websocket（见 streamKey），而客户端可以落在任何一个
// 副本上。没有人告诉它们的话，一个只在看、不发帧的页面会一直停在旧状态：转发失败只有
// 自己发了帧才看得见。于是有三处会判定一条连接没了，全部按 ConnID 点名，因此怎么迟到
// 都碰不到接替它的那条新连接：
//
//  1. 它自己的 handler 收尾（Attach 交回的 detach），正常关闭、异常断开、读超时与
//     handler 自己出错都走这里；
//  2. 同一台机器登记了一条新连接（relaySvc.RegisterDaemon）：旧 handler 可能要等满读
//     超时才发觉，它所在的副本也可能已经死了，永远等不到第 1 处；
//  3. 客户端所在副本的登记续期（renewClient）顺带复查：前两处的通知丢了，或副本死了而
//     机器再没回来，至迟到在线态过期后的下一次续期也会发现。
//
// 通知不走发布订阅：它对断线期间的订阅者直接丢。这里借用客户端所在副本本来就在消费的
// 那条 stream，并留一个墓碑给「正在附着」的通道——附着先登记副本再看墓碑，宣告先立墓碑
// 再读副本名单，所以两者无论怎么交错，至少有一方看得见另一方。

// DaemonGoneListener 是 FrameWriter 的可选扩展：通道接着的那条 daemon 连接没了的时候
// 被叫一次。它在自己的 goroutine 上被调用，可以阻塞，不会拖住 daemon 的 handler 或帧
// 总线的消费循环。不实现它的写端（server 自己的常驻镜像按 DaemonConnID 自查）照旧。
type DaemonGoneListener interface {
	DaemonGone()
}

// daemonGoneTimeout 限制宣告一次的耗时：它跑在 daemon handler 的收尾与登记路径上。
const daemonGoneTimeout = 3 * time.Second

// daemonGoneField 标记 stream 上的一条「连接没了」通知。它不是一帧数据：没有收件通道、
// 也没有投递回执，因此不经过 decodeFrame。
const daemonGoneField = "gone"

// AnnounceDaemonGone 宣告 target.ConnID 那条 daemon 连接没了，通知每个副本上附着在它
// 上面的通道。幂等：重复宣告最多让某个副本多读一条没有收件人的通知。
//
// 本副本的通道不依赖 Redis：Redis 不可用时它们照样当场得知，别的副本靠续期复查兜底。
func (f *redisForwarder) AnnounceDaemonGone(ctx context.Context, target Route) error {
	// 走到这里时 handler 的 request ctx 通常已经取消了。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), daemonGoneTimeout)
	defer cancel()

	var replicas *goredis.StringSliceCmd
	_, err := f.redis.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
		// 墓碑要盖过在线态：连接断开后那条登记还会留到过期（见 RegisterDaemon），这段
		// 时间里别的副本仍会把目标解析到这条死连接上。
		pipe.Set(ctx, daemonGoneKey(target), "1", 2*f.ttl)
		replicas = pipe.SMembers(ctx, clientReplicasKey(target))
		return nil
	})
	local := target
	local.InstanceID = f.instanceID
	f.notifyDaemonGone(streamKey(local))
	if err != nil {
		return fmt.Errorf("mark relay daemon connection gone: %w", err)
	}

	_, err = f.redis.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
		for _, instanceID := range replicas.Val() {
			if instanceID == f.instanceID {
				continue
			}
			remote := target
			remote.InstanceID = instanceID
			stream := streamKey(remote)
			pipe.XAdd(ctx, &goredis.XAddArgs{Stream: stream, Values: map[string]any{daemonGoneField: "1"}})
			pipe.Expire(ctx, stream, f.ttl)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("publish relay daemon connection gone: %w", err)
	}
	return nil
}

// announceDetached 是 daemon 附着收尾时的宣告。失败只记日志：没通知到的副本会在续期
// 复查时自己发现，连接收尾不该因此报错。
func (f *redisForwarder) announceDetached(ctx context.Context, target Route) {
	if err := f.AnnounceDaemonGone(ctx, target); err != nil {
		logger.Ctx(ctx).Warn("relay daemon gone notice failed",
			zap.Int64("accountId", target.AccountID), zap.String("fingerprint", target.Fingerprint),
			zap.String("instanceId", f.instanceID), zap.Error(err))
	}
}

// notifyDaemonGone 通知本副本上附着在这条 stream 的每一条客户端通道。
func (f *redisForwarder) notifyDaemonGone(stream string) {
	f.mu.Lock()
	attachments := make([]*attachedPeer, 0, len(f.attachments[stream][PeerClient]))
	for attachment := range f.attachments[stream][PeerClient] {
		attachments = append(attachments, attachment)
	}
	f.mu.Unlock()
	for _, attachment := range attachments {
		attachment.daemonGone()
	}
}

// daemonGone 至多通知一次。监听者在自己的 goroutine 上跑：它要往客户端写帧，一个慢
// 客户端不能拖住同一条 daemon 连接上其它通道的通知。
func (a *attachedPeer) daemonGone() {
	listener, ok := a.writer.(DaemonGoneListener)
	if !ok {
		return
	}
	a.goneOnce.Do(func() { go listener.DaemonGone() })
}

func isDaemonGoneNotice(values map[string]any) bool {
	_, ok := values[daemonGoneField]
	return ok
}

// claimClient 登记一条刚附着的通道，并确认它的 daemon 连接还没被宣告没了。登记副本与
// 看墓碑的先后不能换，见文件开头。
func (f *redisForwarder) claimClient(ctx context.Context, target Route, channelID string) error {
	var gone *goredis.IntCmd
	_, err := f.redis.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
		pipe.Set(ctx, clientChannelKey(target, channelID), target.InstanceID, f.clientTTL())
		f.claimReplica(ctx, pipe, target)
		gone = pipe.Exists(ctx, daemonGoneKey(target))
		return nil
	})
	if err != nil {
		return fmt.Errorf("register relay client channel: %w", err)
	}
	if gone.Val() > 0 {
		return ErrDaemonOffline
	}
	return nil
}

// renewClient 给一条通道的登记续期，并报告它的 daemon 连接是不是已经没了。
//
// 只有 Redis 明确答得出来才算没了：读不到不等于没了，一次抖动不该关掉所有通道。在线态
// 不存在算没了——那条连接的下一次续期会得到 ErrDaemonOffline 并断开自己。
func (f *redisForwarder) renewClient(ctx context.Context, target Route, channelID string) (gone bool) {
	var tombstone *goredis.IntCmd
	var online *goredis.StringCmd
	_, _ = f.redis.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
		pipe.Expire(ctx, clientChannelKey(target, channelID), f.clientTTL())
		f.claimReplica(ctx, pipe, target)
		tombstone = pipe.Exists(ctx, daemonGoneKey(target))
		online = pipe.Get(ctx, routeKey(target.AccountID, target.Fingerprint))
		return nil
	})
	if tombstone.Err() == nil && tombstone.Val() > 0 {
		return true
	}
	if errors.Is(online.Err(), goredis.Nil) {
		return true
	}
	if online.Err() != nil {
		return false
	}
	_, connID := splitRouteValue(online.Val())
	return connID != "" && connID != target.ConnID
}

// claimReplica 把本副本记进「哪些副本上有通道附着在这条 daemon 连接」的名单。通道走了
// 不摘：别的通道可能还在，而多通知一个已经没有通道的副本没有代价；名单随 TTL 消失。
func (f *redisForwarder) claimReplica(ctx context.Context, pipe goredis.Pipeliner, target Route) {
	key := clientReplicasKey(target)
	pipe.SAdd(ctx, key, f.instanceID)
	pipe.Expire(ctx, key, f.ttl)
}

func daemonGoneKey(route Route) string { return "relay:gone:" + daemonLinkID(route) }

func clientReplicasKey(route Route) string { return "relay:replicas:" + daemonLinkID(route) }

// daemonLinkID 指明一条 daemon 连接，与客户端落在哪个副本无关。
func daemonLinkID(route Route) string {
	return fmt.Sprintf("%d:%s:%s", route.AccountID,
		base64.RawURLEncoding.EncodeToString([]byte(route.Fingerprint)),
		base64.RawURLEncoding.EncodeToString([]byte(route.ConnID)))
}
