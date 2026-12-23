// Package model_price_ctr 把账号自定义单价接到控制台（规格 2026-12-22-token-usage「单价」）。
// 账号只从浏览器会话取。
package model_price_ctr

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/usagekit"

	api "github.com/agentre-hub/agentre-server/internal/api/modelprice"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc"
)

// maxBody 是一次保存的正文上限。
const maxBody = 16 << 10

// ModelPrice 的服务每次请求才取默认单例，测试因此可以随时换掉它。
type ModelPrice struct{}

func New() *ModelPrice { return &ModelPrice{} }

// List 是「单价」视图。
func (*ModelPrice) List(c *gin.Context, _ *api.ListRequest) (*api.ListResponse, error) {
	groups, err := model_price_svc.ModelPrice().List(c.Request.Context(), ginctx.UserID(c))
	if err != nil {
		return nil, err
	}
	out := &api.ListResponse{Groups: make([]api.Group, 0, len(groups))}
	for _, g := range groups {
		group := api.Group{
			Provider: api.Provider{Key: g.Provider.Key, Kind: g.Provider.Kind, Name: g.Provider.Name},
			Rows:     make([]api.Row, 0, len(g.Rows)),
		}
		for _, r := range g.Rows {
			group.Rows = append(group.Rows, api.Row{
				Name: r.Name, Series: r.Series, Covers: r.Covers, Source: string(r.Source), PricedBy: r.PricedBy,
				Price: price(r.Price), Clearable: r.Clearable, AfterClear: string(r.AfterClear),
			})
		}
		out.Groups = append(out.Groups, group)
	}
	return out, nil
}

func price(p *usagekit.Price) *api.Price {
	if p == nil {
		return nil
	}
	cell := func(r *usagekit.Rate) *float64 {
		if r == nil {
			return nil
		}
		v := r.Float64()
		return &v
	}
	return &api.Price{
		Input: p.Input.Float64(), Output: p.Output.Float64(), CacheRead: cell(p.CacheRead),
		CacheWrite5m: cell(p.CacheWrite5m), CacheWrite1h: cell(p.CacheWrite1h),
	}
}

// Preview 说明一个系列写法会管到谁。
func (*ModelPrice) Preview(c *gin.Context, req *api.PreviewRequest) (*api.PreviewResponse, error) {
	got, err := model_price_svc.ModelPrice().PreviewSeries(c.Request.Context(), model_price_svc.PreviewInput{
		UserID: ginctx.UserID(c), ProviderKey: req.ProviderKey, Pattern: req.Pattern, Model: req.Model,
	})
	if err != nil {
		return nil, err
	}
	return &api.PreviewResponse{
		Problem: string(got.Problem), Applies: got.Applies, OwnPriced: got.OwnPriced, OtherSeries: got.OtherSeries,
	}, nil
}

// Clear 恢复官方价。
func (*ModelPrice) Clear(c *gin.Context, req *api.ClearRequest) (*api.ClearResponse, error) {
	err := model_price_svc.ModelPrice().Clear(c.Request.Context(), ginctx.UserID(c), req.ProviderKey, req.Name)
	if err != nil {
		return nil, err
	}
	return &api.ClearResponse{}, nil
}

// fieldNames 把 usagekit 的字段名换成请求正文里的键；没列出的两边同名。
var fieldNames = map[usagekit.Field]string{
	usagekit.FieldCacheRead:    "cache_read",
	usagekit.FieldCacheWrite5m: "cache_write_5m",
	usagekit.FieldCacheWrite1h: "cache_write_1h",
}

// Save 保存一条单价；拒收时点名是哪个字段。
func (*ModelPrice) Save(c *gin.Context) {
	ctx := c.Request.Context()
	var req api.SaveRequest
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)).Decode(&req); err != nil {
		field := ""
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			field = typeErr.Field
		}
		invalid(c, field, "invalid")
		return
	}
	err := save(ctx, ginctx.UserID(c), &req)
	var fieldErr *usagekit.FieldError
	switch {
	case errors.As(err, &fieldErr):
		name, ok := fieldNames[fieldErr.Field]
		if !ok {
			name = string(fieldErr.Field)
		}
		invalid(c, name, string(fieldErr.Reason))
	case err != nil:
		logger.Ctx(ctx).Error("model_price_ctr: 保存单价失败", zap.Int64("userId", ginctx.UserID(c)), zap.Error(err))
		apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
	default:
		httputils.HandleResp(c, struct{}{})
	}
}

func save(ctx context.Context, userID int64, req *api.SaveRequest) error {
	return model_price_svc.ModelPrice().Save(ctx, model_price_svc.SaveInput{
		UserID: userID, ProviderKey: req.ProviderKey, Name: req.Name, Add: req.Add,
		Price: usagekit.PriceDraft{
			Input: req.Input, Output: req.Output, CacheRead: req.CacheRead,
			CacheWrite5m: req.CacheWrite5m, CacheWrite1h: req.CacheWrite1h,
		},
	})
}

func invalid(c *gin.Context, field, reason string) {
	apierr.AbortWithData(c, http.StatusBadRequest, code.ModelPriceInvalid,
		api.ErrorsData{Errors: []api.FieldError{{Field: field, Code: reason}}})
}
