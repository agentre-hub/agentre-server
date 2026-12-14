package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type routerGitStub struct {
	git_repo_svc.GitRepoSvc
	issueCalled int
}

func (s *routerGitStub) IssueCredential(_ context.Context, _, _ int64, _ string) (*git_repo_svc.Credential, error) {
	s.issueCalled++
	return &git_repo_svc.Credential{Username: "x", Password: "p", ExpiresAt: 1}, nil
}

func (s *routerGitStub) AuthenticateGit(_ context.Context, _ string, _ bool) (*git_repo_svc.GitAuth, error) {
	return nil, git_repo_svc.ErrGitUnauthorized
}

func TestRouter_GitPathsNeverHitSPAOrSessionAndCredentialsEnforceDeviceGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	prevAuth := auth_svc.Default()
	store := session.New(redis.Default())
	auth_svc.SetDefault(auth_svc.New(redis.Default(), store))
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth) })

	sid, _, err := store.Create(context.Background(), 7, session.Client{UserAgent: "ua", IP: "127.0.0.1"})
	require.NoError(t, err)

	gitStub := &routerGitStub{}
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &scopedPATs{},
		Git:            gitStub,
	}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)

	// 模拟正式启动时 web.MountSPA 安装的兜底处理器。
	spaHits := 0
	engine.NoRoute(func(c *gin.Context) {
		spaHits++
		c.String(http.StatusOK, "<!doctype html>")
	})

	// 1. /git 裸路径是 404，绝不落进 SPA。
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/git", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Zero(t, spaHits)

	// 2. GET /git/x 无凭据必须返回 401 + WWW-Authenticate，绝不落进 SPA 或会话/CSRF 路径。
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/git/x", nil))
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
	assert.Zero(t, spaHits)

	// 3. 浏览器会话 cookie 不能打开 /git/*（也不走 CSRF/session 路径）。
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequest(method, "/git/proj-1.git/info/refs?service=git-upload-pack", nil)
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
		rec = httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		assert.Equalf(t, http.StatusUnauthorized, rec.Code, "browser cookie must not open %s /git/*", method)
		assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
		assert.Zero(t, spaHits)
	}

	// 4. 设备 Bearer token 也不能打开 /git/*。
	desktopBearer := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 10, Kind: device_entity.KindDesktop})
	req := httptest.NewRequest(http.MethodGet, "/git/proj-1.git/info/refs?service=git-upload-pack", nil)
	req.Header.Set("Authorization", "Bearer "+desktopBearer)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Basic")
	assert.Zero(t, spaHits)

	// 5. POST /v1/git/credentials 拒绝浏览器会话、cli 设备和个人令牌。
	// 5a. 浏览器会话 cookie → 401（AccountBearerAuth 不认 cookie）
	req = httptest.NewRequest(http.MethodPost, "/v1/git/credentials", nil)
	req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// 5b. cli 设备 Bearer → 403（DenyCLIAndTokens）
	cliBearer := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 11, Kind: device_entity.KindCLI})
	req = httptest.NewRequest(http.MethodPost, "/v1/git/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+cliBearer)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	// 5c. 个人令牌 Bearer → 403（DenyCLIAndTokens）
	req = httptest.NewRequest(http.MethodPost, "/v1/git/credentials", nil)
	req.Header.Set("Authorization", "Bearer agr_pat_scoped:git:read+git:write")
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)

	assert.Zero(t, gitStub.issueCalled, "被拒的调用方不应进入 IssueCredential 服务")

	// 5d. 合法 desktop 设备 Bearer 可到达 IssueCredential。
	req = httptest.NewRequest(http.MethodPost, "/v1/git/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+desktopBearer)
	rec = httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, gitStub.issueCalled)

	_ = device_svc.KindPersonalToken
}
