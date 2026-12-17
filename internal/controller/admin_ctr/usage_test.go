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
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// serveUsage 装配真实的读路由（管理员上下文由用例直接给出）。
func serveUsage(t *testing.T, svc admin_svc.AdminSvc) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(admin_ctr.New(svc).Usage)
	req := httptest.NewRequest(http.MethodGet, apiadmin.UsagePath, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// Given 服务层交回合计与排行；Then 每个字段按契约落到 JSON，top 是数组。
func TestUsage_RendersTotalsAndTop(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Usage(gomock.Any()).Return(admin_svc.UsageView{
		ComputedAt:        1700000000123,
		SyncBytes:         3000,
		SavedSessions:     2,
		SavedSessionBytes: 1200,
		GitBytes:          800,
		TotalBytes:        5000,
		Top: []admin_svc.UsageAccount{{
			Account:           admin_svc.UsageIdentity{ID: 9, Name: "Bob", Email: "bob@example.com"},
			SyncBytes:         2000,
			SavedSessions:     2,
			SavedSessionBytes: 700,
			GitBytes:          600,
			TotalBytes:        3300,
		}},
	}, nil)

	w := serveUsage(t, svc)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			ComputedAt        int64 `json:"computed_at"`
			SyncBytes         int64 `json:"sync_bytes"`
			SavedSessions     int64 `json:"saved_sessions"`
			SavedSessionBytes int64 `json:"saved_session_bytes"`
			GitBytes          int64 `json:"git_bytes"`
			TotalBytes        int64 `json:"total_bytes"`
			Top               []struct {
				Account struct {
					ID    int64  `json:"id"`
					Name  string `json:"name"`
					Email string `json:"email"`
				} `json:"account"`
				SyncBytes         int64 `json:"sync_bytes"`
				SavedSessions     int64 `json:"saved_sessions"`
				SavedSessionBytes int64 `json:"saved_session_bytes"`
				GitBytes          int64 `json:"git_bytes"`
				TotalBytes        int64 `json:"total_bytes"`
			} `json:"top"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, int64(1700000000123), envelope.Data.ComputedAt)
	assert.Equal(t, int64(3000), envelope.Data.SyncBytes)
	assert.Equal(t, int64(2), envelope.Data.SavedSessions)
	assert.Equal(t, int64(1200), envelope.Data.SavedSessionBytes)
	assert.Equal(t, int64(800), envelope.Data.GitBytes)
	assert.Equal(t, int64(5000), envelope.Data.TotalBytes)
	require.Len(t, envelope.Data.Top, 1)
	top := envelope.Data.Top[0]
	assert.Equal(t, int64(9), top.Account.ID)
	assert.Equal(t, "Bob", top.Account.Name)
	assert.Equal(t, "bob@example.com", top.Account.Email)
	assert.Equal(t, int64(2000), top.SyncBytes)
	assert.Equal(t, int64(2), top.SavedSessions)
	assert.Equal(t, int64(700), top.SavedSessionBytes)
	assert.Equal(t, int64(600), top.GitBytes)
	assert.Equal(t, int64(3300), top.TotalBytes)
}

// 没有账号占用时 top 是 [] 而不是 null。
func TestUsage_EmptyTopIsArray(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().Usage(gomock.Any()).Return(admin_svc.UsageView{}, nil)

	w := serveUsage(t, svc)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"top":[]`)
}
