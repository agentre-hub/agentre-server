// Package attachment_ctr 提供审阅附件的 HTTP 上传与下载处理器（契约 C5）。
package attachment_ctr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
)

const maxDispositionNameBytes = 200

// Attachment 是审阅附件 HTTP 控制器。
type Attachment struct {
	svc attachment_svc.AttachmentSvc
}

// New 构造控制器；svc 为 nil 时在请求时回落到 attachment_svc.Default()。
func New(svc attachment_svc.AttachmentSvc) *Attachment {
	return &Attachment{svc: svc}
}

func (a *Attachment) service() attachment_svc.AttachmentSvc {
	if a.svc != nil {
		return a.svc
	}
	return attachment_svc.Default()
}

// Upload 处理 PUT /v1/attachments/:sha256：原始字节流上传，按内容寻址并校验哈希与配额。
func (a *Attachment) Upload(c *gin.Context) {
	ctx := c.Request.Context()
	svc := a.service()
	if svc == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "service_unavailable"})
		return
	}
	accountID, err := ginctx.RequireUserID(c)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	res, err := svc.Upload(ctx, accountID, c.Param("sha256"), c.Request.ContentLength, c.Request.Body)
	if err != nil {
		writeUploadError(c, ctx, accountID, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"sha256": res.SHA256,
		"size":   res.Size,
	})
}

// Download 处理 HEAD|GET /v1/attachments/:sha256：带安全响应头、Range 支持与 RFC 5987 文件名编码。
func (a *Attachment) Download(c *gin.Context) {
	ctx := c.Request.Context()
	svc := a.service()
	if svc == nil {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "service_unavailable"})
		return
	}
	accountID, err := ginctx.RequireUserID(c)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	hash := c.Param("sha256")
	opened, err := svc.Open(ctx, accountID, hash)
	if err != nil {
		switch {
		case errors.Is(err, attachment_svc.ErrInvalidHash):
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_sha256"})
		case errors.Is(err, attachment_svc.ErrNotFound):
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "not_found"})
		default:
			logger.Ctx(ctx).Error("attachment_ctr: open failed",
				zap.Int64("accountId", accountID), zap.Error(err))
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal_error"})
		}
		return
	}
	defer func() { _ = opened.File.Close() }()

	// 安全响应头：任何响应都禁止 MIME 嗅探、禁用脚本执行，且仅允许浏览器私有缓存。
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Security-Policy", "sandbox; default-src 'none'")
	c.Header("Cache-Control", "private, max-age=31536000, immutable")

	// 只有实际存储字节嗅探为 png/jpeg/webp/gif 时才允许 inline，query 里的 mime 永不改变该结论。
	disposition := "attachment"
	contentType := "application/octet-stream"
	if opened.Inline {
		disposition = "inline"
		contentType = opened.SniffedType
	}
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", formatContentDisposition(disposition, c.Query("name"), hash))

	// name 传空串避免 http.ServeContent 按后缀覆盖上面已设定的 Content-Type。
	http.ServeContent(c.Writer, c.Request, "", opened.ModTime, opened.File)
}

func writeUploadError(c *gin.Context, ctx context.Context, accountID int64, err error) {
	var quotaErr *attachment_svc.QuotaExceededError
	switch {
	case errors.Is(err, attachment_svc.ErrInvalidHash):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid_sha256"})
	case errors.Is(err, attachment_svc.ErrContentLengthRequired):
		c.AbortWithStatusJSON(http.StatusLengthRequired, gin.H{"error": "content_length_required"})
	case errors.Is(err, attachment_svc.ErrTooLarge):
		c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, gin.H{
			"error": "too_large",
			"limit": attachment_svc.MaxAttachmentBytes,
		})
	case errors.As(err, &quotaErr):
		c.AbortWithStatusJSON(http.StatusInsufficientStorage, gin.H{
			"error": "quota",
			"used":  quotaErr.Used,
			"limit": quotaErr.Limit,
		})
	case errors.Is(err, attachment_svc.ErrHashMismatch):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "hash_mismatch"})
	case errors.Is(err, attachment_svc.ErrLengthMismatch):
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "length_mismatch"})
	case errors.Is(err, context.Canceled):
		c.AbortWithStatus(499)
	default:
		logger.Ctx(ctx).Error("attachment_ctr: upload failed",
			zap.Int64("accountId", accountID), zap.Error(err))
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "internal_error"})
	}
}

// formatContentDisposition 生成安全的 Content-Disposition 头：剥离路径与控制字符（含 CR/LF），
// 同时提供 ASCII 回落 filename 与 RFC 5987 UTF-8 编码的 filename*。
func formatContentDisposition(disposition, rawName, fallback string) string {
	clean := sanitizeFilename(rawName)
	if clean == "" {
		clean = fallback
	}
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`,
		disposition, asciiFallbackFilename(clean), encodeRFC5987(clean))
}

func sanitizeFilename(raw string) string {
	if raw == "" {
		return ""
	}
	// 先按正反斜杠剥离目录，再过滤所有控制字符（含 CR/LF/NUL）。
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '/' || r == '\\' })
	var base string
	if len(parts) > 0 {
		base = parts[len(parts)-1]
	}
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	if name == "" || name == "." || name == ".." {
		return ""
	}
	return truncateUTF8(name, maxDispositionNameBytes)
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func asciiFallbackFilename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "attachment"
	}
	return b.String()
}

// encodeRFC5987 按 RFC 5987 §3.2.1 attr-char 编码：仅保留安全字面量字节，其余全部 %XX 百分号编码。
func encodeRFC5987(name string) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(name) * 2)
	for i := 0; i < len(name); i++ {
		c := name[i]
		if isRFC5987AttrChar(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0f])
		}
	}
	return b.String()
}

func isRFC5987AttrChar(c byte) bool {
	if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
		return true
	}
	switch c {
	case '!', '#', '$', '&', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	default:
		return false
	}
}
