package app_share_svc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/cago-frame/cago/pkg/limit"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

const shareRateLimitWindowSeconds = 60

var (
	// ErrPublicUnavailable 表示分享不存在、已关闭、已过期、所属账号被停用、所属设备被移除、
	// 应用已删除或不允许分享。
	// 所有情形统一回同一个错误，访客侧据此给出完全一致的状态码与静态页面。
	ErrPublicUnavailable = errors.New("app share: unavailable")
	// ErrPasswordInvalid 表示分享密码错误。
	ErrPasswordInvalid = errors.New("app share: invalid password")
	// ErrPasswordLocked 表示该来源地址在此分享上连续输错次数超限，已进入暂停期。
	ErrPasswordLocked = errors.New("app share: password attempts locked")
)

// PublicShare 是匿名访问校验通过后的分享信息（网页应用带已存 HTML）。
type PublicShare struct {
	Share *app_share_entity.AppShare
	HTML  string
}

type shareAuthSession struct {
	ShareID         int64  `json:"shareId"`
	Prefix          string `json:"prefix"`
	PasswordVersion int64  `json:"pwVer"`
}

func shareAuthKey(token string) string { return "share_auth:" + token }
func sharePwFailKey(shareID int64, ip string) string {
	return fmt.Sprintf("share_pw_fail:%d:%s", shareID, ip)
}
func sharePwLockKey(shareID int64, ip string) string {
	return fmt.Sprintf("share_pw_lock:%d:%s", shareID, ip)
}

// sharePwAcquireScript 在执行 bcrypt 比对之前原子地检查锁并累加尝试次数，
// 同时保证计数器键必然带有有效期（崩溃不会留下永不过期的计数键）。
// 返回 {status, value}：
//   - status == 0: 仍在锁定中，value 为剩余锁定毫秒数
//   - status == 1: 允许本次比对，value 为本次累加后的尝试序号（1..maxAttempts）
//   - status == 2: 超出窗口内尝试上限，value 为剩余窗口毫秒数
var sharePwAcquireScript = goredis.NewScript(`
local lockTTL = redis.call('PTTL', KEYS[1])
if lockTTL > 0 then
    return {0, lockTTL}
end
local count = redis.call('INCR', KEYS[2])
local ttl = redis.call('PTTL', KEYS[2])
if ttl < 0 then
    redis.call('PEXPIRE', KEYS[2], ARGV[2])
    ttl = tonumber(ARGV[2])
end
if count > tonumber(ARGV[1]) then
    return {2, ttl}
end
return {1, count}
`)

// ResolvePublic 按分享前缀解析可用分享。任何不可用原因（不存在、关闭、过期、账号停用、
// 设备被移除、网页应用已删除或无内容、应用不允许分享）都返回 ErrPublicUnavailable；
// 查不成也一样，新请求不能因为拿不到结论就放行。
func (s *Shares) ResolvePublic(ctx context.Context, prefix string) (*PublicShare, error) {
	public, err := s.resolvePublic(ctx, prefix)
	if err != nil {
		return nil, ErrPublicUnavailable
	}
	return public, nil
}

// CheckAvailable 给已经放行的长连接复查：分享确实不可用返回 ErrPublicUnavailable，
// 这一次没查成返回别的错误。
func (s *Shares) CheckAvailable(ctx context.Context, prefix string) error {
	_, err := s.resolvePublic(ctx, prefix)
	return err
}

