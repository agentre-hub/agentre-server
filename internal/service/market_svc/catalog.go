package market_svc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

const (
	// MaxIndexBytes 是官方市场索引文件的体积上限（5 MiB）。
	MaxIndexBytes = 5 << 20
	// MaxIconBytes 是内联图标解码后的体积上限（64 KiB），与桌面端一致。
	MaxIconBytes = 64 << 10

	kindPlugin = "plugin"
	kindApp    = "app"
)

var (
	pluginKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	sha256HexPattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
)

// Catalog 是市场目录的校验与缓存结构。
type Catalog struct {
	Commit    string         `json:"commit,omitempty"`
	FetchedAt int64          `json:"fetched_at"`
	Plugins   []CatalogEntry `json:"plugins,omitempty"`
	Apps      []CatalogEntry `json:"apps,omitempty"`
	Errors    []CatalogError `json:"errors,omitempty"`
}

// CatalogError 记录索引中单个损坏条目的错误，不阻断其余有效条目。
type CatalogError struct {
	Section string `json:"section"`
	Index   int    `json:"index"`
	ID      string `json:"id,omitempty"`
	Message string `json:"message"`
}

// CatalogEntry 与桌面端 pluginstore.CatalogEntry 同形（扁平 snake_case），承载内联摘要与安装定位。
type CatalogEntry struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Name        string   `json:"name,omitempty"`
	DisplayName string   `json:"display_name,omitempty"`
	Description string   `json:"description,omitempty"`
	Version     string   `json:"version,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
	Homepage    string   `json:"homepage,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Icon        string   `json:"icon,omitempty"`

	Path    string `json:"path,omitempty"`
	Archive string `json:"archive,omitempty"`
	SHA256  string `json:"sha256,omitempty"`

	Manifest *syncwire.PluginManifest `json:"manifest,omitempty"`

	AppKind      string                      `json:"app_kind,omitempty"`
	Run          []string                    `json:"run,omitempty"`
	Entry        string                      `json:"entry,omitempty"`
	Autostart    bool                        `json:"autostart,omitempty"`
	Config       []syncwire.PluginConfigItem `json:"config,omitempty"`
	UsesAgents   bool                        `json:"uses_agents,omitempty"`
	VisitorAware bool                        `json:"visitor_aware,omitempty"`
}

// ParseAndValidateCatalog 校验并解析官方市场索引 JSON。
// 顶层结构非法或超限时整体报错；单条损坏只记入 Errors，不阻断其余有效条目。
func ParseAndValidateCatalog(raw []byte) (*Catalog, error) {
	if len(raw) > MaxIndexBytes {
		return nil, fmt.Errorf("market index exceeds %d bytes", MaxIndexBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("market index must be a JSON object")
	}
	var doc struct {
		Plugins []json.RawMessage `json:"plugins"`
		Apps    []json.RawMessage `json:"apps"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, fmt.Errorf("decode market index: %w", err)
	}

	cat := &Catalog{}
	cat.Plugins, cat.Errors = parseSection("plugins", kindPlugin, doc.Plugins, cat.Errors)
	cat.Apps, cat.Errors = parseSection("apps", kindApp, doc.Apps, cat.Errors)
	return cat, nil
}

func parseSection(section, kind string, rawEntries []json.RawMessage, errs []CatalogError) ([]CatalogEntry, []CatalogError) {
	if len(rawEntries) == 0 {
		return nil, errs
	}
	seen := make(map[string]struct{}, len(rawEntries))
	out := make([]CatalogEntry, 0, len(rawEntries))

	for i, item := range rawEntries {
		var entry CatalogEntry
		if err := json.Unmarshal(item, &entry); err != nil {
			errs = append(errs, CatalogError{
				Section: section,
				Index:   i,
				Message: fmt.Sprintf("invalid entry json: %v", err),
			})
			continue
		}
		if err := validateCatalogEntry(&entry, seen); err != nil {
			errs = append(errs, CatalogError{
				Section: section,
				Index:   i,
				ID:      entry.ID,
				Message: err.Error(),
			})
			continue
		}
		entry.Kind = kind
		if entry.Icon != "" && !isValidIconDataURI(entry.Icon) {
			entry.Icon = ""
		}
		if entry.Homepage != "" && !isSafeHTTPURL(entry.Homepage) {
			entry.Homepage = ""
		}
		seen[entry.ID] = struct{}{}
		out = append(out, entry)
	}
	return out, errs
}

func validateCatalogEntry(e *CatalogEntry, seen map[string]struct{}) error {
	if !pluginKeyPattern.MatchString(e.ID) {
		return fmt.Errorf("invalid id %q", e.ID)
	}
	if _, dup := seen[e.ID]; dup {
		return fmt.Errorf("duplicate id %q", e.ID)
	}

	hasPath := strings.TrimSpace(e.Path) != ""
	hasArchive := strings.TrimSpace(e.Archive) != ""
	if !hasPath && !hasArchive {
		return errors.New("either path or archive is required")
	}
	if hasPath && hasArchive {
		return errors.New("path and archive are mutually exclusive")
	}

	if hasPath {
		cleaned, err := validateRelativePath(e.Path)
		if err != nil {
			return err
		}
		e.Path = cleaned
	}

	if hasArchive {
		u, err := url.Parse(e.Archive)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New("archive must be an https URL")
		}
		if !sha256HexPattern.MatchString(e.SHA256) {
			return errors.New("sha256 must be 64 hex characters")
		}
		e.SHA256 = strings.ToLower(e.SHA256)
	}
	return nil
}

func validateRelativePath(p string) (string, error) {
	if strings.TrimSpace(p) != p || strings.ContainsAny(p, "\\\x00") {
		return "", fmt.Errorf("invalid relative path %q", p)
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("path must be relative: %q", p)
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("path escapes root: %q", p)
	}
	return cleaned, nil
}

func isSafeHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

func isValidIconDataURI(uri string) bool {
	var encoded string
	switch {
	case strings.HasPrefix(uri, "data:image/svg+xml;base64,"):
		encoded = strings.TrimPrefix(uri, "data:image/svg+xml;base64,")
	case strings.HasPrefix(uri, "data:image/png;base64,"):
		encoded = strings.TrimPrefix(uri, "data:image/png;base64,")
	default:
		return false
	}
	if base64.StdEncoding.DecodedLen(len(encoded)) > MaxIconBytes+3 {
		return false
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	return err == nil && len(decoded) > 0 && len(decoded) <= MaxIconBytes
}
