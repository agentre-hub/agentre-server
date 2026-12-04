// Package session 提供 Redis-backed 浏览器 session 存储 + cookie 编码。
//
// 数据结构：
//
//	session:<sid>       -> JSON{user_id, csrf_token, created_at, user_agent, ip, last_active_at}
//	user_sessions:<uid> -> SET{sid}，一个账号当前有哪些登录会话
//
// TTL：滑动，长度是签发那一刻的 runtimesettings.Current().SessionTTL，记在载荷里
// （规格 2026-12-03「设置」：有效期类改动只影响之后新签发的凭据，已签发的按签发时的
// 有效期到期）。每次 Get 按这条会话自己的有效期重写 session key（顺带记下最后活动
// 时间），并把归集集合的 TTL 推到至少同样远——集合不能比它收录的任何一条会话先过期。
package session

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
)

// CookieName 是 http（dev）部署下浏览器 session cookie 的名字。
//
// 它不是配置项：这枚 cookie 只由本服务写、也只由本服务读（写在 auth_ctr /
// passkey_ctr，读在 middleware 与各控制器），名字唯一的作用是和自己对上。改它的
// 效果只有一个——所有在线用户当场掉线。
//
// https 部署下用的是 HostCookieName；两者之间怎么选是 auth_svc.AuthSvc.CookieName()
// 唯一的职责，本包不做这个判断——它不知道这次部署是不是 https。
const CookieName = "server_session"

// HostCookieName 是 https 部署下浏览器 session cookie 的名字。
//
// `__Host-` 前缀是浏览器自己校验的契约：种下它的 Set-Cookie 必须同时带 Secure、
// Path=/、且不带 Domain——SetCookie 发的正是这三样，ClearCookie 据此按名字反推
// Secure（cookie.go）。满足这三条之后，浏览器保证这枚 cookie 只能是本站在 https
// 下自己种的，同站的另一个子域、或任何 http 页面都种不进来，这是同站转发应用
// （<前缀>.<base_domain>）唯一拿不走控制台会话的一层。
const HostCookieName = "__Host-" + CookieName

// ipMaxLen 是 IP 的存储宽度，与 device_tokens.ip 的 varchar(45) 同规格：
// 客户端能塞进代理头的东西长度不由我们决定，落存储的宽度必须是个定数。
const ipMaxLen = 45

// uaMaxLen 是 User-Agent 的存储宽度。
//
// 与 IP 同一个理由，只是它更值钱一点：UA 完全由客户端决定，而 net/http 默认允许
// 的请求头总量是 1 MB。不收口的话，一条会话就能在 Redis 上占掉那么多、被滑动 TTL
// 每读一次重写一遍、并且原样出现在 /account 的会话清单上。真实 UA 都在 256 字节
// 以内，512 留了一倍余量，超出的部分对「认出这是哪个浏览器」没有任何贡献。
const uaMaxLen = 512

// Session 是 Redis 中的 session payload。
type Session struct {
	UserID    int64  `json:"userId"`
	CSRFToken string `json:"csrf_token"`
	CreatedAt int64  `json:"created_at"`
	// UserAgent 是建立这次会话时的 User-Agent **原文**：不解析、不归一。
	// 任何 UA 解析都是猜测，猜错会让用户在清单上认错浏览器、撤销掉正在用的那一条。
	UserAgent string `json:"user_agent,omitempty"`
	IP        string `json:"ip,omitempty"`
	// LastActiveAt 是这次会话最后一次被读到的时刻（毫秒），也就是滑动 TTL 的那一刻。
	LastActiveAt int64 `json:"last_active_at,omitempty"`
	// LifetimeSeconds 是签发那一刻的网页登录有效期（秒）。之后改设置不影响它：滑动与
	// cookie 的寿命都按这一个值。
	LifetimeSeconds int64 `json:"lifetime_s,omitempty"`
}

// Lifetime 是这条会话签发时的有效期；载荷里没有记（字段出现之前写下的会话）时按此刻
// 的设置。
func (s *Session) Lifetime() time.Duration {
	if s.LifetimeSeconds > 0 {
		return time.Duration(s.LifetimeSeconds) * time.Second
	}
	return ttl()
}

