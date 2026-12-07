package admin_ctr_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"go.uber.org/mock/gomock"

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// serveAdminList 装配一条真实的管理后台只读列表路由：把管理员放进请求上下文、过
// RequireAdmin，再打到指定处理器，返回 recorder。
//
// devices / accounts / tokens / port forwards 四个列表接口原本各抄了一份一模一样的
// 25 行装配，只有处理器与路径常量不同；装配本身属于「管理后台怎么挂路由」这件事，
// 只该有一份。
func serveAdminList[R any, Req any](
	t *testing.T, pathAndQuery string,
	handler func(*gin.Context, *Req) (*R, error),
) *httptest.ResponseRecorder {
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
	).Bind(handler)

	req := httptest.NewRequest(http.MethodGet, pathAndQuery, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// 下面四个是用来让各文件的调用点保持原样的薄封装；真正装配只有 serveAdminList 一份。
func serveDevices(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
	t.Helper()
	return serveAdminList(t, apiadmin.DevicesPath+query, admin_ctr.New(svc).Devices)
}

func serveAccounts(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
	t.Helper()
	return serveAdminList(t, apiadmin.AccountsPath+query, admin_ctr.New(svc).Accounts)
}

func serveTokens(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
	t.Helper()
	return serveAdminList(t, apiadmin.TokensPath+query, admin_ctr.New(svc).Tokens)
}

func servePortForwards(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
	t.Helper()
	return serveAdminList(t, apiadmin.PortForwardsPath+query, admin_ctr.New(svc).PortForwards)
}
