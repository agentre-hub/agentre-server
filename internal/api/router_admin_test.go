package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/audit_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 后台路由守卫（规格 2026-12-03「管理员与入口」「隐私与安全」、决策 7）：每一条
// /v1/admin/* 都必须在这张表里声明。
//
// 三项检查对表里的每一条路由都成立：
//   - 没有网页会话 → 401；
//   - 有会话但不是管理员 → 403；
//   - 设备 access token 与个人 token → 不是 2xx（决策 7：后台只认网页登录）；
//   - 写方法在没有 Origin / Sec-Fetch-Site 时被 CSRF 拒绝。
//
// 每一条写路由「成功时写了一条审计记录」由添加该路由的那个任务的控制器/服务测试
// 断言（审计与被审计的改动同一事务，决策 17）；本表只要求写路由在这里点名它写哪个
// 操作，防止新增写路由时把审计漏在别处。读路由的 auditAction 必须是空串。
type adminRoute struct {
	method      string
	path        string
	auditAction string
}

var adminRoutes = []adminRoute{
	{http.MethodGet, "/v1/admin/accounts", ""},
	{http.MethodGet, "/v1/admin/accounts/:id", ""},
	{http.MethodDelete, "/v1/admin/accounts/:id", audit_entity.ActionDeleteAccount},
	{http.MethodPost, "/v1/admin/accounts/:id/ban", audit_entity.ActionBan},
	{http.MethodPost, "/v1/admin/accounts/:id/unban", audit_entity.ActionUnban},
	{http.MethodPost, "/v1/admin/accounts/:id/sign-out-all", audit_entity.ActionSignOutAll},
	{http.MethodPost, "/v1/admin/accounts/:id/grant-admin", audit_entity.ActionGrantAdmin},
	{http.MethodPost, "/v1/admin/accounts/:id/revoke-admin", audit_entity.ActionRevokeAdmin},
	{http.MethodGet, "/v1/admin/devices", ""},
	{http.MethodPost, "/v1/admin/devices/:id/revoke", audit_entity.ActionRevokeDevice},
	{http.MethodPost, "/v1/admin/accounts/:id/sessions/:handle/end", audit_entity.ActionEndSession},
	{http.MethodGet, "/v1/admin/port-forwards", ""},
	{http.MethodDelete, "/v1/admin/port-forwards/:id", audit_entity.ActionCloseForward},
	{http.MethodGet, "/v1/admin/tokens", ""},
	{http.MethodPost, "/v1/admin/tokens/:id/revoke", audit_entity.ActionRevokeToken},
	{http.MethodGet, "/v1/admin/audit", ""},
	{http.MethodGet, "/v1/admin/settings", ""},
	{http.MethodGet, "/v1/admin/usage", ""},
	{http.MethodGet, "/v1/admin/overview/stats", ""},
	{http.MethodGet, "/v1/admin/overview/versions", ""},
	{http.MethodGet, "/v1/admin/overview/service", ""},
	// 保存设置的审计由 setting_svc 在同一个事务里写：一次保存只改一个分节。
	{http.MethodPut, "/v1/admin/settings", audit_entity.ActionUpdateSettings},
	// 模型资料的审计由 model_catalog_svc 在同一个事务里写；带 dry_run 的请求不写库也不记。
	{http.MethodGet, "/v1/admin/models", ""},
	{http.MethodGet, "/v1/admin/models/name-preview", ""},
	{http.MethodPost, "/v1/admin/models", audit_entity.ActionAddModel},
	{http.MethodPost, "/v1/admin/models/reprice", audit_entity.ActionRepriceModel},
	{http.MethodPost, "/v1/admin/models/correct", audit_entity.ActionCorrectModelPrice},
	{http.MethodPost, "/v1/admin/models/delete-price", audit_entity.ActionCorrectModelPrice},
	{http.MethodPost, "/v1/admin/models/context", audit_entity.ActionChangeModelContext},
	{http.MethodPost, "/v1/admin/models/restore", audit_entity.ActionRestoreModel},
	{http.MethodPost, "/v1/admin/models/delete", audit_entity.ActionDeleteModel},
}

type adminSessionFixture struct {
	admin      *session.Session
	nonAdmin   *session.Session
	adminSID   string
	nonAdminID string
}

