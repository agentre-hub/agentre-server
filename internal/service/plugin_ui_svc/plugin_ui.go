// Package plugin_ui_svc 管理账号里带界面的插件：从来源取得指定版本、核对，并给出安装或
// 更新前要确认的内容。
package plugin_ui_svc

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"time"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// limits 是一次取回的上限；timeout 含排队。
type limits struct {
	compressed int64
	extracted  int64
	entries    int
	timeout    time.Duration
	concurrent int
}

var defaultLimits = limits{
	compressed: 100 << 20,
	extracted:  500 << 20,
	entries:    20000,
	timeout:    2 * time.Minute,
	concurrent: 4,
}

// Config 的各项都可省略；它们供测试接管域名解析、连接与证书。
type Config struct {
	LookupIP  safefetch.LookupIPFunc
	Dial      func(ctx context.Context, network, addr string) (net.Conn, error)
	RootCAs   *x509.CertPool
	SSLCAInfo string // git 用的证书文件
}

// PluginUISvc 是带界面插件的领域服务。
type PluginUISvc interface {
	// Preview 从来源取得一个插件并核对，返回确认安装或更新所需的信息；不写数据库，取到的
	// 文件用完即删。清单不合法时返回 *ManifestError。
	Preview(ctx context.Context, userID int64, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error)
}

var defaultSvc PluginUISvc = New(Config{})

func Default() PluginUISvc       { return defaultSvc }
func SetDefault(s PluginUISvc)   { defaultSvc = s }
func New(cfg Config) PluginUISvc { return newService(cfg) }

type pluginUISvc struct {
	cfg    Config
	dialer *safefetch.Dialer
	limits limits
	// slots 限制本实例同时进行的取回。
	slots chan struct{}
}

func newService(cfg Config) *pluginUISvc {
	return &pluginUISvc{
		cfg:    cfg,
		dialer: &safefetch.Dialer{Lookup: cfg.LookupIP, Dial: cfg.Dial},
		limits: defaultLimits,
		slots:  make(chan struct{}, defaultLimits.concurrent),
	}
}

func (s *pluginUISvc) Preview(ctx context.Context, userID int64, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error) {
	source, err := normalizeSource(req.Key, req.Source)
	if err != nil {
		return nil, s.fail(ctx, userID, req.Source, err)
	}
	var out *syncwire.PluginPreview
	err = s.exclusive(ctx, userID, func(ctx context.Context) error {
		key := req.Key
		var installed *syncwire.PluginPayload
		if req.SyncID != "" {
			var err error
			if installed, err = findPlugin(ctx, userID, req.SyncID); err != nil {
				return err
			}
			// 更新只能换成同一个插件的另一个版本。
			key = installed.Key
		}
		fetched, err := s.fetch(ctx, key, source)
		if err != nil {
			return err
		}
		defer fetched.remove()
		out = fetched.preview()
		if installed != nil {
			out.Changes = pluginspec.Diff(installed.Manifest, out.Manifest)
		}
		return nil
	})
	if err != nil {
		return nil, s.fail(ctx, userID, req.Source, err)
	}
	return out, nil
}

func findPlugin(ctx context.Context, userID int64, syncID string) (*syncwire.PluginPayload, error) {
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.Kind != sync_entity.KindPlugin || row.IsDeleted() {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	var payload syncwire.PluginPayload
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		return nil, err
	}
	return &payload, nil
}

// exclusive 在整次操作的时间上限内执行 fn，同一账号跨副本同时只有一个。
func (s *pluginUISvc) exclusive(ctx context.Context, userID int64, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.limits.timeout)
	defer cancel()
	unlock, err := lockAccount(ctx, userID, s.limits.timeout)
	if err != nil {
		return err
	}
	defer unlock()
	return fn(ctx)
}

// fail 把内部错误换成业务错误，并留一行不含地址参数与清单内容的日志。
func (s *pluginUISvc) fail(ctx context.Context, userID int64, source syncwire.PluginSourceRef, err error) error {
	var manifest *ManifestError
	biz := 0
	switch {
	case errors.As(err, &manifest):
		biz = code.PluginManifestInvalid
	case errors.Is(err, errInvalidRequest):
		return i18n.NewError(ctx, code.InvalidParameter)
	case errors.Is(err, safefetch.ErrInvalidURL), errors.Is(err, safefetch.ErrAddressBlocked):
		biz = code.PluginSourceRefused
	case errors.Is(err, safefetch.ErrTooLarge):
		biz = code.PluginSourceTooLarge
	case errors.Is(err, errChecksumMismatch):
		biz = code.PluginChecksumMismatch
	case errors.Is(err, errUnavailable),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		biz = code.PluginSourceUnavailable
	default:
		return err
	}
	logger.Ctx(ctx).Warn("plugin_ui_svc: plugin source refused",
		zap.Int64("userId", userID), zap.String("sourceType", source.Type),
		zap.String("host", sourceHost(source)), zap.Int("code", biz), zap.Error(err))
	if manifest != nil {
		return manifest
	}
	return i18n.NewError(ctx, biz)
}

func sourceHost(source syncwire.PluginSourceRef) string {
	raw := source.Archive
	if raw == "" {
		raw = source.URL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}
