package device_svc

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/alicebob/miniredis/v2"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/go-sql-driver/mysql"
	goredis "github.com/redis/go-redis/v9"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_flow_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_token_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/hashutil"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_flow_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_flow_repo/mock_device_flow_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_token_repo/mock_device_token_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func setupDeviceTest(t *testing.T) (
	context.Context, *mock_device_repo.MockDeviceRepo,
	*mock_device_token_repo.MockDeviceTokenRepo,
	*mock_device_flow_repo.MockDeviceFlowRepo,
	*deviceSvc,
	sqlmock.Sqlmock,
) {
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mD := mock_device_repo.NewMockDeviceRepo(ctrl)
	mT := mock_device_token_repo.NewMockDeviceTokenRepo(ctrl)
	mF := mock_device_flow_repo.NewMockDeviceFlowRepo(ctrl)
	device_repo.RegisterDevice(mD)
	device_token_repo.RegisterDeviceToken(mT)
	device_flow_repo.RegisterDeviceFlow(mF)
	// 撤销会顺带删掉设备情况上报；这里给一份放任的替身，只有专测它的用例才换成严格的。
	mFacts := mock_device_facts_repo.NewMockDeviceFactsRepo(ctrl)
	mFacts.EXPECT().DeleteByDevice(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	device_facts_repo.RegisterDeviceFacts(mFacts)

	// 用例里的有效期是一份固定的运行设置：下面 ResolveBearer 的几条边界按 1 小时算。
	settings := runtimesettings.Defaults()
	settings.AccessTTL, settings.RefreshTTL = time.Hour, 90*24*time.Hour
	runtimesettings.Set(settings)
	t.Cleanup(func() { runtimesettings.Set(runtimesettings.Defaults()) })
	cfg := Config{VerificationURI: "https://server/device"}
	ctx, _, mock := hubtest.Database(t)
	return ctx, mD, mT, mF, New(cfg), mock
}

func TestAuthorize_ReturnsUserCode(t *testing.T) {
	convey.Convey("Authorize", t, func() {
		ctx, _, _, mF, svc, _ := setupDeviceTest(t)
		mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, code *device_flow_entity.DeviceFlowCode) error {
				assert.Equal(t, "agentred", code.DeviceKind)
				// 自报名字必须落进 flow 行：换取 token 时 devices.name 只认它。
				assert.Equal(t, "coding", code.ClientName)
				return nil
			},
		)

		out, err := svc.Authorize(ctx, AuthorizeInput{
			DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa", Platform: "linux/amd64", Version: "0.5.0",
			Name: "coding",
		})
		assert.NoError(t, err)
		assert.NotEmpty(t, out.DeviceCode)
		assert.NotEmpty(t, out.UserCode)
		assert.Contains(t, out.VerificationURIComplete, "user_code="+out.UserCode)
		assert.Equal(t, 5, out.Interval)
		assert.Equal(t, 600, out.ExpiresIn)
	})
}

// user_code 生成器的码空间不大（32^6），且 pending_flag 部分唯一索引只能拦住
// "还没结算" 的行，撞码不算罕见到可以直接 500 给用户。Authorize 撞见
// uk_dfc_user_code_pending 的 1062 时必须原地重新生成再试，而不是把一次纯粹的
// 随机数运气上抛成失败请求。
func TestAuthorize_UserCodeCollision(t *testing.T) {
	pendingDup := &mysql.MySQLError{
		Number:  1062,
		Message: "Duplicate entry 'ABC-DEF' for key 'device_flow_codes.uk_dfc_user_code_pending'",
	}

	convey.Convey("Authorize 撞 user_code", t, func() {
		convey.Convey("与待授权码冲突一次后重试成功，返回第二次生成的新码", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			var seen []string
			gomock.InOrder(
				mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, c *device_flow_entity.DeviceFlowCode) error {
						seen = append(seen, c.UserCode)
						return pendingDup
					},
				),
				mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, c *device_flow_entity.DeviceFlowCode) error {
						seen = append(seen, c.UserCode)
						return nil
					},
				),
			)

			out, err := svc.Authorize(ctx, AuthorizeInput{DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa"})

			assert.NoError(t, err)
			assert.Len(t, seen, 2)
			assert.Equal(t, seen[1], out.UserCode)
		})

		convey.Convey("连续 5 次撞码后返回错误，不再重试", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().Create(gomock.Any(), gomock.Any()).Return(pendingDup).Times(5)

			out, err := svc.Authorize(ctx, AuthorizeInput{DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa"})

			assert.Nil(t, out)
			assert.Error(t, err)
		})

		convey.Convey("其他唯一键（device_code）冲突不重试，直接上抛", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			identityDup := &mysql.MySQLError{
				Number:  1062,
				Message: "Duplicate entry 'dc-x' for key 'device_flow_codes.uk_device_flow_codes_identity'",
			}
			mF.EXPECT().Create(gomock.Any(), gomock.Any()).Return(identityDup).Times(1)

			out, err := svc.Authorize(ctx, AuthorizeInput{DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa"})

			assert.Nil(t, out)
			assert.ErrorIs(t, err, identityDup)
		})
	})
}

func TestExchangeToken(t *testing.T) {
	convey.Convey("ExchangeToken", t, func() {
		convey.Convey("device_code 不存在 → invalid_grant", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(nil, nil)
			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "invalid_grant")
		})
		convey.Convey("已过期 → expired_token", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{DeviceCode: "dc-x", ExpiresAt: 1}, nil,
			)
			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Contains(t, err.Error(), "expired_token")
		})
		convey.Convey("已 denied → access_denied", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{DeviceCode: "dc-x", ExpiresAt: time.Now().Add(time.Hour).UnixMilli(), DeniedAt: 100}, nil,
			)
			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Contains(t, err.Error(), "access_denied")
		})
		convey.Convey("未授权 → authorization_pending（更新 last_polled）", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{
					DeviceCode: "dc-x", IntervalSeconds: 5,
					ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)
			mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Contains(t, err.Error(), "authorization_pending")
		})
		// 限速判定不能是「先读 last_polled_at 判间隔、再无条件 UPDATE」的 check-then-act：
		// 两个并发或重复的轮询会都读到「已经到点」、都往下走。条件 UPDATE 把
		// 判定收进数据库自己的一条语句，0 行受影响就是这次没抢到，必须 slow_down，
		// 且不能再往下判 IsAuthorized（没有轮到它决定）。
		convey.Convey("并发/重复轮询在限速间隔内只有一个通过，另一个 slow_down", func() {
			ctx, mD, mT, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{
					DeviceCode: "dc-x", IntervalSeconds: 5,
					ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
					AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
				}, nil,
			)
			mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), int64(5000)).Return(int64(0), nil)
			mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).Times(0)
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
			mF.EXPECT().MarkConsumed(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Contains(t, err.Error(), ErrSlowDown)
		})
		convey.Convey("已授权 → 颁发 token + 标 consumed + upsert device", func() {
			ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
			var capturedHash string
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{
					DeviceCode: "dc-x", IntervalSeconds: 5,
					ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
					AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
					DeviceKind: "agentred", ClientFingerprint: "fp-xxxxxxx",
				}, nil,
			)
			mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
			mD.EXPECT().FindByFingerprint(gomock.Any(), int64(42), "fp-xxxxxxx").Return(nil, nil)
			mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, d *device_entity.Device) error {
					assert.Equal(t, "agentred", d.Kind)
					d.ID = 7
					return nil
				},
			)
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, tok *device_token_entity.DeviceToken) error {
					capturedHash = tok.AccessTokenHash
					return nil
				},
			)
			mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)

			mock.ExpectBegin()
			mock.ExpectCommit()

			out, err := svc.ExchangeToken(ctx, "dc-x")
			assert.NoError(t, err)
			assert.NotEmpty(t, out.AccessToken)
			assert.NotEmpty(t, out.RefreshToken)
			assert.Equal(t, int64(7), out.DeviceID)
			assert.Equal(t, hashutil.SHA256Hex(out.AccessToken), capturedHash)
		})
		// 设备流的显示名：客户端自报优先，缺省回退到指纹缩写。回退**必须**剥掉
		// sha256: 前缀 —— 直接截前 8 个字符得到的是 "sha256:" 加一个十六进制字符，
		// 整个账号下的机器最多只有 16 种名字。
		exchangeNamed := func(t *testing.T, reported string) string {
			ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{
					DeviceCode: "dc-x", IntervalSeconds: 5,
					ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
					AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
					DeviceKind:        "agentred",
					ClientFingerprint: "sha256:475776c61078781c9fda7b3345d232e32d5f176a7220ce2d129c5e39ac2db3de",
					ClientName:        reported,
				}, nil,
			)
			mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
			var name string
			mD.EXPECT().FindByFingerprint(gomock.Any(), int64(42), gomock.Any()).Return(nil, nil)
			mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, d *device_entity.Device) error {
					name = d.Name
					d.ID = 7
					return nil
				},
			)
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
			mock.ExpectBegin()
			mock.ExpectCommit()

			_, err := svc.ExchangeToken(ctx, "dc-x")
			assert.NoError(t, err)
			return name
		}
		convey.Convey("设备名取客户端自报的主机名", func() {
			assert.Equal(t, "coding", exchangeNamed(t, "coding"))
		})
		convey.Convey("客户端没自报名字时回退到指纹缩写", func() {
			assert.Equal(t, "475776c6", exchangeNamed(t, ""))
		})
		convey.Convey("并发竞败（MarkConsumed 命中 0 行）→ invalid_grant，且在写 device 之前就出局", func() {
			ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
			mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
				&device_flow_entity.DeviceFlowCode{
					DeviceCode: "dc-x", IntervalSeconds: 5,
					ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
					AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
					DeviceKind: "agentred", ClientFingerprint: "fp-xxxxxxx",
				}, nil,
			)
			mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
			// 赢家已经把这一行标为 consumed，竞败方的 UPDATE 一行也改不到
			mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(0), nil)
			// 消费判定必须排在写 devices / device_tokens 之前：竞败方在这里出局，
			// 一行也不写，不必靠回滚去擦掉已经落到 WAL 上的设备行和 token 行。
			mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).Times(0)
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

			mock.ExpectBegin()
			mock.ExpectRollback()

			out, err := svc.ExchangeToken(ctx, "dc-x")
			assert.Nil(t, out)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), ErrInvalidGrant)
			// 回滚落到数据库上：设备行与 token 行都不留下
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	})
}

// 撤销后原机重新配对：ON DUPLICATE KEY 把同一行设备改回 active。撤销前签发的令牌行若还留着，
// 旧 access token 会随设备复活重新解析出身份，旧 refresh token 会被当成重放把新链一起撤掉——
// 所以重新激活一台已撤销的设备时，先删掉它名下撤销前的令牌行。
func TestExchangeToken_ReactivatingARevokedDevice_DropsItsPreRevocationTokens(t *testing.T) {
	authorizedFlow := func() *device_flow_entity.DeviceFlowCode {
		return &device_flow_entity.DeviceFlowCode{
			DeviceCode: "dc-x", IntervalSeconds: 5,
			ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
			AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
			DeviceKind: "agentred", ClientFingerprint: "fp-xxxxxxx",
		}
	}
	exchange := func(t *testing.T, previous *device_entity.Device, deletes int) {
		ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
		mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(authorizedFlow(), nil)
		mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
		mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
		find := mD.EXPECT().FindByFingerprint(gomock.Any(), int64(42), "fp-xxxxxxx").Return(previous, nil)
		deleted := mT.EXPECT().DeleteByDevice(gomock.Any(), int64(7)).Return(nil).Times(deletes)
		upsert := mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, d *device_entity.Device) error { d.ID = 7; return nil })
		gomock.InOrder(find, deleted, upsert)
		mT.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
		mock.ExpectBegin()
		mock.ExpectCommit()

		out, err := svc.ExchangeToken(ctx, "dc-x")
		require.NoError(t, err)
		assert.Equal(t, int64(7), out.DeviceID)
	}

	convey.Convey("ExchangeToken for a fingerprint", t, func() {
		convey.Convey("whose device row was revoked: its token rows are deleted before the device is reactivated", func() {
			exchange(t, &device_entity.Device{ID: 7, UserID: 42, Fingerprint: "fp-xxxxxxx", Status: consts.DELETE}, 1)
		})
		convey.Convey("whose device is still active: its token rows are kept", func() {
			exchange(t, &device_entity.Device{ID: 7, UserID: 42, Fingerprint: "fp-xxxxxxx", Status: consts.ACTIVE}, 0)
		})
		convey.Convey("seen for the first time: nothing to delete", func() {
			exchange(t, nil, 0)
		})
	})
}

