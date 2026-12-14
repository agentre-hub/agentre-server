package app_share_svc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/crypto/bcrypt"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo/mock_app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type stubGate struct{ err error }

func (g stubGate) Check(context.Context, int64) error { return g.err }

func TestResolvePublic_UnavailableCasesReturnSameError(t *testing.T) {
	now := int64(1_700_000_000_000)
	prefix := "s-abcdefghijklmnopqrst"

	tests := []struct {
		name  string
		setup func(mShare *mock_app_share_repo.MockAppShareRepo, mDev *mock_device_repo.MockDeviceRepo, mSync *mock_sync_repo.MockSyncObjectRepo)
		gate  user_svc.AccountGate
	}{
		{
			name: "unknown prefix",
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(nil, nil)
			},
		},
		{
			name: "closed share",
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindWeb, Prefix: prefix, Status: app_share_entity.StatusOff,
				}, nil)
			},
		},
		{
			name: "expired share",
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindWeb, Prefix: prefix, Status: app_share_entity.StatusOn, ExpiresAt: now - 1,
				}, nil)
			},
		},
		{
			name: "blocked owner account",
			gate: stubGate{err: errors.New("banned")},
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindWeb, Prefix: prefix, Status: app_share_entity.StatusOn,
				}, nil)
			},
		},
		{
			name: "blocked owner account for program share",
			gate: stubGate{err: errors.New("banned")},
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindProgram, Ref: "app-1", DeviceFingerprint: "fp-1", MappingID: 3, Prefix: prefix, Status: app_share_entity.StatusOn,
				}, nil)
			},
		},
		{
			name: "removed device for program share",
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, mDev *mock_device_repo.MockDeviceRepo, _ *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindProgram, Ref: "app-1", DeviceFingerprint: "fp-gone", MappingID: 3, Prefix: prefix, Status: app_share_entity.StatusOn,
				}, nil)
				mDev.EXPECT().FindByFingerprint(gomock.Any(), int64(7), "fp-gone").Return(&device_entity.Device{
					ID: 9, UserID: 7, Fingerprint: "fp-gone", Status: consts.DELETE,
				}, nil)
			},
		},
		{
			name: "deleted web app tombstone",
			setup: func(mShare *mock_app_share_repo.MockAppShareRepo, _ *mock_device_repo.MockDeviceRepo, mSync *mock_sync_repo.MockSyncObjectRepo) {
				mShare.EXPECT().FindByPrefix(gomock.Any(), prefix).Return(&app_share_entity.AppShare{
					ID: 1, UserID: 7, Kind: app_share_entity.KindWeb, Ref: "sync-deleted", Prefix: prefix, Status: app_share_entity.StatusOn,
				}, nil)
				mSync.EXPECT().Find(gomock.Any(), int64(7), "sync-deleted").Return(&sync_entity.SyncObject{
					UserID: 7, SyncID: "sync-deleted", DeletedAt: now - 10,
				}, nil)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hubtest.Redis(t)
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mShare := mock_app_share_repo.NewMockAppShareRepo(ctrl)
			mDev := mock_device_repo.NewMockDeviceRepo(ctrl)
			mSync := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
			device_repo.RegisterDevice(mDev)
			t.Cleanup(func() { device_repo.RegisterDevice(nil) })
			sync_repo.RegisterSyncObject(mSync)
			t.Cleanup(func() { sync_repo.RegisterSyncObject(nil) })

			prevGate := user_svc.Gate()
			user_svc.SetGate(tc.gate)
			t.Cleanup(func() { user_svc.SetGate(prevGate) })

			tc.setup(mShare, mDev, mSync)
			svc := New(Config{}, mShare, redis.Default())
			svc.now = func() int64 { return now }

			got, err := svc.ResolvePublic(context.Background(), prefix)
			assert.Nil(t, got)
			assert.ErrorIs(t, err, ErrPublicUnavailable)
		})
	}
}

func TestAuthenticatePassword_LockoutAfter5WrongAndPasswordVersionInvalidation(t *testing.T) {
	mini := hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	hash, err := bcrypt.GenerateFromPassword([]byte("correct-pw"), bcrypt.MinCost)
	require.NoError(t, err)

	share := &app_share_entity.AppShare{
		ID:              10,
		Prefix:          "s-abcdefghijklmnopqrst",
		PasswordHash:    string(hash),
		PasswordVersion: 1,
	}

	svc := New(Config{
		PasswordMaxAttempts: 5,
		PasswordWindow:      10 * time.Minute,
		PasswordLockout:     10 * time.Minute,
		AuthCookieTTL:       24 * time.Hour,
	}, mock_app_share_repo.NewMockAppShareRepo(ctrl), redis.Default())
	ctx := context.Background()

	// 前 4 次输错返回 ErrPasswordInvalid
	for i := 0; i < 4; i++ {
		_, _, _, err := svc.AuthenticatePassword(ctx, share, "198.51.100.1", "wrong")
		assert.ErrorIs(t, err, ErrPasswordInvalid)
	}
	// 第 5 次触发 10 分钟暂停
	_, _, retryAfter, err := svc.AuthenticatePassword(ctx, share, "198.51.100.1", "wrong")
	assert.ErrorIs(t, err, ErrPasswordLocked)
	assert.Greater(t, retryAfter, 0)

	// 暂停期间即使输对密码也会被挡下
	_, _, retryAfter, err = svc.AuthenticatePassword(ctx, share, "198.51.100.1", "correct-pw")
	assert.ErrorIs(t, err, ErrPasswordLocked)
	assert.Greater(t, retryAfter, 0)

	// 另一来源地址不受影响，输对密码拿票
	token, ttl, _, err := svc.AuthenticatePassword(ctx, share, "198.51.100.2", "correct-pw")
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.Equal(t, 24*time.Hour, ttl)

	ok, err := svc.VerifyAuthToken(ctx, share, token)
	require.NoError(t, err)
	assert.True(t, ok)

	// 改密码后 password_version 变化，旧票立刻失效
	rotated := *share
	rotated.PasswordVersion = 2
	ok, err = svc.VerifyAuthToken(ctx, &rotated, token)
	require.NoError(t, err)
	assert.False(t, ok)

	// 10 分钟后锁定自动解除
	mini.FastForward(10*time.Minute + time.Second)
	token2, _, _, err := svc.AuthenticatePassword(ctx, share, "198.51.100.1", "correct-pw")
	require.NoError(t, err)
	assert.NotEmpty(t, token2)
}

