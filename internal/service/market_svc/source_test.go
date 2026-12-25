package market_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type fakeSourceFetcher struct {
	mu      sync.Mutex
	calls   atomic.Int32
	lastURL string
	lastRef string
	raw     []byte
	commit  string
	err     error
}

func (f *fakeSourceFetcher) FetchMarketIndex(_ context.Context, rawURL, ref string, _ int64) ([]byte, string, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.lastURL = rawURL
	f.lastRef = ref
	raw := f.raw
	commit := f.commit
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	return raw, commit, nil
}

func newSourceRow(t *testing.T, userID int64, syncID, url, ref string, deletedAt int64) *sync_entity.SyncObject {
	t.Helper()
	payload, err := json.Marshal(syncwire.PluginSourcePayload{
		Name: "Team",
		URL:  url,
		Ref:  ref,
	})
	require.NoError(t, err)
	return &sync_entity.SyncObject{
		UserID:    userID,
		Kind:      sync_entity.KindPluginSource,
		SyncID:    syncID,
		Payload:   string(payload),
		DeletedAt: deletedAt,
	}
}

func setupSourceTest(t *testing.T, fetcher *fakeSourceFetcher) (MarketSvc, *mock_sync_repo.MockSyncObjectRepo, *goredis.Client, func(time.Duration)) {
	t.Helper()
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	objRepo := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	prev := sync_repo.SyncObject()
	sync_repo.RegisterSyncObject(objRepo)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(prev) })

	svc := New(Config{
		SourceFetcher: fetcher,
		Now:           func() int64 { return 1700000000000 },
	}, &fakeUpstream{}, client)
	return svc, objRepo, client, mini.FastForward
}

func TestSourceCatalog_GitSourceIncludesCommit(t *testing.T) {
	commit := "0123456789abcdef0123456789abcdef01234567"
	fetcher := &fakeSourceFetcher{
		raw:    validIndexJSON(t),
		commit: commit,
	}
	svc, objRepo, _, _ := setupSourceTest(t, fetcher)
	objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-git").
		Return(newSourceRow(t, 7, "src-git", "https://example.com/team/market", "main", 0), nil)

	snap, err := svc.SourceCatalog(context.Background(), 7, "src-git", false)
	require.NoError(t, err)
	assert.Empty(t, snap.Error)
	require.NotNil(t, snap.Catalog)
	assert.Equal(t, commit, snap.Catalog.Commit)
	assert.Equal(t, int64(1700000000000), snap.FetchedAt)
	assert.Equal(t, int64(1700000000000), snap.Catalog.FetchedAt)
	assert.Len(t, snap.Catalog.Plugins, 2)
	assert.Equal(t, "https://example.com/team/market", fetcher.lastURL)
	assert.Equal(t, "main", fetcher.lastRef)
}

func TestSourceCatalog_JSONIndexSource(t *testing.T) {
	fetcher := &fakeSourceFetcher{
		raw: validIndexJSON(t),
	}
	svc, objRepo, _, _ := setupSourceTest(t, fetcher)
	objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-json").
		Return(newSourceRow(t, 7, "src-json", "https://example.com/index.json", "", 0), nil)

	snap, err := svc.SourceCatalog(context.Background(), 7, "src-json", false)
	require.NoError(t, err)
	assert.Empty(t, snap.Error)
	require.NotNil(t, snap.Catalog)
	assert.Empty(t, snap.Catalog.Commit)
	assert.Len(t, snap.Catalog.Plugins, 2)
}

func TestSourceCatalog_ErrorClassificationAndNoCaching(t *testing.T) {
	cases := []struct {
		name     string
		raw      []byte
		fetchErr error
		wantCode string
	}{
		{
			name:     "private address refused",
			fetchErr: safefetch.ErrAddressBlocked,
			wantCode: ErrorRefused,
		},
		{
			name:     "unsafe url refused",
			fetchErr: safefetch.ErrInvalidURL,
			wantCode: ErrorRefused,
		},
		{
			name:     "unreachable",
			fetchErr: plugin_ui_svc.ErrIndexUnavailable,
			wantCode: ErrorUnreachable,
		},
		{
			name:     "oversized index",
			fetchErr: safefetch.ErrTooLarge,
			wantCode: ErrorTooLarge,
		},
		{
			name:     "repository without index.json",
			fetchErr: plugin_ui_svc.ErrIndexMissing,
			wantCode: ErrorInvalidIndex,
		},
		{
			name:     "invalid index json",
			raw:      []byte(`not valid json`),
			wantCode: ErrorInvalidIndex,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetcher := &fakeSourceFetcher{raw: tc.raw, err: tc.fetchErr}
			svc, objRepo, _, _ := setupSourceTest(t, fetcher)
			row := newSourceRow(t, 7, "src-1", "https://example.com/index.json", "", 0)
			objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-1").Return(row, nil).Times(2)

			snap1, err := svc.SourceCatalog(context.Background(), 7, "src-1", false)
			require.NoError(t, err)
			assert.Nil(t, snap1.Catalog)
			assert.Equal(t, tc.wantCode, snap1.Error)

			// 失败不缓存：第二次请求仍会重新拉取。
			snap2, err := svc.SourceCatalog(context.Background(), 7, "src-1", false)
			require.NoError(t, err)
			assert.Nil(t, snap2.Catalog)
			assert.Equal(t, tc.wantCode, snap2.Error)
			assert.Equal(t, int32(2), fetcher.calls.Load())
		})
	}
}

