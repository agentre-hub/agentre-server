// Package relay_svc 管理 daemon 的短暂在线态，并定义帧转发总线的服务边界。
package relay_svc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gorilla/websocket"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"

	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
)

var (
	ErrDaemonNotFound  = errors.New("relay daemon not found")
	ErrDaemonOffline   = errors.New("relay daemon offline")
	ErrForwardFailed   = errors.New("relay forwarding failed")
	ErrDaemonForbidden = errors.New("relay daemon forbidden")
	// ErrTargetInvalid 是通道声明的目标本身不成形：既不是
	// conversation:<uuid> 也不是 machine:<fingerprint>。它与「解析不出机器」
	// (ErrDaemonNotFound) 是两件事——前者是客户端写错了，后者是账号里确实没有。
	ErrTargetInvalid = errors.New("relay channel target is invalid")
	// ErrRelayUnconfigured 由 Default() 的安全占位实现返回：调用方从未
	// SetDefault() 过真实的 RelaySvc（例如只装配了 device flow、没有跑完整
	// bootstrap 的测试或 handler）。区别于 nil 接口——调用方能拿到一个明确
	// 的错误而不是 panic。
	ErrRelayUnconfigured = errors.New("relay service is not configured")
)

var defaultSvc RelaySvc

// Default 返回当前注册的 RelaySvc。SetDefault() 之前从未被调用时，返回
// unavailableRelaySvc 而不是 nil：任何依赖 Default() 的调用方（比如
// device_svc.ListUserDevices 的在线态 fail-open）都能拿到明确的
// ErrRelayUnconfigured，而不是对 nil 接口调用方法触发 panic。
func Default() RelaySvc {
	if defaultSvc == nil {
		return unavailableRelaySvc{}
	}
	return defaultSvc
}

func SetDefault(s RelaySvc) { defaultSvc = s }

// unavailableRelaySvc 是 Default() 在没有注册真实 RelaySvc 时的安全占位实现：
// 每个方法都明确返回 ErrRelayUnconfigured，而不是把 nil 接口留给调用方去踩。
type unavailableRelaySvc struct{}

func (unavailableRelaySvc) PrepareDaemon(context.Context, int64, int64, string) (Route, error) {
	return Route{}, ErrRelayUnconfigured
}

func (unavailableRelaySvc) RegisterDaemon(context.Context, Route) error {
	return ErrRelayUnconfigured
}

func (unavailableRelaySvc) RenewDaemon(context.Context, Route) error {
	return ErrRelayUnconfigured
}

func (unavailableRelaySvc) TouchDaemonSeen(context.Context, int64) error {
	return ErrRelayUnconfigured
}

func (unavailableRelaySvc) ConnectClient(context.Context, int64, string) (Route, error) {
	return Route{}, ErrRelayUnconfigured
}

func (unavailableRelaySvc) ResolveTarget(context.Context, int64, string) (Route, error) {
	return Route{}, ErrRelayUnconfigured
}

func (unavailableRelaySvc) IsDaemonOnline(context.Context, int64, string) (bool, error) {
	return false, ErrRelayUnconfigured
}

func (unavailableRelaySvc) DaemonConnID(context.Context, int64, string) (string, error) {
	return "", ErrRelayUnconfigured
}

func (unavailableRelaySvc) AttachDaemon(context.Context, Route, FrameWriter) (func(), error) {
	return nil, ErrRelayUnconfigured
}

func (unavailableRelaySvc) AttachClient(context.Context, Route, FrameWriter) (string, func(), error) {
	return "", nil, ErrRelayUnconfigured
}

func (unavailableRelaySvc) ForwardDaemon(context.Context, Route, int, []byte) error {
	return ErrRelayUnconfigured
}

func (unavailableRelaySvc) ForwardClient(context.Context, Route, string, int, []byte) error {
	return ErrRelayUnconfigured
}

// Config 是中转在线态的运行期参数。
type Config struct {
	InstanceID string
	OnlineTTL  time.Duration
}

