package model_catalog_ctr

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

	"github.com/agentre-hub/agentre/pkg/usagekit"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"
)

// setup 装配列表与裸处理器，并让中间件把 7 号管理员放进请求上下文。
func setup(t *testing.T) (*gin.Engine, *mock_model_catalog_svc.MockModelCatalogSvc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctrl := gomock.NewController(t)
	users, admins := mock_user_repo.NewMockUserRepo(ctrl), mock_user_repo.NewMockAdminRepo(ctrl)
	user_repo.RegisterUser(users)
	user_repo.RegisterAdmin(admins)
	t.Cleanup(func() {
		user_repo.RegisterUser(nil)
		user_repo.RegisterAdmin(nil)
	})
	admins.EXPECT().IsAdmin(gomock.Any(), int64(7)).Return(true, nil).AnyTimes()
	users.EXPECT().Find(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, DisplayName: "Ada", Email: "ada@example.com"}, nil).AnyTimes()

	svc := mock_model_catalog_svc.NewMockModelCatalogSvc(ctrl)
	prev := model_catalog_svc.ModelCatalog()
	model_catalog_svc.SetDefault(svc)
	t.Cleanup(func() { model_catalog_svc.SetDefault(prev) })

	tm := muxtest.NewTestMux()
	engine := tm.IRouter.(*gin.Engine)
	engine.Use(func(c *gin.Context) { ginctx.SetUserID(c, 7) }, middleware.RequireAdmin())
	ctr := New()
	tm.Group("/").Bind(ctr.List)
	engine.GET(api.ModelNamePreviewPath, ctr.PreviewName)
	engine.POST(api.ModelCorrectPath, ctr.Correct)
	engine.POST(api.ModelDeletePath, ctr.Delete)
	return engine, svc
}

func serve(engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "203.0.113.9:4000"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

type envelope struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
}

func decode(t *testing.T, w *httptest.ResponseRecorder) envelope {
	t.Helper()
	var e envelope
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &e), w.Body.String())
	return e
}

// assertData 比整份 data：留空的缓存格与不知道的上下文长度都是显式的 null，列表不是 null。
func assertData(t *testing.T, w *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	assert.JSONEq(t, want, string(decode(t, w).Data))
}

var pricedEntry = model_catalog_svc.Entry{
	Name: "gpt-*-astra", Series: true, Vendor: "openai", HasBuiltin: true, PriceAdjusted: true, Version: "3.2",
	Prices: []model_catalog_svc.PriceRecord{{
		DatedPrice: usagekit.DatedPrice{EffectiveFrom: "2026-10-01", SourceURL: "https://e.com/p", CheckedOn: "2026-12-22",
			Price: usagekit.Price{Input: 75_000, Output: 0, CacheRead: new(usagekit.Rate)}},
		State: model_catalog_svc.PriceCurrent,
	}},
}

const pricedJSON = `{"name":"gpt-*-astra","series":true,"vendor":"openai","has_builtin":true,"price_adjusted":true,
	"context_adjusted":false,"context":null,"version":"3.2","prices":[{"effective_from":"2026-10-01","state":"current",
	"input":0.075,"output":0,"cache_read":0,"cache_write_5m":null,"cache_write_1h":null,
	"source_url":"https://e.com/p","checked_on":"2026-12-22"}]}`

func TestList(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().List(gomock.Any(), "gpt-6-astra").Return(&model_catalog_svc.List{
		Today: "2026-12-23", Entries: []model_catalog_svc.Entry{pricedEntry},
		Match: &model_catalog_svc.Match{Price: &model_catalog_svc.PriceMatch{
			Entry: "gpt-*-astra", Series: true, EffectiveFrom: "2026-10-01"}},
	}, nil)
	assertData(t, serve(engine, http.MethodGet, api.ModelsPath+"?q=gpt-6-astra", ""), http.StatusOK,
		`{"today":"2026-12-23","models":[`+pricedJSON+`],"match":{"context":null,
			"price":{"entry":"gpt-*-astra","series":true,"effective_from":"2026-10-01"}}}`)

	svc.EXPECT().List(gomock.Any(), "nothing").Return(&model_catalog_svc.List{Today: "2026-12-23"}, nil)
	assertData(t, serve(engine, http.MethodGet, api.ModelsPath+"?q=nothing", ""), http.StatusOK,
		`{"today":"2026-12-23","models":[],"match":null}`)
}

func TestPreviewName(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().PreviewName(gomock.Any(), "glm-*").Return(&model_catalog_svc.NamePreview{
		Name: "glm-*", Series: true, Models: []model_catalog_svc.SeriesModel{{Name: "glm-5", Vendor: "zhipu", OwnPrice: true, UsesContext: true}},
	}, nil)
	assertData(t, serve(engine, http.MethodGet, api.ModelNamePreviewPath+"?name=glm-*", ""), http.StatusOK,
		`{"name":"glm-*","series":true,"existing":"","models":[{"name":"glm-5","vendor":"zhipu",
			"own_price":true,"own_context":false,"uses_price":false,"uses_context":true}]}`)
}

