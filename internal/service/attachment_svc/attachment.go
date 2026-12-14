// Package attachment_svc 管理审阅附件的内容寻址存储、上传校验、安全下载、配额与清理。
package attachment_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
)

const (
	// MaxAttachmentBytes 是单个审阅附件的大小上限（25 MiB）。
	MaxAttachmentBytes int64 = 25 << 20
	// RetentionWindow 是未引用附件的保留窗口（30 天）。
	RetentionWindow = 30 * 24 * time.Hour
	// MinRefPrefix 是短标识解析允许的最短前缀，与 pkg/syncwire/review 的附件短标识一致。
	MinRefPrefix = 8

	uniqueKeyAccountSHA = "uk_review_attachments_account_sha"
)

var (
	// ErrInvalidHash 表示路径里的 sha256 不是 64 位小写十六进制。
	ErrInvalidHash = errors.New("invalid attachment sha256")
	// ErrContentLengthRequired 表示上传缺少 Content-Length 头。
	ErrContentLengthRequired = errors.New("content-length required")
	// ErrTooLarge 表示附件体积超过 25 MiB 上限。
	ErrTooLarge = errors.New("attachment too large")
	// ErrHashMismatch 表示请求体实际哈希与声明的 sha256 不一致。
	ErrHashMismatch = errors.New("attachment sha256 mismatch")
	// ErrLengthMismatch 表示实际读取字节数与 Content-Length 不一致（如连接中断）。
	ErrLengthMismatch = errors.New("attachment length mismatch")
	// ErrNotFound 表示当前账号下不存在该附件。
	ErrNotFound = errors.New("attachment not found")
	// ErrInvalidRef 表示引用既不是完整 sha256，也不是不短于 MinRefPrefix 的十六进制前缀。
	ErrInvalidRef = errors.New("invalid attachment ref")
	// ErrAmbiguousRef 表示前缀在本账号下命中了不止一份附件。
	ErrAmbiguousRef = errors.New("ambiguous attachment ref")
)

// QuotaExceededError 表示本次上传会超出账号的合并存储配额（托管仓库 + 附件）。
type QuotaExceededError struct {
	Used  int64
	Limit int64
}

func (e *QuotaExceededError) Error() string {
	return fmt.Sprintf("storage quota exceeded (used=%d, limit=%d)", e.Used, e.Limit)
}

// QuotaChecker 是配额查询与账号级写锁的窄接口，由 git_repo_svc 提供唯一实现。
type QuotaChecker interface {
	QuotaUsage(ctx context.Context, accountID int64) (used int64, limit int64, err error)
	LockAccountQuota(ctx context.Context, accountID int64) (func(), error)
}

// Config 是构造 attachmentSvc 的配置。
type Config struct {
	DataDir string
	Quota   QuotaChecker
	Now     func() int64
}

// UploadResult 是上传成功后的元数据摘要。
type UploadResult struct {
	SHA256 string
	Size   int64
}

// OpenedAttachment 是打开待下载附件后的文件句柄与内容嗅探结果；调用方负责关闭 File。
type OpenedAttachment struct {
	File        *os.File
	Size        int64
	ModTime     time.Time
	SniffedType string
	Inline      bool
}

// AttachmentSvc 是审阅附件领域服务接口。
type AttachmentSvc interface {
	Upload(ctx context.Context, accountID int64, sha256Hex string, contentLength int64, body io.Reader) (*UploadResult, error)
	Open(ctx context.Context, accountID int64, sha256Hex string) (*OpenedAttachment, error)
	// Resolve 把引用（完整 sha256 或不少于 MinRefPrefix 位的前缀）解析成本账号下的内容哈希。
	Resolve(ctx context.Context, accountID int64, ref string) (string, error)
	// StagingDir 报告某账号分块上传（ctl）的暂存目录：与内容同一卷，并随账号目录一起清理。
	StagingDir(accountID int64) string
	ReclaimUnreferenced(ctx context.Context) (*ReclaimStats, error)
	PurgeAccountDir(ctx context.Context, accountID int64) error
}

var (
	defaultSvc AttachmentSvc

	attachmentMeter         = otel.GetMeterProvider().Meter("agentre-server/attachment")
	attachmentUploadCounter metric.Int64Counter
	attachmentReclaimCount  metric.Int64Counter
)

func init() {
	attachmentUploadCounter, _ = attachmentMeter.Int64Counter(
		"agentre_attachment_uploads_total",
		metric.WithDescription("Total successful attachment uploads"),
	)
	attachmentReclaimCount, _ = attachmentMeter.Int64Counter(
		"agentre_attachment_reclaimed_total",
		metric.WithDescription("Total unreferenced attachment rows reclaimed"),
	)
}

func Default() AttachmentSvc       { return defaultSvc }
func SetDefault(s AttachmentSvc)   { defaultSvc = s }
func New(cfg Config) AttachmentSvc { return newService(cfg) }

