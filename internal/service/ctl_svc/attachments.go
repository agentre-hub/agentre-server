package ctl_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire/review"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
	"github.com/google/uuid"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
)

// CtlAttachmentPut / CtlAttachmentGet 是审阅附件内容的分块收发（契约 C4）。上限、配额与
// 范围与 HTTP 附件接口完全相同：分块先落在该账号的暂存区（attachment_svc 的账号目录里），
// 收齐后才把整份内容交给附件服务校验哈希、查配额、落盘；取回时按 512 KiB 一块读出。

const (
	// ctlUploadTTL 是分块上传暂存的存活时间：超过这个时间没写完的暂存内容在下次上传时清掉，
	// 客户端拿旧 upload_id 续传会得到「上传已过期」。
	ctlUploadTTL = 2 * time.Hour
	// ctlMaxPendingUploads / ctlMaxPendingBytes 是每账号暂存区的上限：一个上传最大 25 MiB，
	// 所以暂存区最多占 100 MiB。断开重试的上传不会无限堆积。
	ctlMaxPendingUploads = 4
	ctlMaxPendingBytes   = 4 * attachment_svc.MaxAttachmentBytes
	// ctlMaxChunks 是一份内容最多分几块：一块 512 KiB 时 25 MiB 只需 50 块，留一点余量。
	// 没有这个上限，调用方用极小的块就能在暂存区里堆出成千上万个文件。
	ctlMaxChunks = 64
	// ctlMaxNameBytes / ctlMaxMimeBytes 与附件引用里的名字、类型上限一致。
	ctlMaxNameBytes = 255
	ctlMaxMimeBytes = 255

	stagingMetaFile  = "meta.json"
	stagingChunkTail = ".chunk"
)

// ctlUploadIDPattern 是调用方给的 upload_id 允许的字符：只由它拼路径，绝不接受分隔符。
var ctlUploadIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// stagingMeta 是第一次写入时记下的这一份内容，后续分块必须与它一致。
type stagingMeta struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Name   string `json:"name"`
	MIME   string `json:"mime"`
}

