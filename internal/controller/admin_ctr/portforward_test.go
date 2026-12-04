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
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// servePortForwards 装配真实的端口转发清单路由，并让中间件把一个管理员放进上下文。
func servePortForwards(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).PortForwards)

	req := httptest.NewRequest(http.MethodGet, apiadmin.PortForwardsPath+query, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回一页链接；Then 查询参数按契约解析，响应字段与 JSON 名字逐一对上：
// 所属账号与设备是嵌套对象，enabled/base_domain 在顶层。
func TestPortForwards_ParsesQueryAndRendersRows(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().PortForwards(gomock.Any(), admin_svc.PortForwardQuery{Page: 2, Size: 10}).
		Return(admin_svc.PortForwardPage{
			Enabled:    true,
			BaseDomain: "fw.agentre.docker.local",
			Items: []admin_svc.AdminPortForwardItem{{
				ID: 5, Prefix: "abcdefghijkl",
				Account:   admin_svc.PortForwardAccount{ID: 9, Name: "Bob", Email: "bob@example.com"},
				Device:    admin_svc.PortForwardDevice{ID: 12, Name: "工位机"},
				CreatedAt: 1700000000000,
			}},
			Total: 3,
		}, nil)

	w := servePortForwards(t, svc, "?page=2&page_size=10")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Enabled    bool   `json:"enabled"`
			BaseDomain string `json:"base_domain"`
			Total      int64  `json:"total"`
			Items      []struct {
				ID      int64  `json:"id"`
				Prefix  string `json:"prefix"`
				Account struct {
					ID    int64  `json:"id"`
					Name  string `json:"name"`
					Email string `json:"email"`
				} `json:"account"`
				Device struct {
					ID   int64  `json:"id"`
					Name string `json:"name"`
				} `json:"device"`
				CreatedAt int64 `json:"created_at"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	data := envelope.Data
	assert.True(t, data.Enabled)
	assert.Equal(t, "fw.agentre.docker.local", data.BaseDomain)
	assert.Equal(t, int64(3), data.Total)
	require.Len(t, data.Items, 1)
	assert.Equal(t, int64(5), data.Items[0].ID)
	assert.Equal(t, "abcdefghijkl", data.Items[0].Prefix)
	assert.Equal(t, "Bob", data.Items[0].Account.Name)
	assert.Equal(t, "bob@example.com", data.Items[0].Account.Email)
	assert.Equal(t, int64(12), data.Items[0].Device.ID)
	assert.Equal(t, "工位机", data.Items[0].Device.Name)
	assert.Equal(t, int64(1700000000000), data.Items[0].CreatedAt)
}

// 转发域未设置：enabled=false、base_domain 是空串，items 是 [] 而不是 null。
func TestPortForwards_GivenNoDomain_ThenRendersDisabledAndAnEmptyList(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().PortForwards(gomock.Any(), admin_svc.PortForwardQuery{}).
		Return(admin_svc.PortForwardPage{
			Items: []admin_svc.AdminPortForwardItem{},
		}, nil)

	w := servePortForwards(t, svc, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Enabled    bool            `json:"enabled"`
			BaseDomain string          `json:"base_domain"`
			Items      json.RawMessage `json:"items"`
			Total      int64           `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.False(t, envelope.Data.Enabled)
	assert.Equal(t, "", envelope.Data.BaseDomain)
	assert.Equal(t, "[]", string(envelope.Data.Items))
}

// 关闭一条链接：路径里的 id 与管理员身份交下去，答复是 {closed:true}。
func TestClosePortForward_PassesTheLinkAndRendersClosed(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().ClosePortForward(gomock.Any(), gomock.Any(), int64(5)).
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, linkID int64) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			assert.Equal(t, int64(5), linkID)
			return nil
		})
	engine := adminWriteMux(t, svc, func(a *admin_ctr.Admin) any { return a.ClosePortForward })

	req := httptest.NewRequest(http.MethodDelete, "/v1/admin/port-forwards/5", nil)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Closed bool `json:"closed"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.True(t, envelope.Data.Closed)
}

// id 不是正整数时请求在绑定这一步就被拒（400），不进服务层。
func TestClosePortForward_GivenMalformedID_Then400(t *testing.T) {
	svc := auditSvc(t)
	engine := adminWriteMux(t, svc, func(a *admin_ctr.Admin) any { return a.ClosePortForward })

	for _, path := range []string{"/v1/admin/port-forwards/abc", "/v1/admin/port-forwards/0"} {
		req := httptest.NewRequest(http.MethodDelete, path, nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, path)
	}
}

// 路径常量与控制器注册的路径是同一份：测试按契约常量发请求。
func TestPortForward_ContractPathsAreRegistered(t *testing.T) {
	assert.Equal(t, "/v1/admin/port-forwards", apiadmin.PortForwardsPath)
	assert.Equal(t, "/v1/admin/port-forwards/:id", apiadmin.PortForwardPath)
}