func TestRefresh(t *testing.T) {
	convey.Convey("Refresh", t, func() {
		convey.Convey("token 不存在 → invalid_grant", func() {
			ctx, _, mT, _, svc, _ := setupDeviceTest(t)
			mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(nil, nil)
			_, err := svc.Refresh(ctx, "missing")
			assert.Contains(t, err.Error(), "invalid_grant")
		})
		convey.Convey("token 已 revoked、设备仍 active → 重放 → RevokeChain", func() {
			ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
			mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
				&device_token_entity.DeviceToken{ID: 1, DeviceID: 42, RevokedAt: 5000}, nil,
			)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
				&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: consts.ACTIVE}, nil,
			)
			mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			_, err := svc.Refresh(ctx, "stolen")
			assert.Contains(t, err.Error(), "invalid_grant")
		})
		convey.Convey("正常轮换 → 新 refresh + 旧 revoke + touch device", func() {
			ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
			var capturedHash string
			mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
				&device_token_entity.DeviceToken{
					ID: 1, DeviceID: 42, RefreshExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
				&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: 1}, nil,
			)
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, tok *device_token_entity.DeviceToken) error {
					capturedHash = tok.AccessTokenHash
					return nil
				},
			)
			mT.EXPECT().Revoke(gomock.Any(), int64(1), gomock.Any()).Return(int64(1), nil)
			mD.EXPECT().Touch(gomock.Any(), int64(42), gomock.Any()).Return(nil)

			mock.ExpectBegin()
			mock.ExpectCommit()

			out, err := svc.Refresh(ctx, "good")
			assert.NoError(t, err)
			assert.NotEmpty(t, out.AccessToken)
			assert.NotEmpty(t, out.RefreshToken)
			assert.Equal(t, int64(42), out.DeviceID)
			assert.Equal(t, hashutil.SHA256Hex(out.AccessToken), capturedHash)
		})
	})
}

// access token 是不含任何可解析内容的随机串，server 只存它的摘要。
// 反例是一枚 JWT —— 三段、带签名、载荷可解码；以及把明文原样写进库。
func TestExchangeToken_IssuesOpaqueAccessTokenStoredOnlyAsDigest(t *testing.T) {
	ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
	mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
		&device_flow_entity.DeviceFlowCode{
			DeviceCode: "dc-x", IntervalSeconds: 5,
			ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
			AuthorizedUserID: 7, ApprovedAt: time.Now().UnixMilli(),
			DeviceKind: device_entity.KindAgentred, ClientFingerprint: "sha256:aaaa",
		}, nil,
	)
	mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
	mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 42; return nil })
	var stored *device_token_entity.DeviceToken
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tok *device_token_entity.DeviceToken) error { stored = tok; return nil })
	mock.ExpectBegin()
	mock.ExpectCommit()

	out, err := svc.ExchangeToken(ctx, "dc-x")
	require.NoError(t, err)
	require.NotNil(t, stored)

	assert.NotContains(t, out.AccessToken, ".", "access token 不能是 JWT 那种可解析的分段结构")
	assert.GreaterOrEqual(t, len(out.AccessToken), 32, "随机串要有足够熵")
	assert.Equal(t, hashutil.SHA256Hex(out.AccessToken), stored.AccessTokenHash, "库里只存摘要")
	assert.NotEqual(t, out.AccessToken, stored.AccessTokenHash, "明文不能落库")
	assert.Equal(t, int(runtimesettings.Current().AccessTTL/time.Second), out.ExpiresIn, "有效期取签发时生效的设置")
}

// 封禁账号要把该账号每台设备名下的令牌都作废，但设备行本身留着：解封之后设备只需
// 重新登录，不需要重新配对。时间取服务自己的时钟，交给仓储一次落到 revoked_at 与
// access_expires_at 两列上。
func TestRevokeAllTokens_RevokesEveryTokenOfTheAccount(t *testing.T) {
	ctx, _, mT, _, svc, _ := setupDeviceTest(t)
	mT.EXPECT().RevokeAllForUser(gomock.Any(), int64(7), gomock.Any()).
		DoAndReturn(func(_ context.Context, userID, nowMs int64) error {
			assert.Equal(t, int64(7), userID)
			assert.Positive(t, nowMs)
			return nil
		})

	require.NoError(t, svc.RevokeAllTokens(ctx, 7))
}

func TestRevokeAllTokens_RepositoryFailureSurfaces(t *testing.T) {
	ctx, _, mT, _, svc, _ := setupDeviceTest(t)
	mT.EXPECT().RevokeAllForUser(gomock.Any(), int64(7), gomock.Any()).Return(assert.AnError)

	assert.ErrorIs(t, svc.RevokeAllTokens(ctx, 7), assert.AnError)
}

func TestRevoke(t *testing.T) {
	convey.Convey("Revoke", t, func() {
		// 撤销立即生效——该设备名下的 access token（含刷新轮换出的旧令牌）当场解析
		// 不出身份。判据是库里的设备状态，撤销既不写、也不读 Redis。
		convey.Convey("撤销后该设备名下的 access token 立即失效，且不经 Redis", func() {
			mini := hubtest.Redis(t)
			ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
			mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
			dev := &device_entity.Device{
				ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "sha256:aaaa", Status: consts.ACTIVE,
			}
			mD.EXPECT().Find(gomock.Any(), int64(42)).DoAndReturn(
				func(context.Context, int64) (*device_entity.Device, error) { snapshot := *dev; return &snapshot, nil },
			).AnyTimes()
			nowMs := time.Now().UnixMilli()
			// 两枚都是签发时给了 2 小时的 access token，到此刻都还没到点。
			expiresAt := nowMs + (2 * time.Hour).Milliseconds()
			current := &device_token_entity.DeviceToken{
				ID: 2, DeviceID: 42, Createtime: nowMs, AccessExpiresAt: expiresAt,
			}
			rotated := &device_token_entity.DeviceToken{
				ID: 1, DeviceID: 42, Createtime: nowMs - 1000, AccessExpiresAt: expiresAt, RevokedAt: nowMs,
			}
			mT.EXPECT().FindByAccessHash(gomock.Any(), hashutil.SHA256Hex("current")).Return(current, nil).Times(2)
			mT.EXPECT().FindByAccessHash(gomock.Any(), hashutil.SHA256Hex("rotated")).Return(rotated, nil).Times(2)
			mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).DoAndReturn(
				func(context.Context, int64, int64) error { dev.Status = consts.DELETE; return nil },
			)

			for _, token := range []string{"current", "rotated"} {
				_, err := svc.ResolveBearer(ctx, token)
				convey.So(err, convey.ShouldBeNil)
			}
			convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
			for _, token := range []string{"current", "rotated"} {
				_, err := svc.ResolveBearer(ctx, token)
				convey.So(errors.Is(err, ErrBearerInvalid), convey.ShouldBeTrue)
			}
			convey.So(mini.Keys(), convey.ShouldBeEmpty)
		})

		// 「解除授权」的可观察后果：撤销后该设备无法再刷新。黑名单只覆盖已签发
		// access token 的 AccessTTL 窗口，真正让设备回不来的是 devices 行被置为
		// 已撤销后 Refresh 的这道判定 —— 少了它，撤销一台设备只是让它等 15 分钟。
		convey.Convey("撤销后该设备手上未过期的 refresh token 也换不到新凭据", func() {
			hubtest.Redis(t)
			ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
			mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
			dev := &device_entity.Device{ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.ACTIVE}

			mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).DoAndReturn(
				func(_ context.Context, _, _ int64) error {
					dev.Status = consts.DELETE // device_repo.Revoke 的落库效果
					return nil
				},
			)
			// 两次：Revoke 自己要拿这台设备的账号与指纹，Refresh 之后还要再查一次。
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(dev, nil).Times(2)
			convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)

			// refresh token 本身既没被重放也没过期，唯一变的是设备已被解除授权。
			mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
				&device_token_entity.DeviceToken{
					ID: 1, DeviceID: 42,
					RefreshExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)

			_, err := svc.Refresh(ctx, "still-unexpired")
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(err.Error(), convey.ShouldContainSubstring, "invalid_grant")
			convey.So(err.Error(), convey.ShouldContainSubstring, "device revoked")
		})
	})
}

// expectRevokedDeviceLookup 备好 Revoke 解析「这台设备属于哪个账号、指纹是什么」的
// 那一次读——账号级同步对象按（账号, 指纹）圈定，deviceID 本身回答不了这个问题。
func expectRevokedDeviceLookup(mD *mock_device_repo.MockDeviceRepo) {
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(&device_entity.Device{
		ID: 42, UserID: 7, Fingerprint: "sha256:aaaa", Kind: device_entity.KindAgentred,
	}, nil)
}

// purgeCall 是 stubDeviceDataPurger 记下的一次调用。
type purgeCall struct {
	userID      int64
	deviceID    int64
	fingerprint string
}

// stubDeviceDataPurger 记下每一次清理；err 非 nil 时模拟落库失败。
type stubDeviceDataPurger struct {
	localPaths  []purgeCall
	syncObjects []purgeCall
	deleteTodos []purgeCall
	appShares   []purgeCall
	err         error
}

func (s *stubDeviceDataPurger) PurgeDeviceLocalPaths(_ context.Context, deviceID int64) error {
	s.localPaths = append(s.localPaths, purgeCall{deviceID: deviceID})
	return s.err
}

func (s *stubDeviceDataPurger) PurgeDeviceSyncObjects(_ context.Context, userID int64, fingerprint string) error {
	s.syncObjects = append(s.syncObjects, purgeCall{userID: userID, fingerprint: fingerprint})
	return s.err
}

func (s *stubDeviceDataPurger) PurgeDeviceDeleteTodos(_ context.Context, userID int64, fingerprint string) error {
	s.deleteTodos = append(s.deleteTodos, purgeCall{userID: userID, fingerprint: fingerprint})
	return s.err
}

func (s *stubDeviceDataPurger) PurgeDeviceAppShares(_ context.Context, userID int64, fingerprint string) error {
	s.appShares = append(s.appShares, purgeCall{userID: userID, fingerprint: fingerprint})
	return s.err
}

func TestRevoke_PurgesDeviceAppShares(t *testing.T) {
	convey.Convey("撤销设备时清除挂在该设备上的程序应用分享", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.appShares, convey.ShouldResemble,
			[]purgeCall{{userID: 7, fingerprint: "sha256:aaaa"}})
	})
}

// TestRevoke_ClearsImpossibleSessionDeleteTodos：删除一条对话时那台
// 机器要是离线，server 那份当场清掉、给机器留一条待办；设备一旦被撤销，那条指令
// 永远执行不了——它随撤销一并消失。账号里那些对话本身不受影响：留着、读得到、只读。
func TestRevoke_ClearsImpossibleSessionDeleteTodos(t *testing.T) {
	convey.Convey("撤销设备时清掉挂在它上面、永远执行不了的删除待办", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		// 待办按（账号, 那台机器的指纹）圈定，与账号级同步对象同一维度。
		convey.So(purger.deleteTodos, convey.ShouldResemble,
			[]purgeCall{{userID: 7, fingerprint: "sha256:aaaa"}})
	})

	convey.Convey("清待办失败不回滚已经生效的撤销（fail-open，只记日志）", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{err: errors.New("boom")}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.deleteTodos, convey.ShouldResemble,
			[]purgeCall{{userID: 7, fingerprint: "sha256:aaaa"}})
	})

	// 设备行查不到就没有账号与指纹可用——待办按（账号, 指纹）圈定，与账号级同步
	// 对象同一处境：跳过，绝不能拿空指纹去删。
	convey.Convey("设备行查不到时跳过待办清理，撤销照常成功", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(nil, nil)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.deleteTodos, convey.ShouldBeEmpty)
	})
}

