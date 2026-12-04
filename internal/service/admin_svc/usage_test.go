package admin_svc

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// usageSync 在同步仓储桩上补一个跨账号聚合方法：用量页只读这一格。
type usageSync struct {
	*mock_sync_repo.MockSyncObjectRepo
	bytes map[int64]int64
	err   error
}

func (u *usageSync) StorageBytesByAllUsers(context.Context) (map[int64]int64, error) {
	return u.bytes, u.err
}

// usageSession 同理，补用量页的两个跨账号读取。
type usageSession struct {
	*mock_agent_session_repo.MockDurableFrameRepo
	bytes     map[int64]int64
	count     int64
	counts    map[int64]int64
	bytesErr  error
	countErr  error
	countsErr error
	// countsAsked 记下排行那几个账号的条数是按哪些账号问的。
	countsAsked []int64
}

func (u *usageSession) SavedSessionBytesByAllUsers(context.Context) (map[int64]int64, error) {
	return u.bytes, u.bytesErr
}

func (u *usageSession) SavedSessionCountAll(context.Context) (int64, error) {
	return u.count, u.countErr
}

func (u *usageSession) SavedSessionCountsByUsers(_ context.Context, ids []int64) (map[int64]int64, error) {
	u.countsAsked = append([]int64(nil), ids...)
	return u.counts, u.countsErr
}

type usageFixture struct {
	mini     *miniredis.Miniredis
	users    *mock_user_repo.MockUserRepo
	syncs    *usageSync
	sessions *usageSession
	svc      AdminSvc
}

func newUsageFixture(t *testing.T) *usageFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mini := testutils.Redis(t)
	f := &usageFixture{
		mini:  mini,
		users: mock_user_repo.NewMockUserRepo(ctrl),
		syncs: &usageSync{
			MockSyncObjectRepo: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		},
		sessions: &usageSession{
			MockDurableFrameRepo: mock_agent_session_repo.NewMockDurableFrameRepo(ctrl),
		},
	}
	user_repo.RegisterUser(f.users)
	sync_repo.RegisterSyncObject(f.syncs)
	agent_session_repo.RegisterDurableFrame(f.sessions)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		sync_repo.RegisterSyncObject(nil)
		agent_session_repo.RegisterDurableFrame(nil)
	})
	f.svc = New(nil, nil)
	return f
}

// Given 缓存里已经有一份结果；Then 原样交回 cached computed_at，不再查库。
func TestUsage_CacheHitReturnsCachedComputedAt(t *testing.T) {
	f := newUsageFixture(t)
	cached := UsageView{
		ComputedAt:        1700000000123,
		SyncBytes:         1000,
		SavedSessions:     2,
		SavedSessionBytes: 500,
		TotalBytes:        1500,
		Top: []UsageAccount{{
			Account:           UsageIdentity{ID: 7, Name: "Ada", Email: "ada@example.com"},
			SyncBytes:         1000,
			SavedSessionBytes: 500,
			TotalBytes:        1500,
		}},
	}
	raw, err := json.Marshal(cached)
	require.NoError(t, err)
	f.mini.Set(usageCacheKey, string(raw))

	got, err := f.svc.Usage(context.Background())
	require.NoError(t, err)
	assert.Equal(t, cached, got)
}

