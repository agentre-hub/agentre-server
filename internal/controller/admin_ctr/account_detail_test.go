package admin_ctr_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
)

// cookieNamer 只回答「这次部署的会话 cookie 叫什么」：详情要靠它认出这次请求自己的
// 那一条会话。
type cookieNamer struct{ auth_svc.AuthSvc }

func (cookieNamer) CookieName() string { return session.CookieName }

// serveAccountDetail 装配真实的详情路由，让中间件把一个管理员（7 号）放进请求上下文，
// 并带上这次登录自己的 cookie。
func serveAccountDetail(t *testing.T, svc admin_svc.AdminSvc, path, cookieValue string) *httptest.ResponseRecorder {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	users := mock_user_repo.NewMockUserRepo(ctrl)
	admins := mock_user_repo.NewMockAdminRepo(ctrl)
	user_repo.RegisterUser(users)
	user_repo.RegisterAdmin(admins)
	prevAuth := auth_svc.Default()
	auth_svc.SetDefault(cookieNamer{})
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
		auth_svc.SetDefault(prevAuth)
	})
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil).AnyTimes()
	users.EXPECT().Find(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil).AnyTimes()

	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/",
		func(c *gin.Context) { ginctx.SetUserID(c, 7); c.Next() },
		middleware.RequireAdmin(),
	).Bind(admin_ctr.New(svc).AccountDetail)

	req := httptest.NewRequest(http.MethodGet, path, nil)
	if cookieValue != "" {
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: cookieValue})
	}
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// detailEnvelope 是详情响应的 JSON 形状；字段与契约逐个对上。
type detailEnvelope struct {
	Data struct {
		Account struct {
			ID        int64  `json:"id"`
			Name      string `json:"name"`
			Email     string `json:"email"`
			AvatarURL string `json:"avatar_url"`
			Status    string `json:"status"`
			IsAdmin   bool   `json:"is_admin"`
			Self      bool   `json:"self"`
			CreatedAt int64  `json:"created_at"`
		} `json:"account"`
		AdminCount   int64  `json:"admin_count"`
		GithubLogin  string `json:"github_login"`
		PasskeyCount int64  `json:"passkey_count"`
		Devices      []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Kind       string `json:"kind"`
			Version    string `json:"version"`
			Online     bool   `json:"online"`
			LastSeenAt int64  `json:"last_seen_at"`
		} `json:"devices"`
		Sessions []struct {
			Handle       string `json:"handle"`
			UserAgent    string `json:"user_agent"`
			IP           string `json:"ip"`
			CreatedAt    int64  `json:"created_at"`
			LastActiveAt int64  `json:"last_active_at"`
			Current      bool   `json:"current"`
		} `json:"sessions"`
		Tokens []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			CreatedAt  int64  `json:"created_at"`
			LastUsedAt int64  `json:"last_used_at"`
			ExpiresAt  int64  `json:"expires_at"`
		} `json:"tokens"`
		Data struct {
			SyncBytes         int64 `json:"sync_bytes"`
			SavedSessions     int64 `json:"saved_sessions"`
			SavedSessionBytes int64 `json:"saved_session_bytes"`
			Providers         int64 `json:"providers"`
		} `json:"data"`
	} `json:"data"`
}