// Route 是 Redis 寻址记录和帧总线共同使用的目标。
type Route struct {
	AccountID   int64
	Fingerprint string
	InstanceID  string
	// ConnID 标识 daemon 的**这一条** websocket，每次 PrepareDaemon 现取一个。
	//
	// 在线态原本只答得出「这台机器在线吗」，答不出「还是不是原来那条连接」。而
	// daemon 侧的虚拟通道连同它的鉴权状态都活在那条链路上，链路一换就都没了：中继
	// 按指纹寻址，旧通道 id 的帧照样投给新接上的那条 websocket，daemon 对没见过的
	// 通道 id 新建一条**未鉴权**通道，于是那条通道上的 session.* 从此一律
	// Unauthorized。常驻镜像正是靠这个值发现自己手里那条通道已经作废
	// （mirror_svc.follower.keepalive）。
	//
	// 客户端一侧解析出来的 Route（ConnectClient / ResolveTarget）带的是**此刻**登记
	// 的那条链路，因此「解析出来的目标」与「daemon 登记的目标」始终是同一个值。
	ConnID string
}

// Peer 标识帧从 daemon 或客户端一侧进入总线。
type Peer string

const (
	PeerDaemon Peer = "daemon"
	PeerClient Peer = "client"
)

// Forwarder 是 server-internal Redis 帧总线边界。Check 必须在 websocket upgrade
// 前返回可区分的转发失败；Forward 的 peer/channel/messageType 是跨副本路由 metadata，
// frame 是 opaque Protobuf RPC bytes，帧总线不解析其 method 或 payload。
type Forwarder interface {
	Check(ctx context.Context, target Route) error
	Forward(ctx context.Context, target Route, source Peer, channelID string, messageType int, frame []byte) error
}

// RelaySvc 协调设备归属校验、Redis 在线态与帧总线。
type RelaySvc interface {
	PrepareDaemon(ctx context.Context, accountID, deviceID int64, kind string) (Route, error)
	RegisterDaemon(ctx context.Context, route Route) error
	RenewDaemon(ctx context.Context, route Route) error
	// TouchDaemonSeen 把这台设备的 last_seen_at 刷到「现在」。daemon 的中继连接连上与
	// 断开时各调一次（不随帧 / 心跳）：控制台的「最后在线」就读它。单条带单调护栏的
	// UPDATE，多副本同时写也只会前进。
	TouchDaemonSeen(ctx context.Context, deviceID int64) error
	ConnectClient(ctx context.Context, accountID int64, fingerprint string) (Route, error)
	// ResolveTarget 解析一条**虚拟通道**声明的目标。中继连接本身不再有目标
	// （决策 10），所以这件事逐通道发生，一条连接上的两条通道可以落在两台
	// 不同的机器上。
	ResolveTarget(ctx context.Context, accountID int64, target string) (Route, error)
	IsDaemonOnline(ctx context.Context, accountID int64, fingerprint string) (bool, error)
	// DaemonConnID 交出这台机器此刻那条 daemon 连接的身份，机器不在线时交出
	// ErrDaemonOffline。拿着旧值的调用方据此知道对端换过链路，自己手里那条虚拟
	// 通道已经作废，见 Route.ConnID。
	//
	// 在线态值写坏了（没有连接段）时报错而不是交出空串：空串会与调用方手里的空值
	// 比成相等，一条已经作废的通道因此看不出换代。
	DaemonConnID(ctx context.Context, accountID int64, fingerprint string) (string, error)
	AttachDaemon(ctx context.Context, target Route, writer FrameWriter) (func(), error)
	// AttachClient 把一条客户端通道接到 target 那条 daemon 连接上。那条连接没了的时候，
	// writer 若实现了 DaemonGoneListener 会被叫一次；连接已经没了则交回 ErrDaemonOffline。
	AttachClient(ctx context.Context, target Route, writer FrameWriter) (channelID string, detach func(), err error)
	ForwardDaemon(ctx context.Context, target Route, messageType int, frame []byte) error
	ForwardClient(ctx context.Context, target Route, channelID string, messageType int, frame []byte) error
}

type relaySvc struct {
	config    Config
	devices   device_repo.DeviceRepo
	saves     agent_session_repo.SaveRepo
	redis     *goredis.Client
	forwarder Forwarder

	// 每条 daemon 链路一个分派器,把转发从读循环上摘下来,见 fanout.go。
	fanoutMu sync.Mutex
	fanouts  map[Route]*daemonFanout
}