// DataDirFromGitDir 从 git 托管数据目录推导同一数据卷上的附件目录（<data>/attachments）。
func DataDirFromGitDir(gitDataDir string) string {
	clean := filepath.Clean(strings.TrimSpace(gitDataDir))
	if clean == "" || clean == "." {
		return "data/attachments"
	}
	if filepath.Base(clean) == "git" {
		return filepath.Join(filepath.Dir(clean), "attachments")
	}
	return filepath.Join(clean, "attachments")
}

type attachmentSvc struct {
	dataDir string
	quota   QuotaChecker
	now     func() int64
}

func newService(cfg Config) *attachmentSvc {
	dir := strings.TrimSpace(cfg.DataDir)
	if dir == "" {
		dir = "data/attachments"
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &attachmentSvc{
		dataDir: dir,
		quota:   cfg.Quota,
		now:     now,
	}
}

func (s *attachmentSvc) quotaChecker() QuotaChecker {
	if s.quota != nil {
		return s.quota
	}
	return git_repo_svc.Default()
}

func (s *attachmentSvc) accountDir(accountID int64) string {
	return filepath.Join(s.dataDir, strconv.FormatInt(accountID, 10))
}

// filePath 仅由已鉴权的整数 accountID 与已校验的 64 位小写十六进制哈希拼出，绝不接受外部路径片段。
func (s *attachmentSvc) filePath(accountID int64, sha256Hex string) string {
	return filepath.Join(s.accountDir(accountID), sha256Hex[:2], sha256Hex)
}

func (s *attachmentSvc) Upload(
	ctx context.Context, accountID int64, sha256Hex string, contentLength int64, body io.Reader,
) (*UploadResult, error) {
	if accountID <= 0 || !attachment_entity.IsValidSHA256(sha256Hex) {
		return nil, ErrInvalidHash
	}
	if contentLength < 0 {
		return nil, ErrContentLengthRequired
	}
	if contentLength > MaxAttachmentBytes {
		return nil, ErrTooLarge
	}

	// 先不加锁预检一次：明显超额的不读正文。真正算数的是加锁之后的那一次。
	if _, err := s.checkQuota(ctx, accountID, sha256Hex, contentLength); err != nil {
		return nil, err
	}

	// 正文先落进临时文件、校验完再加锁登记：客户端可能很慢，握着账号锁读正文会让同账号的
	// 其他上传等到超时。
	tmpPath, written, err := s.writeTemp(body, contentLength, sha256Hex)
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmpPath) }() // 成功时已改名，这里删不到东西

	unlock, err := s.lockAccount(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	existing, err := s.checkQuota(ctx, accountID, sha256Hex, written)
	if err != nil {
		return nil, err
	}
	finalPath := s.filePath(accountID, sha256Hex)
	if err := os.MkdirAll(filepath.Dir(finalPath), 0o750); err != nil {
		return nil, fmt.Errorf("attachment_svc: mkdir: %w", err)
	}
	// 内容寻址：同名文件必然同内容，已有的直接被同样的字节替换，也顺带补回丢失的文件。
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return nil, fmt.Errorf("attachment_svc: rename: %w", err)
	}

	repo, now := attachment_repo.Attachment(), s.now()
	if existing != nil {
		if err := repo.TouchReferenced(ctx, accountID, sha256Hex, now); err != nil {
			return nil, err
		}
		return &UploadResult{SHA256: sha256Hex, Size: written}, nil
	}
	err = repo.Create(ctx, &attachment_entity.ReviewAttachment{
		AccountID: accountID, SHA256: sha256Hex, Size: written, LastReferencedAt: now, Createtime: now,
	})
	if err != nil && !dberr.IsDuplicateKey(err, uniqueKeyAccountSHA) {
		_ = os.Remove(finalPath)
		return nil, err
	}

	if attachmentUploadCounter != nil {
		attachmentUploadCounter.Add(ctx, 1)
	}
	logger.Ctx(ctx).Info("attachment uploaded",
		zap.Int64("accountId", accountID),
		zap.Int64("size", written),
	)
	return &UploadResult{SHA256: sha256Hex, Size: written}, nil
}

// checkQuota 查这份内容是否已登记；没登记过的按合并配额（仓库 + 附件）检查，已登记的不再占额度。
func (s *attachmentSvc) checkQuota(
	ctx context.Context, accountID int64, sha256Hex string, size int64,
) (*attachment_entity.ReviewAttachment, error) {
	existing, err := attachment_repo.Attachment().Find(ctx, accountID, sha256Hex)
	if err != nil || existing != nil {
		return existing, err
	}
	if q := s.quotaChecker(); q != nil {
		used, limit, err := q.QuotaUsage(ctx, accountID)
		if err != nil {
			return nil, err
		}
		if limit > 0 && used+size > limit {
			return nil, &QuotaExceededError{Used: used, Limit: limit}
		}
	}
	return nil, nil
}

