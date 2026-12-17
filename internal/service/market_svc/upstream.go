package market_svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultFetchTimeout 是拉取官方市场索引的超时上限。
const DefaultFetchTimeout = 15 * time.Second

const maxRedirects = 5

// Upstream 抽象官方目录索引的远端拉取。
type Upstream interface {
	Fetch(ctx context.Context, rawURL string) ([]byte, error)
}

// ValidateIndexURL 要求官方索引地址必须是无控制字符、无首尾空白的 HTTPS URL。
func ValidateIndexURL(rawURL string) error {
	if rawURL == "" || strings.TrimSpace(rawURL) != rawURL {
		return errors.New("market index url must be non-empty without surrounding whitespace")
	}
	for _, r := range rawURL {
		if r < 0x20 || r == 0x7f {
			return errors.New("market index url contains control characters")
		}
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse market index url: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return errors.New("market index url must use https with a host")
	}
	return nil
}

type httpUpstream struct {
	client *http.Client
}

// NewHTTPUpstream 构造默认上游拉取器：强制 HTTPS（含重定向）、15 秒超时、5 MiB 上限。
func NewHTTPUpstream() Upstream {
	return newHTTPUpstreamWithClient(&http.Client{Timeout: DefaultFetchTimeout})
}

func newHTTPUpstreamWithClient(base *http.Client) Upstream {
	c := *base
	if c.Timeout <= 0 {
		c.Timeout = DefaultFetchTimeout
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return errors.New("market index redirect limit exceeded")
		}
		if err := ValidateIndexURL(req.URL.String()); err != nil {
			return fmt.Errorf("market index redirect blocked: %w", err)
		}
		return nil
	}
	return &httpUpstream{client: &c}
}

func (u *httpUpstream) Fetch(ctx context.Context, rawURL string) ([]byte, error) {
	if err := ValidateIndexURL(rawURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := u.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("market index upstream status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxIndexBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read market index body: %w", err)
	}
	if len(raw) > MaxIndexBytes {
		return nil, fmt.Errorf("market index exceeds %d bytes", MaxIndexBytes)
	}
	return raw, nil
}