// New 创建 RelaySvc。实例 ID 必须在每个 server 进程中唯一。
func New(
	config Config, devices device_repo.DeviceRepo, saves agent_session_repo.SaveRepo,
	redisClient *goredis.Client, forwarder Forwarder,
) RelaySvc {
	return &relaySvc{
		config: config, devices: devices, saves: saves, redis: redisClient, forwarder: forwarder,
		fanouts: map[Route]*daemonFanout{},
	}
}

func (s *relaySvc) PrepareDaemon(ctx context.Context, accountID, deviceID int64, kind string) (Route, error) {
	if !device_entity.RunsSessions(kind) {
		return Route{}, ErrDaemonForbidden
	}
	device, err := s.devices.Find(ctx, deviceID)
	if err != nil {
		return Route{}, err
	}
	if !device.UsableBy(accountID) || !device_entity.RunsSessions(device.Kind) {
		return Route{}, ErrDaemonForbidden
	}
	// 一条 websocket 一个 ConnID：PrepareDaemon 在 handler 里只跑一次，见 Route.ConnID。
	connID, err := randomID()
	if err != nil {
		return Route{}, err
	}
	return Route{
		AccountID: accountID, Fingerprint: device.Fingerprint,
		InstanceID: s.config.InstanceID, ConnID: connID,
	}, nil
}

func (s *relaySvc) RegisterDaemon(ctx context.Context, route Route) error {
	previous, err := s.redis.SetArgs(ctx, routeKey(route.AccountID, route.Fingerprint), routeValue(route),
		goredis.SetArgs{TTL: s.config.OnlineTTL, Get: true}).Result()
	if err != nil && !errors.Is(err, goredis.Nil) {
		return fmt.Errorf("register relay daemon: %w", err)
	}
	s.announceSuperseded(ctx, route, previous)
	// 登记完才出声；RenewDaemon 不出声：心跳续期不是状态变化，跟着喊会让这个账号所有
	// 在线连接每 15 秒白拉一页设备列表。下线那一声在 signalWhenOffline。
	accountchan_svc.BroadcastSignalBestEffort(ctx, route.AccountID, accountchan_svc.FrameTypeDevicePresence)
	return nil
}

// announceSuperseded 宣告被 route 顶替下来的那条旧连接没了。机器重连往往快过旧连接的
// 收尾（读超时要 45 秒，旧连接所在的副本也可能已经死了），等旧 handler 自己宣告的话，
// 开在它上面的通道会一直挂着。失败只记日志：新连接已经登记好了，不该为此断开它。
func (s *relaySvc) announceSuperseded(ctx context.Context, route Route, previous string) {
	instanceID, connID := splitRouteValue(previous)
	if connID == "" || connID == route.ConnID {
		return
	}
	forwarder, ok := s.forwarder.(AttachmentForwarder)
	if !ok {
		return // 不支持附着的帧总线上没有通道可通知。
	}
	superseded := route
	superseded.InstanceID, superseded.ConnID = instanceID, connID
	if err := forwarder.AnnounceDaemonGone(ctx, superseded); err != nil {
		logger.Ctx(ctx).Warn("relay superseded daemon notice failed",
			zap.Int64("accountId", route.AccountID), zap.String("fingerprint", route.Fingerprint),
			zap.String("instanceId", route.InstanceID), zap.Error(err))
	}
}

func (s *relaySvc) TouchDaemonSeen(ctx context.Context, deviceID int64) error {
	return s.devices.TouchLastSeen(ctx, deviceID, time.Now().UnixMilli())
}

func (s *relaySvc) RenewDaemon(ctx context.Context, route Route) error {
	key := routeKey(route.AccountID, route.Fingerprint)
	value, err := s.redis.Get(ctx, key).Result()
	if errors.Is(err, goredis.Nil) {
		return ErrDaemonOffline
	}
	if err != nil {
		return fmt.Errorf("get relay daemon: %w", err)
	}
	// 在线态必须还指着**这一条**连接。指着别的——哪怕也在本副本上——就断开自己：替别人
	// 续期的话，两条连接登记乱了序之后，在线态会一直指着那条死的，而客户端只按它寻址。
	if value != routeValue(route) {
		return ErrDaemonOffline
	}
	if err := s.redis.Expire(ctx, key, s.config.OnlineTTL).Err(); err != nil {
		return fmt.Errorf("renew relay daemon: %w", err)
	}
	return nil
}

