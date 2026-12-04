package auth_ctr_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/testutils"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/credstore"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo/mock_user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/oauth_svc"
)

const testCookieName = "server_session"

func newAuthTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
		Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}

// newAuthTestServerSecure 是 newAuthTestServer 的「部署在 https 之后」版本：
// auth_svc 的 CookieName() 换成 session.HostCookieName（bootstrap.RegisterDefaults
// 按 !cfg.InsecureCookies 调 SetSecureCookies 的同一条线，这里手动接上）。
func newAuthTestServerSecure(t *testing.T) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	auth := auth_svc.New(redis.Default(), session.New(redis.Default()))
	auth.SetSecureCookies(true)
	auth_svc.SetDefault(auth)

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
		Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)
	return server
}

// startSession 模拟一次浏览器登录，返回该 session 的 cookie 与配套 CSRF token。
func startSession(t *testing.T, userID int64) (string, string) {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), userID)
	require.NoError(t, err)
	return sid, sess.CSRFToken
}

func postJSON(t *testing.T, url, sid, csrf string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(`{}`))
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	req.Header.Set("X-CSRF-Token", csrf)
	// 这些用例在模拟控制台自己发的请求：真实浏览器给同源请求带这个头，加固层
	// （middleware.originOK）据此放行。专门测跨站拒绝的用例自己覆盖这个头。
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func issueRelayTicket(t *testing.T, server *httptest.Server, sid, csrf string) string {
	t.Helper()
	resp := postJSON(t, server.URL+"/v1/relay/ticket", sid, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data struct {
			AccessToken string `json:"access_token"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	require.NotEmpty(t, envelope.Data.AccessToken)
	return envelope.Data.AccessToken
}

// relayGuardStatus 把票据喂给真正守着 /v1/relay/client 的中间件，返回它的裁决。
// 这是「这张票还能不能读写全部 agentred 会话」的唯一判据。
func relayGuardStatus(t *testing.T, token string) int {
	t.Helper()
	router := gin.New()
	router.GET("/relay", middleware.RelayClientJWT(auth_svc.NewCredentialResolver(nil, auth_svc.Default()), credstore.New(redis.Default())), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/relay", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w.Code
}

// 登出必须立刻掐死这次会话签发过的 relay ticket：票本身还有最长 2 分钟寿命，
// 期间它能连 /v1/relay/client 读写该账号下全部 agentred 的会话。
//
// 登出后出示的是一张**从没用过**的票：用过的票本来就连不了第二次，拿它断言
// 测不出登出有没有生效。
func TestLogoutRevokesRelayTicketsIssuedByThatSession(t *testing.T) {
	server := newAuthTestServer(t)
	sid, csrf := startSession(t, 7)
	used := issueRelayTicket(t, server, sid, csrf)
	unused := issueRelayTicket(t, server, sid, csrf)
	require.Equal(t, http.StatusOK, relayGuardStatus(t, used), "登出前这次会话的票本来就该可用")

	resp := postJSON(t, server.URL+"/v1/auth/logout", sid, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Equal(t, http.StatusUnauthorized, relayGuardStatus(t, unused),
		"登出后仍在有效期内的 relay ticket 必须立即失效")
}

// 登出只作废这一次会话签发的票：同账号的另一个浏览器不受影响。
func TestLogoutKeepsRelayTicketsOfOtherSessions(t *testing.T) {
	server := newAuthTestServer(t)
	sidA, csrfA := startSession(t, 7)
	sidB, csrfB := startSession(t, 7)
	ticketA := issueRelayTicket(t, server, sidA, csrfA)
	ticketB := issueRelayTicket(t, server, sidB, csrfB)

	resp := postJSON(t, server.URL+"/v1/auth/logout", sidA, csrfA)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Equal(t, http.StatusUnauthorized, relayGuardStatus(t, ticketA))
	require.Equal(t, http.StatusOK, relayGuardStatus(t, ticketB),
		"另一个浏览器的会话没有登出，它的票不该被牵连")
}

// startSessionWithClient 模拟一次带 UA / IP 的浏览器登录（真实登录经由
// GithubCallback 从请求头取这两样）。
func startSessionWithClient(t *testing.T, userID int64, client session.Client) (string, string) {
	t.Helper()
	sid, sess, err := auth_svc.Default().StartSession(context.Background(), userID, client)
	require.NoError(t, err)
	return sid, sess.CSRFToken
}

type sessionItem struct {
	UserAgent    string `json:"user_agent"`
	IP           string `json:"ip"`
	CreatedAt    int64  `json:"created_at"`
	LastActiveAt int64  `json:"last_active_at"`
	Current      bool   `json:"current"`
}

func listSessions(t *testing.T, server *httptest.Server, sid string) (*http.Response, []sessionItem, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/sessions", nil)
	require.NoError(t, err)
	if sid != "" {
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var envelope struct {
		Data struct {
			Sessions []sessionItem `json:"sessions"`
		} `json:"data"`
	}
	if resp.StatusCode == http.StatusOK {
		require.NoError(t, json.Unmarshal(body, &envelope), string(body))
	}
	return resp, envelope.Data.Sessions, string(body)
}

// 清单要把这个账号的每一次登录都列出来，并明确标出「你现在用的是哪一条」——
// 没有这个标记，用户没法安全地决定撤销谁。
func TestListSessions_ListsEveryLoginAndMarksTheCurrentOne(t *testing.T) {
	server := newAuthTestServer(t)
	// 本包共用一个 miniredis，别的用例也在给 7 号建会话：各用例用自己的账号，
	// 免得清单里混进别人的登录。
	const uid = 7101
	const ua = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/140.0.0.0"
	sid, _ := startSessionWithClient(t, uid, session.Client{UserAgent: ua, IP: "203.0.113.9"})
	other, _ := startSessionWithClient(t, uid, session.Client{UserAgent: "curl/8.4.0", IP: "198.51.100.7"})

	resp, items, body := listSessions(t, server, sid)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	require.Len(t, items, 2)

	byUA := map[string]sessionItem{}
	for _, item := range items {
		byUA[item.UserAgent] = item
	}
	require.Contains(t, byUA, ua)
	require.Contains(t, byUA, "curl/8.4.0")
	assert.True(t, byUA[ua].Current, "带着这条 cookie 发的请求，它就是当前会话")
	assert.False(t, byUA["curl/8.4.0"].Current)
	assert.Equal(t, "203.0.113.9", byUA[ua].IP)
	assert.Positive(t, byUA[ua].CreatedAt)
	assert.Positive(t, byUA[ua].LastActiveAt)

	// sid 就是 cookie 里那枚凭据，清单不能把它交出去：一条 XSS 就能读走全部会话。
	assert.NotContains(t, body, sid)
	assert.NotContains(t, body, other)
}

func TestListSessions_RequiresALogin(t *testing.T) {
	server := newAuthTestServer(t)
	resp, _, _ := listSessions(t, server, "")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// 「登出其它全部」结束其余会话、留下当前这一条，并如实报告撤销了几条。
func TestRevokeOtherSessions_EndsTheOthersAndKeepsTheCurrentOne(t *testing.T) {
	server := newAuthTestServer(t)
	const uid = 7102 // 同上：本用例独占一个账号
	sid, csrf := startSessionWithClient(t, uid, session.Client{UserAgent: "chrome", IP: "203.0.113.9"})
	other, _ := startSessionWithClient(t, uid, session.Client{UserAgent: "curl/8.4.0", IP: "198.51.100.7"})

	// 写操作，没有 CSRF token 就该被挡在门外。
	noCSRF := postJSON(t, server.URL+"/v1/auth/sessions/revoke-others", sid, "")
	require.Equal(t, http.StatusForbidden, noCSRF.StatusCode)

	resp := postJSON(t, server.URL+"/v1/auth/sessions/revoke-others", sid, csrf)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data struct {
			Revoked int `json:"revoked"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, 1, envelope.Data.Revoked)

	after, items, body := listSessions(t, server, sid)
	require.Equal(t, http.StatusOK, after.StatusCode, body)
	require.Len(t, items, 1, "只该剩下当前这一条")
	assert.True(t, items[0].Current)

	dead, _, _ := listSessions(t, server, other)
	assert.Equal(t, http.StatusUnauthorized, dead.StatusCode, "被登出的浏览器不该再认得出身份")
}

// 加固：即便出示了合法的 CSRF token，跨站发起的写请求也要被拦下——Sec-Fetch-Site
// 是与 CSRF token 分开的第二道判据，两个都要满足（router.go 的
// SessionAuth()+CSRF() 组）。
func TestRevokeOtherSessions_RejectsCrossSiteOrigin(t *testing.T) {
	server := newAuthTestServer(t)
	const uid = 7106
	sid, csrf := startSessionWithClient(t, uid, session.Client{UserAgent: "chrome", IP: "203.0.113.9"})

	req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/auth/sessions/revoke-others", strings.NewReader("{}"))
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// 向 Me 返回的数据里编入 github_login：从 user_identities.provider_login 读出来。
func TestMe_FillsGithubLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	// 模拟 user_repo 与 user_identity_repo：Me 会分别查用户行与账号关联的 GitHub 身份。
	userMock := mock_user_repo.NewMockUserRepo(ctrl)
	identityMock := mock_user_identity_repo.NewMockUserIdentityRepo(ctrl)
	adminMock := mock_user_repo.NewMockAdminRepo(ctrl)

	uid := int64(7103)
	const githubLogin = "testuser"

	userMock.EXPECT().
		Find(gomock.Any(), uid).
		Return(&user_entity.User{
			ID:          uid,
			Email:       "test@example.com",
			DisplayName: "Test User",
			AvatarURL:   "https://example.com/avatar.jpg",
			Status:      1,
		}, nil)

	// 预期 Me 会按 user_id + provider 查询 user_identity，得到 provider_login。
	identityMock.EXPECT().
		FindByUserAndProvider(gomock.Any(), uid, user_identity_entity.ProviderGithub).
		Return(&user_identity_entity.UserIdentity{
			UserID:        uid,
			Provider:      user_identity_entity.ProviderGithub,
			ProviderLogin: githubLogin,
		}, nil)

	adminMock.EXPECT().IsAdmin(gomock.Any(), uid).Return(true, nil)

	// 注册 mock 到 svc；用完摘掉——单例是包级的，留着会跨用例活下去，后面任何一个
	// 用例碰到这两个 repo 都会撞上一个已经 Finish 掉的 ctrl。
	user_repo.RegisterUser(userMock)
	user_identity_repo.RegisterUserIdentity(identityMock)
	user_repo.RegisterAdmin(adminMock)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_identity_repo.RegisterUserIdentity(nil)
		user_repo.RegisterAdmin(nil)
	})

	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
		Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	// 建立会话。
	sid, _ := startSession(t, uid)

	// 调用 /v1/auth/me。
	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/me", nil)
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data struct {
			UserID      int64  `json:"user_id"`
			Email       string `json:"email"`
			DisplayName string `json:"display_name"`
			AvatarURL   string `json:"avatar_url"`
			GithubLogin string `json:"github_login"`
			IsAdmin     bool   `json:"is_admin"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, uid, envelope.Data.UserID)
	// 这是 RED 测试：github_login 应该填充，但当前它是空的。
	assert.Equal(t, githubLogin, envelope.Data.GithubLogin, "github_login 应该从 user_identities.provider_login 读出来")
	assert.True(t, envelope.Data.IsAdmin, "/me 的管理员身份应该来自 user_admins")
}

// 没有 GitHub 身份关联时，github_login 返回空字符串。
func TestMe_ReturnsEmptyGithubLoginWithoutGithubIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	userMock := mock_user_repo.NewMockUserRepo(ctrl)
	identityMock := mock_user_identity_repo.NewMockUserIdentityRepo(ctrl)
	adminMock := mock_user_repo.NewMockAdminRepo(ctrl)

	uid := int64(7104)

	userMock.EXPECT().
		Find(gomock.Any(), uid).
		Return(&user_entity.User{
			ID:          uid,
			Email:       "test@example.com",
			DisplayName: "Test User",
			Status:      1,
		}, nil)

	// 没有 GitHub 身份。
	identityMock.EXPECT().
		FindByUserAndProvider(gomock.Any(), uid, user_identity_entity.ProviderGithub).
		Return(nil, nil)

	adminMock.EXPECT().IsAdmin(gomock.Any(), uid).Return(false, nil)

	user_repo.RegisterUser(userMock)
	user_identity_repo.RegisterUserIdentity(identityMock)
	user_repo.RegisterAdmin(adminMock)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_identity_repo.RegisterUserIdentity(nil)
		user_repo.RegisterAdmin(nil)
	})

	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
		Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	sid, _ := startSession(t, uid)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/me", nil)
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	require.Equal(t, http.StatusOK, resp.StatusCode)
	var envelope struct {
		Data struct {
			GithubLogin string `json:"github_login"`
			IsAdmin     bool   `json:"is_admin"`
		} `json:"data"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	assert.Equal(t, "", envelope.Data.GithubLogin)
	assert.False(t, envelope.Data.IsAdmin)
}

