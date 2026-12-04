package admin_ctr_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// serveBanActions 装配封禁/解封两条真实路由，并让中间件把管理员 7 放进上下文。
func serveBanActions(t *testing.T, svc admin_svc.AdminSvc, method, path, body string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).BanAccount, admin_ctr.New(svc).UnbanAccount)

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层接受了这次封禁；Then 路径里的 id 与正文里的原因原样交下去，答复是
// {status:"banned"}，操作者仍然只从 middleware.AdminActor 来。
func TestBanAccount_PassesActorIDAndReasonThenRendersStatus(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Ban(gomock.Any(), gomock.Any(), int64(9), "spam").
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, accountID int64, reason string) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			return nil
		})

	w := serveBanActions(t, svc, http.MethodPost, "/v1/admin/accounts/9/ban", `{"reason":"spam"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, "banned", envelope.Data.Status)
}

func TestUnbanAccount_RendersActiveStatus(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Unban(gomock.Any(), gomock.Any(), int64(9)).Return(nil)

	w := serveBanActions(t, svc, http.MethodPost, "/v1/admin/accounts/9/unban", "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, "active", envelope.Data.Status)
}
