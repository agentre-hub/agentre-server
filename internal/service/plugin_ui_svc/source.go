package plugin_ui_svc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

const (
	tempDirPrefix     = "agentre-plugin-"
	maxSourceURLBytes = 2048
	maxSourceRefBytes = 255
	pluginManifest    = "plugin.json"
	marketIndex       = "index.json"
)

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// normalizeSource 核对来源的写法并去掉这种来源用不到的字段；不访问网络。
func normalizeSource(key string, in syncwire.PluginSourceRef) (syncwire.PluginSourceRef, error) {
	src := syncwire.PluginSourceRef{
		Type:         in.Type,
		URL:          strings.TrimSpace(in.URL),
		Ref:          strings.TrimSpace(in.Ref),
		Commit:       strings.ToLower(strings.TrimSpace(in.Commit)),
		SourceSyncID: in.SourceSyncID,
	}
	if len(src.URL) > maxSourceURLBytes || len(in.Archive) > maxSourceURLBytes ||
		!validRef(src.Ref) || (src.Commit != "" && !commitPattern.MatchString(src.Commit)) {
		return src, errInvalidRequest
	}
	switch in.Type {
	case syncwire.PluginSourceGit:
		var err error
		if src.Path, err = cleanSubPath(strings.TrimSpace(in.Path)); err != nil {
			return src, err
		}
		return src, safefetch.CheckURL(src.URL)
	case syncwire.PluginSourceIndex:
		src.Archive = strings.TrimSpace(in.Archive)
		src.SHA256 = strings.ToLower(strings.TrimSpace(in.SHA256))
		if pluginspec.ValidateKey(key) != nil || (src.Archive == "") != (src.SHA256 == "") {
			return src, errInvalidRequest
		}
		if src.Archive == "" {
			return src, safefetch.CheckURL(src.URL)
		}
		if !sha256Pattern.MatchString(src.SHA256) {
			return src, errInvalidRequest
		}
		if src.URL != "" {
			if err := safefetch.CheckURL(src.URL); err != nil {
				return src, err
			}
		}
		return src, safefetch.CheckURL(src.Archive)
	default:
		return src, errInvalidRequest
	}
}

func validRef(ref string) bool {
	return len(ref) <= maxSourceRefBytes && !strings.HasPrefix(ref, "-") &&
		!strings.ContainsAny(ref, " ~^:?*[\\") && !strings.Contains(ref, "..") && !strings.Contains(ref, "@{") &&
		!strings.ContainsFunc(ref, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func cleanSubPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	cleaned := path.Clean(p)
	if !filepath.IsLocal(cleaned) || strings.ContainsAny(p, "\\\x00\r\n") {
		return "", errInvalidRequest
	}
	if cleaned == "." {
		return "", nil
	}
	return cleaned, nil
}

// fetchedPlugin 是取到临时目录里、清单已核对的插件；用完必须 remove。
type fetchedPlugin struct {
	workDir string
	dir     string
	// source 钉到具体的提交或校验值。
	source syncwire.PluginSourceRef
	plugin *pluginspec.Plugin
}

func (p *fetchedPlugin) remove() { _ = os.RemoveAll(p.workDir) }

func (p *fetchedPlugin) preview() *syncwire.PluginPreview {
	manifest := pluginspec.Normalize(p.plugin)
	name := manifest.DisplayName
	if name == "" {
		name = p.plugin.Name
	}
	// 图标读不出来时留空，界面改显示文字头像。
	icon, _ := pluginspec.LoadIconDataURI(p.dir, p.plugin.Agentre.Icon)
	return &syncwire.PluginPreview{
		Key: p.plugin.Name, Name: name, Version: p.plugin.Version, Description: p.plugin.Description,
		Icon: icon, Source: p.source, Manifest: manifest,
	}
}

// fetch 取得来源里的插件并核对清单；key 非空时来源里的必须是它。source 须经 normalizeSource。
func (s *pluginUISvc) fetch(ctx context.Context, key string, source syncwire.PluginSourceRef) (*fetchedPlugin, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	workDir, err := os.MkdirTemp("", tempDirPrefix)
	if err != nil {
		return nil, err
	}
	out := &fetchedPlugin{workDir: workDir, dir: filepath.Join(workDir, "plugin"), source: source}
	if err := s.fetchInto(ctx, key, out); err != nil {
		out.remove()
		return nil, err
	}
	return out, nil
}

func (s *pluginUISvc) fetchInto(ctx context.Context, key string, out *fetchedPlugin) error {
	if err := os.Mkdir(out.dir, 0o700); err != nil {
		return err
	}
	// 代理发现地址被拒或下载超限时用 cancel 立即停下 git，原因以它为准。
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if err := s.fetchSource(ctx, cancel, key, out); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return cause
		}
		return err
	}
	plugin, _, err := pluginspec.ParsePlugin(out.dir)
	if err != nil {
		return specProblem(err, pluginManifest)
	}
	if pluginspec.ValidateKey(plugin.Name) != nil || (key != "" && plugin.Name != key) {
		return manifestProblem(pluginManifest, "name", plugin.Name)
	}
	out.plugin = plugin
	return nil
}

