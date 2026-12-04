package admin_ctr_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// serveDeleteAccount 装配真实的删除路由，并让中间件把管理员 7 放进上下文。
func serveDeleteAccount(t *testing.T, svc admin_svc.AdminSvc, path, body string) *httptest.ResponseRecorder {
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
	).DELETE(apiadmin.AccountPath, admin_ctr.New(svc).DeleteAccount)

	req := httptest.NewRequest(http.MethodDelete, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// 路径里的 id 与正文里的确认邮箱原样交给服务层，答复是 {deleted:true}；操作者仍然只
// 从 middleware.AdminActor 来。
func TestDeleteAccount_PassesTheConfirmEmailFromTheJSONBody(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().DeleteAccount(gomock.Any(), gomock.Any(), int64(9), "bob@example.com").
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, accountID int64, confirm string) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			return nil
		})

	w := serveDeleteAccount(t, svc, "/v1/admin/accounts/9", `{"confirm_email":"bob@example.com"}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Deleted bool `json:"deleted"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, 0, envelope.Code)
	assert.True(t, envelope.Data.Deleted)
}

// 服务层的拒绝原样透出：状态码与业务码都不改，确认邮箱不对是 400 而不是 500。
func TestDeleteAccount_RendersTheServiceRefusal(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().DeleteAccount(gomock.Any(), gomock.Any(), int64(9), "wrong@example.com").
		Return(i18n.NewError(context.Background(), code.AdminConfirmMismatch))

	w := serveDeleteAccount(t, svc, "/v1/admin/accounts/9", `{"confirm_email":"wrong@example.com"}`)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, code.AdminConfirmMismatch, envelope.Code)
	assert.NotEmpty(t, envelope.Msg)
}

// 路径里的 id 不是正整数、或者正文整体不是 JSON：当场 400，不拿一次注定失败的删除
// 去打服务层。
func TestDeleteAccount_RejectsAMalformedRequest(t *testing.T) {
	cases := []struct{ name, path, body string }{
		{"id 不是数字", "/v1/admin/accounts/abc", `{"confirm_email":"bob@example.com"}`},
		{"id 为 0", "/v1/admin/accounts/0", `{"confirm_email":"bob@example.com"}`},
		{"正文不是 JSON", "/v1/admin/accounts/9", `not-json`},
		{"正文为空", "/v1/admin/accounts/9", ""},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			// 服务层一次都不该被调到：没有给 DeleteAccount 设期望，调用即失败。
			svc := auditSvc(t)

			w := serveDeleteAccount(t, svc, c.path, c.body)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var envelope struct {
				Code int `json:"code"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
			assert.Equal(t, code.InvalidParameter, envelope.Code)
		})
	}
}