// TestRevoke_PurgesReportedLocalPaths：用户在 web 端删除
// （撤销）一台设备时，该设备上报的本机路径清单一并消失。
func TestRevoke_PurgesReportedLocalPaths(t *testing.T) {
	convey.Convey("撤销设备时清掉它上报的本机路径清单", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.localPaths, convey.ShouldResemble, []purgeCall{{deviceID: 42}})
	})

	convey.Convey("purger 落库失败不回滚已经生效的撤销（fail-open，只记日志）", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{err: errors.New("boom")}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.localPaths, convey.ShouldResemble, []purgeCall{{deviceID: 42}})
		// 两件清理互不牵连：本机路径清单失败之后，账号级那半照样要发生。
		convey.So(purger.syncObjects, convey.ShouldResemble,
			[]purgeCall{{userID: 7, fingerprint: "sha256:aaaa"}})
	})
}

// TestRevoke_TombstonesDeviceScopedSyncObjects 一台设备离开账号时，账号级同步数据里
// 只属于它的那两类行跟着消失（它上面的项目路径、按（运行时, 设备）存的 CLI
// 覆盖）。控制台「解除授权」与机器上 `agentred logout` 走的是同一条服务端路径，
// 因此这一条同时覆盖两者。
func TestRevoke_TombstonesDeviceScopedSyncObjects(t *testing.T) {
	convey.Convey("撤销设备时把只属于它的账号级同步对象落墓碑", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		expectRevokedDeviceLookup(mD)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.syncObjects, convey.ShouldResemble,
			[]purgeCall{{userID: 7, fingerprint: "sha256:aaaa"}})
	})

	// 设备行查不到就没有账号与指纹可用——按（账号, 指纹）圈定的清理无从下手。
	// 撤销本身已经生效，这里只能跳过并记日志，绝不能拿一个空指纹去清（那会命中
	// 账号下每一条不带指纹的项目路径与 CLI 覆盖）。
	convey.Convey("设备行查不到时跳过账号级清理，撤销照常成功", t, func() {
		hubtest.Redis(t)
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil).AnyTimes()
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(nil, nil)

		purger := &stubDeviceDataPurger{}
		SetDeviceDataPurger(purger)
		t.Cleanup(func() { SetDeviceDataPurger(nil) })

		convey.So(svc.Revoke(ctx, 42), convey.ShouldBeNil)
		convey.So(purger.syncObjects, convey.ShouldBeEmpty)
		// 上报组按 device_id 归属，不需要指纹，因此它照清不误。
		convey.So(purger.localPaths, convey.ShouldResemble, []purgeCall{{deviceID: 42}})
	})
}

func TestRefresh_LostRace(t *testing.T) {
	convey.Convey("Refresh", t, func() {
		convey.Convey("并发竞败（Revoke 命中 0 行）→ 可重试的错误、回滚、且不整链撤销", func() {
			ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
			mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
				&device_token_entity.DeviceToken{
					ID: 1, DeviceID: 42, RefreshExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
				&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: 1}, nil,
			)
			// 赢家刚轮换完这条 token，竞败方的 UPDATE 一行也改不到
			mT.EXPECT().Revoke(gomock.Any(), int64(1), gomock.Any()).Return(int64(0), nil)
			// 判定必须排在写 device_tokens 之前：竞败方在这里出局，一行也不写。
			// 这是 architecture.md「事务里先做带条件的 UPDATE，再做依赖胜出的写」
			// 那条规则在 Refresh 上的落点，和 ExchangeToken 保持一致。
			mT.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)
			// 竞败不是重放：链是健康的，撤了会误伤只是重试的客户端
			mT.EXPECT().RevokeChain(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			mock.ExpectBegin()
			mock.ExpectRollback()

			out, err := svc.Refresh(ctx, "good")
			assert.Nil(t, out)
			assert.Error(t, err)
			// 赢家可能正是这台设备上一次超时的请求：答成 invalid_grant 会让它把自己登出。
			var oe *OAuthError
			assert.False(t, errors.As(err, &oe), "竞败要让客户端稍后重试，不能说凭据作废")
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	})
}

// 服务端已经轮换、应答却没送到客户端时，客户端手里只有旧的那枚，只能拿它再来一次。
func TestRefresh_RetryAfterTheReplyWasLost(t *testing.T) {
	const rotatedAt = int64(1_800_000_000_000)
	rotated := func() *device_token_entity.DeviceToken {
		return &device_token_entity.DeviceToken{
			ID: 1, DeviceID: 42, RevokedAt: rotatedAt, RefreshExpiresAt: rotatedAt + time.Hour.Milliseconds(),
		}
	}
	active := &device_entity.Device{ID: 42, UserID: 7, Kind: "desktop", Status: consts.ACTIVE}

	t.Run("时限内、接替它的那枚还没用过 → 撤掉那枚、重新签发", func(t *testing.T) {
		ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
		now := rotatedAt + refreshRetryWindow.Milliseconds()
		svc.now = func() int64 { return now }
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(rotated(), nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(active, nil)
		mT.EXPECT().FindLiveIssuedAt(gomock.Any(), int64(42), rotatedAt).
			Return(&device_token_entity.DeviceToken{ID: 2, DeviceID: 42, Createtime: rotatedAt}, nil)
		mT.EXPECT().Revoke(gomock.Any(), int64(2), now).Return(int64(1), nil)
		mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, tok *device_token_entity.DeviceToken) error {
				assert.Equal(t, rotatedAt, tok.Createtime, "仍是旧令牌的接替者：这一次的应答再丢，还能再来一次")
				assert.Equal(t, now+svc.refreshTTL().Milliseconds(), tok.RefreshExpiresAt, "有效期从现在算")
				return nil
			})
		mD.EXPECT().Touch(gomock.Any(), int64(42), now).Return(nil)
		mock.ExpectBegin()
		mock.ExpectCommit()

		out, err := svc.Refresh(ctx, "old")

		require.NoError(t, err)
		assert.NotEmpty(t, out.RefreshToken)
		assert.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("接替它的那枚已经用过 → 重放，整链撤销", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		now := rotatedAt + 1000
		svc.now = func() int64 { return now }
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(rotated(), nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(active, nil)
		mT.EXPECT().FindLiveIssuedAt(gomock.Any(), int64(42), rotatedAt).Return(nil, nil)
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), now).Return(nil)

		_, err := svc.Refresh(ctx, "stolen")

		var oe *OAuthError
		require.ErrorAs(t, err, &oe)
		assert.Equal(t, code.RefreshTokenReplay, oe.Biz)
	})

	t.Run("过了时限 → 重放，整链撤销", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		now := rotatedAt + refreshRetryWindow.Milliseconds() + 1
		svc.now = func() int64 { return now }
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(rotated(), nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(active, nil)
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), now).Return(nil)

		_, err := svc.Refresh(ctx, "stolen")

		var oe *OAuthError
		require.ErrorAs(t, err, &oe)
		assert.Equal(t, code.RefreshTokenReplay, oe.Biz)
	})
}

// stubForwarder 站在 relay_svc.Forwarder 的位置：本用例只关心 Redis 里的在线态
// 登记，帧总线一次也不会被走到。
type stubForwarder struct{}

func (stubForwarder) Check(context.Context, relay_svc.Route) error { return nil }

func (stubForwarder) Forward(
	context.Context, relay_svc.Route, relay_svc.Peer, string, int, []byte,
) error {
	return nil
}

func TestListUserDevices(t *testing.T) {
	convey.Convey("ListUserDevices marks caller and reports real relay presence", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)
		callerDev := int64(42)
		userID := int64(7)

		// 在线态来自 Redis 中继登记，而非 devices.status：用 miniredis 支撑真实 relay_svc。
		mini := miniredis.RunT(t)
		redisClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { require.NoError(t, redisClient.Close()) })
		relay := relay_svc.New(
			relay_svc.Config{InstanceID: "server-a", OnlineTTL: time.Second},
			nil, nil, redisClient, stubForwarder{},
		)
		relay_svc.SetDefault(relay)
		t.Cleanup(func() { relay_svc.SetDefault(nil) })

		mD.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
			{ID: 42, UserID: 7, Name: "mac-pro-m4", Kind: "desktop", Platform: "darwin/arm64", Version: "v0.4.1", Fingerprint: "fp-a", LastSeenAt: 1000, Status: 1},
			{ID: 43, UserID: 7, Name: "agentred-1", Kind: "agentred", Platform: "linux/amd64", Version: "v0.4.1", Fingerprint: "fp-b", LastSeenAt: 999, Status: 1, ParentDeviceID: 42},
		}, nil)

		// 只为 agentred-1（fp-b）登记在线态；mac-pro-m4 无登记 → 离线。
		require.NoError(t, relay.RegisterDaemon(ctx, relay_svc.Route{
			AccountID: userID, Fingerprint: "fp-b", InstanceID: "server-a",
		}))

		items, err := svc.ListUserDevices(ctx, userID, callerDev)

		convey.So(err, convey.ShouldBeNil)
		convey.So(len(items), convey.ShouldEqual, 2)
		convey.So(items[0].ID, convey.ShouldEqual, int64(42))
		convey.So(items[0].IsThisDevice, convey.ShouldBeTrue)
		convey.So(items[0].ParentDeviceID, convey.ShouldEqual, int64(0))
		convey.So(items[1].ParentDeviceID, convey.ShouldEqual, int64(42))
		convey.So(items[1].IsThisDevice, convey.ShouldBeFalse)
		// 在线态 = Redis 中继登记存在，与 devices.status 无关
		convey.So(items[1].Online, convey.ShouldBeTrue)
		convey.So(items[0].Online, convey.ShouldBeFalse)
	})
}

// 复现集成测试里观测到的崩溃：device_svc.New() 构造出的 deviceSvc 在调用方从未
// 注册 relay_svc.Default()（比如只装配了 device flow 而没有整套 bootstrap 的测试/调用方）
// 时，ListUserDevices 不能 panic——在线态只是增强列，必须 fail-open 为离线。
func TestListUserDevices_RelayNotConfigured(t *testing.T) {
	convey.Convey("relay_svc 未注册时 ListUserDevices 不 panic，在线态 fail-open 为 false", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)
		relay_svc.SetDefault(nil)
		t.Cleanup(func() { relay_svc.SetDefault(nil) })

		mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
			{ID: 42, UserID: 7, Name: "mac-pro-m4", Kind: "desktop", Platform: "darwin/arm64", Fingerprint: "fp-a", Status: 1},
		}, nil)

		items, err := svc.ListUserDevices(ctx, 7, 42)

		convey.So(err, convey.ShouldBeNil)
		convey.So(len(items), convey.ShouldEqual, 1)
		convey.So(items[0].Online, convey.ShouldBeFalse)
	})
}

// seedMirrorHandshake 直接按镜像握手的共享状态键形状往 Redis 写一份记录。镜像是
// 另一个包，它那侧只在包里记这份状态；跨包的设备读侧用例要造前置状态，只能照同一
// 把 key 写（形状见 mirror_svc 的 protocolMismatchKey / daemonBuildKey）。
func seedMirrorHandshakeKey(userID int64, fingerprint string) string {
	return fmt.Sprintf("%d:%s", userID, base64.RawURLEncoding.EncodeToString([]byte(fingerprint)))
}

func seedProtocolMismatch(mini *miniredis.Miniredis, userID int64, fingerprint string) {
	mini.Set("mirror:protocol-mismatch:"+seedMirrorHandshakeKey(userID, fingerprint), "1")
}

