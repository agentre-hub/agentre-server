package ctl_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
	"github.com/agentre-hub/agentre-server/internal/service/ctl_svc/mock_ctl_svc"
)

// CtlAttachmentPut / CtlAttachmentGet 是审阅附件内容的分块收发（契约 C4）：与 HTTP 附件接口
// 同一套上限、配额与范围，分块先落在按账号分隔的暂存区，收齐后才交给附件服务。

// attachmentPut / attachmentGet 包附件分块请求。
func attachmentPut(p *agentrewire.CtlAttachmentPut) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: p}}
}

func attachmentGet(g *agentrewire.CtlAttachmentGet) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: g}}
}

func testHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type attachHarness struct {
	*harness
	store   *mock_ctl_svc.MockAttachmentStore
	staging string
}

func setupAttachments(t *testing.T) *attachHarness {
	t.Helper()
	h := setup(t)
	ctrl := gomock.NewController(t)
	staging := t.TempDir()
	store := mock_ctl_svc.NewMockAttachmentStore(ctrl)
	store.EXPECT().StagingDir(userID).Return(staging).AnyTimes()
	h.svc.attach = store
	return &attachHarness{harness: h, store: store, staging: staging}
}

// expectUpload 断言交给附件服务的正是按顺序拼好的整份内容。
func (ah *attachHarness) expectUpload(t *testing.T, hash string, want []byte) {
	t.Helper()
	ah.store.EXPECT().Upload(gomock.Any(), userID, hash, int64(len(want)), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, _ string, size int64, body io.Reader) (*attachment_svc.UploadResult, error) {
			got, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.Equal(t, want, got)
			return &attachment_svc.UploadResult{SHA256: hash, Size: size}, nil
		})
}

func TestAttachmentGet_GivenUnknownRef_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	ah.store.EXPECT().Resolve(gomock.Any(), userID, "0123456789ab").Return("", attachment_svc.ErrNotFound)
	_, err := ah.do(t, fromAgentred, attachmentGet(&agentrewire.CtlAttachmentGet{Ref: "0123456789ab"}), false)
	require.Error(t, err)
	assert.Equal(t, 404, statusOf(t, err))
}

func TestAttachmentPut_GivenOneChunk_ThenUploadedThroughAttachmentService(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello")
	hash := testHash(body)
	ah.expectUpload(t, hash, body)

	resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Mime: "text/plain", Size: int64(len(body)), Sha256: hash, Data: body,
	}), false)
	require.NoError(t, err)
	out := resp.GetAttachmentPut()
	assert.Equal(t, int64(len(body)), out.GetReceived())
	att := out.GetAttachment()
	require.NotNil(t, att)
	assert.Equal(t, hash, att.GetSha256())
	assert.Equal(t, "note.txt", att.GetName())
	assert.Equal(t, "text/plain", att.GetMime())
	assert.Equal(t, int64(len(body)), att.GetSize())
	assert.Equal(t, hash[:12], att.GetId())

	// 收齐后暂存清空，不占账号的暂存额度。
	entries, err := os.ReadDir(ah.staging)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestAttachmentPut_GivenTwoChunks_ThenAssembledInOrder(t *testing.T) {
	ah := setupAttachments(t)
	first := []byte("hello ")
	second := []byte("world")
	full := append(append([]byte{}, first...), second...)
	hash := testHash(full)

	resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: int64(len(full)), Sha256: hash, Data: first,
	}), false)
	require.NoError(t, err)
	uploadID := resp.GetAttachmentPut().GetUploadId()
	require.NotEmpty(t, uploadID)
	assert.Equal(t, int64(len(first)), resp.GetAttachmentPut().GetReceived())
	assert.Nil(t, resp.GetAttachmentPut().GetAttachment())

	ah.expectUpload(t, hash, full)
	resp, err = ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: uploadID, Name: "note.txt", Size: int64(len(full)), Sha256: hash,
		Offset: int64(len(first)), Data: second,
	}), false)
	require.NoError(t, err)
	assert.Equal(t, int64(len(full)), resp.GetAttachmentPut().GetReceived())
	require.NotNil(t, resp.GetAttachmentPut().GetAttachment())
}

func TestAttachmentPut_GivenRetriedChunk_ThenNotCountedTwice(t *testing.T) {
	ah := setupAttachments(t)
	first := []byte("hello ")
	second := []byte("world")
	hash := testHash(append(append([]byte{}, first...), second...))

	resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 11, Sha256: hash, Data: first,
	}), false)
	require.NoError(t, err)
	uploadID := resp.GetAttachmentPut().GetUploadId()

	// 同一块重发（响应丢了、客户端重试）：字节相同就是幂等的，received 不变。
	resp, err = ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: uploadID, Name: "note.txt", Size: 11, Sha256: hash, Data: first,
	}), false)
	require.NoError(t, err)
	assert.Equal(t, int64(len(first)), resp.GetAttachmentPut().GetReceived())
}

