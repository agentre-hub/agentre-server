package admin_ctr_test

import (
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

	apiadmin "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/controller/admin_ctr"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc/mock_admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
)

func settingsSvc(t *testing.T) *mock_admin_svc.MockAdminSvc {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	return mock_admin_svc.NewMockAdminSvc(ctrl)
}

// serveSettings 装配真实的读路由；操作者不由这里注入——读端点不需要它。
func serveSettings(t *testing.T, svc admin_svc.AdminSvc, xff string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tm := muxtest.NewTestMux()
	tm.Group("/").Bind(admin_ctr.New(svc).Settings)

	req := httptest.NewRequest(http.MethodGet, apiadmin.SettingsPath, nil)
	req.RemoteAddr = "203.0.113.9:41234"
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	tm.IRouter.(*gin.Engine).ServeHTTP(w, req)
	return w
}

// serveSave 装配真实的写路由，并让中间件把一个管理员放进请求上下文：操作者只从
// middleware.AdminActor 取，测试里没有别的口子能塞进去。
func serveSave(t *testing.T, svc admin_svc.AdminSvc, body string) *httptest.ResponseRecorder {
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
	engine := gin.New()
	engine.Use(func(c *gin.Context) {
		ginctx.SetUserID(c, 7)
		c.Next()
	}, middleware.RequireAdmin())
	engine.PUT(apiadmin.SettingsPath, admin_ctr.New(svc).SaveSettings)

	req := httptest.NewRequest(http.MethodPut, apiadmin.SettingsPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// Given 两节设置各有当前值与缺省值；Then data 就是 {values, defaults, request}，其中
// remote 是这一端的 TCP 地址（不是转发头里的客户端地址），xff 是请求头原文。
func TestSettings_RendersValuesDefaultsAndThisRequestSource(t *testing.T) {
	cur := runtimesettings.Defaults()
	cur.PasskeyMax = 4
	cur.ReleaseEnabled = true
	prev := runtimesettings.Current()
	runtimesettings.Set(cur)
	t.Cleanup(func() { runtimesettings.Set(prev) })

	svc := settingsSvc(t)
	svc.EXPECT().Settings(gomock.Any()).Return(admin_svc.SettingsView{
		Values:   runtimesettings.AllSectionsJSON(cur),
		Defaults: runtimesettings.AllSectionsJSON(runtimesettings.Defaults()),
	})

	w := serveSettings(t, svc, "198.51.100.7, 10.0.0.1")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Values   map[string]json.RawMessage `json:"values"`
			Defaults map[string]json.RawMessage `json:"defaults"`
			Request  struct {
				Remote string `json:"remote"`
				XFF    string `json:"xff"`
			} `json:"request"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, 0, envelope.Code, w.Body.String())
	assert.Equal(t, runtimesettings.AllSectionsJSON(cur), envelope.Data.Values)
	assert.Equal(t, runtimesettings.AllSectionsJSON(runtimesettings.Defaults()), envelope.Data.Defaults)
	assert.Equal(t, "203.0.113.9", envelope.Data.Request.Remote,
		"remote 必须是实际连上来的那一端，不是 X-Forwarded-For 里的客户端地址")
	assert.Equal(t, "198.51.100.7, 10.0.0.1", envelope.Data.Request.XFF,
		"xff 是请求头原文，拆分与取舍交给填设置的人")
}

// 没有 X-Forwarded-For 时 xff 是空串（键在、值是 ""），不是 null、也不是缺字段。
func TestSettings_GivenNoForwardedFor_ThenXffIsAnEmptyString(t *testing.T) {
	svc := settingsSvc(t)
	svc.EXPECT().Settings(gomock.Any()).Return(admin_svc.SettingsView{
		Values:   runtimesettings.AllSectionsJSON(runtimesettings.Current()),
		Defaults: runtimesettings.AllSectionsJSON(runtimesettings.Defaults()),
	})

	w := serveSettings(t, svc, "")

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Data struct {
			Request map[string]any `json:"request"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "", body.Data.Request["xff"])
	assert.Equal(t, "203.0.113.9", body.Data.Request["remote"])
}

// Given 一次合法保存；Then 操作者取自中间件、分节与原始 JSON 原样交给服务层，回的是
// 保存后该分节的 values。
func TestSaveSettings_SavesTheSectionAndReturnsItsValues(t *testing.T) {
	svc := settingsSvc(t)
	svc.EXPECT().SaveSettings(gomock.Any(),
		setting_svc.Actor{ID: 7, Name: "Ada", Email: "ada@example.com", IP: "192.0.2.1"},
		runtimesettings.SectionAuth, json.RawMessage(`{"passkey_max":4}`),
	).Return(admin_svc.SettingsSave{Values: json.RawMessage(`{"passkey_max":4,"session_ttl":1209600}`)}, nil)

	w := serveSave(t, svc, `{"section":"auth","values":{"passkey_max":4}}`)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Values json.RawMessage `json:"values"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, 0, envelope.Code, w.Body.String())
	assert.JSONEq(t, `{"passkey_max":4,"session_ttl":1209600}`, string(envelope.Data.Values))
}

// Given 字段校验失败；Then 400 + 新业务码 + data.errors 逐字段，响应里没有 values。
func TestSaveSettings_GivenFieldErrors_Then400WithErrorsData(t *testing.T) {
	svc := settingsSvc(t)
	svc.EXPECT().SaveSettings(gomock.Any(), gomock.Any(), runtimesettings.SectionAuth, gomock.Any()).
		Return(admin_svc.SettingsSave{Errors: []runtimesettings.FieldError{
			{Field: "session_ttl", Code: runtimesettings.CodeOutOfRange},
			{Field: "access_ttl", Code: runtimesettings.CodeMustBeLessThan},
		}}, nil)

	w := serveSave(t, svc, `{"section":"auth","values":{"session_ttl":1}}`)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var envelope struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			Errors []runtimesettings.FieldError `json:"errors"`
			Values json.RawMessage              `json:"values"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, code.AdminSettingsInvalid, envelope.Code)
	assert.NotEmpty(t, envelope.Msg, "msg 必须译过，前端直接展示它")
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: "session_ttl", Code: runtimesettings.CodeOutOfRange},
		{Field: "access_ttl", Code: runtimesettings.CodeMustBeLessThan},
	}, envelope.Data.Errors)
	assert.Empty(t, envelope.Data.Values)
}

