package admin_ctr_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
)

// serveSignOutAll 装配真实的退出全部登录路由，让中间件把管理员 7 放进上下文，并带上
// 这次登录自己的 cookie（服务层要靠它保留当前会话）。
func serveSignOutAll(t *testing.T, svc admin_svc.AdminSvc, path, cookieValue string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).SignOutAll)

	req := httptest.NewRequest(http.MethodPost, path, nil)
	if cookieValue != "" {
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: cookieValue})
	}
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层接受了这次退出；Then 路径里的 id、管理员身份与这次请求自己的 sid 原样
// 交下去，答复是实际结束的条数。
func TestSignOutAll_PassesCurrentSIDThenRendersEndedSessions(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().SignOutAll(gomock.Any(), gomock.Any(), "sid-7", int64(9)).
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, currentSID string, accountID int64) (int, error) {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			assert.Equal(t, "sid-7", currentSID)
			return 3, nil
		})

	w := serveSignOutAll(t, svc, "/v1/admin/accounts/9/sign-out-all", "sid-7")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			EndedSessions int `json:"ended_sessions"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, 3, envelope.Data.EndedSessions)
	assert.NotContains(t, w.Body.String(), "sid-7", "这次登录的 sid 不能出现在答复里")
}

// 路径常量与控制器注册的路径是同一份：测试按契约常量发请求。
func TestSignOutAll_ContractPathIsRegistered(t *testing.T) {
	assert.Equal(t, "/v1/admin/accounts/:id/sign-out-all", apiadmin.SignOutAllAccountPath)
}
