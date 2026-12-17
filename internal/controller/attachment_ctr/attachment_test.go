package attachment_ctr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
)

type memRepo struct {
	mu     sync.Mutex
	nextID int64
	rows   map[string]*attachment_entity.ReviewAttachment
}

func newMemRepo() *memRepo {
	return &memRepo{nextID: 1, rows: make(map[string]*attachment_entity.ReviewAttachment)}
}

func (m *memRepo) key(accountID int64, hash string) string {
	return hash + ":" + string(rune(accountID))
}

func (m *memRepo) Find(_ context.Context, accountID int64, hash string) (*attachment_entity.ReviewAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[m.key(accountID, hash)]
	if !ok {
		return nil, nil
	}
	cp := *r
	return &cp, nil
}

func (m *memRepo) Create(_ context.Context, row *attachment_entity.ReviewAttachment) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(row.AccountID, row.SHA256)
	if _, exists := m.rows[k]; exists {
		return errors.New("Error 1062 (23000): Duplicate entry for key 'uk_review_attachments_account_sha'")
	}
	row.ID = m.nextID
	m.nextID++
	cp := *row
	m.rows[k] = &cp
	return nil
}

func (m *memRepo) FindBatch(_ context.Context, accountID int64, hashes []string) (map[string]*attachment_entity.ReviewAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]*attachment_entity.ReviewAttachment, len(hashes))
	for _, h := range hashes {
		if r, ok := m.rows[m.key(accountID, h)]; ok {
			cp := *r
			out[h] = &cp
		}
	}
	return out, nil
}

func (m *memRepo) TouchReferenced(_ context.Context, accountID int64, hash string, nowMs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.rows[m.key(accountID, hash)]; ok && r.LastReferencedAt < nowMs {
		r.LastReferencedAt = nowMs
	}
	return nil
}

func (m *memRepo) TouchReferencedBatch(_ context.Context, accountID int64, hashes []string, nowMs int64) error {
	for _, h := range hashes {
		_ = m.TouchReferenced(context.Background(), accountID, h, nowMs)
	}
	return nil
}

func (m *memRepo) SumSizeByAccount(_ context.Context, accountID int64) (int64, error) {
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

func (m *memRepo) StorageBytesByAllAccounts(_ context.Context) (map[int64]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]int64)
	for _, r := range m.rows {
		out[r.AccountID] += r.Size
	}
	return out, nil
}

func (m *memRepo) ListStaleAfter(_ context.Context, _ int64, _ int64, _ int) ([]*attachment_entity.ReviewAttachment, error) {
	return nil, nil
}

func (m *memRepo) DeleteIfStale(_ context.Context, _ int64, _ int64) (int64, error) {
	return 0, nil
}

type fakeQuota struct {
	mu      sync.Mutex
	locks   map[int64]*sync.Mutex
	gitUsed map[int64]int64
	limit   int64
	repo    *memRepo
}

func (q *fakeQuota) QuotaUsage(ctx context.Context, accountID int64) (int64, int64, error) {
	q.mu.Lock()
	g := q.gitUsed[accountID]
	lim := q.limit
	q.mu.Unlock()
	a, err := q.repo.SumSizeByAccount(ctx, accountID)
	return g + a, lim, err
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

func hashOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type testHarness struct {
	engine *gin.Engine
	repo   *memRepo
	quota  *fakeQuota
	dir    string
}

func newTestHarness(t *testing.T, quotaLimit int64) *testHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	repo := newMemRepo()
	prev := attachment_repo.Attachment()
	attachment_repo.RegisterAttachment(repo)
	t.Cleanup(func() { attachment_repo.RegisterAttachment(prev) })

	q := &fakeQuota{locks: make(map[int64]*sync.Mutex), gitUsed: make(map[int64]int64), limit: quotaLimit, repo: repo}
	svc := attachment_svc.New(attachment_svc.Config{
		DataDir: dir,
		Quota:   q,
		Now:     func() int64 { return time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC).UnixMilli() },
	})
	ctr := New(svc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		switch c.GetHeader("X-Test-Account") {
		case "8":
			ginctx.SetUserID(c, 8)
		default:
			ginctx.SetUserID(c, 7)
		}
		c.Next()
	})
	r.PUT("/v1/attachments/:sha256", ctr.Upload)
	r.HEAD("/v1/attachments/:sha256", ctr.Download)
	r.GET("/v1/attachments/:sha256", ctr.Download)

	return &testHarness{engine: r, repo: repo, quota: q, dir: dir}
}