func TestAuthenticatePassword_ConcurrentGuessesCappedAtLimit(t *testing.T) {
	mini := hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	hash, err := bcrypt.GenerateFromPassword([]byte("correct-pw"), bcrypt.MinCost)
	require.NoError(t, err)

	share := &app_share_entity.AppShare{
		ID:              11,
		Prefix:          "s-abcdefghijklmnopqrst",
		PasswordHash:    string(hash),
		PasswordVersion: 1,
	}

	svc := New(Config{
		PasswordMaxAttempts: 5,
		PasswordWindow:      10 * time.Minute,
		PasswordLockout:     10 * time.Minute,
		AuthCookieTTL:       24 * time.Hour,
	}, mock_app_share_repo.NewMockAppShareRepo(ctrl), redis.Default())

	const parallel = 20
	var comparisons atomic.Int64
	svc.comparePassword = func(h, pw []byte) error {
		comparisons.Add(1)
		time.Sleep(15 * time.Millisecond)
		return bcrypt.CompareHashAndPassword(h, pw)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	var lockedCount atomic.Int64
	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, _, retryAfter, err := svc.AuthenticatePassword(context.Background(), share, "198.51.100.9", "wrong")
			if errors.Is(err, ErrPasswordLocked) {
				assert.Greater(t, retryAfter, 0)
				lockedCount.Add(1)
			} else {
				assert.ErrorIs(t, err, ErrPasswordInvalid)
			}
		}()
	}
	close(start)
	wg.Wait()

	assert.LessOrEqual(t, comparisons.Load(), int64(5), "parallel guesses must not exceed 5 bcrypt comparisons")
	assert.GreaterOrEqual(t, lockedCount.Load(), int64(parallel-4), "requests beyond limit must be refused as locked")

	// 计数器或锁定键必须带有效期，避免崩溃后永久无过期时间。
	failKey := sharePwFailKey(share.ID, "198.51.100.9")
	lockKey := sharePwLockKey(share.ID, "198.51.100.9")
	if mini.Exists(failKey) {
		assert.Greater(t, mini.TTL(failKey), time.Duration(0))
	}
	if mini.Exists(lockKey) {
		assert.Greater(t, mini.TTL(lockKey), time.Duration(0))
	}
}

func TestCheckRateLimit_PerClientAndPerShareCeiling(t *testing.T) {
	hubtest.Redis(t)
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// 默认配额：每分享+访客地址 300/分，每分享总上限 3000/分
	defSvc := New(Config{}, mock_app_share_repo.NewMockAppShareRepo(ctrl), redis.Default())
	assert.Equal(t, int64(300), defSvc.cfg.PerShareClientRateLimit)
	assert.Equal(t, int64(3000), defSvc.cfg.PerShareRateLimit)

	// 单访客配额按 (shareID, clientIP) 隔离，不互相挤占
	svc := New(Config{
		PerShareClientRateLimit: 2,
		PerShareRateLimit:       10,
	}, mock_app_share_repo.NewMockAppShareRepo(ctrl), redis.Default())
	ctx := context.Background()

	_, ok := svc.CheckRateLimit(ctx, 42, "203.0.113.1")
	assert.True(t, ok)
	_, ok = svc.CheckRateLimit(ctx, 42, "203.0.113.1")
	assert.True(t, ok)
	retryAfter, ok := svc.CheckRateLimit(ctx, 42, "203.0.113.1")
	assert.False(t, ok)
	assert.Equal(t, 60, retryAfter)

	// 同一分享的另一位访客不受影响
	_, ok = svc.CheckRateLimit(ctx, 42, "203.0.113.2")
	assert.True(t, ok)

	// 另一个分享有独立配额
	_, ok = svc.CheckRateLimit(ctx, 43, "203.0.113.1")
	assert.True(t, ok)

	// 每分享总上限跨访客生效
	ceilingSvc := New(Config{
		PerShareClientRateLimit: 5,
		PerShareRateLimit:       3,
	}, mock_app_share_repo.NewMockAppShareRepo(ctrl), redis.Default())
	_, ok = ceilingSvc.CheckRateLimit(ctx, 50, "203.0.113.1")
	assert.True(t, ok)
	_, ok = ceilingSvc.CheckRateLimit(ctx, 50, "203.0.113.1")
	assert.True(t, ok)
	_, ok = ceilingSvc.CheckRateLimit(ctx, 50, "203.0.113.2")
	assert.True(t, ok)
	retryAfter, ok = ceilingSvc.CheckRateLimit(ctx, 50, "203.0.113.3")
	assert.False(t, ok)
	assert.Equal(t, 60, retryAfter)

	// 另一个分享的总上限独立
	_, ok = ceilingSvc.CheckRateLimit(ctx, 51, "203.0.113.3")
	assert.True(t, ok)
}
