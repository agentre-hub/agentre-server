package plugin_ui_svc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

// ErrIndexUnavailable 表示 server 无法触达自定义市场来源（连不上、超时、需要凭据或分支不存在）。
var ErrIndexUnavailable = errors.New("market source unavailable")

// ErrIndexMissing 表示仓库取到了，但里面没有 index.json。
var ErrIndexMissing = errors.New("market source has no index.json")

// IndexFetcher 从自定义市场来源安全拉取原始索引字节与（git 来源的）提交哈希。
type IndexFetcher interface {
	FetchMarketIndex(ctx context.Context, rawURL, ref string, maxBytes int64) (raw []byte, commit string, err error)
}

// DefaultIndexFetcher 返回默认插件服务的索引拉取器；未装配 *pluginUISvc 时返回 nil。
func DefaultIndexFetcher() IndexFetcher {
	if s, ok := defaultSvc.(*pluginUISvc); ok {
		return s
	}
	return nil
}

// FetchMarketIndex 复用插件安装的安全拉取规则读取单个自定义市场来源的索引：
// JSON 索引直连 HTTPS 下载；git 仓库经代理浅拉取并读取 index.json，同时返回解析出的提交哈希。
func (s *pluginUISvc) FetchMarketIndex(ctx context.Context, rawURL, ref string, maxBytes int64) ([]byte, string, error) {
	urlStr := strings.TrimSpace(rawURL)
	refStr := strings.TrimSpace(ref)
	if len(urlStr) > maxSourceURLBytes || !validRef(refStr) {
		return nil, "", safefetch.ErrInvalidURL
	}
	if err := safefetch.CheckURL(urlStr); err != nil {
		return nil, "", err
	}
	if maxBytes <= 0 {
		maxBytes = pluginspec.MaxIndexBytes
	}

	ctx, cancelTimeout := context.WithTimeout(ctx, s.limits.index)
	defer cancelTimeout()

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, "", ErrIndexUnavailable
	}

	if isJSONIndex(urlStr) {
		var raw bytes.Buffer
		if err := s.download(ctx, urlStr, maxBytes, &raw); err != nil {
			return nil, "", classifyIndexError(ctx, err)
		}
		return raw.Bytes(), "", nil
	}

	workDir, err := os.MkdirTemp("", tempDirPrefix)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	repo, err := s.openRepo(ctx, cancel, workDir, urlStr)
	if err != nil {
		return nil, "", classifyIndexError(ctx, err)
	}
	defer repo.close()

	commit, err := repo.resolve(refStr)
	if err != nil {
		return nil, "", classifyIndexError(ctx, err)
	}
	if err := repo.fetch(commit); err != nil {
		return nil, "", classifyIndexError(ctx, err)
	}
	raw, err := repo.readFile(commit, marketIndex, maxBytes)
	if err != nil && ctx.Err() == nil && !errors.Is(err, safefetch.ErrTooLarge) {
		return nil, "", ErrIndexMissing
	}
	if err != nil {
		return nil, "", classifyIndexError(ctx, err)
	}
	return raw, commit, nil
}

func classifyIndexError(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	switch {
	case errors.Is(err, safefetch.ErrInvalidURL):
		return safefetch.ErrInvalidURL
	case errors.Is(err, safefetch.ErrAddressBlocked):
		return safefetch.ErrAddressBlocked
	case errors.Is(err, safefetch.ErrTooLarge):
		return safefetch.ErrTooLarge
	default:
		return ErrIndexUnavailable
	}
}