func (s *relaySvc) ConnectClient(ctx context.Context, accountID int64, fingerprint string) (Route, error) {
	device, err := s.devices.FindByFingerprint(ctx, accountID, fingerprint)
	if err != nil {
		return Route{}, err
	}
	if device == nil || !device_entity.RunsSessions(device.Kind) || !device.IsActive() {
		return Route{}, ErrDaemonNotFound
	}

	value, err := s.redis.Get(ctx, routeKey(accountID, fingerprint)).Result()
	if errors.Is(err, goredis.Nil) {
		return Route{}, ErrDaemonOffline
	}
	if err != nil {
		return Route{}, fmt.Errorf("resolve relay daemon: %w", err)
	}
	// 拆开：InstanceID 是帧总线的寻址依据，整段复合值送进去谁都路由不到。
	instanceID, connID := splitRouteValue(value)
	route := Route{
		AccountID: accountID, Fingerprint: fingerprint,
		InstanceID: instanceID, ConnID: connID,
	}
	if err := s.forwarder.Check(ctx, route); err != nil {
		return Route{}, fmt.Errorf("%w: %v", ErrForwardFailed, err)
	}
	return route, nil
}

// IsDaemonOnline 报告 daemon 的在线登记是否存在（R20 在线态）：
// Redis 路由键存在即在线（带 TTL，断连或进程消失后自动过期），与 devices.status 无关。
func (s *relaySvc) IsDaemonOnline(ctx context.Context, accountID int64, fingerprint string) (bool, error) {
	n, err := s.redis.Exists(ctx, routeKey(accountID, fingerprint)).Result()
	if err != nil {
		return false, fmt.Errorf("check relay daemon presence: %w", err)
	}
	return n > 0, nil
}

// DaemonsOnline 是 IsDaemonOnline 的批量形态：一个账号下一批机器的在线态，一个
// pipeline 读完，往返次数与台数无关（设备列表用它，db-perf-fixes 决策 9）。
//
// 它刻意不进 RelaySvc 接口：只有真实实现能一次读一批，消费方按自己声明的窄接口取用。
// 答案与入参逐格对应、判据与 IsDaemonOnline 相同。某一格读不出来时那一格答离线、
// 其余格照常作答，并交出第一个错误——与逐台读取时的 (false, err) 同一出口，要不要
// fail-open 由调用方决定。
func (s *relaySvc) DaemonsOnline(ctx context.Context, accountID int64, fingerprints []string) ([]bool, error) {
	refs := make([]DaemonRef, len(fingerprints))
	for i, fp := range fingerprints {
		refs[i] = DaemonRef{AccountID: accountID, Fingerprint: fp}
	}
	return s.DaemonsOnlineAcross(ctx, refs)
}

// DaemonsOnline 向当前注册的 RelaySvc 问一批机器的在线态：能一次读一批就一次读完，
// 否则逐台问。答案与错误和同名方法同一约定。
func DaemonsOnline(ctx context.Context, accountID int64, fingerprints []string) ([]bool, error) {
	svc := Default()
	if batch, ok := svc.(interface {
		DaemonsOnline(ctx context.Context, accountID int64, fingerprints []string) ([]bool, error)
	}); ok {
		return batch.DaemonsOnline(ctx, accountID, fingerprints)
	}
	out := make([]bool, len(fingerprints))
	var firstErr error
	for i, fp := range fingerprints {
		on, err := svc.IsDaemonOnline(ctx, accountID, fp)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		out[i] = err == nil && on
	}
	return out, firstErr
}

// DaemonRef 指明一台机器：在线登记按（账号, 指纹）存。
type DaemonRef struct {
	AccountID   int64
	Fingerprint string
}

