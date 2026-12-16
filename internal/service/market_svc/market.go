// Package market_svc 负责定时拉取并缓存官方市场目录索引，供控制台只读查询。
// server 只拉取部署配置的官方索引地址，从不访问用户填写的自定义来源地址。
package market_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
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

	// ErrorNotConfigured 表示官方市场服务未装配。
	ErrorNotConfigured = "not_configured"
	// ErrorFetchFailed 表示拉取官方市场索引失败。
	ErrorFetchFailed = "fetch_failed"
	// ErrorInvalidIndex 表示官方市场索引校验失败。
	ErrorInvalidIndex = "invalid_index"
)

// Config 是市场目录服务的配置。
type Config struct {
	OfficialIndexURL string
}

// Snapshot 是官方市场目录的当前视图（目录、最近成功时间、最近错误）。
type Snapshot struct {
	Catalog   *Catalog `json:"catalog,omitempty"`
	FetchedAt int64    `json:"fetchedAt"`
	Error     string   `json:"error,omitempty"`
}

// MarketSvc 提供官方市场目录的定时拉取与只读查询。
type MarketSvc interface {
	Pull(ctx context.Context) error
	OfficialCatalog(ctx context.Context) (Snapshot, error)
}

type cachedCatalog struct {
	Catalog   *Catalog `json:"catalog"`
	FetchedAt int64    `json:"fetched_at"`
}

type marketSvc struct {
	officialIndexURL string
	upstream         Upstream
	rc               *goredis.Client
}

// New 构造 MarketSvc；未配置 OfficialIndexURL 时回落到官方默认地址。
func New(cfg Config, upstream Upstream, rc *goredis.Client) MarketSvc {
	indexURL := strings.TrimSpace(cfg.OfficialIndexURL)
	if indexURL == "" {
		indexURL = DefaultOfficialIndexURL
	}
	return &marketSvc{
		officialIndexURL: indexURL,
		upstream:         upstream,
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