func seedDaemonBuild(mini *miniredis.Miniredis, userID int64, fingerprint, commit string) {
	mini.Set("mirror:daemon-build:"+seedMirrorHandshakeKey(userID, fingerprint), commit)
}

// Given 镜像握手记下了「这台机器上一次握手被协议拒绝」的共享状态;When 列出设备;
// Then 那台机器的这一行透出这件事,没被记录的机器不受影响。
func TestListUserDevices_ReportsProtocolMismatch(t *testing.T) {
	convey.Convey("ListUserDevices 透出镜像记下的协议不匹配状态", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)
		userID := int64(7)

		mini := miniredis.RunT(t)
		redisClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { require.NoError(t, redisClient.Close()) })
		sup := mirror_svc.NewSupervisor(mirror_svc.Config{InstanceID: "server-a"}, nil, nil, redisClient)
		mirror_svc.SetDefault(sup)
		t.Cleanup(func() { mirror_svc.SetDefault(nil) })
		seedProtocolMismatch(mini, userID, "fp-a")

		mD.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
			{ID: 42, UserID: 7, Kind: "agentred", Fingerprint: "fp-a", Status: 1},
			{ID: 43, UserID: 7, Kind: "agentred", Fingerprint: "fp-b", Status: 1},
		}, nil)

		items, err := svc.ListUserDevices(ctx, userID, 0)

		convey.So(err, convey.ShouldBeNil)
		convey.So(items[0].ProtocolMismatch, convey.ShouldBeTrue)
		convey.So(items[1].ProtocolMismatch, convey.ShouldBeFalse)
	})
}

// Given 镜像握手记下了这台机器自报的短 commit(短 commit 为空 = 非发布构建,显示为开发构建、
// 永不劝升);
// When 列出设备;Then 那一行既带出 commit 本身，也带出「server 到底知不知道这台机器
// 的构建」—— 两者必须分开：没记录过的机器不能被当成「commit 为空」，那会把一台正式版
// 机器说成开发构建。
func TestListUserDevices_ReportsTheDaemonBuildTheHandshakeRecorded(t *testing.T) {
	convey.Convey("ListUserDevices 透出镜像握手记下的短 commit 与「知不知道」", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)
		userID := int64(7)

		mini := miniredis.RunT(t)
		redisClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { require.NoError(t, redisClient.Close()) })
		sup := mirror_svc.NewSupervisor(mirror_svc.Config{InstanceID: "server-a"}, nil, nil, redisClient)
		mirror_svc.SetDefault(sup)
		t.Cleanup(func() { mirror_svc.SetDefault(nil) })
		seedDaemonBuild(mini, userID, "fp-a", "a1b2c3d")
		// 本地构建：握过手、报的 commit 就是空串。它与「没握过手」在库里长得一样,
		// 只有 known 分得开。
		seedDaemonBuild(mini, userID, "fp-b", "")

		mD.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
			{ID: 42, UserID: 7, Kind: "agentred", Fingerprint: "fp-a", Status: 1},
			{ID: 43, UserID: 7, Kind: "agentred", Fingerprint: "fp-b", Status: 1},
			{ID: 44, UserID: 7, Kind: "agentred", Fingerprint: "fp-c", Status: 1},
		}, nil)

		items, err := svc.ListUserDevices(ctx, userID, 0)

		convey.So(err, convey.ShouldBeNil)
		convey.So(items[0].DaemonCommit, convey.ShouldEqual, "a1b2c3d")
		convey.So(items[0].DaemonBuildKnown, convey.ShouldBeTrue)
		convey.So(items[1].DaemonCommit, convey.ShouldEqual, "")
		convey.So(items[1].DaemonBuildKnown, convey.ShouldBeTrue)
		// 从没握过手的那台：不知道就是不知道,不能借「commit 为空」冒充开发构建。
		convey.So(items[2].DaemonBuildKnown, convey.ShouldBeFalse)
	})
}

// Given 没有装配镜像(mirror_svc.Default() 为 nil,例如只跑 device flow 的测试/调用方);
// When 列出设备;Then 不 panic,协议不匹配一律 fail-open 为 false —— 与在线态同一习惯。
func TestListUserDevices_MirrorNotConfigured(t *testing.T) {
	convey.Convey("mirror_svc 未装配时 ListUserDevices 不 panic，协议不匹配 fail-open 为 false", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)
		mirror_svc.SetDefault(nil)
		t.Cleanup(func() { mirror_svc.SetDefault(nil) })

		mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
			{ID: 42, UserID: 7, Kind: "agentred", Fingerprint: "fp-a", Status: 1},
		}, nil)

		items, err := svc.ListUserDevices(ctx, 7, 0)

		convey.So(err, convey.ShouldBeNil)
		convey.So(items[0].ProtocolMismatch, convey.ShouldBeFalse)
	})
}

// redisTrips 数一条 Redis 客户端上发出去的往返：单发一条命令算一次 command，一整个
// pipeline 算一次 pipeline。
type redisTrips struct {
	mu        sync.Mutex
	commands  int
	pipelines int
}

func (h *redisTrips) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (h *redisTrips) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.mu.Lock()
		h.commands++
		h.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (h *redisTrips) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		h.mu.Lock()
		h.pipelines++
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (h *redisTrips) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.commands, h.pipelines = 0, 0
}

func (h *redisTrips) counts() (commands, pipelines int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.commands, h.pipelines
}

// presenceWorld 按 bootstrap 的形状装配设备在线态的两个来源：真实的 relay_svc 与
// mirror_svc.Supervisor 共用同一个 Redis 客户端（生产上都是 redis.Default()），
// 客户端上挂着往返计数。RESP2 且不发 CLIENT SETINFO，连接建立时不夹带握手命令。
func presenceWorld(t *testing.T) (*miniredis.Miniredis, relay_svc.RelaySvc, *mirror_svc.Supervisor, *redisTrips) {
	t.Helper()
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr(), Protocol: 2, DisableIdentity: true})
	t.Cleanup(func() { _ = client.Close() })
	trips := &redisTrips{}
	client.AddHook(trips)

	relay := relay_svc.New(
		relay_svc.Config{InstanceID: "server-a", OnlineTTL: time.Minute},
		nil, nil, client, stubForwarder{},
	)
	relay_svc.SetDefault(relay)
	t.Cleanup(func() { relay_svc.SetDefault(nil) })
	sup := mirror_svc.NewSupervisor(mirror_svc.Config{InstanceID: "server-a"}, nil, nil, client)
	mirror_svc.SetDefault(sup)
	t.Cleanup(func() { mirror_svc.SetDefault(nil) })
	return mini, relay, sup, trips
}

// Given 账号下 5 台机器，在线登记、协议不匹配、握手自报的 commit 各有几台有记录；
// When 列出设备；
// Then 每一行的在线态 / 协议不匹配 / 构建与逐台读取时相同，而 Redis 上没有一条单发命令：
// 中继在线态、镜像握手状态各一次 pipeline 读完，往返次数与设备台数无关。
func TestListUserDevices_GivenManyDevices_ThenPresenceIsReadInBatchesNotPerDevice(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	userID := int64(7)
	mini, relay, _, trips := presenceWorld(t)

	for _, fp := range []string{"fp-b", "fp-d"} {
		require.NoError(t, relay.RegisterDaemon(ctx, relay_svc.Route{AccountID: userID, Fingerprint: fp, InstanceID: "server-a"}))
	}
	seedProtocolMismatch(mini, userID, "fp-a")
	seedDaemonBuild(mini, userID, "fp-a", "a1b2c3d")
	seedDaemonBuild(mini, userID, "fp-d", "")
	mD.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
		{ID: 41, UserID: 7, Name: "a", Kind: "agentred", Fingerprint: "fp-a", Status: 1},
		{ID: 42, UserID: 7, Name: "b", Kind: "agentred", Fingerprint: "fp-b", Status: 1},
		{ID: 43, UserID: 7, Name: "c", Kind: "desktop", Fingerprint: "fp-c", Status: 1},
		{ID: 44, UserID: 7, Name: "d", Kind: "agentred", Fingerprint: "fp-d", Status: 1},
		{ID: 45, UserID: 7, Name: "e", Kind: "agentred", Fingerprint: "fp-e", Status: 1},
	}, nil)
	trips.reset()

	items, err := svc.ListUserDevices(ctx, userID, 43)

	require.NoError(t, err)
	commands, pipelines := trips.counts()
	assert.Zero(t, commands, "no per-device Redis command")
	assert.Equal(t, 2, pipelines, "one pipeline for relay presence, one for mirror handshake state")
	assert.Equal(t, []DeviceView{
		{ID: 41, Name: "a", Kind: "agentred", Fingerprint: "fp-a", Status: 1,
			ProtocolMismatch: true, DaemonCommit: "a1b2c3d", DaemonBuildKnown: true},
		{ID: 42, Name: "b", Kind: "agentred", Fingerprint: "fp-b", Status: 1, Online: true},
		{ID: 43, Name: "c", Kind: "desktop", Fingerprint: "fp-c", Status: 1, IsThisDevice: true},
		{ID: 44, Name: "d", Kind: "agentred", Fingerprint: "fp-d", Status: 1, Online: true, DaemonBuildKnown: true},
		{ID: 45, Name: "e", Kind: "agentred", Fingerprint: "fp-e", Status: 1},
	}, items)
}

// Given Redis 整个读不出来；When 列出设备；Then 列表照常返回，每台机器离线、无协议不匹配、
// 构建未知——在线态是增强列，读不到按 fail-open 处理，不拖垮整个列表。
func TestListUserDevices_GivenRedisFailing_ThenEveryDeviceFailsOpenAndTheListReturns(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	userID := int64(7)
	mini, relay, _, _ := presenceWorld(t)

	require.NoError(t, relay.RegisterDaemon(ctx, relay_svc.Route{AccountID: userID, Fingerprint: "fp-a", InstanceID: "server-a"}))
	seedProtocolMismatch(mini, userID, "fp-a")
	seedDaemonBuild(mini, userID, "fp-a", "a1b2c3d")
	mD.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
		{ID: 41, UserID: 7, Kind: "agentred", Fingerprint: "fp-a", Status: 1},
		{ID: 42, UserID: 7, Kind: "agentred", Fingerprint: "fp-b", Status: 1},
	}, nil)
	mini.SetError("ERR redis is down")

	items, err := svc.ListUserDevices(ctx, userID, 0)

	require.NoError(t, err)
	assert.Equal(t, []DeviceView{
		{ID: 41, Kind: "agentred", Fingerprint: "fp-a", Status: 1},
		{ID: 42, Kind: "agentred", Fingerprint: "fp-b", Status: 1},
	}, items)
}

// 设备流的 user_code 是**凭据**：谁手里有一个还没结算的 pending 码，就能用自己的
// 账号批准它，把受害者那台机器并进自己账号（批准端点认的就是「登录态 + 这个码」）。
// 日志是给排障看的，它进不了浏览器、却进日志文件、日志采集和任何有读权限的人手里，
// 所以它一行都不该带明文 —— docs/observability.md 的 data policy 已经写明「不记凭据」。
//
// 三处都要盯：签发（authorized）、批准（approved）、拒绝（denied）。批准与拒绝那两条
// 更要命：走到那里说明这个码此刻正是**有效的 pending 码**。
func TestDeviceFlow_UserCodeNeverReachesTheLog(t *testing.T) {
	logs := hubtest.Logs(t)
	ctx, _, _, mF, svc, _ := setupDeviceTest(t)

	var issued string
	mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, flow *device_flow_entity.DeviceFlowCode) error {
			issued = flow.UserCode
			return nil
		},
	)
	out, err := svc.Authorize(ctx, AuthorizeInput{
		DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa", Platform: "linux/amd64", Version: "0.5.0",
		Name: "coding",
	})
	require.NoError(t, err)
	require.Equal(t, issued, out.UserCode)

	const approved = "A4F-7Q2"
	mF.EXPECT().FindPendingByUserCode(gomock.Any(), approved).Return(
		&device_flow_entity.DeviceFlowCode{
			UserCode: approved, DeviceKind: "agentred",
			ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
		}, nil,
	)
	mF.EXPECT().Approve(gomock.Any(), approved, int64(42), gomock.Any()).Return(int64(1), nil)
	_, err = svc.Approve(ctx, approved, 42)
	require.NoError(t, err)

	const denied = "B5G-8R3"
	mF.EXPECT().Deny(gomock.Any(), denied, gomock.Any()).Return(int64(1), nil)
	require.NoError(t, svc.Deny(ctx, denied))

	for _, entry := range logs.All() {
		for _, secret := range []string{out.UserCode, approved, denied} {
			assert.NotContains(t, entry.Message, secret,
				"日志消息里出现了 user_code 明文：%s", entry.Message)
			for key, value := range entry.ContextMap() {
				assert.NotContains(t, fmt.Sprint(value), secret,
					"日志字段 %s 里出现了 user_code 明文（%s）", key, entry.Message)
			}
		}
	}
}