func (s *Shares) resolvePublic(ctx context.Context, prefix string) (*PublicShare, error) {
	if !app_share_entity.IsValidPrefix(prefix) {
		return nil, ErrPublicUnavailable
	}
	share, err := s.shareRepo().FindByPrefix(ctx, prefix)
	if err != nil {
		logger.Ctx(ctx).Warn("app share lookup failed", zap.Error(err))
		return nil, err
	}
	if !share.IsActive(s.now()) {
		return nil, ErrPublicUnavailable
	}
	if err := checkOwner(ctx, share.UserID); err != nil {
		return nil, err
	}

	switch share.Kind {
	case app_share_entity.KindWeb:
		allowed, err := webShareable(ctx, share.UserID, share.Ref)
		if err != nil {
			logger.Ctx(ctx).Warn("app share web app sync lookup failed",
				zap.Int64("shareId", share.ID), zap.Error(err))
			return nil, err
		}
		if !allowed {
			return nil, ErrPublicUnavailable
		}
		content, err := s.shareRepo().FindContent(ctx, share.ID)
		if err != nil {
			logger.Ctx(ctx).Warn("app share content lookup failed",
				zap.Int64("shareId", share.ID), zap.Error(err))
			return nil, err
		}
		if content == nil || content.HTML == "" {
			return nil, ErrPublicUnavailable
		}
		return &PublicShare{Share: share, HTML: content.HTML}, nil

	case app_share_entity.KindProgram:
		devRepo := device_repo.Device()
		if devRepo == nil {
			return nil, ErrPublicUnavailable
		}
		d, err := devRepo.FindByFingerprint(ctx, share.UserID, share.DeviceFingerprint)
		if err != nil {
			logger.Ctx(ctx).Warn("app share device lookup failed",
				zap.Int64("shareId", share.ID), zap.Error(err))
			return nil, err
		}
		if !d.UsableBy(share.UserID) {
			return nil, ErrPublicUnavailable
		}
		allowed, err := programShareable(ctx, d.ID, share.Ref)
		if err != nil {
			logger.Ctx(ctx).Warn("app share device facts lookup failed",
				zap.Int64("shareId", share.ID), zap.Error(err))
			return nil, err
		}
		if !allowed {
			return nil, ErrPublicUnavailable
		}
		return &PublicShare{Share: share}, nil

	default:
		return nil, ErrPublicUnavailable
	}
}

// checkOwner 看分享的主人还能不能用这个账号。闸门查不成时回的是 code.Unauthorized，
// 账号真的不可用时回的是具体原因。
func checkOwner(ctx context.Context, userID int64) error {
	gate := user_svc.Gate()
	if gate == nil {
		return nil
	}
	err := gate.Check(ctx, userID)
	if err == nil {
		return nil
	}
	var coded *httputils.Error
	if errors.As(err, &coded) && coded.Code == code.Unauthorized {
		return err
	}
	return ErrPublicUnavailable
}

// CheckRateLimit 对单个分享执行两层通用频率限制：先按 (shareID, clientIP) 限制单访客频率，
// 再按 shareID 限制单个分享的总请求上限；任一层超限即返回 (Retry-After 秒数, false)。
// Redis 不可用时按限流中间件同口径 fail-open。
func (s *Shares) CheckRateLimit(ctx context.Context, shareID int64, clientIP string) (int, bool) {
	if s.rc == nil {
		return 0, true
	}
	if s.cfg.PerShareClientRateLimit > 0 {
		clientKey := fmt.Sprintf("%d:%s", shareID, clientIP)
		if retryAfter, ok := s.takeRateLimit(ctx, shareID, "rl:app_share_ip", clientKey, s.cfg.PerShareClientRateLimit); !ok {
			return retryAfter, false
		}
	}
	if s.cfg.PerShareRateLimit > 0 {
		shareKey := strconv.FormatInt(shareID, 10)
		if retryAfter, ok := s.takeRateLimit(ctx, shareID, "rl:app_share", shareKey, s.cfg.PerShareRateLimit); !ok {
			return retryAfter, false
		}
	}
	return 0, true
}

func (s *Shares) takeRateLimit(
	ctx context.Context, shareID int64, prefix, key string, quota int64,
) (int, bool) {
	limiter := limit.NewPeriodLimit(shareRateLimitWindowSeconds, quota, s.rc, prefix)
	_, err := limiter.Take(ctx, key)
	if err == nil {
		return 0, true
	}
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) && httpErr.Status == http.StatusTooManyRequests {
		return shareRateLimitWindowSeconds, false
	}
	logger.Ctx(ctx).Warn("app share rate limit check failed, allowing request",
		zap.Int64("shareId", shareID), zap.String("prefix", prefix), zap.Error(err))
	return 0, true
}