// Client 是建立会话时的客户端信息，由 HTTP 层从请求头取。
type Client struct {
	UserAgent string
	IP        string
}

// Info 是清单里的一条登录会话。
//
// 刻意不复用 Session：那里带着 CSRF token，而清单是要发给浏览器的东西，
// 结构上不给它任何漏出去的机会。
type Info struct {
	SID          string
	UserAgent    string
	IP           string
	CreatedAt    int64
	LastActiveAt int64
}

// Store 封装 Redis session 读写。cookie 名不是配置项，直接取包常量 CookieName。
type Store struct {
	rc *goredis.Client
}

// New 构造 store。
//
// TTL 不在构造期确定：签发时从运行设置取当时生效的值并记进载荷，之后这条会话的滑动
// 一直按它。改设置只影响之后新签发的会话。
func New(rc *goredis.Client) *Store {
	return &Store{rc: rc}
}

// ttl 是此刻生效的会话滑动 TTL。
func ttl() time.Duration { return runtimesettings.Current().SessionTTL }

func sessionKey(sid string) string { return "session:" + sid }

// userSessionsKey 是「这个账号有哪些登录会话」的归集键，成员就是 sid 本身。
//
// 成员不带时间戳（与 session_relay_ticket 的手法差别就在这里）：撤销一次会话是直接
// 删 key，不需要算黑名单 TTL；而 session 是滑动 TTL，写进成员的时刻一滑就是错的。
func userSessionsKey(userID int64) string {
	return "user_sessions:" + strconv.FormatInt(userID, 10)
}

// Create 新建 session，返回 sid 与 session payload。
func (s *Store) Create(ctx context.Context, userID int64, client Client) (string, *Session, error) {
	sid, err := randomToken(32)
	if err != nil {
		return "", nil, err
	}
	csrf, err := randomToken(24)
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UnixMilli()
	lifetime := ttl()
	sess := &Session{
		UserID:          userID,
		CSRFToken:       csrf,
		CreatedAt:       now,
		UserAgent:       truncate(client.UserAgent, uaMaxLen),
		IP:              truncate(client.IP, ipMaxLen),
		LastActiveAt:    now,
		LifetimeSeconds: int64(lifetime / time.Second),
	}
	body, _ := json.Marshal(sess)
	if err := s.rc.Set(ctx, sessionKey(sid), body, sess.Lifetime()).Err(); err != nil {
		return "", nil, err
	}
	// 归集失败就让整次登录失败（fail-closed，与 auth_svc.IssueRelayTicket 同向）：进不了索引的
	// 会话既不会出现在清单里，也永远不会被「登出其它全部」撤掉——那是一次用户自己
	// 看不见、也关不掉的登录。宁可让他重登一次。
	if err := s.index(ctx, userID, sid, sess.Lifetime()); err != nil {
		// 已经写进去的 key 没人拿得到（sid 不返回），顺手删掉别让它白占一份 TTL。
		_ = s.rc.Del(ctx, sessionKey(sid)).Err()
		return "", nil, err
	}
	return sid, sess, nil
}

// index 把 sid 收进账号的归集集合，并把集合 TTL 推到至少与会话同样远。
func (s *Store) index(ctx context.Context, userID int64, sid string, lifetime time.Duration) error {
	key := userSessionsKey(userID)
	if err := s.rc.SAdd(ctx, key, sid).Err(); err != nil {
		return err
	}
	_, err := s.rc.Pipelined(ctx, func(p goredis.Pipeliner) error {
		extendIndex(ctx, p, key, lifetime)
		return nil
	})
	return err
}

// extendIndex 只把集合的到期时刻往后推、从不往前拉：集合里的会话签发时的有效期各不
// 相同（中途改过设置），一条短会话的写入不能让长会话先从索引里掉出去。NX 给还没有
// 到期时刻的集合（刚 SADD 出来）设一个，GT 只在更远时覆盖（Redis 7.0+）。
func extendIndex(ctx context.Context, p goredis.Pipeliner, key string, lifetime time.Duration) {
	p.ExpireNX(ctx, key, lifetime)
	p.ExpireGT(ctx, key, lifetime)
}