// Given 缓存为空；Then 现算合计与排行、写回缓存（10 分钟内），并把统计时间落进结果。
func TestUsage_CacheMissComputesAndStores(t *testing.T) {
	f := newUsageFixture(t)
	f.syncs.bytes = map[int64]int64{7: 1000, 9: 2000}
	f.sessions.bytes = map[int64]int64{7: 500, 9: 700}
	f.sessions.count = 3
	f.sessions.counts = map[int64]int64{7: 1, 9: 2}
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(9)).
		Return(&user_entity.User{ID: 9, DisplayName: "Bob", Email: "bob@example.com"}, nil)
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil)

	before := time.Now().UnixMilli()
	got, err := f.svc.Usage(context.Background())
	after := time.Now().UnixMilli()

	require.NoError(t, err)
	assert.Equal(t, int64(3000), got.SyncBytes)
	assert.Equal(t, int64(3), got.SavedSessions)
	assert.Equal(t, int64(1200), got.SavedSessionBytes)
	assert.Equal(t, int64(4200), got.TotalBytes)
	assert.GreaterOrEqual(t, got.ComputedAt, before)
	assert.LessOrEqual(t, got.ComputedAt, after)
	require.Len(t, got.Top, 2)
	assert.Equal(t, int64(9), got.Top[0].Account.ID, "按合计降序")
	assert.Equal(t, int64(2700), got.Top[0].TotalBytes)
	assert.Equal(t, int64(2), got.Top[0].SavedSessions, "保存的对话是条数与大小，排行每行也有条数")
	assert.Equal(t, int64(7), got.Top[1].Account.ID)
	assert.Equal(t, int64(1500), got.Top[1].TotalBytes)
	assert.Equal(t, int64(1), got.Top[1].SavedSessions)
	assert.ElementsMatch(t, []int64{9, 7}, f.sessions.countsAsked, "条数只按排行里的账号问")

	stored, err := f.mini.Get(usageCacheKey)
	require.NoError(t, err, "现算的结果必须写回缓存")
	var cached UsageView
	require.NoError(t, json.Unmarshal([]byte(stored), &cached))
	assert.Equal(t, got, cached)
	ttl := f.mini.TTL(usageCacheKey)
	assert.Positive(t, ttl)
	assert.LessOrEqual(t, ttl, usageCacheTTL)
}

// Given Redis 读写都失败；Then 不报错，照常现算（缓存只是加速，不能变成唯一数据源）。
func TestUsage_RedisFailureFallsBackToComputing(t *testing.T) {
	f := newUsageFixture(t)
	f.syncs.bytes = map[int64]int64{7: 1000}
	f.sessions.bytes = map[int64]int64{7: 500}
	f.sessions.count = 1
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil)
	f.mini.SetError("redis down")

	got, err := f.svc.Usage(context.Background())
	require.NoError(t, err)
	assert.Equal(t, int64(1500), got.TotalBytes)
	require.Len(t, got.Top, 1)
	assert.Equal(t, int64(7), got.Top[0].Account.ID)
}

// 排行只取合计最大的 20 个账号，降序、同额按账号 id 稳定；身份只按这 20 个读。
func TestUsage_TopIsTwentyAccountsByTotalDescending(t *testing.T) {
	f := newUsageFixture(t)
	syncBytes := make(map[int64]int64, 25)
	savedBytes := make(map[int64]int64, 25)
	for id := int64(1); id <= 25; id++ {
		syncBytes[id] = id * 100
		savedBytes[id] = id * 10
	}
	f.syncs.bytes = syncBytes
	f.sessions.bytes = savedBytes
	f.sessions.count = 0
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, id int64) (*user_entity.User, error) {
			return &user_entity.User{
				ID: id, DisplayName: fmt.Sprintf("u%d", id), Email: fmt.Sprintf("u%d@example.com", id),
			}, nil
		}).Times(usageTopAccounts)

	got, err := f.svc.Usage(context.Background())
	require.NoError(t, err)
	require.Len(t, got.Top, usageTopAccounts)
	for i, item := range got.Top {
		wantID := int64(25 - i)
		assert.Equal(t, wantID, item.Account.ID, "第 %d 名应是 id=%d", i+1, wantID)
		assert.Equal(t, wantID*110, item.TotalBytes)
	}
}

// Given 排行那几个账号的条数读不出来；Then 整次计算失败（不缓存一份缺列的结果）。
func TestUsage_SavedCountsFailureFailsTheComputation(t *testing.T) {
	f := newUsageFixture(t)
	f.syncs.bytes = map[int64]int64{7: 1000}
	f.sessions.bytes = map[int64]int64{7: 500}
	f.sessions.countsErr = fmt.Errorf("库读不出来")
	f.users.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil)

	_, err := f.svc.Usage(context.Background())
	require.Error(t, err)
	assert.False(t, f.mini.Exists(usageCacheKey), "失败的计算不写缓存")
}