func TestSourceCatalog_OtherAccountOrDeletedIsNotFound(t *testing.T) {
	t.Run("missing or other account", func(t *testing.T) {
		svc, objRepo, _, _ := setupSourceTest(t, &fakeSourceFetcher{})
		objRepo.EXPECT().Find(gomock.Any(), int64(8), "src-other").Return(nil, nil)

		_, err := svc.SourceCatalog(context.Background(), 8, "src-other", false)
		var httpErr *httputils.Error
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, http.StatusNotFound, httpErr.Status)
		assert.Equal(t, code.OrgObjectNotFound, httpErr.Code)
	})

	t.Run("deleted source", func(t *testing.T) {
		svc, objRepo, _, _ := setupSourceTest(t, &fakeSourceFetcher{})
		objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-del").
			Return(newSourceRow(t, 7, "src-del", "https://example.com/index.json", "", 1700000001000), nil)

		_, err := svc.SourceCatalog(context.Background(), 7, "src-del", false)
		var httpErr *httputils.Error
		require.True(t, errors.As(err, &httpErr))
		assert.Equal(t, http.StatusNotFound, httpErr.Status)
		assert.Equal(t, code.OrgObjectNotFound, httpErr.Code)
	})
}

func TestSourceCatalog_CacheHitSkipsFetchAndRefreshRewritesCache(t *testing.T) {
	commit1 := "1111111111111111111111111111111111111111"
	commit2 := "2222222222222222222222222222222222222222"
	fetcher := &fakeSourceFetcher{
		raw:    validIndexJSON(t),
		commit: commit1,
	}
	svc, objRepo, _, fastForward := setupSourceTest(t, fetcher)
	row := newSourceRow(t, 7, "src-cache", "https://example.com/team/market", "main", 0)
	objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-cache").Return(row, nil).Times(4)

	// 1. 首次拉取写入缓存。
	snap1, err := svc.SourceCatalog(context.Background(), 7, "src-cache", false)
	require.NoError(t, err)
	require.NotNil(t, snap1.Catalog)
	assert.Equal(t, commit1, snap1.Catalog.Commit)
	assert.Equal(t, int32(1), fetcher.calls.Load())

	// 2. 10 分钟内缓存命中，不再拉取。
	snap2, err := svc.SourceCatalog(context.Background(), 7, "src-cache", false)
	require.NoError(t, err)
	require.NotNil(t, snap2.Catalog)
	assert.Equal(t, commit1, snap2.Catalog.Commit)
	assert.Equal(t, int32(1), fetcher.calls.Load())

	// 3. refresh=true 绕过缓存并覆盖写入新结果。
	fetcher.mu.Lock()
	fetcher.commit = commit2
	fetcher.mu.Unlock()
	snap3, err := svc.SourceCatalog(context.Background(), 7, "src-cache", true)
	require.NoError(t, err)
	require.NotNil(t, snap3.Catalog)
	assert.Equal(t, commit2, snap3.Catalog.Commit)
	assert.Equal(t, int32(2), fetcher.calls.Load())

	// 4. 随后普通读取命中刷新后的缓存。
	snap4, err := svc.SourceCatalog(context.Background(), 7, "src-cache", false)
	require.NoError(t, err)
	require.NotNil(t, snap4.Catalog)
	assert.Equal(t, commit2, snap4.Catalog.Commit)
	assert.Equal(t, int32(2), fetcher.calls.Load())

	// 5. 超过 10 分钟 TTL 缓存过期。
	fastForward(11 * time.Minute)
	objRepo.EXPECT().Find(gomock.Any(), int64(7), "src-cache").Return(row, nil)
	_, err = svc.SourceCatalog(context.Background(), 7, "src-cache", false)
	require.NoError(t, err)
	assert.Equal(t, int32(3), fetcher.calls.Load())
}