func TestPending(t *testing.T) {
	convey.Convey("Pending", t, func() {
		for name, want := range map[string]string{"带主机名": "nuc-01", "主机名为空": ""} {
			want := want
			convey.Convey(name+" → name 原样返回，不编造", func() {
				ctx, _, _, mF, svc, _ := setupDeviceTest(t)
				mF.EXPECT().FindPendingByUserCode(gomock.Any(), "A4F-7Q2").Return(
					&device_flow_entity.DeviceFlowCode{
						UserCode: "A4F-7Q2", DeviceKind: "agentred", ClientName: want,
						Platform: "linux", Version: "0.4.0",
						ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
					}, nil,
				)
				info, err := svc.Pending(ctx, "A4F-7Q2")
				assert.NoError(t, err)
				assert.Equal(t, want, info.Name)
				assert.Equal(t, "agentred", info.DeviceKind)
			})
		}
	})
}

func TestApprove(t *testing.T) {
	convey.Convey("Approve", t, func() {
		convey.Convey("不存在 → user_code_invalid", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindPendingByUserCode(gomock.Any(), "A4F-7Q2").Return(nil, nil)
			_, err := svc.Approve(ctx, "A4F-7Q2", 42)
			assert.Error(t, err)
		})
		convey.Convey("成功 → 返回 device_kind", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindPendingByUserCode(gomock.Any(), "A4F-7Q2").Return(
				&device_flow_entity.DeviceFlowCode{
					UserCode: "A4F-7Q2", DeviceKind: "agentred",
					ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)
			mF.EXPECT().Approve(gomock.Any(), "A4F-7Q2", int64(42), gomock.Any()).Return(int64(1), nil)

			kind, err := svc.Approve(ctx, "A4F-7Q2", 42)
			assert.NoError(t, err)
			assert.Equal(t, "agentred", kind)
		})
		convey.Convey("并发竞败（Approve 命中 0 行）→ user_code_invalid", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().FindPendingByUserCode(gomock.Any(), "A4F-7Q2").Return(
				&device_flow_entity.DeviceFlowCode{
					UserCode: "A4F-7Q2", DeviceKind: "agentred",
					ExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
				}, nil,
			)
			// 另一个请求已抢先批准/拒绝/换取，UPDATE 一行也改不到
			mF.EXPECT().Approve(gomock.Any(), "A4F-7Q2", int64(42), gomock.Any()).Return(int64(0), nil)

			kind, err := svc.Approve(ctx, "A4F-7Q2", 42)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "user_code_invalid")
			assert.Empty(t, kind)
		})
	})
}

func TestDeny(t *testing.T) {
	convey.Convey("Deny", t, func() {
		convey.Convey("命中 1 行 → 成功", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().Deny(gomock.Any(), "A4F-7Q2", gomock.Any()).Return(int64(1), nil)
			assert.NoError(t, svc.Deny(ctx, "A4F-7Q2"))
		})
		convey.Convey("命中 0 行（不存在/已换取/已拒绝）→ user_code_invalid，不再假成功", func() {
			ctx, _, _, mF, svc, _ := setupDeviceTest(t)
			mF.EXPECT().Deny(gomock.Any(), "A4F-7Q2", gomock.Any()).Return(int64(0), nil)
			err := svc.Deny(ctx, "A4F-7Q2")
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "user_code_invalid")
		})
		convey.Convey("格式非法 → user_code_invalid", func() {
			ctx, _, _, _, svc, _ := setupDeviceTest(t)
			err := svc.Deny(ctx, "!!!")
			assert.Error(t, err)
			assert.Contains(t, err.Error(), "user_code_invalid")
		})
	})
}

// TestExchangeToken_GivenADevice_ThenTheAccessTokenResolvesToTheDeviceFingerprint
// 对端身份取自 server 对凭据的解析，不再看请求体。设备 access token 解析出的
// 对端指纹必须是该设备自己那条 devices.fingerprint —— 少了它，这条路上的账号握手会被
// 对端全数拒绝。
func TestExchangeToken_GivenADevice_ThenTheAccessTokenResolvesToTheDeviceFingerprint(t *testing.T) {
	const fingerprint = "sha256:475776c61078781c9fda7b3345d232e32d5f176a7220ce2d129c5e39ac2db3de"
	ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
	mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
		&device_flow_entity.DeviceFlowCode{
			DeviceCode: "dc-x", IntervalSeconds: 5,
			ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
			AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
			DeviceKind: "agentred", ClientFingerprint: fingerprint,
		}, nil,
	)
	mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
	var upserted device_entity.Device
	mD.EXPECT().FindByFingerprint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 7; upserted = *d; return nil },
	)
	var stored *device_token_entity.DeviceToken
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tok *device_token_entity.DeviceToken) error { stored = tok; return nil },
	)
	mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	out, err := svc.ExchangeToken(ctx, "dc-x")
	require.NoError(t, err)

	mT.EXPECT().FindByAccessHash(gomock.Any(), hashutil.SHA256Hex(out.AccessToken)).Return(stored, nil)
	mD.EXPECT().Find(gomock.Any(), int64(7)).Return(&upserted, nil)
	principal, err := svc.ResolveBearer(ctx, out.AccessToken)
	require.NoError(t, err)
	assert.Equal(t, fingerprint, principal.PeerFingerprint)
	assert.Equal(t, int64(42), principal.AccountID)
	assert.Equal(t, int64(7), principal.DeviceID)
}

// TestRefreshBizCode 钉住 refresh 失败的**诊断**：线上的 error 字面量按 RFC 8628
// 恒为 invalid_grant（agentred 只认这个词，见 cmd/agentred/login.go 的 switch），
// 但用户看到的那句话必须说清楚到底哪里不对。
//
// 在此之前六条失败路径共用一个 DeviceFlowInvalidGrant，文案是「device_code 无效」——
// 而 refresh 这次请求里根本没有 device_code；同时 RefreshTokenReplay /
// RefreshTokenExpired 这两个文案正确的码在整个代码库零引用。
func TestRefreshBizCode(t *testing.T) {
	// biz 取出 OAuthError 携带的业务码；顺带确认线上字面量没被改掉。
	biz := func(t *testing.T, err error) int {
		t.Helper()
		var oe *OAuthError
		require.ErrorAs(t, err, &oe)
		assert.Equal(t, ErrInvalidGrant, oe.Code, "线上字面量必须仍是 invalid_grant")
		return oe.Biz
	}

	t.Run("refresh_token 缺失 → RefreshTokenInvalid", func(t *testing.T) {
		ctx, _, _, _, svc, _ := setupDeviceTest(t)
		_, err := svc.Refresh(ctx, "")
		assert.Equal(t, code.RefreshTokenInvalid, biz(t, err))
	})

	t.Run("refresh_token 查不到 → RefreshTokenInvalid", func(t *testing.T) {
		ctx, _, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(nil, nil)
		_, err := svc.Refresh(ctx, "missing")
		assert.Equal(t, code.RefreshTokenInvalid, biz(t, err))
	})

	t.Run("重放 → RefreshTokenReplay", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
			&device_token_entity.DeviceToken{ID: 1, DeviceID: 42, RevokedAt: 5000}, nil,
		)
		// 设备仍然 active：这才是一次真正的重放，不是撤销的连带效果。
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
			&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: consts.ACTIVE}, nil,
		)
		mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
		_, err := svc.Refresh(ctx, "stolen")
		assert.Equal(t, code.RefreshTokenReplay, biz(t, err))
	})

	// 整条链已经被 Revoke 标过 revoked_at 的这枚 token 不算「重放」证据——它只是
	// 撤销留下的既有状态。设备撤销是终态判定，优先于这枚具体 token 的 revoked_at：
	// 答案必须是 DeviceRevoked，且不能再触发一次 RevokeChain（没有 EXPECT 就不允许调用）。
	t.Run("设备整链已撤销后刷新（token 行本身也已被标 revoked）→ DeviceRevoked，不判重放", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
			&device_token_entity.DeviceToken{ID: 1, DeviceID: 42, RevokedAt: 5000}, nil,
		)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
			&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: consts.DELETE}, nil,
		)
		_, err := svc.Refresh(ctx, "revoked-chain-token")
		assert.Equal(t, code.DeviceRevoked, biz(t, err))
	})

	t.Run("已过期 → RefreshTokenExpired", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
			&device_token_entity.DeviceToken{
				ID: 1, DeviceID: 42,
				RefreshExpiresAt: time.Now().Add(-time.Hour).UnixMilli(),
			}, nil,
		)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
			&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: consts.ACTIVE}, nil,
		)
		_, err := svc.Refresh(ctx, "stale")
		assert.Equal(t, code.RefreshTokenExpired, biz(t, err))
	})

	t.Run("设备已撤销 → DeviceRevoked", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
			&device_token_entity.DeviceToken{
				ID: 1, DeviceID: 42,
				RefreshExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
			}, nil,
		)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
			&device_entity.Device{ID: 42, UserID: 7, Kind: "agentred", Status: consts.DELETE}, nil,
		)
		_, err := svc.Refresh(ctx, "revoked-device")
		assert.Equal(t, code.DeviceRevoked, biz(t, err))
	})

	// devices 行整个不见了，与「还在、但已撤销」不是同一件事：前者是数据不一致，
	// 后者是用户自己在控制台点的。压成同一个码，排查时分不出来。
	t.Run("设备行不存在 → DeviceNotFound", func(t *testing.T) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		mT.EXPECT().FindByHash(gomock.Any(), gomock.Any()).Return(
			&device_token_entity.DeviceToken{
				ID: 1, DeviceID: 42,
				RefreshExpiresAt: time.Now().Add(time.Hour).UnixMilli(),
			}, nil,
		)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(nil, nil)
		_, err := svc.Refresh(ctx, "orphan")
		assert.Equal(t, code.DeviceNotFound, biz(t, err))
	})
}

// ── 换取 token 那一刻要出声 ────────────────────────────────────────────────

// heardFrame 是一次广播：发给哪个账号、发了哪一帧。
type heardFrame struct {
	accountID int64
	frame     accountchan_svc.Frame
}

// exchangeSignals 记下换 token / 撤销设备时广播出去的每一帧。SetDefault 换掉包级入口。
// err 非 nil 时模拟通道不可用。
type exchangeSignals struct {
	sent []heardFrame
	err  error
}

func (s *exchangeSignals) Broadcast(_ context.Context, accountID int64, frame accountchan_svc.Frame) error {
	s.sent = append(s.sent, heardFrame{accountID: accountID, frame: frame})
	return s.err
}

// ofType 只挑某一类信号：同一次撤销里可能还有别的帧（例如 lease_revoked）。
func (s *exchangeSignals) ofType(frameType string) []heardFrame {
	var out []heardFrame
	for _, h := range s.sent {
		if h.frame.Type == frameType {
			out = append(out, h)
		}
	}
	return out
}

func (s *exchangeSignals) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, accountchan_svc.ErrChannelUnconfigured
}

