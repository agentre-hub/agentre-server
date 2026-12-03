package admin_ctr_test

import (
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

// serveAccounts 装配真实的读路由，并让中间件把一个管理员放进请求上下文：self 的
// 判定依据只能从 middleware.AdminActor 来。
func serveAccounts(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).Accounts)

	req := httptest.NewRequest(http.MethodGet, apiadmin.AccountsPath+query, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回一页账号；Then 查询参数按契约解析，响应字段与 JSON 名字逐一对上，
// 没有最后在线时间时 at 是显式的 null。
func TestAccounts_ParsesQueryAndRendersRows(t *testing.T) {
	svc := auditSvc(t)
	at := int64(500)
	svc.EXPECT().Accounts(gomock.Any(), int64(7), admin_svc.AccountQuery{
		Q: "bob", Status: "banned", Role: "admin", Page: 2, Size: 10,
	}).Return(admin_svc.AccountPage{
		Items: []admin_svc.AccountItem{{
			ID: 9, Name: "Bob", Email: "bob@example.com", AvatarURL: "https://b",
			Status: "banned", IsAdmin: true, Self: true, DeviceCount: 3, StorageBytes: 2048,
			LastOnline: admin_svc.AccountLastOnline{Online: false, At: &at}, CreatedAt: 100,
		}},
		Total: 7,
	}, nil)

	w := serveAccounts(t, svc, "?q=bob&status=banned&role=admin&page=2&page_size=10")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Items []struct {
				ID           int64  `json:"id"`
				Name         string `json:"name"`
				Email        string `json:"email"`
				AvatarURL    string `json:"avatar_url"`
				Status       string `json:"status"`
				IsAdmin      bool   `json:"is_admin"`
				Self         bool   `json:"self"`
				DeviceCount  int64  `json:"device_count"`
				StorageBytes int64  `json:"storage_bytes"`
				LastOnline   struct {
					Online bool   `json:"online"`
					At     *int64 `json:"at"`
				} `json:"last_online"`
				CreatedAt int64 `json:"created_at"`
			} `json:"items"`
			Total int64 `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	assert.Equal(t, int64(9), item.ID)
	assert.Equal(t, "Bob", item.Name)
	assert.Equal(t, "bob@example.com", item.Email)
	assert.Equal(t, "https://b", item.AvatarURL)
	assert.Equal(t, "banned", item.Status)
	assert.True(t, item.IsAdmin)
	assert.True(t, item.Self)
	assert.Equal(t, int64(3), item.DeviceCount)
	assert.Equal(t, int64(2048), item.StorageBytes)
	assert.False(t, item.LastOnline.Online)
	require.NotNil(t, item.LastOnline.At)
	assert.Equal(t, int64(500), *item.LastOnline.At)
	assert.Equal(t, int64(100), item.CreatedAt)
	assert.Equal(t, int64(7), envelope.Data.Total)
}

// 在线时 at 是 null（不是 0、也不是缺字段）；没有结果时 items 是 []。
func TestAccounts_OnlineHasNullAtAndEmptyListIsArray(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Accounts(gomock.Any(), int64(7), admin_svc.AccountQuery{}).
		Return(admin_svc.AccountPage{
			Items: []admin_svc.AccountItem{{
				ID: 7, Status: "active", LastOnline: admin_svc.AccountLastOnline{Online: true},
			}},
		}, nil)

	w := serveAccounts(t, svc, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `"last_online":{"online":true,"at":null}`)
	assert.Contains(t, body, `"items":[`)
}

// 只认识 active / banned 与 admin 两个筛选值：其它值当场 400，不拿一次注定空的结果
// 去打服务层。
func TestAccounts_RejectsUnknownFilters(t *testing.T) {
	svc := auditSvc(t)

	for _, query := range []string{"?status=deleted", "?role=owner", "?page=-1", "?page_size=-1"} {
		w := serveAccounts(t, svc, query)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", query, w.Body.String())
	}
}