func TestAttachmentPut_GivenChunkBeyondDeclaredSize_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello world")
	hash := testHash(body)
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 5, Sha256: hash, Data: body,
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "offset_mismatch")
}

func TestAttachmentPut_GivenOversizedChunk_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name:   "big.bin",
		Size:   int64(len(make([]byte, 512<<10))) + 1,
		Sha256: strings.Repeat("ab", 32),
		Data:   make([]byte, (512<<10)+1),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "chunk_too_large")
}

func TestAttachmentPut_GivenSizeOverTheLimit_ThenTooLarge(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "big.bin", Size: attachment_svc.MaxAttachmentBytes + 1,
		Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 413, statusOf(t, err))
	assert.Contains(t, err.Error(), "too_large")
}

func TestAttachmentPut_GivenOffsetThatDoesNotContinue_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	hash := strings.Repeat("ab", 32)
	resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 100, Sha256: hash, Data: []byte("0123456789"),
	}), false)
	require.NoError(t, err)
	uploadID := resp.GetAttachmentPut().GetUploadId()

	_, err = ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: uploadID, Name: "note.txt", Size: 100, Sha256: hash,
		Offset: 50, Data: []byte("0123456789"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "offset_mismatch")
}

func TestAttachmentPut_GivenChangedMetadataBetweenChunks_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	hash := strings.Repeat("ab", 32)
	resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 100, Sha256: hash, Data: []byte("0123456789"),
	}), false)
	require.NoError(t, err)
	uploadID := resp.GetAttachmentPut().GetUploadId()

	_, err = ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: uploadID, Name: "note.txt", Size: 100, Sha256: strings.Repeat("cd", 32),
		Offset: 10, Data: []byte("0123456789"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "metadata_mismatch")
}

func TestAttachmentPut_GivenUnknownOrExpiredUploadID_ThenNotFound(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: "0123456789abcdef", Name: "note.txt", Size: 10,
		Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 404, statusOf(t, err))

	// 过期：暂存目录超过存活时间，下次上传时被清掉，续传拿到 404。
	expired := filepath.Join(ah.staging, "0123456789abcdef")
	require.NoError(t, os.MkdirAll(expired, 0o750))
	old := time.Now().Add(-ctlUploadTTL - time.Hour)
	require.NoError(t, os.Chtimes(expired, old, old))

	_, err = ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: "0123456789abcdef", Name: "note.txt", Size: 10,
		Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 404, statusOf(t, err))
	_, statErr := os.Stat(expired)
	assert.True(t, os.IsNotExist(statErr))
}

func TestAttachmentPut_GivenTooManyPendingUploads_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	for i := 0; i < ctlMaxPendingUploads; i++ {
		dir := filepath.Join(ah.staging, "pending-"+strings.Repeat("a", i+1))
		require.NoError(t, os.MkdirAll(dir, 0o750))
	}
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 10, Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 429, statusOf(t, err))
	assert.Contains(t, err.Error(), "staging_full")
}

func TestAttachmentPut_GivenTooManyChunks_ThenRejected(t *testing.T) {
	ah := setupAttachments(t)
	size := int64(ctlMaxChunks + 1)
	hash := strings.Repeat("ab", 32)
	uploadID := ""
	for offset := int64(0); offset < ctlMaxChunks; offset++ {
		resp, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
			UploadId: uploadID, Name: "tiny.bin", Size: size, Sha256: hash,
			Offset: offset, Data: []byte("x"),
		}), false)
		require.NoError(t, err)
		uploadID = resp.GetAttachmentPut().GetUploadId()
	}
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		UploadId: uploadID, Name: "tiny.bin", Size: size, Sha256: hash,
		Offset: int64(ctlMaxChunks), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "too_many_chunks")
}

func TestAttachmentPut_GivenHashMismatch_ThenRejectedAndStagingCleared(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello")
	hash := testHash(body)
	ah.store.EXPECT().Upload(gomock.Any(), userID, hash, int64(len(body)), gomock.Any()).
		Return(nil, attachment_svc.ErrHashMismatch)

	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: int64(len(body)), Sha256: hash, Data: body,
	}), false)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
	assert.Contains(t, err.Error(), "hash_mismatch")

	entries, readErr := os.ReadDir(ah.staging)
	require.NoError(t, readErr)
	assert.Empty(t, entries)
}

func TestAttachmentPut_GivenQuotaExceeded_ThenInsufficientStorage(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello")
	hash := testHash(body)
	ah.store.EXPECT().Upload(gomock.Any(), userID, hash, int64(len(body)), gomock.Any()).
		Return(nil, &attachment_svc.QuotaExceededError{Used: 100, Limit: 100})

	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: int64(len(body)), Sha256: hash, Data: body,
	}), false)
	require.Error(t, err)
	assert.Equal(t, 507, statusOf(t, err))
	assert.Contains(t, err.Error(), "quota")
}