// Given 服务层交回一个账号的详情；Then 路径参数、操作者与这次登录的会话原样传给服务层，
// 每个字段按契约落到 JSON，而且响应里**没有** sid——只有不可反推的句柄。
func TestAccountDetail_RendersContractWithoutAnySID(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().AccountDetail(gomock.Any(), admin_svc.AccountDetailQuery{
		ID: 42, ActorID: 7, CurrentSID: "sid-current-value",
	}).Return(admin_svc.AccountDetail{
		Account: admin_svc.AccountProfile{
			ID: 42, Name: "Ada", Email: "ada@example.com", AvatarURL: "https://a",
			Status: "banned", IsAdmin: true, Self: true, CreatedAt: 200,
		},
		AdminCount:   3,
		GithubLogin:  "octocat",
		PasskeyCount: 2,
		Devices: []admin_svc.AccountDevice{{
			ID: 51, Name: "mac", Kind: "desktop", Version: "1.2.3", Online: true, LastSeenAt: 900,
		}},
		Sessions: []admin_svc.AccountSession{{
			Handle: "ba7816bf8f01cfea", UserAgent: "Firefox/120", IP: "203.0.113.9",
			CreatedAt: 100, LastActiveAt: 500, Current: true,
		}},
		Tokens: []admin_svc.AccountToken{{
			ID: 61, Name: "ci", CreatedAt: 300, LastUsedAt: 700, ExpiresAt: 900,
		}},
		Data: admin_svc.AccountData{
			SyncBytes: 1000, SavedSessions: 5, SavedSessionBytes: 400, Providers: 2,
		},
	}, nil)

	w := serveAccountDetail(t, svc, "/v1/admin/accounts/42", "sid-current-value")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.NotContains(t, body, "sid", "响应里不许出现 sid 这个词或它的值")
	assert.NotContains(t, body, "sid-current-value")

	var envelope detailEnvelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	d := envelope.Data
	assert.Equal(t, int64(42), d.Account.ID)
	assert.Equal(t, "Ada", d.Account.Name)
	assert.Equal(t, "ada@example.com", d.Account.Email)
	assert.Equal(t, "https://a", d.Account.AvatarURL)
	assert.Equal(t, "banned", d.Account.Status)
	assert.True(t, d.Account.IsAdmin)
	assert.True(t, d.Account.Self)
	assert.Equal(t, int64(200), d.Account.CreatedAt)
	assert.Equal(t, int64(3), d.AdminCount)
	assert.Equal(t, "octocat", d.GithubLogin)
	assert.Equal(t, int64(2), d.PasskeyCount)

	require.Len(t, d.Devices, 1)
	assert.Equal(t, int64(51), d.Devices[0].ID)
	assert.Equal(t, "mac", d.Devices[0].Name)
	assert.Equal(t, "desktop", d.Devices[0].Kind)
	assert.Equal(t, "1.2.3", d.Devices[0].Version)
	assert.True(t, d.Devices[0].Online)
	assert.Equal(t, int64(900), d.Devices[0].LastSeenAt)

	require.Len(t, d.Sessions, 1)
	assert.Equal(t, "ba7816bf8f01cfea", d.Sessions[0].Handle)
	assert.Equal(t, "Firefox/120", d.Sessions[0].UserAgent)
	assert.Equal(t, "203.0.113.9", d.Sessions[0].IP)
	assert.Equal(t, int64(100), d.Sessions[0].CreatedAt)
	assert.Equal(t, int64(500), d.Sessions[0].LastActiveAt)
	assert.True(t, d.Sessions[0].Current)

	require.Len(t, d.Tokens, 1)
	assert.Equal(t, int64(61), d.Tokens[0].ID)
	assert.Equal(t, "ci", d.Tokens[0].Name)
	assert.Equal(t, int64(300), d.Tokens[0].CreatedAt)
	assert.Equal(t, int64(700), d.Tokens[0].LastUsedAt)
	assert.Equal(t, int64(900), d.Tokens[0].ExpiresAt)

	assert.Equal(t, int64(1000), d.Data.SyncBytes)
	assert.Equal(t, int64(5), d.Data.SavedSessions)
	assert.Equal(t, int64(400), d.Data.SavedSessionBytes)
	assert.Equal(t, int64(2), d.Data.Providers)
}

// 一个干净账号的四个清单在 JSON 里是 []，不是 null。
func TestAccountDetail_GivenEmptyLists_ThenJsonArrays(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().AccountDetail(gomock.Any(), admin_svc.AccountDetailQuery{ID: 42, ActorID: 7}).
		Return(admin_svc.AccountDetail{
			Account:  admin_svc.AccountProfile{ID: 42, Status: "active"},
			Devices:  []admin_svc.AccountDevice{},
			Sessions: []admin_svc.AccountSession{},
			Tokens:   []admin_svc.AccountToken{},
		}, nil)

	w := serveAccountDetail(t, svc, "/v1/admin/accounts/42", "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	for _, want := range []string{`"devices":[]`, `"sessions":[]`, `"tokens":[]`} {
		assert.Contains(t, body, want)
	}
}

// 不存在的账号是 404；控制器不自己编一个空详情。
func TestAccountDetail_GivenUnknownAccount_Then404(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().AccountDetail(gomock.Any(), admin_svc.AccountDetailQuery{ID: 404, ActorID: 7}).
		Return(admin_svc.AccountDetail{}, i18n.NewNotFoundError(context.Background(), code.UserNotFound))

	w := serveAccountDetail(t, svc, "/v1/admin/accounts/404", "")

	require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
	var envelope struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, code.UserNotFound, envelope.Code)
}

// 非数字的 id 当场 400：不拿一次注定读不到的目标去打服务层。
func TestAccountDetail_RejectsNonNumericID(t *testing.T) {
	svc := auditSvc(t)

	w := serveAccountDetail(t, svc, "/v1/admin/accounts/abc", "")

	assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
}
