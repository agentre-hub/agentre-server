// Package market_svc 负责定时拉取并缓存官方市场目录索引，以及按账号同步标识安全读取自定义市场来源目录。
// 自定义来源地址仅从账号自身的 plugin_source 同步记录中查询，绝不接受客户端直接传入 URL，
// 且复用 plugin_ui_svc 的地址校验、下载限额与并发控制规则。
package market_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

const (
	// DefaultOfficialIndexURL 是未显式配置官方目录地址时的默认索引地址。
	DefaultOfficialIndexURL = "https://raw.githubusercontent.com/agentre-hub/extensions/main/catalog.json"

	// cacheKey 存最近一次成功拉取的官方目录，不设 TTL：拉取失败时保留旧目录。
	cacheKey = "market:official:catalog"
	// errorKey 记录最近一次拉取失败的稳定错误码，成功后清除。
	errorKey = "market:official:error"
	// onDemandLockKey 在缓存为空时跨副本防并发与防失败高频重试的短锁。
	onDemandLockKey = "market:official:pull_lock"
	onDemandLockTTL = 60 * time.Second

	// sourceCacheKeyPrefix 是自定义市场来源成功结果的 Redis 缓存前缀（按 url+ref 哈希，10 分钟过期）。
	sourceCacheKeyPrefix = "market:source:"
	sourceCacheTTL       = 10 * time.Minute

	// ErrorNotConfigured 表示市场服务未装配。
	ErrorNotConfigured = "not_configured"
	// ErrorFetchFailed 表示拉取官方市场索引失败。
	ErrorFetchFailed = "fetch_failed"
	// ErrorInvalidIndex 表示市场索引校验失败（已触达但内容非法）。
	ErrorInvalidIndex = "invalid_index"
	// ErrorUnreachable 表示 server 无法触达该自定义来源（网络不可达、超时、需要凭据或分支不存在）。
	ErrorUnreachable = "unreachable"
	// ErrorRefused 表示该自定义来源地址不符合 server 安全规则（非 HTTPS、含凭据或指向私网/本机/元数据地址）。
	ErrorRefused = "refused"
	// ErrorTooLarge 表示自定义来源索引体积超过上限。
	ErrorTooLarge = "too_large"
)

// Config 是市场目录服务的配置。
type Config struct {
	OfficialIndexURL string
	SourceFetcher    plugin_ui_svc.IndexFetcher
	Now              func() int64
}

// Snapshot 是市场目录的当前视图（目录、最近成功时间、稳定错误码）。
type Snapshot struct {
	Catalog   *Catalog `json:"catalog,omitempty"`
	FetchedAt int64    `json:"fetchedAt"`
	Error     string   `json:"error,omitempty"`
}

// MarketSvc 提供官方市场目录的定时拉取与只读查询，以及账号自定义市场来源的安全读取。
type MarketSvc interface {
	Pull(ctx context.Context) error
	OfficialCatalog(ctx context.Context) (Snapshot, error)
	SourceCatalog(ctx context.Context, userID int64, syncID string, refresh bool) (Snapshot, error)
}

type cachedCatalog struct {
	Catalog   *Catalog `json:"catalog"`
	FetchedAt int64    `json:"fetched_at"`
}

type marketSvc struct {
	officialIndexURL string
	upstream         Upstream
	sourceFetcher    plugin_ui_svc.IndexFetcher
	now              func() int64
	rc               *goredis.Client
}

