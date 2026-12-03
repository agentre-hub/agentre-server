package middleware_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
)

// adminGate 装一条与生产同形的链：SessionAuth（拿会话 + 过账号闸门）→ RequireAdmin。
// 闸门在这里保持 nil：账号闸门自己的用例在 account_gate_test.go，这里判的是管理员判定。
func adminGate(t *testing.T) (*mock_user_repo.MockUserRepo, *mock_user_repo.MockAdminRepo, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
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

	r := gin.New()
	r.GET("/admin", middleware.SessionAuth(), middleware.RequireAdmin(), func(c *gin.Context) {
		actor, ok := middleware.AdminActor(c.Request.Context())
		if !ok {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "actor missing"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"actor": actor})
	})
	return users, admins, r
}

func serveAdminGate(engine *gin.Engine, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.RemoteAddr = "203.0.113.7:5555"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// 管理员放行，且下游拿到的是这次请求的操作者（当时的名字与邮箱）与来源 IP。
func TestRequireAdmin_AdminPassesAndActorIsInContext(t *testing.T) {
	cookie := sessionCookieFor(t, 7)
	users, admins, engine := adminGate(t)
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil)
	users.EXPECT().Find(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil)

	w := serveAdminGate(engine, cookie)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Actor middleware.Actor `json:"actor"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, middleware.Actor{
		ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.7",
	}, body.Actor)
}

// 非管理员：403，且不去读账号行（拒绝在判定成立的那一刻就结束）。
func TestRequireAdmin_NonAdminIsForbidden(t *testing.T) {
	cookie := sessionCookieFor(t, 7)
	_, admins, engine := adminGate(t)
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(false, nil)

	w := serveAdminGate(engine, cookie)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.NotContains(t, w.Body.String(), "actor")
}

// 判定本身查不出来（库抖动）不是「不是管理员」，如实答 500。
func TestRequireAdmin_AdminLookupErrorIsServerError(t *testing.T) {
	cookie := sessionCookieFor(t, 7)
	_, admins, engine := adminGate(t)
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(false, errors.New("db down"))

	w := serveAdminGate(engine, cookie)

	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// 没有会话：SessionAuth 先作答 401，管理员判定根本走不到。
func TestRequireAdmin_NoSessionIsUnauthorized(t *testing.T) {
	_, admins, engine := adminGate(t)
	// 一条都不该调：没有会话就没有账号可判。
	admins.EXPECT().IsAdmin(gomock.Any(), gomock.Any()).Times(0)

	w := serveAdminGate(engine, nil)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
