package attachment_svc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
)

// memAttachmentRepo 是供并发与上传/下载测试使用的内存仓储替身。
type memAttachmentRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[string]*attachment_entity.ReviewAttachment
}

func newMemAttachmentRepo() *memAttachmentRepo {
	return &memAttachmentRepo{
		nextID: 1,
		rows:   make(map[string]*attachment_entity.ReviewAttachment),
	}
}

func memKey(accountID int64, hash string) string {
	return hash + ":" + string(rune(accountID))
}

func (m *memAttachmentRepo) Find(_ context.Context, accountID int64, hash string) (*attachment_entity.ReviewAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[memKey(accountID, hash)]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (m *memAttachmentRepo) Create(_ context.Context, row *attachment_entity.ReviewAttachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memKey(row.AccountID, row.SHA256)
	if _, exists := m.rows[k]; exists {
		return errors.New("Error 1062 (23000): Duplicate entry for key 'uk_review_attachments_account_sha'")
	}
	row.ID = m.nextID
	m.nextID++
	cp := *row
	m.rows[k] = &cp
	return nil
}

func (m *memAttachmentRepo) FindBatch(_ context.Context, accountID int64, hashes []string) (map[string]*attachment_entity.ReviewAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]*attachment_entity.ReviewAttachment, len(hashes))
	for _, h := range hashes {
		if r, ok := m.rows[memKey(accountID, h)]; ok {
			cp := *r
			out[h] = &cp
		}
	}
	return out, nil
}

func (m *memAttachmentRepo) TouchReferenced(_ context.Context, accountID int64, hash string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[memKey(accountID, hash)]; ok && r.LastReferencedAt < nowMs {
		r.LastReferencedAt = nowMs
	}
	return nil
}

func (m *memAttachmentRepo) TouchReferencedBatch(_ context.Context, accountID int64, hashes []string, nowMs int64) error {
	for _, h := range hashes {
		_ = m.TouchReferenced(context.Background(), accountID, h, nowMs)
	}
	return nil
}

func (m *memAttachmentRepo) SumSizeByAccount(_ context.Context, accountID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total int64
	for _, r := range m.rows {
		if r.AccountID == accountID {
			total += r.Size
		}
	}
	return total, nil
}

func (m *memAttachmentRepo) StorageBytesByAllAccounts(_ context.Context) (map[int64]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]int64)
	for _, r := range m.rows {
		out[r.AccountID] += r.Size
	}
	return out, nil
}

