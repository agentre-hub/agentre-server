// Package relay_ctr 提供 daemon 与客户端的 websocket 中转入口。
package relay_ctr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"go.uber.org/zap"

	agentreWire "github.com/agentre-hub/agentre/pkg/wire/relayenvelope"

	"github.com/agentre-hub/agentre-server/internal/controller/connguard"
	"github.com/agentre-hub/agentre-server/internal/controller/relay_ctr/relayws"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// AccountSignals 是中继客户端连接上那条保留通道要的全部能力（ISP）：订阅一个账号，
// 拿一条已经编好的线上帧流，外加一条复查请求流。中继因此不认识 accountchan_svc，也不
// 解释信号内容。
type AccountSignals interface {
	// SubscribeSignals 订阅一个账号的信号，交回帧流、复查请求流与它的收尾。
	//
	// 复查请求来自封禁之类的撤销（规格 2026-12-03 决策 15）：收到就让这条连接当场重跑
	// 连接守卫（relayws.Connection.Recheck），判据仍是 connguard 那一份，心跳复查照旧兜底。
	//
	// 它由 Client 在 upgrade **之前**调用：upgrade 成功之后发生的每一次广播都必然
	// 落在这份订阅上，不留漏帧窗口（Hard invariant 5）。
	//
	// daemonFingerprint 是 daemon 连接所属机器的指纹，客户端连接传空串：带作用域的信号
	// （供应商租约吊销）只落在被点名的 daemon 连接上。
	SubscribeSignals(
		ctx context.Context, accountID int64, daemonFingerprint string,
	) (<-chan []byte, <-chan struct{}, func(), error)
}

type Relay struct {
	svc     relay_svc.RelaySvc
	signals AccountSignals
	// 两个端点收的都是信封，读上限同值（relayws.ReadLimit），因此共用一份 transport：连接登记表也只有一份，Drain
	// 一次就关掉本进程手里所有的中继 websocket。
	transport relayws.Transport
}

func New(svc relay_svc.RelaySvc, signals AccountSignals) *Relay {
	return &Relay{
		svc:       svc,
		signals:   signals,
		transport: relayws.New(relayws.ReadLimit),
	}
}

// Drain 优雅下线:把这个进程手里还活着的中继 websocket 逐条礼貌关掉
// (1001 Going Away),让对端立刻重连到别的副本,而不是当成网络抖动慢慢退避。
//
// 关掉之后每个 handler 的读循环随即出错返回,它的 detach 才跑得到 —— 那是把连接
// 从帧总线上摘下来的唯一一步,也是 mux 的 Shutdown 等的那件事。
func (r *Relay) Drain() int {
	return r.transport.Drain()
}