func recordExchangeSignals(t *testing.T) *exchangeSignals {
	t.Helper()
	signals := &exchangeSignals{}
	accountchan_svc.SetDefault(signals)
	t.Cleanup(func() { accountchan_svc.SetDefault(nil) })
	return signals
}

// Given 用户已经在控制台上批准了这台设备；When daemon 下一次轮询换到 token（devices
// 行正是在这一刻才建出来）；Then 这个账号收到一条 device_presence。
//
// 少了这一声，控制台只剩 relay 的 RegisterDaemon 那一条可指望：批准只改
// device_flow_codes，设备行要等 daemon 轮询（interval 默认 5 秒）才存在，而设备页只在
// 挂载时取一次、之后只跟着 device_presence 重取。用户批准完立刻进设备页正好落在这个
// 窗口里，看到的是空的；而账号通道此刻多半还在取票建连，RegisterDaemon 那一条发出来
// 也接不着。信号不补发、连着时兜底轮询又让路（见前端 accountChannel 的 poll），页面
// 于是一直停在空列表上直到手动刷新。
func TestExchangeToken_SignalsThatTheDeviceRowNowExists(t *testing.T) {
	ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
	signals := recordExchangeSignals(t)
	mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
		&device_flow_entity.DeviceFlowCode{
			DeviceCode: "dc-x", IntervalSeconds: 5,
			ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
			AuthorizedUserID: 42, ApprovedAt: time.Now().UnixMilli(),
			DeviceKind: "agentred", ClientFingerprint: "fp-aaaaaaaa",
		}, nil,
	)
	mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
	mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 7; return nil },
	)
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	_, err := svc.ExchangeToken(ctx, "dc-x")

	require.NoError(t, err)
	require.Equal(t, []heardFrame{
		{accountID: 42, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeDevicePresence}},
	}, signals.sent)
}

// Bearer 按摘要查到它的账号、设备、类型与对端指纹。未知、已过期、所属设备已撤销
// 一律答同一种无效；查库失败是另一回事，不能冒充成「令牌无效」。
func TestResolveBearer(t *testing.T) {
	const frozen int64 = 1_700_000_000_000
	const token = "opaque-access-token"
	digest := hashutil.SHA256Hex(token)
	activeDevice := func() *device_entity.Device {
		return &device_entity.Device{
			ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "sha256:aaaa", Status: consts.ACTIVE,
		}
	}
	setup := func(t *testing.T) (
		context.Context, *mock_device_repo.MockDeviceRepo, *mock_device_token_repo.MockDeviceTokenRepo, *deviceSvc,
	) {
		ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
		svc.now = func() int64 { return frozen }
		return ctx, mD, mT, svc
	}

	t.Run("有效令牌交出账号、设备、类型、对端指纹、过期时刻与凭据句柄", func(t *testing.T) {
		ctx, mD, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(
			&device_token_entity.DeviceToken{
				ID: 11, DeviceID: 42, AccessTokenHash: digest, Createtime: frozen - 1000,
				AccessExpiresAt: frozen - 1000 + time.Hour.Milliseconds(),
			}, nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(activeDevice(), nil)

		got, err := svc.ResolveBearer(ctx, token)

		require.NoError(t, err)
		assert.Equal(t, &Principal{
			AccountID: 7, DeviceID: 42, Kind: device_entity.KindAgentred, PeerFingerprint: "sha256:aaaa",
			ExpiresAt: frozen - 1000 + time.Hour.Milliseconds(), Handle: "11",
		}, got)
	})

	t.Run("刷新轮换出的旧令牌在过期前仍有效：行上的 revoked_at 不参与判定", func(t *testing.T) {
		ctx, mD, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(&device_token_entity.DeviceToken{
			ID: 11, DeviceID: 42, Createtime: frozen - time.Hour.Milliseconds() + 1,
			AccessExpiresAt: frozen + 1, RevokedAt: frozen - 500,
		}, nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(activeDevice(), nil)

		_, err := svc.ResolveBearer(ctx, token)

		assert.NoError(t, err)
	})

	t.Run("未知令牌无效", func(t *testing.T) {
		ctx, _, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(nil, nil)

		_, err := svc.ResolveBearer(ctx, token)

		assert.ErrorIs(t, err, ErrBearerInvalid)
	})

	t.Run("到点即过期", func(t *testing.T) {
		ctx, _, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(
			&device_token_entity.DeviceToken{ID: 11, DeviceID: 42, Createtime: frozen - time.Hour.Milliseconds(), AccessExpiresAt: frozen}, nil)

		_, err := svc.ResolveBearer(ctx, token)

		assert.ErrorIs(t, err, ErrBearerInvalid)
	})

	t.Run("所属设备已撤销", func(t *testing.T) {
		ctx, mD, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(
			&device_token_entity.DeviceToken{ID: 11, DeviceID: 42, Createtime: frozen, AccessExpiresAt: frozen + time.Hour.Milliseconds()}, nil)
		revoked := activeDevice()
		revoked.Status = consts.DELETE
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(revoked, nil)

		_, err := svc.ResolveBearer(ctx, token)

		assert.ErrorIs(t, err, ErrBearerInvalid)
	})

	t.Run("设备行已不存在", func(t *testing.T) {
		ctx, mD, mT, svc := setup(t)
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(
			&device_token_entity.DeviceToken{ID: 11, DeviceID: 42, Createtime: frozen, AccessExpiresAt: frozen + time.Hour.Milliseconds()}, nil)
		mD.EXPECT().Find(gomock.Any(), int64(42)).Return(nil, nil)

		_, err := svc.ResolveBearer(ctx, token)

		assert.ErrorIs(t, err, ErrBearerInvalid)
	})

	t.Run("空令牌不查库", func(t *testing.T) {
		ctx, _, _, svc := setup(t)

		_, err := svc.ResolveBearer(ctx, "")

		assert.ErrorIs(t, err, ErrBearerInvalid)
	})

	t.Run("查库失败原样上抛，不冒充成令牌无效", func(t *testing.T) {
		ctx, _, mT, svc := setup(t)
		boom := errors.New("boom")
		mT.EXPECT().FindByAccessHash(gomock.Any(), digest).Return(nil, boom)

		_, err := svc.ResolveBearer(ctx, token)

		assert.ErrorIs(t, err, boom)
		assert.NotErrorIs(t, err, ErrBearerInvalid)
	})
}

// bizCode 取一个服务层错误上钉着的业务码。
func bizCode(t *testing.T, err error) int {
	t.Helper()
	var he *httputils.Error
	require.True(t, errors.As(err, &he), "服务层的拒绝必须是成形的 httputils.Error，实际 %T: %v", err, err)
	return he.Code
}

// Rename 是账号级备注名的写入口（设备列表里三行同名 MacBook 时唯一分得清谁是谁的
// 办法）。它写的是 display_name 那一列，不是设备自报的 name——后者会被那台机器下一次
// claim 覆盖回去。
func TestRename_WritesTheNormalizedDisplayName(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	svc.now = func() int64 { return 5000 }

	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Name: "wangyizhideMacBook-Pro.local", Status: consts.ACTIVE}, nil)
	// 首尾空白在落库之前就被去掉：存进去的空格此后每一处显示都带着。
	mD.EXPECT().UpdateDisplayName(gomock.Any(), int64(42), "办公室那台", int64(5000)).Return(nil)

	name, err := svc.Rename(ctx, 7, 42, "  办公室那台  ")

	assert.NoError(t, err)
	assert.Equal(t, "办公室那台", name, "交回的是这一改之后生效的显示名")
}

// 清空备注名是合法操作：写空串，生效的显示名回落到设备自报名。
func TestRename_ClearingFallsBackToTheReportedName(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	svc.now = func() int64 { return 5000 }

	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Name: "wangyizhideMacBook-Pro.local", Status: consts.ACTIVE}, nil)
	mD.EXPECT().UpdateDisplayName(gomock.Any(), int64(42), "", int64(5000)).Return(nil)

	name, err := svc.Rename(ctx, 7, 42, "   ")

	assert.NoError(t, err)
	assert.Equal(t, "wangyizhideMacBook-Pro.local", name)
}

// 别人账号下的设备改不了。没有 UpdateDisplayName 的 EXPECT —— 真写下去就会在这里红。
func TestRename_RejectsADeviceFromAnotherAccount(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)

	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 8, Name: "someone-else", Status: consts.ACTIVE}, nil)

	_, err := svc.Rename(ctx, 7, 42, "我的")

	assert.Error(t, err)
	assert.Equal(t, code.DeviceNotFound, bizCode(t, err),
		"查不到 / 不归他 / 已撤销一律同一个出口：区分它们等于告诉调用方这台设备存在")
}

// 已撤销的设备同样改不了（与撤销、升级同一条归属判定 OwnedDevice）。
func TestRename_RejectsARevokedDevice(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)

	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Status: consts.DELETE}, nil)

	_, err := svc.Rename(ctx, 7, 42, "我的")

	assert.Error(t, err)
	assert.Equal(t, code.DeviceNotFound, bizCode(t, err))
}

// 超长的名字在写库之前就被挡下，且判的是**修剪之后**的长度。
func TestRename_RejectsAnOverlongName(t *testing.T) {
	ctx, _, _, _, svc, _ := setupDeviceTest(t)

	_, err := svc.Rename(ctx, 7, 42, strings.Repeat("名", device_entity.MaxDisplayNameRunes+1))

	assert.Error(t, err)
	assert.Equal(t, code.InvalidParameter, bizCode(t, err))
	// 连归属都不必查：这条请求本身就不成立。没有 Find 的 EXPECT，查了就红。
}

// 恰好到上限、且首尾带空白的名字要收下：修剪掉的空格不占额度。
func TestRename_AcceptsALimitLengthNameWithSurroundingSpace(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	svc.now = func() int64 { return 5000 }
	name := strings.Repeat("名", device_entity.MaxDisplayNameRunes)

	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Status: consts.ACTIVE}, nil)
	mD.EXPECT().UpdateDisplayName(gomock.Any(), int64(42), name, int64(5000)).Return(nil)

	got, err := svc.Rename(ctx, 7, 42, " "+name+" ")

	assert.NoError(t, err)
	assert.Equal(t, name, got)
}

// 设备列表要把账号级备注名带出去，控制台与桌面端才都看得见（这就是「账号级」的全部
// 意思）。原始的自报名同时保留：改名对话框要拿它当占位符，清空之后也要回落到它。
func TestListUserDevices_CarriesTheAccountLevelDisplayName(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	relay_svc.SetDefault(nil)
	t.Cleanup(func() { relay_svc.SetDefault(nil) })

	mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
		{ID: 42, UserID: 7, Name: "wangyizhideMacBook-Pro.local", DisplayName: "办公室那台", Fingerprint: "fp-a", Status: 1},
		{ID: 43, UserID: 7, Name: "wangyizhideMacBook-Pro.local", Fingerprint: "fp-b", Status: 1},
	}, nil)

	items, err := svc.ListUserDevices(ctx, 7, 0)

	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "办公室那台", items[0].DisplayName)
	assert.Equal(t, "wangyizhideMacBook-Pro.local", items[0].Name, "自报名不被备注名顶掉")
	assert.Equal(t, "", items[1].DisplayName, "没设过备注名就是空串，消费端据此回落到 name")
}

