package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// installAccountGate 装上真闸门（miniredis + repo mock），让这些用例走的是生产那条
// 判定链路：改库封禁 → 取账号行不过滤状态 → user_entity.Check → 401。
func installAccountGate(t *testing.T, status int) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mock_user_repo.NewMockUserRepo(ctrl)
	// MinTimes(1) 而不是 AnyTimes()：AnyTimes 允许**零次**，于是「放行」那几条用例
	// （只断言 200）在闸门根本没被接进这条鉴权路径时照样是绿的——而「闸门装上了」
	// 正是它们要证明的事。封禁那几条用例不受影响，它们本来就必然要查这一次。
	repo.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, Status: status}, nil).MinTimes(1)
	user_repo.RegisterUser(repo)
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	user_svc.SetGate(user_svc.NewGate(client, time.Minute))
	t.Cleanup(func() {
		user_svc.SetGate(nil)
		user_repo.RegisterUser(nil)
		_ = client.Close()
	})
}

// installSwitchableGate 装一台能改判定的闸门：先用可用账号把「可用」缓存下来，再翻转
// 账号状态并主动清缓存。封禁必须走这条路径——缓存不丢的话，TTL 内它还是放行的。
func installSwitchableGate(t *testing.T, banned *bool) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mock_user_repo.NewMockUserRepo(ctrl)
	repo.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).DoAndReturn(
		func(context.Context, int64) (*user_entity.User, error) {
			status := consts.ACTIVE
			if *banned {
				status = consts.BAN
			}
			return &user_entity.User{ID: 7, Status: status}, nil
		}).AnyTimes()
	user_repo.RegisterUser(repo)
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	user_svc.SetGate(user_svc.NewGate(client, time.Minute))
	t.Cleanup(func() {
		user_svc.SetGate(nil)
		user_repo.RegisterUser(nil)
		_ = client.Close()
	})
}

// 封禁立即生效：清掉缓存之后，同一个会话与同一枚设备令牌的下一次请求就必须被拒，
// 不能等满一个缓存 TTL。
func TestAccountGate_Invalidate_RejectsSessionAndBearerImmediately(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, branch := range []struct {
		name   string
		route  func() *gin.Engine
		attach func(*http.Request)
	}{
		{"网页会话", func() *gin.Engine { return gatedRoute(middleware.SessionAuth()) },
			func(req *http.Request) { req.AddCookie(sessionCookieFor(t, 7)) }},
		{"设备令牌", func() *gin.Engine { return gatedRoute(middleware.DeviceJWT(bearertest.Resolver{})) },
			func(req *http.Request) {
				req.Header.Set("Authorization", "Bearer "+bearertest.Issue(device_svc.Principal{
					AccountID: 7, DeviceID: 42, Kind: "desktop",
				}))
			}},
	} {
		branch := branch
		t.Run(branch.name, func(t *testing.T) {
			testutils.Redis(t)
			banned := false
			installSwitchableGate(t, &banned)
			engine := branch.route()
			attach := branch.attach
			if branch.name == "网页会话" {
				cookie := sessionCookieFor(t, 7)
				attach = func(req *http.Request) { req.AddCookie(cookie) }
			}

			first := httptest.NewRequest(http.MethodGet, "/me", nil)
			attach(first)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, first)
			require.Equal(t, http.StatusOK, w.Code, "封禁前必须放行，并把这个结论缓存下来")

			banned = true
			require.NoError(t, user_svc.InvalidateGate(context.Background(), 7))

			second := httptest.NewRequest(http.MethodGet, "/me", nil)
			attach(second)
			w = httptest.NewRecorder()
			engine.ServeHTTP(w, second)
			assert.Equal(t, http.StatusUnauthorized, w.Code)
			assert.Contains(t, w.Body.String(), bannedCode())
		})
	}
}

func gatedRoute(handler gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.GET("/me", handler, func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"ok": true}) })
	return r
}

// sessionCookieFor 起一次真实的登录会话，返回可直接挂到请求上的 cookie。
func sessionCookieFor(t *testing.T, userID int64) *http.Cookie {
	t.Helper()
	testutils.Redis(t)
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	sid, _, err := auth_svc.Default().StartSession(context.Background(), userID)
	require.NoError(t, err)
	return &http.Cookie{Name: "server_session", Value: sid}
}

func bannedCode() string { return `"code":` + strconv.Itoa(code.UserBanned) }

// 会话有效但账号已被封禁：凭据这一关过了，账号这一关没过，必须 401 + UserBanned。
func TestSessionAuth_BannedAccountRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cookie := sessionCookieFor(t, 7)
	installAccountGate(t, consts.BAN)

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	gatedRoute(middleware.SessionAuth()).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}

func TestSessionAuth_ActiveAccountStillPasses(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cookie := sessionCookieFor(t, 7)
	installAccountGate(t, consts.ACTIVE)

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	gatedRoute(middleware.SessionAuth()).ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestSessionOrDeviceAuth_BannedAccountRejectedOnSessionBranch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cookie := sessionCookieFor(t, 7)
	installAccountGate(t, consts.BAN)

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.AddCookie(cookie)
	w := httptest.NewRecorder()
	gatedRoute(middleware.SessionOrDeviceAuth(bearertest.Resolver{}, nil)).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}

func TestSessionOrDeviceAuth_BannedAccountRejectedOnBearerBranch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	installAccountGate(t, consts.BAN)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 42, Kind: "desktop"})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	gatedRoute(middleware.SessionOrDeviceAuth(bearertest.Resolver{}, nil)).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}

func TestDeviceJWT_BannedAccountRejected(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	installAccountGate(t, consts.BAN)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 42, Kind: "desktop"})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	gatedRoute(middleware.DeviceJWT(bearertest.Resolver{})).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}

// relay ticket 走的是另一个中间件（DeviceJWT 刻意拒绝它），闸门必须一样挡得住。
func TestRelayClientJWT_BannedAccountRejected(t *testing.T) {
	auth := shortLivedCredentials(t)
	installAccountGate(t, consts.BAN)
	token, _ := issueTicket(t, auth, 7)

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	gatedRoute(relayClientGuard(auth)).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}

// 原生端的设备 access token 走同一个中继入口，闸门同样挡得住。
func TestRelayClientJWT_BannedAccountRejectedOnDeviceToken(t *testing.T) {
	auth := shortLivedCredentials(t)
	installAccountGate(t, consts.BAN)
	token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 42, Kind: "desktop"})

	req := httptest.NewRequest(http.MethodGet, "/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	gatedRoute(relayClientGuard(auth)).ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), bannedCode())
}
