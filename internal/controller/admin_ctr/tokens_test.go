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

// serveTokens 装配真实的读路由，并让中间件把一个管理员放进请求上下文。
func serveTokens(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).Tokens)

	req := httptest.NewRequest(http.MethodGet, apiadmin.TokensPath+query, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回一页令牌；Then 查询参数按契约解析，JSON 字段逐一对上，且答复里没有
// 密钥摘要与范围（Hard invariant）。
func TestTokens_ParsesQueryAndRendersRows(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Tokens(gomock.Any(), admin_svc.TokenQuery{Page: 2, Size: 10}).
		Return(admin_svc.TokenPage{
			Items: []admin_svc.AdminTokenItem{{
				ID: 11, Name: "ci",
				Account:   admin_svc.TokenAccount{ID: 9, Name: "Bob", Email: "bob@example.com"},
				CreatedAt: 1700000000000, LastUsedAt: 1750000000000, ExpiresAt: 1800000000000,
			}},
			Total: 3,
		}, nil)

	w := serveTokens(t, svc, "?page=2&page_size=10")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Items []struct {
				ID      int64  `json:"id"`
				Name    string `json:"name"`
				Account struct {
					ID    int64  `json:"id"`
					Name  string `json:"name"`
					Email string `json:"email"`
				} `json:"account"`
				CreatedAt  int64 `json:"created_at"`
				LastUsedAt int64 `json:"last_used_at"`
				ExpiresAt  int64 `json:"expires_at"`
			} `json:"items"`
			Total int64 `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, int64(3), envelope.Data.Total)
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	assert.Equal(t, int64(11), item.ID)
	assert.Equal(t, "ci", item.Name)
	assert.Equal(t, int64(9), item.Account.ID)
	assert.Equal(t, "Bob", item.Account.Name)
	assert.Equal(t, "bob@example.com", item.Account.Email)
	assert.Equal(t, int64(1700000000000), item.CreatedAt)
	assert.Equal(t, int64(1750000000000), item.LastUsedAt)
	assert.Equal(t, int64(1800000000000), item.ExpiresAt)
	assert.NotContains(t, w.Body.String(), "token_hash", "答复里不能有密钥摘要")
	assert.NotContains(t, w.Body.String(), "scopes", "答复里不能有范围")
}

// 吊销令牌：路径里的 id 与管理员身份交下去，答复是 {revoked:true}。审计由服务层写。
func TestRevokeToken_PassesTheTokenAndRendersRevoked(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().RevokeToken(gomock.Any(), gomock.Any(), int64(11)).
		DoAndReturn(func(_ context.Context, actor admin_svc.Actor, tokenID int64) error {
			assert.Equal(t, int64(7), actor.ID)
			assert.Equal(t, "Ada", actor.Name)
			assert.Equal(t, "ada@example.com", actor.Email)
			assert.NotEmpty(t, actor.IP)
			assert.Equal(t, int64(11), tokenID)
			return nil
		})
	engine := adminWriteMux(t, svc, func(a *admin_ctr.Admin) any { return a.RevokeToken })

	req := httptest.NewRequest(http.MethodPost, "/v1/admin/tokens/11/revoke", nil)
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