// DaemonsOnlineAcross 是跨账号的批量形态：任意多个账号下的一批机器，一个 pipeline
// 读完，往返次数与账号数、台数都无关（后台概览数全站在线机器用它）。答案、错误与
// DaemonsOnline 同一约定，同样不进 RelaySvc 接口。
func (s *relaySvc) DaemonsOnlineAcross(ctx context.Context, refs []DaemonRef) ([]bool, error) {
	online := make([]bool, len(refs))
	if len(refs) == 0 {
		return online, nil
	}
	pipe := s.redis.Pipeline()
	cmds := make([]*goredis.IntCmd, len(refs))
	for i, ref := range refs {
		cmds[i] = pipe.Exists(ctx, routeKey(ref.AccountID, ref.Fingerprint))
	}
	// Exec 只交出第一个失败命令的错；每一格的答案落在各自的 cmd 上，逐格判。
	_, execErr := pipe.Exec(ctx)
	for i, cmd := range cmds {
		online[i] = cmd.Err() == nil && cmd.Val() > 0
	}
	if execErr != nil {
		return online, fmt.Errorf("check relay daemon presence: %w", execErr)
	}
	return online, nil
}

func (s *relaySvc) DaemonConnID(ctx context.Context, accountID int64, fingerprint string) (string, error) {
	value, err := s.redis.Get(ctx, routeKey(accountID, fingerprint)).Result()
	if errors.Is(err, goredis.Nil) {
		return "", ErrDaemonOffline
	}
	if err != nil {
		return "", fmt.Errorf("get relay daemon connection: %w", err)
	}
	_, connID := splitRouteValue(value)
	if connID == "" {
		// 坏值，不是「认不出换代」：当前写入方只会写「实例|连接」两段。
		return "", fmt.Errorf("relay daemon presence is malformed")
	}
	return connID, nil
}

// channelCloseTimeout 限制「通知 daemon 通道关闭」这一步的耗时:它跑在客户端
// 断开的清理路径上,阻塞在这里会拖住 websocket handler 的返回。
const channelCloseTimeout = 3 * time.Second

func (s *relaySvc) AttachDaemon(ctx context.Context, target Route, writer FrameWriter) (func(), error) {
	detach, err := s.attach(ctx, target, PeerDaemon, "", writer)
	if err != nil {
		return nil, err
	}
	// 分派器与这条链路同生共死:它一收工,排着的帧就不该再投,新来的帧也不该再收。
	closeFanout := s.registerFanout(target)
	return func() {
		closeFanout()
		detach()
		s.signalWhenOffline(context.WithoutCancel(ctx), target)
	}, nil
}

// signalWhenOffline 等这台机器的在线登记到期，确实不在了就让账号的各端重读设备清单。
//
// 登记只会自己到期、不主动删除（见 accountchan_svc.FrameTypeDevicePresence），所以这里
// 等满一个 TTL 再看：期间重连的那条连接会把键写回来，那时在线态没有变过，不出声。
// 读不出来时照样说一声——多重读一次清单没有坏处，漏说会让开着的页面一直当它在线。
// 本副本在等的时候退出，这一声就没了；那时各端的通道也断了，重连时会整份重读。
func (s *relaySvc) signalWhenOffline(ctx context.Context, route Route) {
	time.AfterFunc(s.config.OnlineTTL+s.config.OnlineTTL/10, func() {
		if online, err := s.IsDaemonOnline(ctx, route.AccountID, route.Fingerprint); err == nil && online {
			return
		}
		accountchan_svc.BroadcastSignalBestEffort(ctx, route.AccountID, accountchan_svc.FrameTypeDevicePresence)
	})
}

func (s *relaySvc) AttachClient(ctx context.Context, target Route, writer FrameWriter) (string, func(), error) {
	channelID, err := randomID()
	if err != nil {
		return "", nil, err
	}
	if _, ok := writer.(LosslessWriter); ok {
		channelID = losslessChannelPrefix + channelID
	}
	link := &clientLink{FrameWriter: writer}
	detach, err := s.attach(ctx, target, PeerClient, channelID, link)
	if err != nil {
		return "", nil, err
	}
	return channelID, func() {
		if link.gone.Load() {
			// 机器那侧随整条连接一起没了，没有谁可通知；照发只会白等一次投递超时。
			detach()
			return
		}
		// 客户端走了:先把「这条虚拟通道没了」告诉 daemon,再摘掉本地附着。
		// 共享的 relay websocket 还开着,daemon 侧不会收到任何整链路断开事件,
		// 只能靠这个逐通道信号避免留下幽灵对端(见 relay_test 的说明)。
		// 用 WithoutCancel:走到这里时 handler 的 request ctx 通常已经取消了。
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelCloseTimeout)
		defer cancel()
		_ = s.ForwardClient(closeCtx, target, channelID, websocket.BinaryMessage, nil)
		detach()
	}, nil
}