// cli 设备（agrctl）不连中继，列表不给它在线态——即便 Redis 里恰有同指纹的登记也一样
// （在线是 daemon 的概念；cli 的活动信号是 last_seen_at，即最近一次令牌签发/刷新）。
func TestListUserDevices_CLIDeviceIsNeverOnlineAndKeepsLastUsed(t *testing.T) {
	convey.Convey("cli 设备 Online 恒为 false，LastSeenAt 原样给出", t, func() {
		ctx, mD, _, _, svc, _ := setupDeviceTest(t)

		mini := miniredis.RunT(t)
		redisClient := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { require.NoError(t, redisClient.Close()) })
		relay := relay_svc.New(
			relay_svc.Config{InstanceID: "server-a", OnlineTTL: time.Second},
			nil, nil, redisClient, stubForwarder{},
		)
		relay_svc.SetDefault(relay)
		t.Cleanup(func() { relay_svc.SetDefault(nil) })

		mD.EXPECT().ListByUser(gomock.Any(), int64(7)).Return([]*device_entity.Device{
			{ID: 50, UserID: 7, Name: "agrctl@laptop", Kind: device_entity.KindCLI, Fingerprint: "fp-cli", LastSeenAt: 1234, Status: 1},
			{ID: 43, UserID: 7, Name: "agentred-1", Kind: "agentred", Fingerprint: "fp-b", LastSeenAt: 999, Status: 1},
		}, nil)
		require.NoError(t, relay.RegisterDaemon(ctx, relay_svc.Route{AccountID: 7, Fingerprint: "fp-cli", InstanceID: "server-a"}))
		require.NoError(t, relay.RegisterDaemon(ctx, relay_svc.Route{AccountID: 7, Fingerprint: "fp-b", InstanceID: "server-a"}))

		items, err := svc.ListUserDevices(ctx, 7, 0)
		convey.So(err, convey.ShouldBeNil)
		convey.So(items, convey.ShouldHaveLength, 2)
		convey.So(items[0].Kind, convey.ShouldEqual, "cli")
		convey.So(items[0].Online, convey.ShouldBeFalse)
		convey.So(items[0].LastSeenAt, convey.ShouldEqual, int64(1234))
		convey.So(items[1].Online, convey.ShouldBeTrue)
	})
}

// ---- 桌面代签 cli 子设备 ----

const (
	desktopFP = "sha256:desktop-own-fingerprint"
	childFP   = "sha256:child-cli-fingerprint"
)

func activeDesktop() *device_entity.Device {
	return &device_entity.Device{
		ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: desktopFP,
		Platform: "darwin/arm64", Version: "1.0.0", Status: consts.ACTIVE,
	}
}

func TestMintCLIChild_DesktopMintsItsOwnCLIDeviceWithTokenPair(t *testing.T) {
	ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), int64(7), childFP).Return(nil, nil)
	var upserted device_entity.Device
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 55; upserted = *d; return nil },
	)
	var stored *device_token_entity.DeviceToken
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tok *device_token_entity.DeviceToken) error { stored = tok; return nil },
	)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return(nil, nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	out, err := svc.MintCLIChild(ctx, MintCLIChildInput{
		UserID: 7, CallerDeviceID: 10, Fingerprint: childFP, Name: "agrctl on mac",
	})

	require.NoError(t, err)
	assert.Equal(t, device_entity.KindCLI, upserted.Kind)
	assert.Equal(t, int64(10), upserted.ParentDeviceID)
	assert.Equal(t, childFP, upserted.Fingerprint)
	assert.Equal(t, int64(7), upserted.UserID)
	assert.Equal(t, "agrctl on mac", upserted.Name)
	assert.Equal(t, consts.ACTIVE, upserted.Status)
	assert.Equal(t, int64(55), out.DeviceID)
	assert.NotEmpty(t, out.AccessToken)
	assert.NotEmpty(t, out.RefreshToken)
	assert.Equal(t, int64(55), stored.DeviceID)
	assert.Equal(t, hashutil.SHA256Hex(out.AccessToken), stored.AccessTokenHash)
}

func TestMintCLIChild_SameFingerprintReissuesForTheSameChild(t *testing.T) {
	ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), int64(7), childFP).Return(&device_entity.Device{
		ID: 55, UserID: 7, Kind: device_entity.KindCLI, ParentDeviceID: 10, Fingerprint: childFP, Status: consts.ACTIVE,
	}, nil)
	// 旧凭据链整条作废：同一个孩子只有一条在用的链，丢了凭据重新申请不会留下两条。
	mT.EXPECT().DeleteByDevice(gomock.Any(), int64(55)).Return(nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 55; return nil },
	)
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return(nil, nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	out, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 10, Fingerprint: childFP, Name: "n"})

	require.NoError(t, err)
	assert.Equal(t, int64(55), out.DeviceID)
}

// 一台桌面只有一台在用的 cli 子设备：应答丢失或换过指纹留下的旧子设备，在签发新的时收回。
func TestMintCLIChild_RetiresTheDesktopsOtherChildren(t *testing.T) {
	ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), int64(7), childFP).Return(nil, nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 55; return nil },
	)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return([]*device_entity.Device{{ID: 51}, {ID: 55}}, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(51), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(51), gomock.Any()).Return(nil)
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	_, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 10, Fingerprint: childFP, Name: "n"})

	require.NoError(t, err)
}

func TestMintCLIChild_RejectsTheCallersOwnFingerprint(t *testing.T) {
	ctx, mD, _, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)

	out, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 10, Fingerprint: desktopFP, Name: "n"})

	assert.Nil(t, out)
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, code.InvalidParameter, he.Code)
}

func TestMintCLIChild_RejectsAFingerprintBelongingToAnotherDevice(t *testing.T) {
	for name, other := range map[string]*device_entity.Device{
		"another desktop":         {ID: 20, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: childFP, Status: consts.ACTIVE},
		"another desktop's child": {ID: 21, UserID: 7, Kind: device_entity.KindCLI, ParentDeviceID: 99, Fingerprint: childFP, Status: consts.ACTIVE},
		"a login-flow cli device": {ID: 22, UserID: 7, Kind: device_entity.KindCLI, Fingerprint: childFP, Status: consts.ACTIVE},
		"a revoked agentred":      {ID: 23, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: childFP, Status: consts.DELETE},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, mD, _, _, svc, mock := setupDeviceTest(t)
			mock.ExpectBegin()
			mock.ExpectRollback()
			mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
			mD.EXPECT().FindByFingerprint(gomock.Any(), int64(7), childFP).Return(other, nil)

			out, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 10, Fingerprint: childFP, Name: "n"})

			assert.Nil(t, out)
			var he *httputils.Error
			require.ErrorAs(t, err, &he)
			assert.Equal(t, 409, he.Status)
		})
	}
}

func TestMintCLIChild_OnlyAnActiveDesktopMayMint(t *testing.T) {
	cases := map[string]*device_entity.Device{
		"agentred":        {ID: 10, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.ACTIVE},
		"cli":             {ID: 10, UserID: 7, Kind: device_entity.KindCLI, Status: consts.ACTIVE},
		"web":             {ID: 10, UserID: 7, Kind: device_entity.KindWeb, Status: consts.ACTIVE},
		"revoked desktop": {ID: 10, UserID: 7, Kind: device_entity.KindDesktop, Status: consts.DELETE},
		"foreign desktop": {ID: 10, UserID: 8, Kind: device_entity.KindDesktop, Status: consts.ACTIVE},
	}
	for name, caller := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mD, _, _, svc, _ := setupDeviceTest(t)
			mD.EXPECT().Find(gomock.Any(), int64(10)).Return(caller, nil)

			out, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 10, Fingerprint: childFP, Name: "n"})

			assert.Nil(t, out)
			var he *httputils.Error
			require.ErrorAs(t, err, &he)
			assert.Equal(t, 403, he.Status)
		})
	}
}

func TestMintCLIChild_PersonalTokenCallerHasNoDeviceAndIsRefused(t *testing.T) {
	ctx, _, _, _, svc, _ := setupDeviceTest(t)

	out, err := svc.MintCLIChild(ctx, MintCLIChildInput{UserID: 7, CallerDeviceID: 0, Fingerprint: childFP, Name: "n"})

	assert.Nil(t, out)
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, 403, he.Status)
}

func TestRevoke_ChildListFailureSurfacesSoTheRevokeCanBeRetried(t *testing.T) {
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil).AnyTimes()
	mT.EXPECT().RevokeChain(gomock.Any(), int64(10), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(10), gomock.Any()).Return(nil)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return(nil, errors.New("db down"))

	require.Error(t, svc.Revoke(ctx, 10))
}

// 设备被移除时，经账号通道通知那台 agentred
// 立即丢弃内存里缓存的全部供应商 key（作用域 = 这台设备、全部供应商）。撤销本身已经让续租
// 失败，但已缓存的租约还要等到期——这条信号把那段窗口关掉；被移除那台的连接多半已断，其它
// 副本上还挂着的那条连接照样收得到。
func TestRevoke_GivenAnAgentred_ThenRevokesAllItsLeases(t *testing.T) {
	hubtest.Redis(t)
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	expectRevokedDeviceLookup(mD)
	signals := recordExchangeSignals(t)

	require.NoError(t, svc.Revoke(ctx, 42))

	assert.Equal(t, []heardFrame{
		{accountID: 7, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: []string{"sha256:aaaa"}}},
	}, signals.ofType(accountchan_svc.FrameTypeLeaseRevoked))
}

// 桌面端不租 key（它经账号同步拿），查不到设备行就不知道是哪台：都不发吊销——绝不发一条
// 空设备作用域的吊销，那是「账号下每一台」。
func TestRevoke_GivenANonAgentredOrAnUnresolvableDevice_ThenRevokesNoLeases(t *testing.T) {
	for name, d := range map[string]*device_entity.Device{
		"desktop":        {ID: 42, UserID: 7, Fingerprint: "sha256:aaaa", Kind: device_entity.KindDesktop},
		"unresolvable":   nil,
		"no fingerprint": {ID: 42, UserID: 7, Kind: device_entity.KindAgentred},
	} {
		t.Run(name, func(t *testing.T) {
			hubtest.Redis(t)
			ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
			mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
			mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(d, nil)
			signals := recordExchangeSignals(t)

			require.NoError(t, svc.Revoke(ctx, 42))

			// 撤销本来就会发一条 device_presence，这里只关心吊销信号一条都不该有。
			assert.Empty(t, signals.ofType(accountchan_svc.FrameTypeLeaseRevoked))
		})
	}
}

// 账号里的其它客户端（桌面、控制台、会话的设备选择）都只在这条 device_presence 上重读
// 设备清单：移除一台设备后不发这一声，开着的页面就一直挂着那台已经不在账号里的机器。
func TestRevoke_SignalsTheAccountThatTheDeviceListChanged(t *testing.T) {
	for name, d := range map[string]*device_entity.Device{
		"agentred": {ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Fingerprint: "sha256:aaaa"},
		"desktop":  {ID: 42, UserID: 7, Kind: device_entity.KindDesktop, Fingerprint: "sha256:bbbb"},
	} {
		t.Run(name, func(t *testing.T) {
			hubtest.Redis(t)
			ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
			mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
			mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
			mD.EXPECT().Find(gomock.Any(), int64(42)).Return(d, nil)
			signals := recordExchangeSignals(t)

			require.NoError(t, svc.Revoke(ctx, 42))

			assert.Equal(t, []heardFrame{
				{accountID: 7, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeDevicePresence}},
			}, signals.ofType(accountchan_svc.FrameTypeDevicePresence))
		})
	}
}

// 移除一台设备时整条刷新链与它的 cli 子设备一起收回；信号只发一次——一条信号说的就是
// 「这个账号的设备清单变了」，收件人据此重读整份列表。
func TestRevoke_GivenChildCLIDevices_ThenSignalsOnlyOnce(t *testing.T) {
	hubtest.Redis(t)
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return([]*device_entity.Device{
		{ID: 55, UserID: 7, Kind: device_entity.KindCLI, ParentDeviceID: 10},
		{ID: 56, UserID: 7, Kind: device_entity.KindCLI, ParentDeviceID: 10},
	}, nil)
	for _, id := range []int64{10, 55, 56} {
		mT.EXPECT().RevokeChain(gomock.Any(), id, gomock.Any()).Return(nil)
		mD.EXPECT().Revoke(gomock.Any(), id, gomock.Any()).Return(nil)
	}
	signals := recordExchangeSignals(t)

	require.NoError(t, svc.Revoke(ctx, 10))

	assert.Equal(t, []heardFrame{
		{accountID: 7, frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeDevicePresence}},
	}, signals.sent)
}