// attachmentPut 收一块内容。upload_id 为空表示新上传；收齐（received == size）时才交给
// 附件服务，回填完整的附件引用。
func (s *ctlSvc) attachmentPut(
	ctx context.Context, caller Caller, in *agentrewire.CtlAttachmentPut, preview bool,
) (*agentrewire.CtlAttachmentPutResponse, error) {
	if preview {
		return nil, badRequest("attachment uploads cannot be previewed: the bytes have to be received")
	}
	if err := caller.requireScope(personal_token_entity.ScopeResourcesWrite); err != nil {
		return nil, err
	}
	store := s.attachmentStore()
	if store == nil {
		return nil, &Error{Status: http.StatusServiceUnavailable, Msg: "attachment storage is unavailable"}
	}

	size := in.GetSize()
	if size <= 0 || size > attachment_svc.MaxAttachmentBytes {
		return nil, attachmentErr(http.StatusRequestEntityTooLarge, "too_large",
			fmt.Sprintf("attachment size must be between 1 and %d bytes", attachment_svc.MaxAttachmentBytes))
	}
	hash := strings.ToLower(strings.TrimSpace(in.GetSha256()))
	if !attachment_entity.IsValidSHA256(hash) {
		return nil, attachmentErr(http.StatusBadRequest, "invalid_sha256", "sha256 must be 64 lowercase hex digits")
	}
	data := in.GetData()
	if len(data) == 0 {
		return nil, attachmentErr(http.StatusBadRequest, "empty_chunk", "an attachment chunk must carry at least one byte")
	}
	if int64(len(data)) > wirelimits.CtlAttachmentChunkBytes {
		return nil, attachmentErr(http.StatusBadRequest, "chunk_too_large",
			fmt.Sprintf("one attachment chunk carries at most %d bytes", wirelimits.CtlAttachmentChunkBytes))
	}
	name := strings.TrimSpace(in.GetName())
	if name == "" || len(name) > ctlMaxNameBytes || strings.ContainsAny(name, "\x00\r\n") {
		return nil, attachmentErr(http.StatusBadRequest, "invalid_name", "attachment name is required and must be a single line of at most 255 bytes")
	}
	mime := strings.TrimSpace(in.GetMime())
	if len(mime) > ctlMaxMimeBytes || strings.ContainsAny(mime, "\x00\r\n") {
		return nil, attachmentErr(http.StatusBadRequest, "invalid_mime", "attachment mime must be a single line of at most 255 bytes")
	}

	accountDir := store.StagingDir(caller.UserID)
	if accountDir == "" {
		return nil, &Error{Status: http.StatusServiceUnavailable, Msg: "attachment storage is unavailable"}
	}
	s.sweepStaging(accountDir)

	uploadID := strings.TrimSpace(in.GetUploadId())
	var dir string
	if uploadID == "" {
		if err := checkStagingBounds(accountDir, size); err != nil {
			return nil, err
		}
		uploadID = uuid.NewString()
		dir = filepath.Join(accountDir, uploadID)
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, fmt.Errorf("ctl_svc: create staging dir: %w", err)
		}
	} else {
		if !ctlUploadIDPattern.MatchString(uploadID) {
			return nil, attachmentErr(http.StatusBadRequest, "invalid_upload_id", "upload_id must be 8-64 characters of A-Z a-z 0-9 _ -")
		}
		dir = filepath.Join(accountDir, uploadID)
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			if err == nil || errors.Is(err, os.ErrNotExist) {
				return nil, attachmentErr(http.StatusNotFound, "not_found", "attachment upload not found or expired")
			}
			return nil, err
		}
	}

	meta, err := readStagingMeta(dir)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		meta = &stagingMeta{Size: size, SHA256: hash, Name: name, MIME: mime}
		if err := writeStagingMeta(dir, meta); err != nil {
			return nil, err
		}
	} else if meta.Size != size || meta.SHA256 != hash {
		return nil, attachmentErr(http.StatusBadRequest, "metadata_mismatch",
			"attachment size or sha256 changed between chunks")
	}

	offset := in.GetOffset()
	if offset < 0 || offset+int64(len(data)) > size {
		return nil, attachmentErr(http.StatusBadRequest, "offset_mismatch",
			fmt.Sprintf("chunk at offset %d with %d bytes does not fit the declared %d bytes", offset, len(data), size))
	}
	received, chunks, err := stagingState(dir)
	if err != nil {
		return nil, err
	}
	switch {
	case offset == received:
		if chunks >= ctlMaxChunks {
			return nil, attachmentErr(http.StatusBadRequest, "too_many_chunks",
				fmt.Sprintf("one attachment may be sent in at most %d chunks", ctlMaxChunks))
		}
		if err := writeStagingChunk(dir, offset, data); err != nil {
			return nil, err
		}
		received += int64(len(data))
	case offset < received && stagingChunkMatches(dir, offset, data):
		// 重试已经收下的那一块：同样的字节、同样的位置，不重复计数。
	default:
		return nil, attachmentErr(http.StatusBadRequest, "offset_mismatch",
			fmt.Sprintf("chunk at offset %d does not continue the upload at %d", offset, received))
	}

	if received < size {
		return &agentrewire.CtlAttachmentPutResponse{UploadId: uploadID, Received: received}, nil
	}

	// 收齐了：整份内容交给附件服务校验哈希与配额并落盘，随后清掉暂存（无论成败）。
	att, err := s.completeStagedUpload(ctx, caller.UserID, dir, meta)
	_ = os.RemoveAll(dir)
	if err != nil {
		return nil, err
	}
	return &agentrewire.CtlAttachmentPutResponse{
		UploadId: uploadID, Received: received, Attachment: att,
	}, nil
}

// completeStagedUpload 按顺序把分块串成一份内容交给附件服务。附件服务自己算哈希、比长度、
// 查配额，这里不重复实现任何一条。
func (s *ctlSvc) completeStagedUpload(
	ctx context.Context, userID int64, dir string, meta *stagingMeta,
) (*agentrewire.CtlAttachment, error) {
	reader, closeAll, err := openStagedChunks(dir)
	if err != nil {
		return nil, err
	}
	defer closeAll()

	res, err := s.attachmentStore().Upload(ctx, userID, meta.SHA256, meta.Size, reader)
	if err != nil {
		return nil, uploadError(err)
	}
	return &agentrewire.CtlAttachment{
		Id:     review.AttachmentID(res.SHA256),
		Sha256: res.SHA256,
		Name:   meta.Name,
		Mime:   meta.MIME,
		Size:   res.Size,
	}, nil
}