// VerifyAuthToken 核验访客密码 cookie 里的不透明令牌是否绑定到当前分享及当前密码版本。
func (s *Shares) VerifyAuthToken(ctx context.Context, share *app_share_entity.AppShare, token string) (bool, error) {
	if share == nil || token == "" || s.rc == nil {
		return false, nil
	}
	raw, err := s.rc.Get(ctx, shareAuthKey(token)).Bytes()
	if errors.Is(err, goredis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var sess shareAuthSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		return false, nil
	}
	return sess.ShareID == share.ID &&
		sess.Prefix == share.Prefix &&
		sess.PasswordVersion == share.PasswordVersion, nil
}

// AuthenticatePassword 校验访客提交的分享密码。
// 同一来源地址在窗口内连续输错达到上限后进入暂停期，期间直接拒绝；校验通过后在 Redis 写入
// 绑定 (shareId, prefix, passwordVersion) 的访客令牌并返回令牌与建议 cookie 寿命。
func (s *Shares) AuthenticatePassword(
	ctx context.Context, share *app_share_entity.AppShare, clientIP, password string,
) (string, time.Duration, int, error) {
	if share == nil || !share.HasPassword() {
		return "", 0, 0, ErrPublicUnavailable
	}
	if s.rc == nil {
		return "", 0, 0, errors.New("app share: redis not configured")
	}

	lockKey := sharePwLockKey(share.ID, clientIP)
	failKey := sharePwFailKey(share.ID, clientIP)
	res, err := sharePwAcquireScript.Run(
		ctx, s.rc, []string{lockKey, failKey},
		s.cfg.PasswordMaxAttempts, s.cfg.PasswordWindow.Milliseconds(),
	).Int64Slice()
	if err != nil {
		logger.Ctx(ctx).Warn("app share password attempt acquire failed",
			zap.Int64("shareId", share.ID), zap.Error(err))
		return "", 0, 0, err
	}
	if len(res) != 2 {
		return "", 0, 0, errors.New("app share: unexpected password counter result")
	}
	if res[0] != 1 {
		return "", 0, ceilSeconds(time.Duration(res[1]) * time.Millisecond), ErrPasswordLocked
	}
	attempt := res[1]

	// bcrypt 恒定时间比对，日志绝不记录 password 原文。
	compare := s.comparePassword
	if compare == nil {
		compare = bcrypt.CompareHashAndPassword
	}
	if err := compare([]byte(share.PasswordHash), []byte(password)); err != nil {
		if attempt >= s.cfg.PasswordMaxAttempts {
			_ = s.rc.Set(ctx, lockKey, "1", s.cfg.PasswordLockout).Err()
			_ = s.rc.Del(ctx, failKey).Err()
			return "", 0, ceilSeconds(s.cfg.PasswordLockout), ErrPasswordLocked
		}
		return "", 0, 0, ErrPasswordInvalid
	}

	_ = s.rc.Del(ctx, failKey, lockKey).Err()

	token, err := randomOpaqueToken()
	if err != nil {
		return "", 0, 0, err
	}
	ttl := s.cfg.AuthCookieTTL
	if share.ExpiresAt > 0 {
		remaining := time.Duration(share.ExpiresAt-s.now()) * time.Millisecond
		if remaining <= 0 {
			return "", 0, 0, ErrPublicUnavailable
		}
		if remaining < ttl {
			ttl = remaining
		}
	}
	payload, _ := json.Marshal(shareAuthSession{
		ShareID:         share.ID,
		Prefix:          share.Prefix,
		PasswordVersion: share.PasswordVersion,
	})
	if err := s.rc.Set(ctx, shareAuthKey(token), payload, ttl).Err(); err != nil {
		return "", 0, 0, err
	}
	return token, ttl, 0, nil
}

// RecordOpen 将分享的打开次数原子加一。
func (s *Shares) RecordOpen(ctx context.Context, shareID int64) error {
	return s.shareRepo().IncrementOpenCount(ctx, shareID)
}

func randomOpaqueToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func ceilSeconds(d time.Duration) int {
	secs := int(d / time.Second)
	if d%time.Second != 0 {
		secs++
	}
	if secs < 1 {
		return 1
	}
	return secs
}