// 查管理员身份失败时 /me 必须报错，不能悄悄当成非管理员：否则后台入口会在一次
// 数据库抖动后对一个真管理员消失。
func TestMe_IsAdminLookupErrorFails(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	userMock := mock_user_repo.NewMockUserRepo(ctrl)
	identityMock := mock_user_identity_repo.NewMockUserIdentityRepo(ctrl)
	adminMock := mock_user_repo.NewMockAdminRepo(ctrl)

	uid := int64(7105)
	userMock.EXPECT().Find(gomock.Any(), uid).
		Return(&user_entity.User{ID: uid, Email: "test@example.com", Status: 1}, nil)
	identityMock.EXPECT().
		FindByUserAndProvider(gomock.Any(), uid, user_identity_entity.ProviderGithub).
		Return(nil, nil)
	boom := errors.New("connection refused")
	adminMock.EXPECT().IsAdmin(gomock.Any(), uid).Return(false, boom)

	user_repo.RegisterUser(userMock)
	user_identity_repo.RegisterUserIdentity(identityMock)
	user_repo.RegisterAdmin(adminMock)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_identity_repo.RegisterUserIdentity(nil)
		user_repo.RegisterAdmin(nil)
	})

	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
		Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	sid, _ := startSession(t, uid)

	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/me", nil)
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
}