// attachmentGet 取回一块内容。ref 是附件短标识（sha256 前 12 位）、它的前缀或完整哈希。
func (s *ctlSvc) attachmentGet(
	ctx context.Context, caller Caller, in *agentrewire.CtlAttachmentGet,
) (*agentrewire.CtlAttachmentGetResponse, error) {
	if err := caller.requireScope(personal_token_entity.ScopeRead, personal_token_entity.ScopeResourcesWrite); err != nil {
		return nil, err
	}
	store := s.attachmentStore()
	if store == nil {
		return nil, &Error{Status: http.StatusServiceUnavailable, Msg: "attachment storage is unavailable"}
	}
	hash, err := store.Resolve(ctx, caller.UserID, in.GetRef())
	if err != nil {
		return nil, resolveError(err)
	}
	opened, err := store.Open(ctx, caller.UserID, hash)
	if err != nil {
		return nil, openError(err)
	}
	defer func() { _ = opened.File.Close() }()

	offset := in.GetOffset()
	if offset < 0 || offset > opened.Size {
		return nil, attachmentErr(http.StatusRequestedRangeNotSatisfiable, "range",
			fmt.Sprintf("offset %d is outside the attachment (%d bytes)", offset, opened.Size))
	}
	if _, err := opened.File.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, wirelimits.CtlAttachmentChunkBytes)
	n, err := io.ReadFull(opened.File, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	// 名字与原始 mime 只存在审阅引用里（同一份内容可以被多条评论用不同名字引用），所以
	// 这里只回内容自身的标识与嗅探出来的真实类型。
	return &agentrewire.CtlAttachmentGetResponse{
		Attachment: &agentrewire.CtlAttachment{
			Id:     review.AttachmentID(hash),
			Sha256: hash,
			Mime:   opened.SniffedType,
			Size:   opened.Size,
		},
		Data: buf[:n],
		Eof:  offset+int64(n) >= opened.Size,
	}, nil
}

// ── 暂存区 ──────────────────────────────────────────────────────────────────

// sweepStaging 清掉过期的暂存上传（进程被杀、断网后再没回来）。只看该账号自己的目录。
func (s *ctlSvc) sweepStaging(accountDir string) {
	entries, err := os.ReadDir(accountDir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-ctlUploadTTL)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(accountDir, entry.Name()))
	}
}

// checkStagingBounds 拦住暂存区被同一账号堆满：并发上传数与总字节都有限。
func checkStagingBounds(accountDir string, size int64) error {
	entries, err := os.ReadDir(accountDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var pending int
	var bytesPending int64
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pending++
		bytesPending += dirBytes(filepath.Join(accountDir, entry.Name()))
	}
	if pending >= ctlMaxPendingUploads {
		return attachmentErr(http.StatusTooManyRequests, "staging_full",
			fmt.Sprintf("at most %d attachment uploads may be in progress at once", ctlMaxPendingUploads))
	}
	if bytesPending+size > ctlMaxPendingBytes {
		return attachmentErr(http.StatusInsufficientStorage, "staging_full",
			fmt.Sprintf("pending attachment uploads would exceed %d bytes", ctlMaxPendingBytes))
	}
	return nil
}

// dirBytes 是暂存目录里已写下的字节数（分块文件之和；meta.json 忽略不计）。
func dirBytes(dir string) int64 {
	chunks, err := stagedChunks(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, c := range chunks {
		total += c.size
	}
	return total
}

// stagingState 报告已经连续收到的字节数与分块数：分块必须从 0 开始首尾相接。
func stagingState(dir string) (received int64, count int, err error) {
	chunks, err := stagedChunks(dir)
	if err != nil {
		return 0, 0, err
	}
	for _, c := range chunks {
		if c.offset != received {
			return 0, 0, attachmentErr(http.StatusBadRequest, "offset_mismatch",
				fmt.Sprintf("staged chunks are not contiguous at offset %d", c.offset))
		}
		received += c.size
	}
	return received, len(chunks), nil
}

type stagedChunk struct {
	offset int64
	size   int64
	path   string
}

// stagedChunks 列出暂存目录里的分块，按偏移升序。临时文件（写入中的 chunk-*）没有 .chunk
// 后缀，因此不会被算进来。
func stagedChunks(dir string) ([]stagedChunk, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	chunks := make([]stagedChunk, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, stagingChunkTail) {
			continue
		}
		offset, err := strconv.ParseInt(strings.TrimSuffix(name, stagingChunkTail), 10, 64)
		if err != nil || offset < 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, stagedChunk{offset: offset, size: info.Size(), path: filepath.Join(dir, name)})
	}
	sort.Slice(chunks, func(i, j int) bool { return chunks[i].offset < chunks[j].offset })
	return chunks, nil
}