func (m *memAttachmentRepo) ListStaleAfter(_ context.Context, cutoffMs int64, afterID int64, limit int) ([]*attachment_entity.ReviewAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*attachment_entity.ReviewAttachment
	for _, r := range m.rows {
		if r.ID > afterID && r.Createtime < cutoffMs && (r.LastReferencedAt == 0 || r.LastReferencedAt < cutoffMs) {
			cp := *r
			out = append(out, &cp)
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memAttachmentRepo) DeleteIfStale(_ context.Context, id int64, cutoffMs int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.rows {
		if r.ID == id && r.Createtime < cutoffMs && (r.LastReferencedAt == 0 || r.LastReferencedAt < cutoffMs) {
			delete(m.rows, k)
			return 1, nil
		}
	}
	return 0, nil
}

func (m *memAttachmentRepo) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

type fakeQuota struct {
	mu      sync.Mutex
	locks   map[int64]*sync.Mutex
	gitUsed map[int64]int64
	limit   int64
	repo    *memAttachmentRepo
}

func newFakeQuota(limit int64, repo *memAttachmentRepo) *fakeQuota {
	return &fakeQuota{
		locks:   make(map[int64]*sync.Mutex),
		gitUsed: make(map[int64]int64),
		limit:   limit,
		repo:    repo,
	}
}

func (q *fakeQuota) QuotaUsage(ctx context.Context, accountID int64) (int64, int64, error) {
	q.mu.Lock()
	gitBytes := q.gitUsed[accountID]
	limit := q.limit
	q.mu.Unlock()
	attBytes, err := q.repo.SumSizeByAccount(ctx, accountID)
	if err != nil {
		return 0, limit, err
	}
	return gitBytes + attBytes, limit, nil
}

func (q *fakeQuota) LockAccountQuota(_ context.Context, accountID int64) (func(), error) {
	q.mu.Lock()
	mu, ok := q.locks[accountID]
	if !ok {
		mu = &sync.Mutex{}
		q.locks[accountID] = mu
	}
	q.mu.Unlock()
	mu.Lock()
	return mu.Unlock, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type failingReader struct {
	data []byte
	pos  int
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.pos < len(r.data) {
		n := copy(p, r.data[r.pos:])
		r.pos += n
		return n, nil
	}
	return 0, r.err
}

func setupAttachmentSvc(t *testing.T, quotaLimit int64) (AttachmentSvc, *memAttachmentRepo, *fakeQuota, string) {
	t.Helper()
	dir := t.TempDir()
	repo := newMemAttachmentRepo()
	prev := attachment_repo.Attachment()
	attachment_repo.RegisterAttachment(repo)
	t.Cleanup(func() { attachment_repo.RegisterAttachment(prev) })

	q := newFakeQuota(quotaLimit, repo)
	svc := New(Config{
		DataDir: dir,
		Quota:   q,
		Now:     func() int64 { return time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC).UnixMilli() },
	})
	return svc, repo, q, dir
}

func TestUpload_ValidationsAndLimits(t *testing.T) {
	svc, repo, q, dir := setupAttachmentSvc(t, 1000)
	ctx := context.Background()
	body := []byte("hello world")
	hash := sha256Hex(body)

	// 非法哈希（路径穿越 / 大写）直接拒绝，不碰磁盘。
	_, err := svc.Upload(ctx, 7, "../"+hash[3:], int64(len(body)), bytes.NewReader(body))
	assert.ErrorIs(t, err, ErrInvalidHash)
	_, err = svc.Upload(ctx, 7, strings.ToUpper(hash), int64(len(body)), bytes.NewReader(body))
	assert.ErrorIs(t, err, ErrInvalidHash)

	// 缺少 Content-Length → ErrContentLengthRequired (411)
	_, err = svc.Upload(ctx, 7, hash, -1, bytes.NewReader(body))
	assert.ErrorIs(t, err, ErrContentLengthRequired)

	// 超过 25 MiB → ErrTooLarge (413)，不读 body
	_, err = svc.Upload(ctx, 7, hash, MaxAttachmentBytes+1, &failingReader{err: errors.New("should not read")})
	assert.ErrorIs(t, err, ErrTooLarge)

	// 配额不足（含 git 仓库占用）→ QuotaExceededError (507)
	q.gitUsed[7] = 995
	_, err = svc.Upload(ctx, 7, hash, int64(len(body)), &failingReader{err: errors.New("should not read")})
	var qErr *QuotaExceededError
	require.ErrorAs(t, err, &qErr)
	assert.Equal(t, int64(995), qErr.Used)
	assert.Equal(t, int64(1000), qErr.Limit)
	assert.Equal(t, 0, repo.count())

	// 目录里不留任何临时文件
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestUpload_HashMismatchAndAbortLeaveNothingBehind(t *testing.T) {
	svc, repo, _, dir := setupAttachmentSvc(t, 10<<20)
	ctx := context.Background()
	wrongHash := sha256Hex([]byte("expected"))
	actual := []byte("different content")

	_, err := svc.Upload(ctx, 7, wrongHash, int64(len(actual)), bytes.NewReader(actual))
	assert.ErrorIs(t, err, ErrHashMismatch)
	assert.Equal(t, 0, repo.count())

	// 中途断开流也不留任何文件或行。
	abortedHash := sha256Hex([]byte("full payload here"))
	_, err = svc.Upload(ctx, 7, abortedHash, 17, &failingReader{data: []byte("partial"), err: io.ErrUnexpectedEOF})
	require.Error(t, err)
	assert.Equal(t, 0, repo.count())

	// 检查账号子目录下无残留文件（含 .tmp-*）。
	var files []string
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	assert.Empty(t, files)
}

func TestUpload_ConcurrentSameHashAndQuotaRace(t *testing.T) {
	svc, repo, _, _ := setupAttachmentSvc(t, 150)
	ctx := context.Background()

	// 1. 两个并发上传同一内容 → 最终只有 1 行和 1 个文件，两次都成功。
	same := bytes.Repeat([]byte("a"), 60)
	sameHash := sha256Hex(same)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = svc.Upload(ctx, 7, sameHash, int64(len(same)), bytes.NewReader(same))
		}(i)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, 1, repo.count())

	// 2. 剩余配额 90 字节，两个并发上传各 60 字节的不同内容 → 只能成功一个，另一个 507。
	b1 := bytes.Repeat([]byte("b"), 60)
	b2 := bytes.Repeat([]byte("c"), 60)
	h1, h2 := sha256Hex(b1), sha256Hex(b2)
	var e1, e2 error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, e1 = svc.Upload(ctx, 7, h1, int64(len(b1)), bytes.NewReader(b1))
	}()
	go func() {
		defer wg.Done()
		_, e2 = svc.Upload(ctx, 7, h2, int64(len(b2)), bytes.NewReader(b2))
	}()
	wg.Wait()

	var okCount, quotaCount int
	for _, err := range []error{e1, e2} {
		if err == nil {
			okCount++
		} else {
			var qErr *QuotaExceededError
			if errors.As(err, &qErr) {
				quotaCount++
			} else {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
	assert.Equal(t, 1, okCount)
	assert.Equal(t, 1, quotaCount)
	assert.Equal(t, 2, repo.count())
}

func TestOpen_SniffingAndCrossAccountIsolation(t *testing.T) {
	svc, _, _, _ := setupAttachmentSvc(t, 10<<20)
	ctx := context.Background()

	// 真实 PNG 魔数头
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	pngHash := sha256Hex(pngBytes)
	_, err := svc.Upload(ctx, 7, pngHash, int64(len(pngBytes)), bytes.NewReader(pngBytes))
	require.NoError(t, err)

	opened, err := svc.Open(ctx, 7, pngHash)
	require.NoError(t, err)
	defer func() { _ = opened.File.Close() }()
	assert.True(t, opened.Inline)
	assert.Equal(t, "image/png", opened.SniffedType)

	// 跨账号访问同一个哈希 → ErrNotFound
	_, err = svc.Open(ctx, 8, pngHash)
	assert.ErrorIs(t, err, ErrNotFound)

	// HTML 与 SVG 永远不能 inline
	for _, payload := range [][]byte{
		[]byte("<html><body><script>alert(1)</script></body></html>"),
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
	} {
		h := sha256Hex(payload)
		_, err := svc.Upload(ctx, 7, h, int64(len(payload)), bytes.NewReader(payload))
		require.NoError(t, err)
		got, err := svc.Open(ctx, 7, h)
		require.NoError(t, err)
		_ = got.File.Close()
		assert.False(t, got.Inline)
	}
}

// Resolve 是 ctl 分块收发解析附件引用的入口：完整哈希原样返回，短标识按前缀在本账号的
// 内容目录里唯一匹配（跨账号不泄露存在性）。

func TestResolve_GivenFullHash_ThenReturnedVerbatim(t *testing.T) {
	svc, _, _, _ := setupAttachmentSvc(t, 10<<20)
	hash := sha256Hex([]byte("payload"))
	got, err := svc.Resolve(context.Background(), 7, strings.ToUpper(hash))
	require.NoError(t, err)
	assert.Equal(t, hash, got)
}

func TestResolve_GivenPrefix_ThenMatchedWithinTheAccountOnly(t *testing.T) {
	svc, _, _, _ := setupAttachmentSvc(t, 10<<20)
	ctx := context.Background()
	body := []byte("payload")
	hash := sha256Hex(body)
	_, err := svc.Upload(ctx, 7, hash, int64(len(body)), bytes.NewReader(body))
	require.NoError(t, err)

	got, err := svc.Resolve(ctx, 7, hash[:12])
	require.NoError(t, err)
	assert.Equal(t, hash, got)

	// 别的账号里没有这份内容 → 解析不到。
	_, err = svc.Resolve(ctx, 8, hash[:12])
	assert.ErrorIs(t, err, ErrNotFound)

	// 太短或不是十六进制的引用不接受。
	_, err = svc.Resolve(ctx, 7, hash[:7])
	assert.ErrorIs(t, err, ErrInvalidRef)
	_, err = svc.Resolve(ctx, 7, "zzzzzzzz")
	assert.ErrorIs(t, err, ErrInvalidRef)
}

func TestResolve_GivenAmbiguousPrefix_ThenErrAmbiguousRef(t *testing.T) {
	svc, _, _, dir := setupAttachmentSvc(t, 10<<20)
	h1 := "abcdef12" + strings.Repeat("0", 56)
	h2 := "abcdef12" + strings.Repeat("1", 56)
	for _, h := range []string{h1, h2} {
		bucket := filepath.Join(dir, "7", h[:2])
		require.NoError(t, os.MkdirAll(bucket, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(bucket, h), []byte("x"), 0o600))
	}
	_, err := svc.Resolve(context.Background(), 7, h1[:8])
	assert.ErrorIs(t, err, ErrAmbiguousRef)
}

func TestStagingDir_ThenRemovedWithTheAccountContent(t *testing.T) {
	svc, _, _, _ := setupAttachmentSvc(t, 10<<20)
	staging := svc.StagingDir(7)
	require.NoError(t, os.MkdirAll(filepath.Join(staging, "upload-1"), 0o750))

	// 暂存区在账号内容目录里：删账号时随内容一起清掉，不会留下没人认领的分块。
	require.NoError(t, svc.PurgeAccountDir(context.Background(), 7))
	_, err := os.Stat(staging)
	assert.True(t, errors.Is(err, os.ErrNotExist))
}