func TestAttachmentPut_GivenPreview_ThenRefused(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, fromAgentred, attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 1, Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), true)
	require.Error(t, err)
	assert.Equal(t, 400, statusOf(t, err))
}

func TestAttachmentPut_GivenPATWithoutResourcesWrite_ThenForbidden(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, patCaller("read"), attachmentPut(&agentrewire.CtlAttachmentPut{
		Name: "note.txt", Size: 1, Sha256: strings.Repeat("ab", 32), Data: []byte("x"),
	}), false)
	require.Error(t, err)
	assert.Equal(t, 403, statusOf(t, err))
	assert.Equal(t, "token lacks scope resources:write", err.Error())
}

func TestAttachmentGet_GivenRef_ThenChunkedContentIsReturned(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello world")
	hash := testHash(body)
	path := filepath.Join(t.TempDir(), hash)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	file, err := os.Open(path) //nolint:gosec // 测试自建的临时文件
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	ah.store.EXPECT().Resolve(gomock.Any(), userID, hash[:12]).Return(hash, nil)
	ah.store.EXPECT().Open(gomock.Any(), userID, hash).Return(&attachment_svc.OpenedAttachment{
		File: file, Size: int64(len(body)), SniffedType: "text/plain",
	}, nil)

	resp, err := ah.do(t, fromAgentred, attachmentGet(&agentrewire.CtlAttachmentGet{Ref: hash[:12]}), false)
	require.NoError(t, err)
	out := resp.GetAttachmentGet()
	assert.Equal(t, body, out.GetData())
	assert.True(t, out.GetEof())
	require.NotNil(t, out.GetAttachment())
	assert.Equal(t, hash, out.GetAttachment().GetSha256())
	assert.Equal(t, hash[:12], out.GetAttachment().GetId())
	assert.Equal(t, int64(len(body)), out.GetAttachment().GetSize())
}

func TestAttachmentGet_GivenOffset_ThenRemainingChunkAndEof(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello world")
	hash := testHash(body)
	path := filepath.Join(t.TempDir(), hash)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	file, err := os.Open(path) //nolint:gosec // 测试自建的临时文件
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	ah.store.EXPECT().Resolve(gomock.Any(), userID, hash).Return(hash, nil)
	ah.store.EXPECT().Open(gomock.Any(), userID, hash).Return(&attachment_svc.OpenedAttachment{
		File: file, Size: int64(len(body)), SniffedType: "text/plain",
	}, nil)

	resp, err := ah.do(t, fromAgentred, attachmentGet(&agentrewire.CtlAttachmentGet{Ref: hash, Offset: 6}), false)
	require.NoError(t, err)
	assert.Equal(t, []byte("world"), resp.GetAttachmentGet().GetData())
	assert.True(t, resp.GetAttachmentGet().GetEof())
}

func TestAttachmentGet_GivenOffsetBeyondTheEnd_ThenRangeError(t *testing.T) {
	ah := setupAttachments(t)
	body := []byte("hello")
	hash := testHash(body)
	path := filepath.Join(t.TempDir(), hash)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	file, err := os.Open(path) //nolint:gosec // 测试自建的临时文件
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })

	ah.store.EXPECT().Resolve(gomock.Any(), userID, hash).Return(hash, nil)
	ah.store.EXPECT().Open(gomock.Any(), userID, hash).Return(&attachment_svc.OpenedAttachment{
		File: file, Size: int64(len(body)),
	}, nil)

	_, err = ah.do(t, fromAgentred, attachmentGet(&agentrewire.CtlAttachmentGet{Ref: hash, Offset: 99}), false)
	require.Error(t, err)
	assert.Equal(t, 416, statusOf(t, err))
}

func TestAttachmentGet_GivenResolveRefusals_ThenMapped(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{name: "not found", err: attachment_svc.ErrNotFound, status: 404, code: "not_found"},
		{name: "ambiguous", err: attachment_svc.ErrAmbiguousRef, status: 400, code: "ambiguous_id"},
		{name: "invalid ref", err: attachment_svc.ErrInvalidRef, status: 400, code: "invalid_ref"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ah := setupAttachments(t)
			ah.store.EXPECT().Resolve(gomock.Any(), userID, "0123456789ab").Return("", tc.err)
			_, err := ah.do(t, fromAgentred, attachmentGet(&agentrewire.CtlAttachmentGet{Ref: "0123456789ab"}), false)
			require.Error(t, err)
			assert.Equal(t, tc.status, statusOf(t, err))
			assert.Contains(t, err.Error(), tc.code)
		})
	}
}

func TestAttachmentGet_GivenPATWithoutRead_ThenForbidden(t *testing.T) {
	ah := setupAttachments(t)
	_, err := ah.do(t, patCaller("chat"), attachmentGet(&agentrewire.CtlAttachmentGet{Ref: "0123456789ab"}), false)
	require.Error(t, err)
	assert.Equal(t, 403, statusOf(t, err))
	assert.Equal(t, "token lacks scope read", err.Error())
}