// Get 取 session，命中则刷新 TTL 并记下最后活动时间；未命中返 (nil, nil)。
func (s *Store) Get(ctx context.Context, sid string) (*Session, error) {
	if sid == "" {
		return nil, nil
	}
	sess, err := s.read(ctx, sid)
	if err != nil || sess == nil {
		return nil, err
	}
	// 滑动 TTL：重写整条载荷而不是单发 EXPIRE，同一条命令顺带把「最后活动时间」记上。
	// 集合自身的 TTL 跟着一起滑，否则一条一直在用、TTL 一直被续的会话会在集合到点时
	// 从索引里掉出去，清单和「登出其它全部」从此都看不见它。
	//
	// SADD 不是多余的：索引是尽力而为的。三条写在一个 pipeline 里、失败一律忽略，而
	// 集合键与会话键是两个独立的 key——集合键可能被淘汰、也可能因为某次写失败没跟上，
	// 于是「会话还活着、却不在索引里」是当前版本就会遇到的状态：这样的会话既不出现在
	// 清单上，也扛得过「登出其它全部」——而丢了笔记本的人按的正是那个按钮。每被用到
	// 一次就补回去，索引因此自己收敛。
	//
	// 三条写并成一次 pipeline：这是每个已登录请求都要走的路，多一个往返就是全站的
	// 常态开销。写失败一律忽略——滑不动 TTL 顶多让这次登录
	// 早一点到期，不该反过来把人从当前请求里踢出去。
	sess.LastActiveAt = time.Now().UnixMilli()
	body, _ := json.Marshal(sess)
	slideTTL := sess.Lifetime()
	_, _ = s.rc.Pipelined(ctx, func(p goredis.Pipeliner) error {
		// XX：只在 key 还在时写。少了它，另一个副本在这次请求读到载荷之后、写回之前
		// 执行的登出就会被这条 SET 原地复活，「登出其它全部」变成撤不干净。
		p.SetXX(ctx, sessionKey(sid), body, slideTTL)
		p.SAdd(ctx, userSessionsKey(sess.UserID), sid)
		extendIndex(ctx, p, userSessionsKey(sess.UserID), slideTTL)
		return nil
	})
	return sess, nil
}