// writeStagingChunk 原子地写下一块：先写临时文件再改名，中途断掉不会留下半块。
func writeStagingChunk(dir string, offset int64, data []byte) error {
	tmp, err := os.CreateTemp(dir, "chunk-*")
	if err != nil {
		return fmt.Errorf("ctl_svc: create chunk temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }() // 成功改名后删不到东西
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ctl_svc: write chunk: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ctl_svc: fsync chunk: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ctl_svc: close chunk: %w", err)
	}
	if err := os.Rename(tmpName, filepath.Join(dir, strconv.FormatInt(offset, 10)+stagingChunkTail)); err != nil {
		return fmt.Errorf("ctl_svc: commit chunk: %w", err)
	}
	return nil
}

// stagingChunkMatches 报告这个偏移上已有的分块是不是同一份字节（重试幂等）。
func stagingChunkMatches(dir string, offset int64, data []byte) bool {
	existing, err := os.ReadFile(filepath.Join(dir, strconv.FormatInt(offset, 10)+stagingChunkTail)) //nolint:gosec // 路径由数字偏移拼出
	if err != nil {
		return false
	}
	return bytes.Equal(existing, data)
}

// openStagedChunks 按顺序打开全部分块，返回串起来的读者；调用方负责关闭。
func openStagedChunks(dir string) (io.Reader, func(), error) {
	chunks, err := stagedChunks(dir)
	if err != nil {
		return nil, nil, err
	}
	readers := make([]io.Reader, 0, len(chunks))
	files := make([]*os.File, 0, len(chunks))
	closeAll := func() {
		for _, f := range files {
			_ = f.Close()
		}
	}
	for _, c := range chunks {
		f, err := os.Open(c.path) //nolint:gosec // 路径来自本函数列出的暂存目录
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		files = append(files, f)
		readers = append(readers, f)
	}
	return io.MultiReader(readers...), closeAll, nil
}

func readStagingMeta(dir string) (*stagingMeta, error) {
	raw, err := os.ReadFile(filepath.Join(dir, stagingMetaFile)) //nolint:gosec // 固定文件名拼在暂存目录上
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var meta stagingMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, attachmentErr(http.StatusBadRequest, "metadata_mismatch", "staged upload metadata is unreadable")
	}
	return &meta, nil
}

func writeStagingMeta(dir string, meta *stagingMeta) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "meta-*")
	if err != nil {
		return fmt.Errorf("ctl_svc: create meta temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("ctl_svc: write meta: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ctl_svc: close meta: %w", err)
	}
	return os.Rename(tmpName, filepath.Join(dir, stagingMetaFile))
}

// ── 错误映射 ────────────────────────────────────────────────────────────────

// attachmentErr 是附件路径上的稳定拒绝：Msg 以稳定码开头，后面跟人能读的原因。
func attachmentErr(status int, code, detail string) error {
	return &Error{Status: status, Msg: code + ": " + detail}
}

// resolveError 把引用解析失败翻成明确拒绝（400 引用不合法 / 有歧义，404 没有这份内容）。
func resolveError(err error) error {
	switch {
	case errors.Is(err, attachment_svc.ErrInvalidRef):
		return attachmentErr(http.StatusBadRequest, "invalid_ref",
			fmt.Sprintf("attachment ref must be a sha256 or at least %d hex digits", attachment_svc.MinRefPrefix))
	case errors.Is(err, attachment_svc.ErrAmbiguousRef):
		return attachmentErr(http.StatusBadRequest, "ambiguous_id", "attachment ref matches more than one attachment")
	case errors.Is(err, attachment_svc.ErrNotFound):
		return attachmentErr(http.StatusNotFound, "not_found", "attachment not found")
	default:
		return err
	}
}

// openError 把取内容失败翻成明确拒绝。
func openError(err error) error {
	switch {
	case errors.Is(err, attachment_svc.ErrInvalidHash):
		return attachmentErr(http.StatusBadRequest, "invalid_sha256", "sha256 must be 64 lowercase hex digits")
	case errors.Is(err, attachment_svc.ErrNotFound):
		return attachmentErr(http.StatusNotFound, "not_found", "attachment not found")
	default:
		return err
	}
}

// uploadError 把附件服务的上传拒绝翻成 ctl 的拒绝（与 HTTP 附件接口同一套状态与原因）。
func uploadError(err error) error {
	var quota *attachment_svc.QuotaExceededError
	switch {
	case errors.Is(err, attachment_svc.ErrTooLarge):
		return attachmentErr(http.StatusRequestEntityTooLarge, "too_large",
			fmt.Sprintf("attachment exceeds %d bytes", attachment_svc.MaxAttachmentBytes))
	case errors.As(err, &quota):
		return attachmentErr(http.StatusInsufficientStorage, "quota",
			fmt.Sprintf("account storage is full (used=%d, limit=%d)", quota.Used, quota.Limit))
	case errors.Is(err, attachment_svc.ErrHashMismatch):
		return attachmentErr(http.StatusBadRequest, "hash_mismatch",
			"received bytes do not match the declared sha256")
	case errors.Is(err, attachment_svc.ErrLengthMismatch):
		return attachmentErr(http.StatusBadRequest, "length_mismatch",
			"received fewer bytes than declared")
	case errors.Is(err, attachment_svc.ErrContentLengthRequired):
		return attachmentErr(http.StatusLengthRequired, "content_length_required", "attachment size is required")
	case errors.Is(err, attachment_svc.ErrInvalidHash):
		return attachmentErr(http.StatusBadRequest, "invalid_sha256", "sha256 must be 64 lowercase hex digits")
	default:
		return err
	}
}