// setRateLimits 把限流配额装进运行设置（路由每请求从这里读，规格 2026-12-03
// 决策 9），并把原值装回去——用例之间不互相污染。
func setRateLimits(t *testing.T, edit func(*runtimesettings.RateLimit)) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := runtimesettings.Defaults()
	edit(&v.RateLimit)
	runtimesettings.Set(v)
}

// GithubAuthorize 端点按 IP 限流，超限返回 429 并带 Retry-After。
func TestGithubAuthorize_RateLimitByIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	testMux := muxtest.NewTestMux()
	const limit = 1 // 只允许 1 次，这样第二次直接超限
	setRateLimits(t, func(rl *runtimesettings.RateLimit) { rl.GithubAuthorizePerIP = limit })
	require.NoError(t, (&api.RouterDeps{
		Cfg: &bootstrap.ServerConfig{},
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	const clientIP = "192.0.2.1"

	// 第一次请求通过（允许）。
	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/oauth/github/authorize", nil)
	require.NoError(t, err)
	req.Header.Set("X-Forwarded-For", clientIP)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.NotEqual(t, http.StatusTooManyRequests, resp.StatusCode)

	// 第二次请求超过限额，返回 429。
	req, err = http.NewRequest(http.MethodGet, server.URL+"/v1/auth/oauth/github/authorize", nil)
	require.NoError(t, err)
	req.Header.Set("X-Forwarded-For", clientIP)
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Retry-After"), "应该带 Retry-After 头")
}

// GithubCallback 端点按 IP 限流，超限返回 429 并带 Retry-After。
func TestGithubCallback_RateLimitByIP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	testMux := muxtest.NewTestMux()
	const limit = 1 // 只允许 1 次，这样第二次直接超限
	setRateLimits(t, func(rl *runtimesettings.RateLimit) { rl.GithubCallbackPerIP = limit })
	require.NoError(t, (&api.RouterDeps{
		Cfg: &bootstrap.ServerConfig{},
	}).Router(context.Background(), testMux.Router))
	server := httptest.NewServer(testMux.IRouter.(*gin.Engine))
	t.Cleanup(server.Close)

	const clientIP = "192.0.2.2"

	// 第一次请求通过（允许）。
	req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/oauth/github/callback?code=test&state=test", nil)
	require.NoError(t, err)
	req.Header.Set("X-Forwarded-For", clientIP)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.NotEqual(t, http.StatusTooManyRequests, resp.StatusCode)

	// 第二次请求超过限额，返回 429。
	req, err = http.NewRequest(http.MethodGet, server.URL+"/v1/auth/oauth/github/callback?code=test&state=test", nil)
	require.NoError(t, err)
	req.Header.Set("X-Forwarded-For", clientIP)
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
	assert.NotEmpty(t, resp.Header.Get("Retry-After"), "应该带 Retry-After 头")
}

// https 部署下旧名字（session.CookieName，即 "server_session"）的 cookie 不再被
// 读取——上线后已有的登录会被登出一次，这是已知代价；session.HostCookieName
// （__Host-server_session）才认得出。
func TestUnderHTTPS_SessionCookie_OldNameNotReadNewNameWorks(t *testing.T) {
	server := newAuthTestServerSecure(t)
	sid, _ := startSession(t, 8101)

	oldNameReq, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/sessions", nil)
	require.NoError(t, err)
	oldNameReq.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
	oldNameResp, err := http.DefaultClient.Do(oldNameReq)
	require.NoError(t, err)
	t.Cleanup(func() { _ = oldNameResp.Body.Close() })
	assert.Equal(t, http.StatusUnauthorized, oldNameResp.StatusCode,
		"https 下旧名字的 cookie 不该再被认出")

	newNameReq, err := http.NewRequest(http.MethodGet, server.URL+"/v1/auth/sessions", nil)
	require.NoError(t, err)
	newNameReq.AddCookie(&http.Cookie{Name: session.HostCookieName, Value: sid})
	newNameResp, err := http.DefaultClient.Do(newNameReq)
	require.NoError(t, err)
	t.Cleanup(func() { _ = newNameResp.Body.Close() })
	assert.Equal(t, http.StatusOK, newNameResp.StatusCode, "新名字应该认得出同一次登录")
}

// 登出必须真的清掉 __Host- 前缀的 cookie：浏览器只认带 Secure 的 Set-Cookie
// 删除指令，session.ClearCookie 按名字反推 Secure（pkg/session/cookie.go）。
func TestUnderHTTPS_Logout_ClearsHostPrefixedCookieWithSecure(t *testing.T) {
	server := newAuthTestServerSecure(t)
	sid, csrf := startSession(t, 8102)

	req, err := http.NewRequest(http.MethodPost, server.URL+"/v1/auth/logout", strings.NewReader("{}"))
	require.NoError(t, err)
	req.AddCookie(&http.Cookie{Name: session.HostCookieName, Value: sid})
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)

	setCookie := resp.Header.Get("Set-Cookie")
	assert.Contains(t, setCookie, session.HostCookieName+"=")
	assert.Contains(t, setCookie, "Secure")
}

