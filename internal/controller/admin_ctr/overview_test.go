package admin_ctr_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 概览三块的 HTTP 契约（规格 2026-12-03「概览」）：字段名与形状，以及服务块里只有
// 状态、没有任何密钥、校验值或 OAuth 凭据。

// overviewKey 造一把 32 字节的 base64 主密钥。
func overviewKey(b byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(b), 32)))
}

// serveOverviewStats 装配概览的统计读路由。
func serveOverviewStats(t *testing.T, svc admin_svc.AdminSvc) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(admin_ctr.New(svc).OverviewStats)
	req := httptest.NewRequest(http.MethodGet, apiadmin.OverviewStatsPath, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// serveOverviewVersions 装配概览的客户端版本读路由。
func serveOverviewVersions(t *testing.T, svc admin_svc.AdminSvc) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(admin_ctr.New(svc).OverviewVersions)
	req := httptest.NewRequest(http.MethodGet, apiadmin.OverviewVersionsPath, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// serveOverviewService 装配概览的服务读路由，并像路由装配那样把部署期事实交进去。
func serveOverviewService(
	t *testing.T, svc admin_svc.AdminSvc, env admin_svc.ServiceEnv,
) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	ctr := admin_ctr.New(svc)
	ctr.SetServiceEnv(env)
	tm.Group("/").Bind(ctr.OverviewService)
	req := httptest.NewRequest(http.MethodGet, apiadmin.OverviewServicePath, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回四个统计；Then 每个数字按契约落到 JSON 的对应格子里。
func TestOverviewStats_RendersCounts(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Stats(gomock.Any()).Return(admin_svc.OverviewStats{
		Accounts: admin_svc.AccountCounts{Total: 120, New7d: 9},
		Devices:  admin_svc.DeviceCounts{Online: 7, Total: 31},
		Forwards: 5,
		Banned:   4,
	}, nil)

	w := serveOverviewStats(t, svc)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Accounts struct {
				Total int64 `json:"total"`
				New7d int64 `json:"new_7d"`
			} `json:"accounts"`
			Devices struct {
				Online int64 `json:"online"`
				Total  int64 `json:"total"`
			} `json:"devices"`
			Forwards int64 `json:"forwards"`
			Banned   int64 `json:"banned"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, int64(120), envelope.Data.Accounts.Total)
	assert.Equal(t, int64(9), envelope.Data.Accounts.New7d)
	assert.Equal(t, int64(7), envelope.Data.Devices.Online)
	assert.Equal(t, int64(31), envelope.Data.Devices.Total)
	assert.Equal(t, int64(5), envelope.Data.Forwards)
	assert.Equal(t, int64(4), envelope.Data.Banned)
}

// Given 版本分布与已知的最新发布；Then release_check、latest 与 groups 原样带出；没有
// 设备时 groups 是 [] 而不是 null。
func TestOverviewVersions_RendersGroupsAndLatest(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Versions(gomock.Any()).Return(admin_svc.OverviewVersions{
		ReleaseCheck: true,
		Latest:       admin_svc.LatestRelease{Known: true, Version: "0.9.5"},
		Groups: []admin_svc.DeviceVersionCount{
			{Kind: "desktop", Version: "0.9.4", Count: 2},
			{Kind: "agentred", Version: "0.9.5", Count: 3},
		},
	}, nil)

	w := serveOverviewVersions(t, svc)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			ReleaseCheck bool `json:"release_check"`
			Latest       struct {
				Known   bool   `json:"known"`
				Version string `json:"version"`
			} `json:"latest"`
			Groups []struct {
				Kind    string `json:"kind"`
				Version string `json:"version"`
				Count   int64  `json:"count"`
			} `json:"groups"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.True(t, envelope.Data.ReleaseCheck)
	assert.True(t, envelope.Data.Latest.Known)
	assert.Equal(t, "0.9.5", envelope.Data.Latest.Version)
	require.Len(t, envelope.Data.Groups, 2)
	assert.Equal(t, "desktop", envelope.Data.Groups[0].Kind)
	assert.Equal(t, "0.9.4", envelope.Data.Groups[0].Version)
	assert.Equal(t, int64(2), envelope.Data.Groups[0].Count)

	empty := auditSvc(t)
	empty.EXPECT().Versions(gomock.Any()).Return(admin_svc.OverviewVersions{}, nil)
	w = serveOverviewVersions(t, empty)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"groups":[]`)
}

// Given 服务层交回服务块；Then 每一格按契约落到 JSON，密钥来源是 file 时带路径。
func TestOverviewService_RendersStatusFields(t *testing.T) {
	env := admin_svc.ServiceEnv{PublicURL: "https://app.example.com", GithubConfigured: true}
	svc := auditSvc(t)
	svc.EXPECT().Service(gomock.Any(), env).Return(admin_svc.OverviewService{
		Version:      "1.4.2",
		ReleaseCheck: true,
		Latest:       admin_svc.LatestRelease{Known: true, Version: "0.9.5"},
		DB:           "ok",
		Redis:        "down",
		PublicURL:    "https://app.example.com",
		Key: admin_svc.ServiceKeyStatus{
			Configured: true, Source: "file", File: "/var/lib/agentre/data/secret.key",
		},
		OldKeys: 2,
		Github:  true,
	})

	w := serveOverviewService(t, svc, env)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Version      string `json:"version"`
			ReleaseCheck bool   `json:"release_check"`
			Latest       struct {
				Known   bool   `json:"known"`
				Version string `json:"version"`
			} `json:"latest"`
			DB        string `json:"db"`
			Redis     string `json:"redis"`
			PublicURL string `json:"public_url"`
			Key       struct {
				Configured bool   `json:"configured"`
				Source     string `json:"source"`
				File       string `json:"file"`
			} `json:"key"`
			OldKeys int  `json:"old_keys"`
			Github  bool `json:"github"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, "1.4.2", envelope.Data.Version)
	assert.True(t, envelope.Data.ReleaseCheck)
	assert.Equal(t, "0.9.5", envelope.Data.Latest.Version)
	assert.Equal(t, "ok", envelope.Data.DB)
	assert.Equal(t, "down", envelope.Data.Redis)
	assert.Equal(t, "https://app.example.com", envelope.Data.PublicURL)
	assert.True(t, envelope.Data.Key.Configured)
	assert.Equal(t, "file", envelope.Data.Key.Source)
	assert.Equal(t, "/var/lib/agentre/data/secret.key", envelope.Data.Key.File)
	assert.Equal(t, 2, envelope.Data.OldKeys)
	assert.True(t, envelope.Data.Github)
}

// 硬性约束（规格「隐私与安全」）：真的主密钥、校验值与 OAuth 凭据都在进程里时，服务块
// 的响应体里一个都找不到。用真的服务层跑一遍，而不是让桩返回一份「已经干净」的数据。
func TestOverviewService_NeverReturnsKeyMaterialOrOAuthSecrets(t *testing.T) {
	current, old := overviewKey('a'), overviewKey('b')
	keys, err := providerkey.ParseKeys(current, old)
	require.NoError(t, err)
	prevCipher, prevSource := providerkey.Default(), providerkey.DefaultSource()
	providerkey.SetDefault(keys.Cipher(providerkey.PurposeProviderAPIKey))
	providerkey.SetDefaultSource(providerkey.Source{
		Kind: providerkey.SourceFile, Path: "/var/lib/agentre/data/secret.key",
	})
	t.Cleanup(func() {
		providerkey.SetDefault(prevCipher)
		providerkey.SetDefaultSource(prevSource)
	})
	// 数据库与 Redis 都得是「连得上」的真实替身，否则服务块会去探一个没装的默认库。
	testutils.Redis(t)
	_, gormDB, _ := testutils.Database(t)
	db.SetDefault(gormDB)

	const clientID, clientSecret = "Iv1.0abc123def456", "s3cr3t-github-client-secret"
	cfg := &bootstrap.ServerConfig{
		PublicURL: "https://app.example.com",
		OAuth: bootstrap.OAuthConfig{Github: bootstrap.GithubOAuthConfig{
			ClientID: clientID, ClientSecret: clientSecret,
		}},
	}
	// 与 router_admin.go 装配时同一段逻辑：只有「两个都填了」才算配好。
	env := admin_svc.ServiceEnv{
		PublicURL:        cfg.PublicURL,
		GithubConfigured: cfg.OAuth.Github.ClientID != "" && cfg.OAuth.Github.ClientSecret != "",
	}

	w := serveOverviewService(t, admin_svc.New(nil, nil), env)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `"github":true`)
	assert.Contains(t, body, `"configured":true`)
	assert.Contains(t, body, `"source":"file"`)
	for name, secret := range map[string]string{
		"当前主密钥": current, "旧主密钥": old, "密钥校验值": keys.CheckValue(),
		"GitHub client id": clientID, "GitHub client secret": clientSecret,
	} {
		assert.NotContains(t, body, secret, "服务块不该带出%s", name)
	}
}