// 凭据那一步失败就是撤销失败：设备还在账号里，设备清单没变，一条信号也不该发。
func TestRevoke_GivenTheCredentialRevokeFails_ThenSignalsNothing(t *testing.T) {
	ctx, _, mT, _, svc, _ := setupDeviceTest(t)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(errors.New("db down"))
	signals := recordExchangeSignals(t)

	require.Error(t, svc.Revoke(ctx, 42))

	assert.Empty(t, signals.sent)
}

// 设备行读不到就不知道发给哪个账号：跳过，撤销本身已经生效。
func TestRevoke_GivenTheDeviceRowCannotBeRead_ThenSignalsNothingAndStillSucceeds(t *testing.T) {
	hubtest.Redis(t)
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(42)).Return(nil, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(nil, errors.New("db down"))
	signals := recordExchangeSignals(t)

	require.NoError(t, svc.Revoke(ctx, 42))

	assert.Empty(t, signals.sent)
}

// 通道发不出去只记日志：撤销已经生效，不能因为一条提示信号回滚。
func TestRevoke_GivenTheSignalFails_ThenTheRevokeStillSucceeds(t *testing.T) {
	hubtest.Redis(t)
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	mD.EXPECT().Find(gomock.Any(), int64(10)).Return(activeDesktop(), nil)
	mD.EXPECT().ListActiveChildren(gomock.Any(), int64(10)).Return(nil, nil)
	mT.EXPECT().RevokeChain(gomock.Any(), int64(10), gomock.Any()).Return(nil)
	mD.EXPECT().Revoke(gomock.Any(), int64(10), gomock.Any()).Return(nil)
	signals := recordExchangeSignals(t)
	signals.err = accountchan_svc.ErrChannelUnconfigured

	require.NoError(t, svc.Revoke(ctx, 10))

	assert.Len(t, signals.ofType(accountchan_svc.FrameTypeDevicePresence), 1)
}

// setDeviceAuthSettings 换一份只改凭据有效期的运行设置，用例结束后还原缺省值。
func setDeviceAuthSettings(t *testing.T, mutate func(*runtimesettings.Values)) {
	t.Helper()
	v := runtimesettings.Defaults()
	v.AccessTTL, v.RefreshTTL = time.Hour, 90*24*time.Hour
	mutate(&v)
	runtimesettings.Set(v)
	t.Cleanup(func() { runtimesettings.Set(runtimesettings.Defaults()) })
}

// 设备授权码有效期与轮询间隔取**开流程那一刻**
// 的生效值（服务是先构造好的，证明值不是在构造期定死）；已经开出去的流程按它自己那一
// 行上的 expires_at 到期，改设置不许回写。
func TestAuthorize_GivenANewCodeTTLAndPollInterval_ThenTheFlowUsesThem(t *testing.T) {
	ctx, _, _, mF, svc, _ := setupDeviceTest(t)

	var issued *device_flow_entity.DeviceFlowCode
	mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, c *device_flow_entity.DeviceFlowCode) error { issued = c; return nil })
	before := time.Now().UnixMilli()
	out, err := svc.Authorize(ctx, AuthorizeInput{DeviceKind: "agentred", Fingerprint: "fp-aaaaaaaa"})
	require.NoError(t, err)
	require.NotNil(t, issued)
	assert.Equal(t, 5, out.Interval, "缺省仍是 5 秒")
	assert.Equal(t, 600, out.ExpiresIn, "缺省仍是 10 分钟")
	assert.InDelta(t, before+(10*time.Minute).Milliseconds(), issued.ExpiresAt, 5000)

	setDeviceAuthSettings(t, func(v *runtimesettings.Values) {
		v.DeviceCodeTTL, v.PollInterval = 7*time.Minute, 3*time.Second
	})
	var again *device_flow_entity.DeviceFlowCode
	mF.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, c *device_flow_entity.DeviceFlowCode) error { again = c; return nil })
	before = time.Now().UnixMilli()
	out, err = svc.Authorize(ctx, AuthorizeInput{DeviceKind: "agentred", Fingerprint: "fp-bbbbbbbb"})
	require.NoError(t, err)
	assert.Equal(t, 3, out.Interval)
	assert.Equal(t, 420, out.ExpiresIn)
	assert.Equal(t, 3, again.IntervalSeconds)
	assert.InDelta(t, before+(7*time.Minute).Milliseconds(), again.ExpiresAt, 5000)

	// 先开出去那一条：仍然按它自己的 10 分钟算，不跟着新设置缩水。
	mF.EXPECT().FindPendingByUserCode(gomock.Any(), issued.UserCode).Return(issued, nil)
	pending, err := svc.Pending(ctx, issued.UserCode)
	require.NoError(t, err)
	assert.InDelta(t, 600, pending.ExpiresIn, 5)
}

// 签发时把两枚令牌的到期时刻按当时生效的有效期写进行；改设置只影响之后签发的行。
func TestExchangeToken_GivenANewTokenTTL_ThenTheIssuedRowUsesThem(t *testing.T) {
	ctx, mD, mT, mF, svc, mock := setupDeviceTest(t)
	setDeviceAuthSettings(t, func(v *runtimesettings.Values) {
		v.AccessTTL, v.RefreshTTL = 30*time.Minute, 7*24*time.Hour
	})
	mF.EXPECT().FindByDeviceCode(gomock.Any(), "dc-x").Return(
		&device_flow_entity.DeviceFlowCode{
			DeviceCode: "dc-x", IntervalSeconds: 5,
			ExpiresAt:        time.Now().Add(time.Hour).UnixMilli(),
			AuthorizedUserID: 7, ApprovedAt: time.Now().UnixMilli(),
			DeviceKind: device_entity.KindAgentred, ClientFingerprint: "sha256:aaaa",
		}, nil,
	)
	mF.EXPECT().UpdateLastPolledIfDue(gomock.Any(), "dc-x", gomock.Any(), gomock.Any()).Return(int64(1), nil)
	mF.EXPECT().MarkConsumed(gomock.Any(), "dc-x", gomock.Any()).Return(int64(1), nil)
	mD.EXPECT().FindByFingerprint(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil)
	mD.EXPECT().Upsert(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, d *device_entity.Device) error { d.ID = 42; return nil })
	var stored *device_token_entity.DeviceToken
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tok *device_token_entity.DeviceToken) error { stored = tok; return nil })
	mock.ExpectBegin()
	mock.ExpectCommit()

	before := time.Now().UnixMilli()
	out, err := svc.ExchangeToken(ctx, "dc-x")
	require.NoError(t, err)
	require.NotNil(t, stored)
	assert.Equal(t, 1800, out.ExpiresIn)
	assert.Equal(t, 604800, out.RefreshExpiresIn)
	assert.InDelta(t, before+(7*24*time.Hour).Milliseconds(), stored.RefreshExpiresAt, 5000)
	assert.InDelta(t, before+(30*time.Minute).Milliseconds(), stored.AccessExpiresAt, 5000)
}

// 已经签发的刷新令牌按它自己那一行上的到期时刻算：把刷新有效期改短，不会把还在有效期
// 里的旧令牌当场作废；只有轮换出来的新行按新值。轮换出的新 access token 同理。
func TestRefresh_GivenTheRefreshTTLChangedAfterIssue_ThenTheOldRowKeepsItsExpiry(t *testing.T) {
	ctx, mD, mT, _, svc, mock := setupDeviceTest(t)
	nowMs := time.Now().UnixMilli()
	old := &device_token_entity.DeviceToken{
		ID: 1, DeviceID: 42, RefreshExpiresAt: nowMs + (2 * time.Hour).Milliseconds(), Createtime: nowMs,
	}
	mT.EXPECT().FindByHash(gomock.Any(), hashutil.SHA256Hex("old")).Return(old, nil)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.ACTIVE}, nil)
	mT.EXPECT().Revoke(gomock.Any(), int64(1), gomock.Any()).Return(int64(1), nil)
	var created *device_token_entity.DeviceToken
	mT.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, tok *device_token_entity.DeviceToken) error { created = tok; return nil })
	mD.EXPECT().Touch(gomock.Any(), int64(42), gomock.Any()).Return(nil)
	mock.ExpectBegin()
	mock.ExpectCommit()

	setDeviceAuthSettings(t, func(v *runtimesettings.Values) { v.RefreshTTL = time.Hour })
	before := time.Now().UnixMilli()
	out, err := svc.Refresh(ctx, "old")
	require.NoError(t, err)
	require.NotNil(t, created)
	assert.Equal(t, 3600, out.RefreshExpiresIn)
	assert.InDelta(t, before+time.Hour.Milliseconds(), created.RefreshExpiresAt, 5000)
	assert.InDelta(t, before+time.Hour.Milliseconds(), created.AccessExpiresAt, 5000, "新 access token 的到期时刻取刷新那一刻的 AccessTTL")
	assert.Equal(t, nowMs+(2*time.Hour).Milliseconds(), old.RefreshExpiresAt, "旧行上的到期时刻不动")
}

// 有效期类改动只影响之后新签发的凭据。access token 的到期时刻
// 落在这枚令牌自己那一行上（签发时生效的 AccessTTL），之后改设置既不续命也不提前作废。
func TestResolveBearer_GivenTheAccessTTLChangedAfterIssue_ThenTheTokenKeepsItsIssuedExpiry(t *testing.T) {
	const frozen int64 = 1_700_000_000_000
	ctx, mD, mT, _, svc, _ := setupDeviceTest(t)
	svc.now = func() int64 { return frozen }

	// 签发时 AccessTTL 是 2 小时：行上记下的就是那一刻定下的到期时刻。
	issuedAt := frozen - (10 * time.Minute).Milliseconds()
	live := func() *device_token_entity.DeviceToken {
		return &device_token_entity.DeviceToken{
			ID: 11, DeviceID: 42, Createtime: issuedAt,
			AccessExpiresAt: issuedAt + (2 * time.Hour).Milliseconds(),
		}
	}
	expiredAt := frozen - (3 * time.Hour).Milliseconds()
	expired := &device_token_entity.DeviceToken{
		ID: 12, DeviceID: 42, Createtime: expiredAt,
		AccessExpiresAt: expiredAt + (2 * time.Hour).Milliseconds(),
	}
	liveDigest, expiredDigest := hashutil.SHA256Hex("live"), hashutil.SHA256Hex("expired")
	mT.EXPECT().FindByAccessHash(gomock.Any(), liveDigest).Return(live(), nil).Times(2)
	mT.EXPECT().FindByAccessHash(gomock.Any(), expiredDigest).Return(expired, nil)
	mD.EXPECT().Find(gomock.Any(), int64(42)).Return(
		&device_entity.Device{ID: 42, UserID: 7, Kind: device_entity.KindAgentred, Status: consts.ACTIVE}, nil).Times(2)

	// 改大到 24 小时：有效令牌照常有效，过期时刻仍是签发时定下的那一个。
	setDeviceAuthSettings(t, func(v *runtimesettings.Values) { v.AccessTTL = 24 * time.Hour })
	got, err := svc.ResolveBearer(ctx, "live")
	require.NoError(t, err)
	assert.Equal(t, issuedAt+(2*time.Hour).Milliseconds(), got.ExpiresAt, "过期时刻取行上记下的值")

	// 改小到 5 分钟：签发时给的 2 小时还没到，令牌不跟着缩水。
	setDeviceAuthSettings(t, func(v *runtimesettings.Values) { v.AccessTTL = 5 * time.Minute })
	_, err = svc.ResolveBearer(ctx, "live")
	require.NoError(t, err, "签发时的 2 小时还没到")

	// 反过来：改大到 24 小时也不能给已经过了签发时那 2 小时的令牌续命。
	setDeviceAuthSettings(t, func(v *runtimesettings.Values) { v.AccessTTL = 24 * time.Hour })
	_, err = svc.ResolveBearer(ctx, "expired")
	assert.ErrorIs(t, err, ErrBearerInvalid)
}