// setRegistrationRules 把注册规则装进运行设置，用例结束装回原值。
func setRegistrationRules(t *testing.T, open bool, domains ...string) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := runtimesettings.Defaults()
	v.RegistrationOpen = open
	v.AllowedEmailDomains = domains
	runtimesettings.Set(v)
}

// registerBrandNewAccountMocks 让 user_svc 走到「全新账号」那一步：identity 与邮箱都
// 查不到。注册规则要在开事务之前挡住它，所以这里不给 Create 任何期望——真去建号
// 就是 gomock 的意外调用。
func registerBrandNewAccountMocks(t *testing.T, email string) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	userMock := mock_user_repo.NewMockUserRepo(ctrl)
	identityMock := mock_user_identity_repo.NewMockUserIdentityRepo(ctrl)
	identityMock.EXPECT().
		FindByProviderUID(gomock.Any(), user_identity_entity.ProviderGithub, gomock.Any()).
		Return(nil, nil)
	userMock.EXPECT().FindByEmail(gomock.Any(), email).Return(nil, nil)
	user_repo.RegisterUser(userMock)
	user_identity_repo.RegisterUserIdentity(identityMock)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_identity_repo.RegisterUserIdentity(nil)
	})
}

// fakeGithub 是 oauth_svc.GithubClient 的替身：回调这条路要走到「按资料建号」那一步，
// 不替身就得真的连 GitHub。
type fakeGithub struct{ profile oauth_svc.Profile }