// read 读出载荷但**不**碰 TTL。
func (s *Store) read(ctx context.Context, sid string) (*Session, error) {
	val, err := s.rc.Get(ctx, sessionKey(sid)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sess Session
	if err := json.Unmarshal(val, &sess); err != nil {
		return nil, err
	}
	return &sess, nil
}

// Exists 报告 session 是否还在，且**不**滑动 TTL。
//
// 与 Get 的区别就在这一点上：给长连接反复轮询「这次登录还有效吗」用 Get 的话，
// 一条空闲的 websocket 就能把 14 天的滑动 TTL 无限续下去，session 永远不过期。
func (s *Store) Exists(ctx context.Context, sid string) (bool, error) {
	if sid == "" {
		return false, nil
	}
	n, err := s.rc.Exists(ctx, sessionKey(sid)).Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListByUser 列出一个账号当前全部登录会话，最近活动的在前。
//
// 存活判据一律是 session:<sid> 还在不在：滑动 TTL 让集合无法预知成员何时消失，
// 死成员只能在这里当场 SREM 回收，这是它唯一的回收路径。
//
// 全程不滑动任何 TTL——载荷用裸读而不是 Get 取，否则打开一次清单就等于把名下
// 所有会话都续了 14 天，「看一眼」变成了「全部续命」。
func (s *Store) ListByUser(ctx context.Context, userID int64) ([]Info, error) {
	key := userSessionsKey(userID)
	sids, err := s.rc.SMembers(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	if len(sids) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(sids))
	for _, sid := range sids {
		keys = append(keys, sessionKey(sid))
	}
	vals, err := s.rc.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	list := make([]Info, 0, len(sids))
	var dead []any
	for i, sid := range sids {
		raw, ok := vals[i].(string)
		if !ok { // key 不在了：这次登录已经过期
			dead = append(dead, sid)
			continue
		}
		var sess Session
		if err := json.Unmarshal([]byte(raw), &sess); err != nil {
			// 载荷坏了的会话连鉴权都过不去（Get 会报错），但 key 还在，不能当死成员
			// 摘掉——留着，等它自然过期后由下一次读清单回收。
			logger.Ctx(ctx).Warn("session.ListByUser: 会话载荷无法解析，本条不列出",
				zap.Int64("userId", userID), zap.Error(err))
			continue
		}
		list = append(list, Info{
			SID:          sid,
			UserAgent:    sess.UserAgent,
			IP:           sess.IP,
			CreatedAt:    sess.CreatedAt,
			LastActiveAt: sess.LastActiveAt,
		})
	}
	if len(dead) > 0 {
		if err := s.rc.SRem(ctx, key, dead...).Err(); err != nil {
			// 没摘掉不影响这次结果（死成员已经不在返回里），下次读清单再摘。
			logger.Ctx(ctx).Warn("session.ListByUser: 回收失效会话成员失败",
				zap.Int64("userId", userID), zap.Error(err))
		}
	}
	// 定序，最近活动的在前：集合成员本身是无序的，不排的话同一份清单每次刷新都在跳。
	sort.Slice(list, func(i, j int) bool {
		if list[i].LastActiveAt != list[j].LastActiveAt {
			return list[i].LastActiveAt > list[j].LastActiveAt
		}
		if list[i].CreatedAt != list[j].CreatedAt {
			return list[i].CreatedAt > list[j].CreatedAt
		}
		return list[i].SID < list[j].SID
	})
	return list, nil
}

// FindByHandle 在账号名下的会话清单里按对外句柄找回一条会话；找不到返回
// (零值, false, nil)。sid 本身不外发，后台的「结束这一条」只能按句柄指明目标，
// 由这里换回删除需要的 sid。
//
// 与 ListByUser 同一条理由：全程不滑动任何 TTL，否则看一眼后台就等于把名下所有
// 登录一起续命。死成员照常由 ListByUser 回收。
func (s *Store) FindByHandle(ctx context.Context, userID int64, handle string) (Info, bool, error) {
	if handle == "" {
		return Info{}, false, nil
	}
	list, err := s.ListByUser(ctx, userID)
	if err != nil {
		return Info{}, false, err
	}
	for _, info := range list {
		if Handle(info.SID) == handle {
			return info, true, nil
		}
	}
	return Info{}, false, nil
}

// Delete 删除 session，并把它从账号的归集集合里摘掉。
func (s *Store) Delete(ctx context.Context, sid string) error {
	if sid == "" {
		return nil
	}
	// 先读出归属账号：集合键里有 uid，删完 key 就再也问不出来了。读不出来（已过期或
	// Redis 出错）不拦着删——删 key 才是登出的实质动作，索引里留下的死成员由
	// ListByUser 回收。
	sess, err := s.read(ctx, sid)
	if err != nil {
		logger.Ctx(ctx).Warn("session.Delete: 读取会话归属账号失败，索引成员留给读清单回收",
			zap.Error(err))
	}
	if err := s.rc.Del(ctx, sessionKey(sid)).Err(); err != nil {
		return err
	}
	if sess != nil {
		if err := s.rc.SRem(ctx, userSessionsKey(sess.UserID), sid).Err(); err != nil {
			// 会话已经删掉了，登出本身已经成功，不因为索引没摘干净把它报成失败。
			logger.Ctx(ctx).Warn("session.Delete: 从账号会话索引摘除失败，留给读清单回收",
				zap.Int64("userId", sess.UserID), zap.Error(err))
		}
	}
	return nil
}

// truncate 按字节上限截断，但落刀点退到最近的**字符**边界上：切出半个 rune 的
// 结果是一段非法 UTF-8，json.Marshal 会把它换成 U+FFFD，于是清单上多出一个乱码
// 尾巴。IP 是 ASCII，这一步对它没有区别。
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