// Daemon 接收 agentred 的出站连接。在线态只由 Redis TTL 表示；连接断开时
// 不主动删除，进程失联后也会在最后一次续期后自动消失。附着在它上面的客户端通道不等
// 那么久：detach 当场通知它们关闭（relay_svc 的 framebus_gone.go）。
func (r *Relay) Daemon(c *gin.Context) {
	// ctx 在这里取一次：心跳回调跑在另一个 goroutine 上，不能在那里碰 gin.Context。
	ctx := c.Request.Context()
	accountID, deviceID, kind, handle := deviceClaims(c)
	route, err := r.svc.PrepareDaemon(ctx, accountID, deviceID, kind)
	if err != nil {
		relayError(c, err)
		return
	}
	// 账号信号并入这条 daemon 连接（决策 13），与 Client 对称：订阅排在 upgrade
	// **之前**（Hard invariant 5），upgrade 成功之后发生的每一次广播都必然落在
	// 这份订阅上。订阅失败**不**挡住 upgrade——这条连接上还要跑 agentred 的 RPC
	// 转发，为一个「尽力而为、可合并、可丢弃」的订阅拒绝整条连接不成立；agentred
	// 该用哪台机器的信号权威仍在数据库，失去这一路只是退回下一次重连或
	// 下一次成功的引擎快照拉取。
	signals, rechecks, stopSignals, signalErr := r.subscribeSignals(ctx, accountID, route.Fingerprint)
	if stopSignals != nil {
		defer stopSignals()
	}
	guard := connguard.New(ctx, accountID, deviceID, handle)
	// 这条连接的每一行日志都带同一组身份字段：出问题时是按机器还是按账号捞，
	// 取决于报障的人手里有什么,两个都得能捞。
	peer := func(extra ...zap.Field) []zap.Field {
		return append([]zap.Field{
			zap.Int64("accountId", accountID), zap.Int64("deviceId", deviceID),
			zap.String("fingerprint", route.Fingerprint),
			zap.String("instanceId", route.InstanceID),
		}, extra...)
	}
	conn, err := r.transport.Upgrade(c.Writer, c.Request, relayws.Hooks{
		OnPeerActivity: func() error {
			if err := guard(); err != nil {
				return err
			}
			return r.svc.RenewDaemon(ctx, route)
		},
		OnHeartbeat: guard,
	})
	if err != nil {
		// 握手没成多半是对端的锅(少了 Upgrade 头、子协议对不上),服务端照常活着,
		// 所以是 Warn 不是 Error。但它必须留痕——「连不上」的现场在服务端本来
		// 一片空白,而这是唯一能说明「请求到了、只是没握上手」的一行。
		logger.Ctx(ctx).Warn("relay daemon websocket upgrade failed", peer(zap.Error(err))...)
		return
	}
	defer func() { _ = conn.Close() }()
	if signalErr != nil {
		logger.Ctx(ctx).Warn("relay account signals unavailable",
			zap.Int64("accountId", accountID), zap.String("peer", "daemon"), zap.Error(signalErr))
		signalUnavailable(ctx, conn)
	} else {
		go pumpSignals(conn, signals)
		go pumpRechecks(conn, rechecks)
	}
	detach, err := r.svc.AttachDaemon(ctx, route, conn)
	if err != nil {
		// 挂不上帧总线 = 这台 daemon 一条跨实例来的帧都收不到;登记不上在线态 =
		// 客户端全都解析不到这台机器。两件都是服务端侧坏了,要人去看,Error。
		logger.Ctx(ctx).Error("relay daemon attach failed", peer(zap.Error(err))...)
		return
	}
	detach = sync.OnceFunc(detach)
	defer detach()
	if err := r.svc.RegisterDaemon(ctx, route); err != nil {
		logger.Ctx(ctx).Error("relay daemon registration failed", peer(zap.Error(err))...)
		return
	}
	// 记在登记之后而不是 upgrade 之后:在此之前这条连接还不算在线,提前记一行
	// 「已连接」会把上面两个失败分支盖过去。
	logger.Ctx(ctx).Info("relay daemon connected", peer()...)
	r.touchLastSeen(ctx, deviceID, peer)

	// exit 是读循环的收场,由下面每个 return 点填上;defer 据它决定这次断开
	// 记 Info 还是 Warn。
	var exit error
	defer func() {
		logRelayDisconnect(ctx, "relay daemon disconnected",
			"relay daemon disconnected unexpectedly", exit, peer()...)
		// 先摘附着再写库：摘附着会通知客户端这台机器没了，不能被一次慢的写库拖住。
		detach()
		// 断开那一刻的时间才是「最后在线」：正常 / 异常关闭都走这里。
		r.touchLastSeen(ctx, deviceID, peer)
	}()

	// 登记这一步刚把在线态 TTL 写满,所以从现在开始计时。
	renew := &renewThrottle{interval: relayws.HeartbeatInterval, last: time.Now()}

	for {
		messageType, frame, err := conn.ReadMessage()
		if err != nil {
			exit = err
			return
		}
		if renew.due(time.Now()) {
			if err := r.svc.RenewDaemon(ctx, route); err != nil {
				exit = fmt.Errorf("renew daemon presence: %w", err)
				return
			}
		}
		if err := r.svc.ForwardDaemon(ctx, route, messageType, frame); err != nil {
			// daemon websocket 由所有客户端通道共享。单个客户端已经断开或写入失败时，
			// service 仍须如实返回转发失败，但不能因此关闭其它通道共用的物理连接。
			if errors.Is(err, relay_svc.ErrForwardFailed) {
				continue
			}
			exit = fmt.Errorf("forward daemon frame: %w", err)
			return
		}
	}
}

// touchLastSeen 刷新设备的 last_seen_at（连上与断开各一次，见 RelaySvc.TouchDaemonSeen）。
// 失败只记 Warn：「最后在线」是展示用的尽力而为，不能因此动这条连接。ctx 脱离请求
// 取消并设上限：断开时请求上下文可能已经取消，写库不该因此落空，也不该无限挂住 handler。
func (r *Relay) touchLastSeen(ctx context.Context, deviceID int64, peer func(...zap.Field) []zap.Field) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lastSeenWriteTimeout)
	defer cancel()
	if err := r.svc.TouchDaemonSeen(wctx, deviceID); err != nil {
		logger.Ctx(ctx).Warn("relay daemon last_seen refresh failed", peer(zap.Error(err))...)
	}
}