func (f fakeGithub) BuildAuthorizeURL(state string) string { return "/fake?state=" + state }
func (f fakeGithub) ExchangeCode(context.Context, string) (string, error) {
	return "access-token", nil
}

func (f fakeGithub) FetchProfile(context.Context, string) (*oauth_svc.Profile, error) {
	p := f.profile
	return &p, nil
}

// githubCallbackOnce 走一次完整的 GitHub 回调，返回不跟随重定向的响应。
func githubCallbackOnce(t *testing.T, server *httptest.Server, profile oauth_svc.Profile) *http.Response {
	t.Helper()
	prev := oauth_svc.DefaultGithub()
	oauth_svc.SetDefaultGithub(fakeGithub{profile: profile})
	t.Cleanup(func() { oauth_svc.SetDefaultGithub(prev) })

	state, err := auth_svc.Default().CreateOAuthState(context.Background(),
		auth_svc.OAuthStatePayload{Next: "/"})
	require.NoError(t, err)

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodGet,
		server.URL+"/v1/auth/oauth/github/callback?code=c&state="+url.QueryEscape(state), nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// 规格「设置」：注册关掉时，本来要新建账号的 GitHub 登录被拒，登录页显示
// 「这个服务器暂不开放注册」。
func TestGithubCallback_RegistrationClosed_RedirectsToLoginError(t *testing.T) {
	server := newAuthTestServer(t)
	setRegistrationRules(t, false)
	registerBrandNewAccountMocks(t, "new@example.com")

	resp := githubCallbackOnce(t, server, oauth_svc.Profile{
		ID: 1, Login: "alice", Email: "new@example.com",
	})

	require.Equal(t, http.StatusFound, resp.StatusCode)
	assert.Equal(t, "/login?err=registration_closed", resp.Header.Get("Location"))
}

// 规格「设置」：设了域名名单时，邮箱域名不在名单里的新账号被拒，登录页显示
// 「这个邮箱不能在这个服务器注册」。
func TestGithubCallback_EmailDomainNotAllowed_RedirectsToLoginError(t *testing.T) {
	server := newAuthTestServer(t)
	setRegistrationRules(t, true, "example.com")
	registerBrandNewAccountMocks(t, "someone@other.test")

	resp := githubCallbackOnce(t, server, oauth_svc.Profile{
		ID: 2, Login: "bob", Email: "someone@other.test",
	})

	require.Equal(t, http.StatusFound, resp.StatusCode)
	assert.Equal(t, "/login?err=email_domain_not_allowed", resp.Header.Get("Location"))
}