// New 构造 MarketSvc；未配置 OfficialIndexURL 时回落到官方默认地址。
func New(cfg Config, upstream Upstream, rc *goredis.Client) MarketSvc {
	indexURL := strings.TrimSpace(cfg.OfficialIndexURL)
	if indexURL == "" {
		indexURL = DefaultOfficialIndexURL
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &marketSvc{
		officialIndexURL: indexURL,
		upstream:         upstream,
		sourceFetcher:    cfg.SourceFetcher,
		now:              now,
		rc:               rc,
	}
}

var defaultMarket MarketSvc

// Default 返回已装配的官方市场目录服务；未装配时为 nil。
func Default() MarketSvc { return defaultMarket }

// SetDefault 装配默认实例，由 bootstrap.RegisterDefaults 调用。
func SetDefault(s MarketSvc) { defaultMarket = s }

func (s *marketSvc) Pull(ctx context.Context) error {
	raw, err := s.upstream.Fetch(ctx, s.officialIndexURL)
	if err != nil {
		s.recordError(ctx, ErrorFetchFailed)
		return fmt.Errorf("fetch official market catalog: %w", err)
	}
	cat, err := ParseAndValidateCatalog(raw)
	if err != nil {
		s.recordError(ctx, ErrorInvalidIndex)
		return fmt.Errorf("validate official market catalog: %w", err)
	}
	nowMs := time.Now().UnixMilli()
	cat.FetchedAt = nowMs

	payload, err := json.Marshal(cachedCatalog{
		Catalog:   cat,
		FetchedAt: nowMs,
	})
	if err != nil {
		return fmt.Errorf("marshal official market catalog: %w", err)
	}
	// 不设 TTL：上游暂时不可用时继续返回上次成功的目录。
	if err := s.rc.Set(ctx, cacheKey, payload, 0).Err(); err != nil {
		return fmt.Errorf("cache official market catalog: %w", err)
	}
	_ = s.rc.Del(ctx, errorKey, onDemandLockKey).Err()
	return nil
}

func (s *marketSvc) OfficialCatalog(ctx context.Context) (Snapshot, error) {
	snap, found, err := s.readSnapshot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	// 已有缓存时绝不按需拉取，由定时任务异步刷新。
	if found {
		return snap, nil
	}

	// 首次部署或 Redis 清空后，用跨副本短锁只放行一次按需拉取；锁在失败后保留至过期，避免高频冲击上游。
	acquired, err := s.rc.SetNX(ctx, onDemandLockKey, "1", onDemandLockTTL).Result()
	if err != nil {
		return Snapshot{}, err
	}
	if !acquired {
		return snap, nil
	}

	pullCtx, cancel := context.WithTimeout(ctx, DefaultFetchTimeout)
	defer cancel()
	if pullErr := s.Pull(pullCtx); pullErr != nil {
		logger.Ctx(ctx).Warn("on-demand pull official market catalog", zap.Error(pullErr))
	}
	updated, _, err := s.readSnapshot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	return updated, nil
}

func (s *marketSvc) readSnapshot(ctx context.Context) (Snapshot, bool, error) {
	var snap Snapshot
	var found bool
	raw, err := s.rc.Get(ctx, cacheKey).Result()
	if err != nil && !errors.Is(err, goredis.Nil) {
		return Snapshot{}, false, err
	}
	if err == nil {
		var cached cachedCatalog
		if unmarshalErr := json.Unmarshal([]byte(raw), &cached); unmarshalErr != nil {
			return Snapshot{}, false, fmt.Errorf("decode cached official market catalog: %w", unmarshalErr)
		}
		snap.Catalog = cached.Catalog
		snap.FetchedAt = cached.FetchedAt
		found = true
	}

	lastErr, err := s.rc.Get(ctx, errorKey).Result()
	if err != nil && !errors.Is(err, goredis.Nil) {
		return Snapshot{}, false, err
	}
	if err == nil {
		snap.Error = normalizeErrorCode(lastErr)
	}
	return snap, found, nil
}

func (s *marketSvc) recordError(ctx context.Context, code string) {
	if s.rc == nil || code == "" {
		return
	}
	_ = s.rc.Set(ctx, errorKey, code, 0).Err()
	// 失败时同步刷新短锁，避免缓存为空时定时任务刚失败又被按需请求立刻重试。
	_ = s.rc.Set(ctx, onDemandLockKey, "1", onDemandLockTTL).Err()
}

func normalizeErrorCode(raw string) string {
	switch raw {
	case "", ErrorNotConfigured, ErrorFetchFailed, ErrorInvalidIndex:
		return raw
	default:
		return ErrorFetchFailed
	}
}

func (s *marketSvc) SourceCatalog(ctx context.Context, userID int64, syncID string, refresh bool) (Snapshot, error) {
	syncID = strings.TrimSpace(syncID)
	if syncID == "" {
		return Snapshot{}, i18n.NewError(ctx, code.InvalidParameter)
	}
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return Snapshot{}, err
	}
	if row == nil || row.Kind != sync_entity.KindPluginSource || row.IsDeleted() {
		return Snapshot{}, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	var payload syncwire.PluginSourcePayload
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		logger.Ctx(ctx).Warn("market_svc: custom source payload invalid",
			zap.String("syncId", syncID), zap.String("reason", ErrorInvalidIndex))
		return Snapshot{Error: ErrorInvalidIndex}, nil
	}
	sourceURL := strings.TrimSpace(payload.URL)
	sourceRef := strings.TrimSpace(payload.Ref)
	if sourceURL == "" {
		logger.Ctx(ctx).Warn("market_svc: custom source url empty",
			zap.String("syncId", syncID), zap.String("reason", ErrorRefused))
		return Snapshot{Error: ErrorRefused}, nil
	}

	key := sourceCacheKey(sourceURL, sourceRef)
	if !refresh && s.rc != nil {
		if rawCached, err := s.rc.Get(ctx, key).Result(); err == nil {
			var cached cachedCatalog
			if json.Unmarshal([]byte(rawCached), &cached) == nil && cached.Catalog != nil {
				return Snapshot{Catalog: cached.Catalog, FetchedAt: cached.FetchedAt}, nil
			}
		} else if !errors.Is(err, goredis.Nil) {
			logger.Ctx(ctx).Warn("market_svc: custom source cache read failed",
				zap.String("syncId", syncID), zap.String("reason", "cache_read_failed"))
		}
	}

	if s.sourceFetcher == nil {
		return Snapshot{Error: ErrorNotConfigured}, nil
	}

	raw, commit, err := s.sourceFetcher.FetchMarketIndex(ctx, sourceURL, sourceRef, MaxIndexBytes)
	if err != nil {
		reason := classifySourceFetchError(err)
		logger.Ctx(ctx).Warn("market_svc: custom source fetch failed",
			zap.String("syncId", syncID), zap.String("reason", reason))
		return Snapshot{Error: reason}, nil
	}

	cat, err := ParseAndValidateCatalog(raw)
	if err != nil {
		logger.Ctx(ctx).Warn("market_svc: custom source index invalid",
			zap.String("syncId", syncID), zap.String("reason", ErrorInvalidIndex))
		return Snapshot{Error: ErrorInvalidIndex}, nil
	}

	nowMs := s.now()
	cat.FetchedAt = nowMs
	cat.Commit = commit

	if s.rc != nil {
		if data, err := json.Marshal(cachedCatalog{Catalog: cat, FetchedAt: nowMs}); err == nil {
			if err := s.rc.Set(ctx, key, data, sourceCacheTTL).Err(); err != nil {
				logger.Ctx(ctx).Warn("market_svc: custom source cache write failed",
					zap.String("syncId", syncID), zap.String("reason", "cache_write_failed"))
			}
		}
	}
	return Snapshot{Catalog: cat, FetchedAt: nowMs}, nil
}

func sourceCacheKey(sourceURL, sourceRef string) string {
	sum := sha256.Sum256([]byte(sourceURL + "\x00" + sourceRef))
	return sourceCacheKeyPrefix + hex.EncodeToString(sum[:])
}

func classifySourceFetchError(err error) string {
	switch {
	case errors.Is(err, safefetch.ErrInvalidURL), errors.Is(err, safefetch.ErrAddressBlocked):
		return ErrorRefused
	case errors.Is(err, safefetch.ErrTooLarge):
		return ErrorTooLarge
	case errors.Is(err, plugin_ui_svc.ErrIndexMissing):
		return ErrorInvalidIndex
	default:
		return ErrorUnreachable
	}
}