func TestUpload_LimitsHashMismatchQuotaAndAbort(t *testing.T) {
	h := newTestHarness(t, 1000)
	payload := []byte("hello attachment")
	validHash := hashOf(payload)

	// 1. 缺少 Content-Length → 411
	req := httptest.NewRequest(http.MethodPut, "/v1/attachments/"+validHash, bytes.NewReader(payload))
	req.ContentLength = -1
	w := httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusLengthRequired, w.Code)

	// 2. 超过 25 MiB → 413（不读正文）
	req = httptest.NewRequest(http.MethodPut, "/v1/attachments/"+validHash, bytes.NewReader(nil))
	req.ContentLength = attachment_svc.MaxAttachmentBytes + 1
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)

	// 3. 哈希不匹配 → 400，不留文件
	wrongHash := hashOf([]byte("other"))
	req = httptest.NewRequest(http.MethodPut, "/v1/attachments/"+wrongHash, bytes.NewReader(payload))
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 4. 配额不足（计入托管 git 仓库占用）→ 507，返回 used / limit
	h.quota.gitUsed[7] = 990
	req = httptest.NewRequest(http.MethodPut, "/v1/attachments/"+validHash, bytes.NewReader(payload))
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusInsufficientStorage, w.Code)
	var quotaResp struct {
		Error string `json:"error"`
		Used  int64  `json:"used"`
		Limit int64  `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &quotaResp))
	assert.Equal(t, "quota", quotaResp.Error)
	assert.Equal(t, int64(990), quotaResp.Used)
	assert.Equal(t, int64(1000), quotaResp.Limit)

	// 5. 流中断（声明长度大于实际内容）→ 400，不留任何临时文件
	h.quota.gitUsed[7] = 0
	req = httptest.NewRequest(http.MethodPut, "/v1/attachments/"+validHash, bytes.NewReader(payload[:5]))
	req.ContentLength = int64(len(payload))
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	var leftover []string
	_ = filepath.WalkDir(h.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			leftover = append(leftover, p)
		}
		return nil
	})
	assert.Empty(t, leftover)
}

func TestDownload_SecurityHeadersRangeHeadAndCrossAccount(t *testing.T) {
	h := newTestHarness(t, 10<<20)

	upload := func(data []byte) string {
		sum := hashOf(data)
		req := httptest.NewRequest(http.MethodPut, "/v1/attachments/"+sum, bytes.NewReader(data))
		w := httptest.NewRecorder()
		h.engine.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		return sum
	}

	// 真实 PNG：允许 inline
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R', 1, 2, 3, 4}
	pngHash := upload(pngBytes)

	req := httptest.NewRequest(http.MethodGet, "/v1/attachments/"+pngHash+"?name=../../shot.png&mime=text/html", nil)
	w := httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))
	assert.Contains(t, w.Header().Get("Cache-Control"), "private")
	assert.Equal(t, "image/png", w.Header().Get("Content-Type"))
	assert.True(t, strings.HasPrefix(w.Header().Get("Content-Disposition"), `inline; filename="shot.png"`))
	assert.NotContains(t, w.Header().Get("Content-Disposition"), "..")

	// HTML、SVG 与伪装成 .png 的 HTML（即使 query 带 mime=image/png）：一律 attachment + application/octet-stream
	cases := []struct {
		name  string
		bytes []byte
		query string
	}{
		{"html", []byte("<html><body><script>alert(1)</script></body></html>"), "?name=page.html&mime=text/html"},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), "?name=icon.svg&mime=image/svg+xml"},
		{"png-named-html", []byte("<!doctype html><script>alert(1)</script>"), "?name=evil.png&mime=image/png"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum := upload(tc.bytes)
			req := httptest.NewRequest(http.MethodGet, "/v1/attachments/"+sum+tc.query, nil)
			w := httptest.NewRecorder()
			h.engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox; default-src 'none'", w.Header().Get("Content-Security-Policy"))
			assert.Equal(t, "application/octet-stream", w.Header().Get("Content-Type"))
			assert.True(t, strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;"))
		})
	}

	// Range 与 HEAD 支持
	req = httptest.NewRequest(http.MethodGet, "/v1/attachments/"+pngHash, nil)
	req.Header.Set("Range", "bytes=0-3")
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusPartialContent, w.Code)
	assert.Equal(t, pngBytes[:4], w.Body.Bytes())

	req = httptest.NewRequest(http.MethodHead, "/v1/attachments/"+pngHash, nil)
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Empty(t, w.Body.Bytes())
	assert.Equal(t, "20", w.Header().Get("Content-Length"))

	// 跨账号访问 → 404
	req = httptest.NewRequest(http.MethodGet, "/v1/attachments/"+pngHash, nil)
	req.Header.Set("X-Test-Account", "8")
	w = httptest.NewRecorder()
	h.engine.ServeHTTP(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpload_ConcurrentSameHashViaHTTP(t *testing.T) {
	h := newTestHarness(t, 10<<20)
	data := bytes.Repeat([]byte("z"), 4096)
	sum := hashOf(data)

	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodPut, "/v1/attachments/"+sum, bytes.NewReader(data))
			w := httptest.NewRecorder()
			h.engine.ServeHTTP(w, req)
			codes[idx] = w.Code
		}(i)
	}
	wg.Wait()
	assert.Equal(t, http.StatusOK, codes[0])
	assert.Equal(t, http.StatusOK, codes[1])
	assert.Len(t, h.repo.rows, 1)
}

func TestFormatContentDisposition_SafetyAndRFC5987(t *testing.T) {
	cd := formatContentDisposition("attachment", "dir/sub/报告\r\nX-Injected: 1.pdf", "fallback")
	assert.NotContains(t, cd, "\r")
	assert.NotContains(t, cd, "\n")
	assert.NotContains(t, cd, "dir")
	assert.True(t, strings.HasPrefix(cd, `attachment; filename="`))
	assert.Contains(t, cd, `filename*=UTF-8''`)

	// 空名字或 .. 回落到哈希
	assert.Equal(t, `attachment; filename="abc"; filename*=UTF-8''abc`,
		formatContentDisposition("attachment", "../../..", "abc"))
	_ = io.EOF
}