const lastSeenWriteTimeout = 5 * time.Second

// logRelayDisconnect 把一条中继连接的收场记成一行。
//
// 分级判据是「这次断开要不要人去看」：对端好好地关掉、以及服务端优雅下线自己关掉
// 的，是 Info——那是一条连接本来的结局，但必须留得下来，否则「这台机器什么时候
// 在线过、什么时候走的」在服务端无从回答。其余（读超时、1006、对端进程没了、
// 协议违例）是 Warn。Error 不用在这里：断开不等于服务端坏了。
func logRelayDisconnect(
	ctx context.Context, orderly, unexpected string, err error, fields ...zap.Field,
) {
	// 复制一份再追加:调用方传进来的那截还可能被它自己接着用。
	fields = append(append(make([]zap.Field, 0, len(fields)+1), fields...), zap.Error(err))
	if isOrderlyClose(err) {
		logger.Ctx(ctx).Info(orderly, fields...)
		return
	}
	logger.Ctx(ctx).Warn(unexpected, fields...)
}

func isOrderlyClose(err error) bool {
	if err == nil {
		return true
	}
	if websocket.IsCloseError(err, websocket.CloseNormalClosure,
		websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
		return true
	}
	// 优雅下线（Drain）是服务端自己把连接关掉的：读循环随后拿到的是「在已关闭的
	// 连接上读」，那是下线流程的正常结局，不是对端异常。
	return errors.Is(err, net.ErrClosed)
}

// renewThrottle 把 daemon 读循环里的在线态续期压到每 interval 至多一次。
//
// 不逐帧续期。在线态 TTL 是 30 秒,而心跳的 pong 每 HeartbeatInterval 就会走一次
// OnPeerActivity 续期,逐帧续是纯冗余——代价却是每帧多两次**串行** Redis 往返
// (RenewDaemon 是 GET + EXPIRE),而转发就跑在这条读循环上,这两次往返会原样计入
// 每一帧的转发延迟。
//
// 也不完全靠心跳:一条只顾发数据、pong 迟迟不来的连接,读超时是 45 秒而 TTL 只有
// 30 秒,中间那段它会被当成离线。节流保证「在发帧的连接每 HeartbeatInterval 至少
// 续一次」。
//
// 单条连接的读循环独占一个实例,因此不需要加锁。
type renewThrottle struct {
	interval time.Duration
	last     time.Time
}

func (t *renewThrottle) due(now time.Time) bool {
	if now.Sub(t.last) < t.interval {
		return false
	}
	t.last = now
	return true
}