// tempDir 与正式文件在同一个卷上，改名才是原子的；集中在一处，崩溃留下的由每日清理收走。
func (s *attachmentSvc) tempDir() string { return filepath.Join(s.dataDir, ".tmp") }

func (s *attachmentSvc) writeTemp(body io.Reader, contentLength int64, sha256Hex string) (path string, written int64, err error) {
	if err := os.MkdirAll(s.tempDir(), 0o750); err != nil {
		return "", 0, fmt.Errorf("attachment_svc: mkdir: %w", err)
	}
	tmp, err := os.CreateTemp(s.tempDir(), "upload-*")
	if err != nil {
		return "", 0, fmt.Errorf("attachment_svc: create temp: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	if written, err = writeAndHash(tmp, body, contentLength, sha256Hex); err != nil {
		return "", 0, err
	}
	if err = tmp.Sync(); err != nil {
		return "", 0, fmt.Errorf("attachment_svc: fsync: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("attachment_svc: close temp: %w", err)
	}
	return tmp.Name(), written, nil
}

// StagingDir 见接口注释。
func (s *attachmentSvc) StagingDir(accountID int64) string {
	return filepath.Join(s.accountDir(accountID), ".tmp", "ctl")
}

// Resolve 见接口注释。解析只看本账号的内容目录：库里没有行的文件会在 Open 时被拒，
// 而按哈希前缀找文件只需扫 sha256 前两位那一层目录，不必为一次 CLI 取回查库。
func (s *attachmentSvc) Resolve(_ context.Context, accountID int64, ref string) (string, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if accountID <= 0 || len(ref) < MinRefPrefix || len(ref) > 64 || !isLowerHex(ref) {
		return "", ErrInvalidRef
	}
	if len(ref) == 64 {
		return ref, nil
	}
	entries, err := os.ReadDir(filepath.Join(s.accountDir(accountID), ref[:2]))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrNotFound
		}
		return "", err
	}
	matched := ""
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, ref) {
			continue
		}
		if matched != "" && matched != name {
			return "", ErrAmbiguousRef
		}
		matched = name
	}
	if matched == "" {
		return "", ErrNotFound
	}
	return matched, nil
}

// isLowerHex 报告 s 是否全部由小写十六进制字符组成（Resolve 的引用只接受这一种写法）。
func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (s *attachmentSvc) Open(ctx context.Context, accountID int64, sha256Hex string) (*OpenedAttachment, error) {
	if accountID <= 0 || !attachment_entity.IsValidSHA256(sha256Hex) {
		return nil, ErrInvalidHash
	}
	row, err := attachment_repo.Attachment().Find(ctx, accountID, sha256Hex)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrNotFound
	}

	path := s.filePath(accountID, sha256Hex)
	f, err := os.Open(path) //nolint:gosec // 路径由鉴权整数 accountID 与 64 位小写十六进制哈希拼出
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	var head [512]byte
	n, readErr := f.Read(head[:])
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		_ = f.Close()
		return nil, readErr
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}

	sniffed := http.DetectContentType(head[:n])
	return &OpenedAttachment{
		File:        f,
		Size:        row.Size,
		ModTime:     time.UnixMilli(row.Createtime),
		SniffedType: sniffed,
		Inline:      isInlineImageType(sniffed),
	}, nil
}

func (s *attachmentSvc) PurgeAccountDir(ctx context.Context, accountID int64) error {
	if accountID <= 0 {
		return nil
	}
	if err := os.RemoveAll(s.accountDir(accountID)); err != nil {
		logger.Ctx(ctx).Warn("attachment_svc: purge account dir failed",
			zap.Int64("accountId", accountID), zap.Error(err))
		return err
	}
	return nil
}

func (s *attachmentSvc) lockAccount(ctx context.Context, accountID int64) (func(), error) {
	if q := s.quotaChecker(); q != nil {
		return q.LockAccountQuota(ctx, accountID)
	}
	return func() {}, nil
}

func writeAndHash(dst io.Writer, body io.Reader, contentLength int64, expectedHash string) (int64, error) {
	hasher := sha256.New()
	limited := io.LimitReader(body, MaxAttachmentBytes+1)
	written, err := io.Copy(io.MultiWriter(dst, hasher), limited)
	if err != nil {
		return 0, err
	}
	if written > MaxAttachmentBytes {
		return 0, ErrTooLarge
	}
	if written != contentLength {
		return 0, ErrLengthMismatch
	}
	if hex.EncodeToString(hasher.Sum(nil)) != expectedHash {
		return 0, ErrHashMismatch
	}
	return written, nil
}

// isInlineImageType 仅放行真实字节嗅探为常见位图格式的附件内联展示；HTML/SVG 等一律禁止内联。
func isInlineImageType(sniffed string) bool {
	switch sniffed {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}