// newAdminGuardRouter 装配真实路由树，并让管理员判定与账号行都来自 mock：
// 7 号是管理员，8 号是普通账号。
func newAdminGuardRouter(t *testing.T) (*gin.Engine, adminSessionFixture) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	users := mock_user_repo.NewMockUserRepo(ctrl)
	admins := mock_user_repo.NewMockAdminRepo(ctrl)
	user_repo.RegisterUser(users)
	user_repo.RegisterAdmin(admins)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
	})

	// 账号闸门有自己的用例；这里要判的是管理员判定，先把它摘掉避免多查一次库。
	prevGate := user_svc.Gate()
	user_svc.SetGate(nil)
	t.Cleanup(func() { user_svc.SetGate(prevGate) })

	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil).AnyTimes()
	admins.EXPECT().IsAdmin(gomock.Any(), int64(8)).Return(false, nil).AnyTimes()
	users.EXPECT().Find(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil).AnyTimes()

	adminSID, adminSess, err := auth_svc.Default().StartSession(context.Background(), 7)
	require.NoError(t, err)
	nonAdminSID, nonAdminSess, err := auth_svc.Default().StartSession(context.Background(), 8)
	require.NoError(t, err)

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &fakePersonalTokens{},
	}).Router(context.Background(), testMux.Router))

	return testMux.IRouter.(*gin.Engine), adminSessionFixture{
		admin: adminSess, nonAdmin: nonAdminSess, adminSID: adminSID, nonAdminID: nonAdminSID,
	}
}

func adminRequest(engine *gin.Engine, rt adminRoute, cookie *http.Cookie, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(rt.method, rt.path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestAdminRoutes_DeclaredAndGuarded(t *testing.T) {
	engine, sess := newAdminGuardRouter(t)

	registered := make(map[string]bool)
	var prefixes []string
	for _, rt := range engine.Routes() {
		if !strings.HasPrefix(rt.Path, "/v1/admin/") {
			continue
		}
		registered[rt.Method+" "+rt.Path] = true
		prefixes = append(prefixes, rt.Method+" "+rt.Path)
	}
	require.NotEmpty(t, prefixes, "一条 /v1/admin/* 路由都没注册：守卫会空扫，等于没守")

	for _, rt := range adminRoutes {
		key := rt.method + " " + rt.path
		if !registered[key] {
			t.Errorf("守卫表里声明了 %s，但路由树里没有它——表已经和 router_admin.go 漂开", key)
		}
		isWrite := rt.method != http.MethodGet && rt.method != http.MethodHead && rt.method != http.MethodOptions
		if isWrite && !audit_entity.IsAction(rt.auditAction) {
			t.Errorf("写路由 %s 必须在这里点名它写哪个审计操作，%q 不是已知操作", key, rt.auditAction)
		}
		if !isWrite && rt.auditAction != "" {
			t.Errorf("读路由 %s 不该声明审计操作，%q 是写操作的", key, rt.auditAction)
		}
	}

	declared := make(map[string]adminRoute, len(adminRoutes))
	for _, rt := range adminRoutes {
		declared[rt.method+" "+rt.path] = rt
	}
	for _, key := range prefixes {
		if _, ok := declared[key]; !ok {
			t.Errorf("%s 是新增的 /v1/admin/* 路由，但没在本文件的守卫表里声明——"+
				"后台路由只认网页会话 + 管理员，写路由还必须写审计", key)
		}
	}

	for _, rt := range adminRoutes {
		rt := rt
		t.Run(rt.method+" "+rt.path, func(t *testing.T) {
			t.Run("没有会话得到 401", func(t *testing.T) {
				assert.Equal(t, http.StatusUnauthorized, adminRequest(engine, rt, nil, "").Code)
			})

			t.Run("非管理员得到 403", func(t *testing.T) {
				w := adminRequest(engine, rt, &http.Cookie{Name: session.CookieName, Value: sess.nonAdminID}, "")
				assert.Equal(t, http.StatusForbidden, w.Code)
			})

			t.Run("设备令牌被拒", func(t *testing.T) {
				token := bearertest.Issue(device_svc.Principal{
					AccountID: 7, DeviceID: 3, Kind: device_entity.KindDesktop,
				})
				w := adminRequest(engine, rt, nil, token)
				assert.GreaterOrEqual(t, w.Code, http.StatusBadRequest, "设备令牌绝不能进后台")
				assert.NotEqual(t, http.StatusOK, w.Code)
			})

			t.Run("个人令牌被拒", func(t *testing.T) {
				w := adminRequest(engine, rt, nil, fakePAT)
				assert.GreaterOrEqual(t, w.Code, http.StatusBadRequest, "个人令牌绝不能进后台")
				assert.NotEqual(t, http.StatusOK, w.Code)
			})

			if rt.method == http.MethodGet || rt.method == http.MethodHead || rt.method == http.MethodOptions {
				return
			}
			t.Run("写方法没有来源头被 CSRF 拒绝", func(t *testing.T) {
				req := httptest.NewRequest(rt.method, rt.path, nil)
				req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sess.adminSID})
				// 会话的 CSRF token 是对的，缺的只是 Origin / Sec-Fetch-Site。
				req.Header.Set("X-CSRF-Token", sess.admin.CSRFToken)
				w := httptest.NewRecorder()
				engine.ServeHTTP(w, req)
				assert.Equal(t, http.StatusForbidden, w.Code)
			})
		})
	}
}