func (s *pluginUISvc) fetchSource(ctx context.Context, cancel context.CancelCauseFunc, key string, out *fetchedPlugin) error {
	src := &out.source
	if src.Type == syncwire.PluginSourceIndex && src.Archive == "" && isJSONIndex(src.URL) {
		var raw bytes.Buffer
		if err := s.download(ctx, src.URL, pluginspec.MaxIndexBytes, &raw); err != nil {
			return err
		}
		entry, err := findIndexEntry(raw.Bytes(), key)
		if err != nil {
			return err
		}
		if entry.Archive == "" {
			// 这种索引不在仓库里，条目里的相对路径无处可取。
			return fmt.Errorf("%w: index entry has no archive", errUnavailable)
		}
		src.Archive, src.SHA256 = entry.Archive, entry.SHA256
	}
	if src.Archive != "" {
		return s.fetchArchive(ctx, out)
	}

	repo, err := s.openRepo(ctx, cancel, out.workDir, src.URL)
	if err != nil {
		return err
	}
	defer repo.close()
	if src.Commit == "" {
		if src.Commit, err = repo.resolve(src.Ref); err != nil {
			return err
		}
	}
	if err := repo.fetch(src.Commit); err != nil {
		return err
	}
	if src.Type == syncwire.PluginSourceIndex {
		raw, err := repo.readFile(src.Commit, marketIndex, pluginspec.MaxIndexBytes)
		if err != nil {
			return err
		}
		entry, err := findIndexEntry(raw, key)
		if err != nil {
			return err
		}
		if entry.Archive != "" {
			src.Archive, src.SHA256 = entry.Archive, entry.SHA256
			return s.fetchArchive(ctx, out)
		}
		src.Type = syncwire.PluginSourceGit
		if src.Path, err = cleanSubPath(entry.Path); err != nil {
			return manifestProblem(marketIndex, "plugins.path", entry.Path)
		}
	}
	return repo.extract(src.Commit, src.Path, out.dir)
}

func isJSONIndex(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".json")
}

func findIndexEntry(raw []byte, key string) (pluginspec.IndexEntry, error) {
	index, _, err := pluginspec.ParseIndex(raw)
	if err != nil {
		return pluginspec.IndexEntry{}, specProblem(err, marketIndex)
	}
	i := slices.IndexFunc(index.Plugins, func(e pluginspec.IndexEntry) bool { return e.ID == key })
	if i < 0 {
		return pluginspec.IndexEntry{}, fmt.Errorf("%w: not in the index", errUnavailable)
	}
	entry := index.Plugins[i]
	if entry.Archive != "" {
		if err := safefetch.CheckURL(entry.Archive); err != nil {
			return pluginspec.IndexEntry{}, err
		}
	}
	return entry, nil
}

func (s *pluginUISvc) fetchArchive(ctx context.Context, out *fetchedPlugin) error {
	file, err := os.Create(filepath.Join(out.workDir, "archive.tar.gz"))
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if err := s.download(ctx, out.source.Archive, s.limits.compressed, io.MultiWriter(file, hash)); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != out.source.SHA256 {
		return errChecksumMismatch
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := extractTarGz(ctx, file, out.dir, s.limits); err != nil {
		if errors.Is(err, errBadArchive) {
			return manifestProblem("", "", "invalid archive")
		}
		return err
	}
	out.dir = unwrapSingleDir(out.dir)
	return nil
}

// download 把 rawURL 的内容写进 w，边写边计，超过 limit 立即停止。
func (s *pluginUISvc) download(ctx context.Context, rawURL string, limit int64, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return safefetch.ErrInvalidURL
	}
	resp, err := s.dialer.Client(s.cfg.RootCAs).Do(req)
	if err != nil {
		if errors.Is(err, safefetch.ErrInvalidURL) || errors.Is(err, safefetch.ErrAddressBlocked) {
			return errors.Unwrap(err)
		}
		// *url.Error 带着完整地址，跳转错误还会带上 Location；日志里只留错误类型。
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return fmt.Errorf("%w: download failed (%T)", errUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: download answered %d", errUnavailable, resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return safefetch.ErrTooLarge
	}
	body := &countingReader{ctx: ctx, r: resp.Body, remain: limit}
	if _, err := io.Copy(w, body); err != nil {
		if body.err != nil && !errors.Is(err, safefetch.ErrTooLarge) {
			return fmt.Errorf("%w: download interrupted (%T)", errUnavailable, err)
		}
		return err
	}
	return nil
}
