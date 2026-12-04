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

	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc/mock_admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

func serveAudit(t *testing.T, svc admin_svc.AdminSvc, query string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(admin_ctr.New(svc).Audit)
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/audit"+query, nil)
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

func auditSvc(t *testing.T) *mock_admin_svc.MockAdminSvc {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	return mock_admin_svc.NewMockAdminSvc(ctrl)
}

// Given 服务层交回一页记录；Then 每个字段按契约落到 JSON，detail 保持原样的 JSON。
func TestAudit_RendersItemsActorsAndDetail(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().AuditList(gomock.Any(), admin_svc.AuditQuery{
		ActorID: 7, Action: audit_svc.ActionBan, SinceMs: 1700000000000,
		Q: "bob", Page: 2, Size: 10,
	}).Return(admin_svc.AuditPage{
		Items: []admin_svc.AuditItem{{
			ID: 11, CreatedAt: 1700000000123, ActorID: 7, ActorName: "Ada",
			ActorEmail: "ada@example.com", Action: audit_svc.ActionBan,
			ObjectType: audit_svc.ObjectAccount, ObjectID: "42", ObjectName: "bob",
			IP: "203.0.113.9", Detail: json.RawMessage(`{"reason":"spam"}`),
		}},
		Total:  3,
		Actors: []admin_svc.AuditActor{{ID: 7, Name: "Ada"}},
	}, nil)

	w := serveAudit(t, svc,
		"?actor_id=7&action=ban&since_ms=1700000000000&q=bob&page=2&page_size=10")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Data struct {
			Items []struct {
				ID        int64 `json:"id"`
				CreatedAt int64 `json:"created_at"`
				Actor     struct {
					ID    int64  `json:"id"`
					Name  string `json:"name"`
					Email string `json:"email"`
				} `json:"actor"`
				Action string `json:"action"`
				Object struct {
					Type string `json:"type"`
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"object"`
				IP     string          `json:"ip"`
				Detail json.RawMessage `json:"detail"`
			} `json:"items"`
			Total  int64 `json:"total"`
			Actors []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"actors"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.Len(t, envelope.Data.Items, 1)
	item := envelope.Data.Items[0]
	assert.Equal(t, int64(11), item.ID)
	assert.Equal(t, int64(1700000000123), item.CreatedAt)
	assert.Equal(t, int64(7), item.Actor.ID)
	assert.Equal(t, "Ada", item.Actor.Name)
	assert.Equal(t, "ada@example.com", item.Actor.Email)
	assert.Equal(t, audit_svc.ActionBan, item.Action)
	assert.Equal(t, audit_svc.ObjectAccount, item.Object.Type)
	assert.Equal(t, "42", item.Object.ID)
	assert.Equal(t, "bob", item.Object.Name)
	assert.Equal(t, "203.0.113.9", item.IP)
	assert.JSONEq(t, `{"reason":"spam"}`, string(item.Detail))
	assert.Equal(t, int64(3), envelope.Data.Total)
	require.Len(t, envelope.Data.Actors, 1)
	assert.Equal(t, int64(7), envelope.Data.Actors[0].ID)
	assert.Equal(t, "Ada", envelope.Data.Actors[0].Name)
}

// 没有补充信息时 detail 是显式的 null（不是空对象、也不是缺字段），没有记录时两个
// 列表都是 [] 而不是 null。
func TestAudit_EmptyDetailIsNullAndEmptyListsAreArrays(t *testing.T) {
	svc := auditSvc(t)
	svc.EXPECT().AuditList(gomock.Any(), admin_svc.AuditQuery{}).
		Return(admin_svc.AuditPage{
			Items:  []admin_svc.AuditItem{{ID: 1, Action: audit_svc.ActionUnban}},
			Actors: []admin_svc.AuditActor{},
		}, nil)

	w := serveAudit(t, svc, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `"detail":null`)
	assert.Contains(t, body, `"actors":[]`)
}