// Client 接收同账号客户端的**账号级**中继连接。
//
// 连接本身不再有目标（决策 10）：URL 上没有 daemon_fingerprint，鉴权之外没有别的
// 准入判据，因此这里除了鉴权不会再有 upgrade 前的失败。目标由每条虚拟通道开通时
// 自己声明（conversation:<uuid> 或 machine:<fingerprint>），于是同一条连接上的两条
// 通道可以落在两台不同的机器上。
//
// 单条通道的目标不存在 / 离线 / 转发失败只答复给那一条通道（可区分的通道级错误码），
// 同连接其它通道照常收发；只有鉴权失效（连接守卫）才关掉整条连接。
func (r *Relay) Client(c *gin.Context) {
	ctx := c.Request.Context()
	accountID, deviceID, _, handle := deviceClaims(c)
	// 账号信号的订阅排在 upgrade **之前**（决策 13 + Hard invariant 5）：合并之后
	// 它跑在这条 socket 的保留通道上，但「先订阅再握手」这条不变量原样成立。
	//
	// 订阅失败**不**挡住 upgrade：这条连接上还要跑别人的 RPC，为一个「尽力而为、
	// 可合并、可丢弃」的订阅回一个 HTTP 错误等于杀掉全部 RPC。失败改由保留通道
	// 自己收一帧通道级错误，客户端据此只把信号那一路退回 30 秒轮询。
	signals, rechecks, stopSignals, signalErr := r.subscribeSignals(ctx, accountID, "")
	if stopSignals != nil {
		defer stopSignals()
	}
	guard := connguard.New(ctx, accountID, deviceID, handle)
	// 客户端连接没有机器身份可记（目标是逐通道声明的），账号就是它的全部身份。
	peer := func(extra ...zap.Field) []zap.Field {
		return append([]zap.Field{zap.Int64("accountId", accountID)}, extra...)
	}
	conn, err := r.transport.Upgrade(c.Writer, c.Request, relayws.Hooks{
		OnPeerActivity: guard, OnHeartbeat: guard,
	})
	if err != nil {
		logger.Ctx(ctx).Warn("relay client websocket upgrade failed", peer(zap.Error(err))...)
		return
	}
	defer func() { _ = conn.Close() }()
	channels := newClientChannels(r.svc, conn, accountID)
	// 连接走人时逐条摘：daemon 那侧收不到任何整链路断开事件，只能靠逐通道信号
	// 避免留下幽灵对端。
	defer channels.closeAll()
	if signalErr != nil {
		logger.Ctx(ctx).Warn("relay account signals unavailable",
			zap.Int64("accountId", accountID), zap.String("peer", "client"), zap.Error(signalErr))
		signalUnavailable(ctx, conn)
	} else {
		go pumpSignals(conn, signals)
		go pumpRechecks(conn, rechecks)
	}
	logger.Ctx(ctx).Info("relay client connected", peer()...)

	var exit error
	defer func() {
		logRelayDisconnect(ctx, "relay client disconnected",
			"relay client disconnected unexpectedly", exit, peer()...)
	}()

	for {
		messageType, frame, err := conn.ReadMessage()
		if err != nil {
			exit = err
			return
		}
		if messageType != websocket.BinaryMessage {
			// 客户端那条链路现在也收发信封，非二进制帧是协议违例。
			//
			// 违例把整条连接判死,而客户端只看得到「又断了」。断开的原因因此必须
			// 落在服务端这一行上,否则它和一次网络抖动在日志里长得一模一样。
			exit = fmt.Errorf("relay client protocol violation: non-binary frame type %d", messageType)
			return
		}
		channelID, payload, err := agentreWire.Unwrap(frame)
		if err != nil {
			// 信封拆不开就归不到任何一条通道头上，只能按整条连接的协议违例处理。
			exit = fmt.Errorf("relay client protocol violation: undecodable envelope: %w", err)
			return
		}
		channels.handle(ctx, channelID, payload)
	}
}

// subscribeSignals 建立账号信号订阅。没有配置信号源时按「订阅建不起来」处理——
// 那与 Redis 连不上对客户端是同一件事：信号那一路不可用，退回轮询。
func (r *Relay) subscribeSignals(
	ctx context.Context, accountID int64, daemonFingerprint string,
) (<-chan []byte, <-chan struct{}, func(), error) {
	if r.signals == nil {
		return nil, nil, nil, relay_svc.ErrRelayUnconfigured
	}
	return r.signals.SubscribeSignals(ctx, accountID, daemonFingerprint)
}

// pumpRechecks 把账号的复查请求交给这条连接：每来一次就当场重跑一次连接守卫，判死时
// 传输层以 1008 关闭，与心跳复查同一条路。流在订阅收尾时关闭，它随之退出。
//
// 订阅建不起来时没有这一路，已经建好的连接退回心跳复查（HeartbeatInterval 之内断开）。
func pumpRechecks(conn relayws.Connection, rechecks <-chan struct{}) {
	for range rechecks {
		conn.Recheck()
	}
}

func deviceClaims(c *gin.Context) (int64, int64, string, string) {
	return ginctx.UserID(c), ginctx.DeviceID(c), ginctx.DeviceKind(c), ginctx.CredentialHandle(c)
}

func relayError(c *gin.Context, err error) {
	status, businessCode := http.StatusInternalServerError, code.ServerError
	switch {
	case errors.Is(err, relay_svc.ErrDaemonNotFound):
		status, businessCode = http.StatusNotFound, code.RelayDaemonNotFound
	case errors.Is(err, relay_svc.ErrDaemonOffline):
		status, businessCode = http.StatusConflict, code.RelayDaemonOffline
	case errors.Is(err, relay_svc.ErrForwardFailed):
		status, businessCode = http.StatusBadGateway, code.RelayForwardFailed
	case errors.Is(err, relay_svc.ErrDaemonForbidden):
		status, businessCode = http.StatusForbidden, code.Forbidden
	}
	apierr.Abort(c, status, businessCode)
}