func TestWrite_PassesTheFormAndTheActor(t *testing.T) {
	engine, svc := setup(t)
	input, output := 1.5, 4.4
	svc.EXPECT().Correct(gomock.Any(),
		model_catalog_svc.Actor{ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.9"},
		model_catalog_svc.CorrectInput{
			Target:        model_catalog_svc.Target{Name: "gpt-*-astra", Version: "3.1", DryRun: true},
			EffectiveFrom: "2026-09-01",
			Price: model_catalog_svc.PriceInput{EffectiveFrom: "2026-10-01", SourceURL: "https://e.com/p",
				Cells: usagekit.PriceDraft{Input: &input, Output: &output}},
		}).Return(&model_catalog_svc.Change{Entry: &pricedEntry, RecalculateFrom: "2026-09-01", RecalculatesEarlier: true}, nil)
	w := serve(engine, http.MethodPost, api.ModelCorrectPath, `{"name":"gpt-*-astra","version":"3.1","dry_run":true,
		"price_date":"2026-09-01","effective_from":"2026-10-01","input":1.5,"output":4.4,"cache_read":null,"source_url":"https://e.com/p"}`)
	assertData(t, w, http.StatusOK, `{"model":`+pricedJSON+`,"recalculate_from":"2026-09-01","recalculates_earlier":true,"affected_models":[]}`)

	svc.EXPECT().Delete(gomock.Any(), gomock.Any(), model_catalog_svc.Target{Name: "m-1", Version: "3.1"}).
		Return(&model_catalog_svc.Change{Affected: []model_catalog_svc.AffectedModel{{Name: "m-1", PriceChanges: true, PriceEntry: "m*"}}}, nil)
	w = serve(engine, http.MethodPost, api.ModelDeletePath, `{"name":"m-1","version":"3.1"}`)
	assertData(t, w, http.StatusOK, `{"model":null,"recalculate_from":"","recalculates_earlier":false,"affected_models":[
		{"name":"m-1","price_changes":true,"price_entry":"m*","context_changes":false,"context_entry":""}]}`)
}

// 每一种拒绝都有自己的业务码，并带上界面要用的那个事实。
func TestWrite_EachRefusalIsDistinct(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		want   string
	}{
		"字段不合法": {&model_catalog_svc.InvalidError{Fields: []usagekit.FieldError{
			{Field: usagekit.FieldCacheWrite1h, Reason: usagekit.ReasonOutOfRange},
			{Field: usagekit.FieldInput, Reason: usagekit.ReasonRequired},
			{Field: model_catalog_svc.FieldEffectiveFrom, Reason: model_catalog_svc.ReasonBeforeToday},
		}}, http.StatusBadRequest, `{"code":31410,"data":{"errors":[{"field":"cache_write_1h","code":"out_of_range"},
			{"field":"input","code":"required"},{"field":"effective_from","code":"before_today"}]}}`},
		"名称已存在":   {&model_catalog_svc.NameTakenError{Name: "glm-5"}, http.StatusConflict, `{"code":31411,"data":{"name":"glm-5"}}`},
		"这一天已有价格": {&model_catalog_svc.PriceExistsError{EffectiveFrom: "2026-10-01"}, http.StatusConflict, `{"code":31412,"data":{"effective_from":"2026-10-01"}}`},
		"别人先改了":   {model_catalog_svc.ErrConflict, http.StatusConflict, `{"code":31413,"data":null}`},
		"其它":      {assert.AnError, http.StatusInternalServerError, `{"code":30003,"data":null}`},
	} {
		t.Run(name, func(t *testing.T) {
			engine, svc := setup(t)
			svc.EXPECT().Correct(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, tc.err)
			w := serve(engine, http.MethodPost, api.ModelCorrectPath, `{}`)
			assert.Equal(t, tc.status, w.Code)
			got, err := json.Marshal(decode(t, w))
			require.NoError(t, err)
			assert.JSONEq(t, tc.want, string(got))
		})
	}
}

// 不是数字的单价点名那一格；正文整体解不开时没有字段可点名。两种都不到服务。
func TestWrite_GivenAnUndecodableBody_ThenNothingIsSaved(t *testing.T) {
	engine, _ := setup(t)
	w := serve(engine, http.MethodPost, api.ModelCorrectPath, `{"input":"abc"}`)
	assertData(t, w, http.StatusBadRequest, `{"errors":[{"field":"input","code":"invalid"}]}`)
	w = serve(engine, http.MethodPost, api.ModelCorrectPath, `{`)
	assertData(t, w, http.StatusBadRequest, `{"errors":[{"field":"","code":"invalid"}]}`)
}
