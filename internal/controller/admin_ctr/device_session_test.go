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

// adminWriteMux 装配一条后台写路由，并让中间件把管理员 7 放进上下文。
func adminWriteMux(t *testing.T, svc admin_svc.AdminSvc, bind func(*admin_ctr.Admin) any) *gin.Engine {
	t.Helper()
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
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil).AnyTimes()
	users.EXPECT().Find(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil).AnyTimes()

	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/",
		func(c *gin.Context) { ginctx.SetUserID(c, 7); c.Next() },
		middleware.RequireAdmin(),
	).Bind(bind(admin_ctr.New(svc)))
	return tm.IRouter.(*gin.Engine)
}

// 撤销设备：路径里的 id 与管理员身份交下去，答复是 {revoked:true}。
func TestRevokeDevice_PassesTheDeviceAndRendersRevoked(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().RevokeDevice(gomock.Any(), gomock.Any(), int64(51)).
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, deviceID int64) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			assert.Equal(t, int64(51), deviceID)
			return nil
		})
	engine := adminWriteMux(t, svc, func(a *admin_ctr.Admin) any { return a.RevokeDevice })

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/devices/51/revoke", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Revoked bool `json:"revoked"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.True(t, envelope.Data.Revoked)
}

// 结束单条网页登录：句柄原样交下去，这次请求自己的 sid 从 cookie 取（服务层靠它
// 拒绝「结束自己正在用的这一条」），答复是 {ended:true}，且不回显 sid。
func TestEndSession_PassesTheHandleAndCurrentSIDThenRendersEnded(t *testing.T) {
	svc := auditSvc(t)
	handle := session.Handle("sid-other")
	svc.EXPECT().EndSession(gomock.Any(), gomock.Any(), "sid-7", int64(9), handle).
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, currentSID string,
			accountID int64, gotHandle string) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			assert.Equal(t, "sid-7", currentSID)
			assert.Equal(t, int64(9), accountID)
			assert.Equal(t, handle, gotHandle)
			return nil
		})
	prevAuth := auth_svc.Default()
	auth_svc.SetDefault(cookieNamer{})
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth) })
	engine := adminWriteMux(t, svc, func(a *admin_ctr.Admin) any { return a.EndSession })

	req := httptest.NewRequest(http.MethodPost,
		"/v1/admin/accounts/9/sessions/"+handle+"/end", nil)
	req.AddCookie(&http.Cookie{Name: session.CookieName, Value: "sid-7"})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Ended bool `json:"ended"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.True(t, envelope.Data.Ended)
	assert.NotContains(t, w.Body.String(), "sid-7", "这次登录的 sid 不能出现在答复里")
}

// 路径常量与控制器注册的路径是同一份：测试按契约常量发请求。
func TestDeviceSession_ContractPathsAreRegistered(t *testing.T) {
	assert.Equal(t, "/v1/admin/devices/:id/revoke", apiadmin.RevokeDevicePath)
	assert.Equal(t, "/v1/admin/accounts/:id/sessions/:handle/end", apiadmin.EndSessionPath)
}
