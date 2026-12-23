package model_price_ctr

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

	api "github.com/agentre-hub/agentre-server/internal/api/modelprice"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc/mock_model_price_svc"
)

func setup(t *testing.T) (*gin.Engine, *mock_model_price_svc.MockModelPriceSvc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	svc := mock_model_price_svc.NewMockModelPriceSvc(gomock.NewController(t))
	prev := model_price_svc.ModelPrice()
	model_price_svc.SetDefault(svc)
	t.Cleanup(func() { model_price_svc.SetDefault(prev) })

	tm := muxtest.NewTestMux()
	engine := tm.IRouter.(*gin.Engine)
	engine.Use(func(c *gin.Context) { ginctx.SetUserID(c, 7) })
	ctr := New()
	tm.Group("/").Bind(ctr.List, ctr.Preview, ctr.Clear)
	engine.PUT(api.Path, ctr.Save)
	return engine, svc
}

func serve(t *testing.T, engine *gin.Engine, method, path, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	var envelope struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), w.Body.String())
	out, err := json.Marshal(envelope)
	require.NoError(t, err)
	return w.Code, string(out)
}

func TestList(t *testing.T) {
	engine, svc := setup(t)
	free := usagekit.Rate(0)
	svc.EXPECT().List(gomock.Any(), int64(7)).Return([]model_price_svc.PriceGroup{{
		Provider: model_price_svc.Provider{Key: "relay", Name: "Relay"},
		Rows: []model_price_svc.PriceRow{
			{Name: "claude-*", Series: true, Covers: 2, Source: usagekit.SourceCustom, Clearable: true,
				Price: &usagekit.Price{Input: 1_500_000, Output: 7_000_000, CacheRead: &free}},
			{Name: "mystery", Source: usagekit.SourceUnpriced},
		},
	}}, nil)

	status, got := serve(t, engine, http.MethodGet, api.Path, "")

	assert.Equal(t, http.StatusOK, status)
	assert.JSONEq(t, `{"code":0,"data":{"groups":[{"provider":{"key":"relay","kind":"","name":"Relay"},"rows":[
		{"name":"claude-*","series":true,"covers":2,"source":"custom","priced_by":"","clearable":true,"after_clear":"",
			"price":{"input":1.5,"output":7,"cache_read":0,"cache_write_5m":null,"cache_write_1h":null}},
		{"name":"mystery","series":false,"covers":0,"source":"unpriced","priced_by":"","clearable":false,
			"after_clear":"","price":null}]}]}}`, got)
}

func TestList_GivenNothing_ThenGroupsIsAnEmptyList(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().List(gomock.Any(), int64(7)).Return(nil, nil)
	_, got := serve(t, engine, http.MethodGet, api.Path, "")
	assert.JSONEq(t, `{"code":0,"data":{"groups":[]}}`, got)
}

func TestPreview(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().PreviewSeries(gomock.Any(), model_price_svc.PreviewInput{
		UserID: 7, ProviderKey: "relay", Pattern: "gpt-*", Model: "gpt-6",
	}).Return(&model_price_svc.SeriesPreview{Applies: []string{"gpt-6"}, OwnPriced: []string{}, OtherSeries: []string{}}, nil)

	_, got := serve(t, engine, http.MethodGet, api.PreviewPath+"?provider_key=relay&pattern=gpt-*&model=gpt-6", "")

	assert.JSONEq(t, `{"code":0,"data":{"problem":"","applies":["gpt-6"],"own_priced":[],"other_series":[]}}`, got)
}

func TestSave_PassesTheFormThrough(t *testing.T) {
	engine, svc := setup(t)
	input, output, write := 1.0, 2.0, 0.5
	svc.EXPECT().Save(gomock.Any(), model_price_svc.SaveInput{
		UserID: 7, ProviderKey: "relay", Name: "gpt-*", Add: true,
		Price: usagekit.PriceDraft{Input: &input, Output: &output, CacheWrite5m: &write},
	}).Return(nil)

	status, _ := serve(t, engine, http.MethodPut, api.Path,
		`{"provider_key":"relay","name":"gpt-*","add":true,"input":1,"output":2,"cache_read":null,"cache_write_5m":0.5}`)

	assert.Equal(t, http.StatusOK, status)
}

// 每一种拒收都点名是哪个字段，用请求正文里的键名。
func TestSave_GivenInvalidInput_ThenNamesTheField(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().Save(gomock.Any(), gomock.Any()).Return(&usagekit.FieldError{
		Field: usagekit.FieldCacheWrite1h, Reason: usagekit.ReasonOutOfRange,
	})

	status, got := serve(t, engine, http.MethodPut, api.Path, `{"name":"m","input":1,"output":2}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.JSONEq(t, `{"code":31900,"data":{"errors":[{"field":"cache_write_1h","code":"out_of_range"}]}}`, got)

	// 不是数字的正文不到服务。
	status, got = serve(t, engine, http.MethodPut, api.Path, `{"name":"m","input":"abc"}`)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.JSONEq(t, `{"code":31900,"data":{"errors":[{"field":"input","code":"invalid"}]}}`, got)
}

func TestClear(t *testing.T) {
	engine, svc := setup(t)
	svc.EXPECT().Clear(gomock.Any(), int64(7), "relay", "gpt-*").Return(nil)

	status, _ := serve(t, engine, http.MethodDelete, api.Path+"?provider_key=relay&name=gpt-%2A", "")

	assert.Equal(t, http.StatusOK, status)
}