// 不认识的分节同样是 400 + 新业务码，并且错误点名的就是那个分节。
func TestSaveSettings_GivenUnknownSection_Then400WithAnErrorForIt(t *testing.T) {
	svc := settingsSvc(t)
	svc.EXPECT().SaveSettings(gomock.Any(), gomock.Any(), "nope", gomock.Any()).
		Return(admin_svc.SettingsSave{Errors: []runtimesettings.FieldError{
			{Field: "nope", Code: runtimesettings.CodeUnknownSection},
		}}, nil)

	w := serveSave(t, svc, `{"section":"nope","values":{}}`)

	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Errors []runtimesettings.FieldError `json:"errors"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, code.AdminSettingsInvalid, envelope.Code)
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: "nope", Code: runtimesettings.CodeUnknownSection},
	}, envelope.Data.Errors)
}

// 请求体少了 section / values 时当场报 400，不拿一次必然失败的保存去打设置服务。
func TestSaveSettings_GivenAnIncompleteBody_Then400WithoutCallingTheService(t *testing.T) {
	for _, c := range []struct {
		name, body, field string
	}{
		{"没有 section", `{"values":{}}`, "section"},
		{"没有 values", `{"section":"auth"}`, "values"},
		{"正文不是对象", `[]`, ""},
		{"正文不是 JSON", `{`, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			svc := settingsSvc(t)

			w := serveSave(t, svc, c.body)

			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var envelope struct {
				Code int `json:"code"`
				Data struct {
					Errors []runtimesettings.FieldError `json:"errors"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
			assert.Equal(t, code.AdminSettingsInvalid, envelope.Code)
			require.Len(t, envelope.Data.Errors, 1)
			assert.Equal(t, c.field, envelope.Data.Errors[0].Field)
			assert.Equal(t, runtimesettings.CodeInvalid, envelope.Data.Errors[0].Code)
		})
	}
}

// Given 落库出错；Then 500 + 服务器错误码，细节不外泄。
func TestSaveSettings_GivenAStoreError_Then500(t *testing.T) {
	svc := settingsSvc(t)
	svc.EXPECT().SaveSettings(gomock.Any(), gomock.Any(), runtimesettings.SectionAuth, gomock.Any()).
		Return(admin_svc.SettingsSave{}, assert.AnError)

	w := serveSave(t, svc, `{"section":"auth","values":{}}`)

	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	var envelope struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	assert.Equal(t, code.ServerError, envelope.Code)
	assert.NotContains(t, w.Body.String(), assert.AnError.Error(), "内部错误细节不能出现在响应里")
	assert.JSONEq(t, `null`, string(envelope.Data))
}
