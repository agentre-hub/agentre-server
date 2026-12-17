package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentre-hub/agentre/pkg/gitkit"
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
	issueCalled  int
	lastEnable   git_repo_svc.EnableInput
	lastPushBase string
	mergeErr     error
}

func (s *routerGitStub) Enable(_ context.Context, _ int64, project string, in git_repo_svc.EnableInput) (*git_repo_svc.RepoView, error) {
	s.lastEnable = in
	return &git_repo_svc.RepoView{
		ProjectSyncID:    project,
		UpstreamURL:      in.UpstreamURL,
		UpstreamTokenSet: in.UpstreamToken != nil && *in.UpstreamToken != "",
		Enabled:          true,
	}, nil
}

func (s *routerGitStub) SyncUpstream(_ context.Context, _ int64, project string) (*git_repo_svc.RepoView, error) {
	return &git_repo_svc.RepoView{
		ProjectSyncID: project,
		DefaultBranch: "main",
		LastSyncOk:    true,
		Enabled:       true,
	}, nil
}

func (s *routerGitStub) Heads(_ context.Context, _ int64, _ string) (*git_repo_svc.HeadsResult, error) {
	return &git_repo_svc.HeadsResult{
		Heads:       []gitkit.Head{{Name: "main", SHA: "1111", Current: true}},
		DefaultBase: "main",
	}, nil
}

func (s *routerGitStub) Range(_ context.Context, _ int64, _, _, _ string, _ bool) (*git_repo_svc.RangeResult, error) {
	return &git_repo_svc.RangeResult{
		MergeBase: "1111",
		Head:      "2222",
		BaseSHA:   "1111",
		Files:     []gitkit.FileChange{{Path: "a.go", Status: "M", Added: 2, Deleted: 1}},
		Commits:   []gitkit.Commit{{SHA: "2222", Subject: "fix", Author: "Alice", At: 1000}},
	}, nil
}

func (s *routerGitStub) FileAt(_ context.Context, _ int64, _, _, _ string) (*git_repo_svc.FileResult, error) {
	return &git_repo_svc.FileResult{Content: []byte("hello"), Exists: true}, nil
}

func (s *routerGitStub) Merge(_ context.Context, _ int64, _ string, _ git_repo_svc.MergeInput) (*git_repo_svc.MergeResult, error) {
	if s.mergeErr != nil {
		return nil, s.mergeErr
	}
	return &git_repo_svc.MergeResult{
		MergedSHA: "3333",
		Pushed:    true,
		Upstream:  git_repo_svc.UpstreamPushStatus{State: git_repo_svc.UpstreamResultOK},
	}, nil
}

func (s *routerGitStub) PushUpstream(_ context.Context, _ int64, _, base string) (*git_repo_svc.UpstreamPushStatus, error) {
	s.lastPushBase = base
	return &git_repo_svc.UpstreamPushStatus{State: git_repo_svc.UpstreamResultOK}, nil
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

func TestRouter_GitHostedEndpointsAndStructuredGitKitErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	gitStub := &routerGitStub{}
	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &scopedPATs{},
		Git:            gitStub,
	}).Router(context.Background(), testMux.Router))
	engine := testMux.IRouter.(*gin.Engine)

	desktopBearer := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 10, Kind: device_entity.KindDesktop})
	authReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.Header.Set("Authorization", "Bearer "+desktopBearer)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}

	// PUT /v1/git/repos/:project with upstream fields
	rec := authReq(http.MethodPut, "/v1/git/repos/proj-1", map[string]any{
		"upstream_url":   "https://github.com/org/repo.git",
		"upstream_token": "tok-1",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "https://github.com/org/repo.git", gitStub.lastEnable.UpstreamURL)
	require.NotNil(t, gitStub.lastEnable.UpstreamToken)
	assert.Equal(t, "tok-1", *gitStub.lastEnable.UpstreamToken)

	// POST /v1/git/repos/:project/sync
	rec = authReq(http.MethodPost, "/v1/git/repos/proj-1/sync", nil)
	require.Equal(t, http.StatusOK, rec.Code)

	// GET /v1/git/repos/:project/heads
	rec = authReq(http.MethodGet, "/v1/git/repos/proj-1/heads", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"default_base":"main"`)

	// GET /v1/git/repos/:project/range
	rec = authReq(http.MethodGet, "/v1/git/repos/proj-1/range?base=main&head=feat", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"merge_base":"1111"`)

	// GET /v1/git/repos/:project/file
	rec = authReq(http.MethodGet, "/v1/git/repos/proj-1/file?commit=2222&path=a.go", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"exists":true`)

	// POST /v1/git/repos/:project/merge (ok)
	rec = authReq(http.MethodPost, "/v1/git/repos/proj-1/merge", map[string]any{
		"base": "main", "source": "feat", "expected_source": "2222", "method": "squash", "title": "Merge feat",
	})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"merged_sha":"3333"`)
	assert.Contains(t, rec.Body.String(), `"state":"ok"`)

	// POST /v1/git/repos/:project/merge (gitkit conflict → 409 with single JSON envelope containing {code, detail, files})
	gitStub.mergeErr = &gitkit.Error{Code: gitkit.ErrCodeConflict, Detail: "merge conflict", Files: []string{"a.go"}}
	rec = authReq(http.MethodPost, "/v1/git/repos/proj-1/merge", map[string]any{
		"base": "main", "source": "feat", "expected_source": "2222", "method": "squash", "title": "Merge feat",
	})
	require.Equal(t, http.StatusConflict, rec.Code)
	var env struct {
		Code int `json:"code"`
		Data struct {
			Code   string   `json:"code"`
			Detail string   `json:"detail"`
			Files  []string `json:"files"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env), "response body must be a single valid JSON object: %s", rec.Body.String())
	assert.Equal(t, gitkit.ErrCodeConflict, env.Data.Code)
	assert.Equal(t, []string{"a.go"}, env.Data.Files)

	// POST /v1/git/repos/:project/push-upstream (empty body → default branch)
	gitStub.mergeErr = nil
	gitStub.lastPushBase = "sentinel"
	rec = authReq(http.MethodPost, "/v1/git/repos/proj-1/push-upstream", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"state":"ok"`)
	assert.Equal(t, "", gitStub.lastPushBase)

	// POST /v1/git/repos/:project/push-upstream (optional JSON {base})
	rec = authReq(http.MethodPost, "/v1/git/repos/proj-1/push-upstream", map[string]any{"base": "release"})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "release", gitStub.lastPushBase)

	// POST /v1/git/repos/:project/push-upstream (malformed JSON → 400 InvalidParameter)
	badReq := httptest.NewRequest(http.MethodPost, "/v1/git/repos/proj-1/push-upstream", bytes.NewReader([]byte("{")))
	badReq.Header.Set("Authorization", "Bearer "+desktopBearer)
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	engine.ServeHTTP(badRec, badReq)
	assert.Equal(t, http.StatusBadRequest, badRec.Code, "malformed JSON body on push-upstream must return 400")
}
