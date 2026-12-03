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

// serveDevices 装配真实的设备清单路由，并让中间件把一个管理员放进请求上下文。
func serveDevices(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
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
	).Bind(admin_ctr.New(svc).Devices)

	req := httptest.NewRequest(http.MethodGet, apiadmin.DevicesPath+query, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回一页设备；Then 查询参数按契约解析，响应字段与 JSON 名字逐一对上：
// 所属账号是嵌套对象，versions 是扁平数组，latest 带 known。
func TestDevices_ParsesQueryAndRendersRows(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Devices(gomock.Any(), admin_svc.DeviceQuery{
		Q: "studio", Kind: "desktop", Status: "online", Version: "0.9.5", Page: 2, Size: 10,
	}).Return(admin_svc.DevicePage{
		Items: []admin_svc.AdminDeviceItem{{
			ID: 3, Name: "工位机", Kind: "desktop", Platform: "darwin/arm64", Version: "0.9.5",
			Owner:      admin_svc.DeviceOwner{ID: 9, Name: "Bob", Email: "bob@example.com"},
			Online:     true,
			LastSeenAt: 500, CreatedAt: 100,
		}},
		Total:    7,
		Versions: []admin_svc.DeviceVersionCount{{Kind: "desktop", Version: "0.9.4", Count: 2}},
		Latest:   admin_svc.LatestRelease{Known: true, Version: "0.9.5"},
	}, nil)

	w := serveDevices(t, svc, "?q=studio&kind=desktop&status=online&version=0.9.5&page=2&page_size=10")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Items []struct {
				ID       int64  `json:"id"`
				Name     string `json:"name"`
				Kind     string `json:"kind"`
				Platform string `json:"platform"`
				Version  string `json:"version"`
				Owner    struct {
					ID    int64  `json:"id"`
					Name  string `json:"name"`
					Email string `json:"email"`
				} `json:"owner"`
				Online     bool  `json:"online"`
				LastSeenAt int64 `json:"last_seen_at"`
				CreatedAt  int64 `json:"created_at"`
			} `json:"items"`
			Total    int64 `json:"total"`
			Versions []struct {
				Kind    string `json:"kind"`
				Version string `json:"version"`
				Count   int64  `json:"count"`
			} `json:"versions"`
			Latest struct {
				Known   bool   `json:"known"`
				Version string `json:"version"`
			} `json:"latest"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	assert.Equal(t, int64(3), item.ID)
	assert.Equal(t, "工位机", item.Name)
	assert.Equal(t, "desktop", item.Kind)
	assert.Equal(t, "darwin/arm64", item.Platform)
	assert.Equal(t, "0.9.5", item.Version)
	assert.Equal(t, int64(9), item.Owner.ID)
	assert.Equal(t, "Bob", item.Owner.Name)
	assert.Equal(t, "bob@example.com", item.Owner.Email)
	assert.True(t, item.Online)
	assert.Equal(t, int64(500), item.LastSeenAt)
	assert.Equal(t, int64(100), item.CreatedAt)
	assert.Equal(t, int64(7), envelope.Data.Total)
	require.Len(t, envelope.Data.Versions, 1)
	assert.Equal(t, "0.9.4", envelope.Data.Versions[0].Version)
	assert.Equal(t, int64(2), envelope.Data.Versions[0].Count)
	assert.True(t, envelope.Data.Latest.Known)
	assert.Equal(t, "0.9.5", envelope.Data.Latest.Version)
}

// 没有结果时 items / versions 是 []，latest 是 known=false——不是 null。
func TestDevices_EmptyListsAreArrays(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Devices(gomock.Any(), admin_svc.DeviceQuery{}).
		Return(admin_svc.DevicePage{
			Items:    []admin_svc.AdminDeviceItem{},
			Versions: []admin_svc.DeviceVersionCount{},
		}, nil)

	w := serveDevices(t, svc, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `"items":[]`)
	assert.Contains(t, body, `"versions":[]`)
	assert.Contains(t, body, `"latest":{"known":false,"version":""}`)
}

// 只认识 desktop / agentred、online / offline：其它值当场 400，不拿一次注定空的结果
// 去打服务层。
func TestDevices_RejectsUnknownFilters(t *testing.T) {
	svc := auditSvc(t)

	for _, query := range []string{"?kind=cli", "?status=away", "?page=-1", "?page_size=-1"} {
		w := serveDevices(t, svc, query)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%s: %s", query, w.Body.String())
	}
}