// clientLink 记住这条通道的 daemon 连接是不是已经没了，再把通知转给真正的写端。
type clientLink struct {
	FrameWriter
	gone atomic.Bool
}

func (l *clientLink) DaemonGone() {
	l.gone.Store(true)
	if listener, ok := l.FrameWriter.(DaemonGoneListener); ok {
		listener.DaemonGone()
	}
}

func (s *relaySvc) attach(ctx context.Context, target Route, peer Peer, channelID string, writer FrameWriter) (func(), error) {
	forwarder, ok := s.forwarder.(AttachmentForwarder)
	if !ok {
		return nil, errors.New("relay frame bus does not support websocket attachment")
	}
	return forwarder.Attach(ctx, target, peer, channelID, writer)
}

// ForwardDaemon 只做两件事:拆信封、把内层帧排给它那条虚拟通道。**不等转发完成**。
//
// 调用它的是 daemon 的读循环,而转发在跨副本时要等一次 Redis 投递回执。在这里等
// 就等于让一台机器上所有会话的每一个 token 排同一条队(见 fanout.go 开头)。
//
// 信封解不开是**协议违例**,不是转发失败:它照旧同步报上去,控制器据此拆掉这条链路。
// 而转发本身的失败发生在 worker 里,不再连坐这条共享的物理连接。
func (s *relaySvc) ForwardDaemon(ctx context.Context, target Route, messageType int, frame []byte) error {
	if messageType != websocket.BinaryMessage {
		return errors.New("relay daemon envelope must be a binary websocket message")
	}
	channelID, innerFrame, err := relayenvelope.Unwrap(frame)
	if err != nil {
		return fmt.Errorf("decode relay daemon envelope: %w", err)
	}
	fanout, ok := s.fanoutFor(target)
	if !ok {
		return fmt.Errorf("%w: relay daemon link is not attached", ErrForwardFailed)
	}
	return fanout.enqueue(ctx, channelID, innerFrame)
}

func (s *relaySvc) ForwardClient(ctx context.Context, target Route, channelID string, messageType int, frame []byte) error {
	envelope, err := relayenvelope.Wrap(channelID, frame)
	if err != nil {
		return fmt.Errorf("encode relay client envelope: %w", err)
	}
	return s.forward(ctx, target, PeerClient, "", websocket.BinaryMessage, envelope)
}

func (s *relaySvc) forward(ctx context.Context, target Route, source Peer, channelID string, messageType int, frame []byte) error {
	if err := s.forwarder.Forward(ctx, target, source, channelID, messageType, frame); err != nil {
		return fmt.Errorf("%w: %w", ErrForwardFailed, err)
	}
	return nil
}

func randomID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate relay ID: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

// routeValueSeparator 分开在线态值里的实例与连接。base64.RawURLEncoding 的字母表
// （A-Z a-z 0-9 - _）里没有它，所以两段永远分得开。
const routeValueSeparator = "|"

// routeValue 是在线态键里存的东西：本副本的实例 id + daemon 的这条连接。两段都必须有，
// 少一段的值读回来就是个坏值（见 DaemonConnID）。
func routeValue(route Route) string {
	return route.InstanceID + routeValueSeparator + route.ConnID
}

// splitRouteValue 拆回实例与连接。没有分隔符的值是坏值，连接交回空串——调用方据此
// 把「认不出这条连接」当成事实，而不是把空串当成一个连接身份。
func splitRouteValue(value string) (instanceID, connID string) {
	instanceID, connID, _ = strings.Cut(value, routeValueSeparator)
	return instanceID, connID
}

func routeKey(accountID int64, fingerprint string) string {
	return fmt.Sprintf("relay:daemon:%d:%s", accountID, base64.RawURLEncoding.EncodeToString([]byte(fingerprint)))
}
