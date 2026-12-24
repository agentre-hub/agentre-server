// Package plugin_ui_svc 管理账号里带界面的插件：从来源取得指定版本、核对、确认安装
// 或更新、按内容寻址存储与安全读取界面文件，以及未引用文件的定期回收。
package plugin_ui_svc

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

const (
	// MaxAccountUIBytes 是单个账号界面文件合计的容量上限（200 MB，按唯一哈希计一次）。
	MaxAccountUIBytes int64 = 200 << 20
	// FileRetentionWindow 是未被任何已安装版本引用的界面文件的保留时长（24 小时）。
	FileRetentionWindow = 24 * time.Hour
)

// limits 是一次取回的上限；timeout 与 index 含排队。index 是只读市场目录的时限：浏览市场要等
// 每个来源答复，比安装短。
type limits struct {
	compressed int64
	extracted  int64
	entries    int
	timeout    time.Duration
	index      time.Duration
	concurrent int
	// bundledLockWait 是预装等账号锁的上限：它在登录路径上，等不到就留给定时任务。
	bundledLockWait time.Duration
}

var defaultLimits = limits{
	compressed: 100 << 20,
	extracted:  500 << 20,
	entries:    20000,
	timeout:    2 * time.Minute,
	index:      30 * time.Second,
	concurrent: 4,

	bundledLockWait: 5 * time.Second,
}

// Config 的各项都可省略；DataDir 为空时回落到 data/plugin-ui，其余供测试接管时钟、
// 域名解析、连接、配额与证书。
type Config struct {
	DataDir         string
	MaxAccountBytes int64
	Retention       time.Duration
	Now             func() int64
	NewSyncID       func(nowMs int64) string
	LookupIP        safefetch.LookupIPFunc
	Dial            func(ctx context.Context, network, addr string) (net.Conn, error)
	RootCAs         *x509.CertPool
	SSLCAInfo       string // git 用的证书文件
	// Bundled 是随产品附带的插件，省略时用 bundled.Plugins()；测试用它注入虚构插件。
	Bundled []bundled.Plugin
}

// PluginUISvc 是带界面插件的领域服务。
type PluginUISvc interface {
	// Preview 从来源取得一个插件并核对，返回确认安装或更新所需的信息；不写数据库，取到的
	// 文件用完即删。清单不合法时返回 *ManifestError。
	Preview(ctx context.Context, userID int64, req syncwire.PluginPreviewRequest) (*syncwire.PluginPreview, error)
	// Install 确认安装或更新一个插件：重新取回并核对预览给出的提交与文件哈希，先落盘界面
	// 文件，再以同步对象写入插件定义并广播版本变更。新安装的接管它声明的内容，更新不改变
	// 选择时间；别的插件都不改动。
	Install(ctx context.Context, userID int64, req syncwire.PluginInstallRequest) (*syncwire.PluginInstallResult, error)
	// Enable 启用一个带界面的插件，它声明的内容都改由它显示；已经启用且全由它显示时不写入。
	Enable(ctx context.Context, userID int64, req syncwire.PluginEnableRequest) (*syncwire.PluginEnableResult, error)
	// OpenFile 打开当前账号名下按内容哈希存放的界面文件，并在返回前核对磁盘字节的哈希。
	OpenFile(ctx context.Context, userID int64, sha256Hex string) (*OpenedUIFile, error)
	// ListEnabledUI 返回当前账号下启用中的界面插件及此刻由它显示的内容、文件哈希与非密钥
	// 配置；一项都不显示的不列。
	ListEnabledUI(ctx context.Context, userID int64) (*syncwire.PluginUIList, error)
	// ReclaimUnreferenced 刷新所有已安装版本引用的界面文件时间戳，并回收 24 小时未被引用的
	// 文件行与磁盘文件。
	ReclaimUnreferenced(ctx context.Context) (*ReclaimStats, error)
	// PurgeAccountDir 删除该账号在共享卷上的全部界面文件目录（账号删除后调用）。
	PurgeAccountDir(ctx context.Context, userID int64) error

	// EnsureBundled 给账号补齐还没有预装过的附带插件；每个只创建一次，不联网。
	EnsureBundled(ctx context.Context, userID int64) error

	// BundledKeys 返回附带插件的标识。
	BundledKeys() []string
}

var defaultSvc PluginUISvc = New(Config{})

func Default() PluginUISvc       { return defaultSvc }
func SetDefault(s PluginUISvc)   { defaultSvc = s }
func New(cfg Config) PluginUISvc { return newService(cfg) }

// DataDirFromGitDir 从 git 托管数据目录推导同一共享卷上的插件界面文件目录（<data>/plugin-ui）。
func DataDirFromGitDir(gitDataDir string) string {
	clean := filepath.Clean(strings.TrimSpace(gitDataDir))
	if clean == "" || clean == "." {
		return "data/plugin-ui"
	}
	if filepath.Base(clean) == "git" {
		return filepath.Join(filepath.Dir(clean), "plugin-ui")
	}
	return filepath.Join(clean, "plugin-ui")
}

type pluginUISvc struct {
	cfg             Config
	dataDir         string
	maxAccountBytes int64
	retention       time.Duration
	now             func() int64
	newSyncID       func(nowMs int64) string
	dialer          *safefetch.Dialer
	limits          limits
	// slots 限制本实例同时进行的取回。
	slots   chan struct{}
	bundled []bundled.Plugin
}

func newService(cfg Config) *pluginUISvc {
	dir := strings.TrimSpace(cfg.DataDir)
	if dir == "" {
		dir = "data/plugin-ui"
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	maxBytes := cfg.MaxAccountBytes
	if maxBytes <= 0 {
		maxBytes = MaxAccountUIBytes
	}
	retention := cfg.Retention
	if retention <= 0 {
		retention = FileRetentionWindow
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	newSyncID := cfg.NewSyncID
	if newSyncID == nil {
		newSyncID = orgwrite.NewSyncID
	}
	bundledPlugins := cfg.Bundled
	if bundledPlugins == nil {
		bundledPlugins = bundled.Plugins()
	}
	return &pluginUISvc{
		cfg:             cfg,
		dataDir:         dir,
		maxAccountBytes: maxBytes,
		retention:       retention,
		now:             now,
		newSyncID:       newSyncID,
		dialer:          &safefetch.Dialer{Lookup: cfg.LookupIP, Dial: cfg.Dial},
		limits:          defaultLimits,
		slots:           make(chan struct{}, defaultLimits.concurrent),
		bundled:         bundledPlugins,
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
		// 停用着的插件更新后仍然停用，什么也不显示。
		if out.Manifest.UI == nil || (installed != nil && !installed.Enabled) {
			return nil
		}
		live, err := livePlugins(ctx, userID)
		if err != nil {
			return err
		}
		plugins := enabledUIs(live)
		holders := holdersOf(plugins)
		candidate := syncwire.PluginUIHolder{SyncID: req.SyncID, UI: out.Manifest.UI}
		if installed != nil {
			candidate.ClaimedAt = installed.ClaimedAt
		} else {
			candidate.ClaimedAt = syncwire.NextPluginClaimedAt(s.now(), holders)
		}
		out.Takeovers = syncwire.PluginUITakeovers(holders, candidate, nameIn(plugins))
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
	case errors.Is(err, errPreviewStale):
		biz = code.PluginPreviewStale
	case errors.Is(err, errStorageFull):
		biz = code.PluginStorageFull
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
