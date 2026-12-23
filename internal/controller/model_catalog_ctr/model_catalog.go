// Package model_catalog_ctr 把模型资料服务接到 HTTP：下发给桌面端与 agentred 的那一份，
// 以及管理后台「模型」页的列表与操作（规格 2026-12-22-token-usage）。
package model_catalog_ctr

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

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/api/modelcatalog"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/pkg/apierr"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
)

// maxBody 是一次写请求的正文上限：最长的一格是 2048 字符的来源网址。
const maxBody = 64 << 10

// ModelCatalog 的服务每次请求才取默认单例，测试因此可以随时换掉它。
type ModelCatalog struct{}

func New() *ModelCatalog { return &ModelCatalog{} }

// Read 下发当前的模型资料；谁能读由路由组决定。
func (*ModelCatalog) Read(ctx context.Context, req *modelcatalog.ReadRequest) (*modelcatalog.ReadResponse, error) {
	return model_catalog_svc.ModelCatalog().Read(ctx, req.Revision)
}

// List 是后台的模型列表。
func (*ModelCatalog) List(ctx context.Context, req *api.ModelsRequest) (*api.ModelsResponse, error) {
	list, err := model_catalog_svc.ModelCatalog().List(ctx, req.Q)
	if err != nil {
		return nil, err
	}
	out := &api.ModelsResponse{Today: list.Today, Models: make([]api.ModelItem, 0, len(list.Entries))}
	for i := range list.Entries {
		out.Models = append(out.Models, item(&list.Entries[i]))
	}
	if m := list.Match; m != nil {
		out.Match = &api.ModelMatch{}
		if m.Price != nil {
			out.Match.Price = &api.ModelPriceMatch{
				Entry: m.Price.Entry, Series: m.Price.Series, EffectiveFrom: m.Price.EffectiveFrom,
			}
		}
		if m.Context != nil {
			out.Match.Context = &api.ModelContextMatch{
				Entry: m.Context.Entry, Series: m.Context.Series, Length: m.Context.Length,
			}
		}
	}
	return out, nil
}

// PreviewName 检查一个准备添加的名称。
func (*ModelCatalog) PreviewName(c *gin.Context) {
	got, err := model_catalog_svc.ModelCatalog().PreviewName(c.Request.Context(), c.Query("name"))
	if err != nil {
		abort(c, err)
		return
	}
	out := &api.ModelNamePreviewResponse{
		Name: got.Name, Series: got.Series, Existing: got.Existing,
		Models: make([]api.ModelSeriesMember, 0, len(got.Models)),
	}
	for _, m := range got.Models {
		out.Models = append(out.Models, api.ModelSeriesMember{
			Name: m.Name, Vendor: m.Vendor, OwnPrice: m.OwnPrice, OwnContext: m.OwnContext,
			UsesPrice: m.UsesPrice, UsesContext: m.UsesContext,
		})
	}
	httputils.HandleResp(c, out)
}

func (*ModelCatalog) Add(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelAddRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().Add(ctx, actor, model_catalog_svc.AddInput{
			Name: req.Name, Vendor: req.Vendor, ContextLength: req.ContextLength,
			Price: price(req.ModelPriceForm), DryRun: req.DryRun,
		})
	})
}

func (*ModelCatalog) Reprice(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelRepriceRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().Reprice(ctx, actor, model_catalog_svc.RepriceInput{
			Target: target(req.ModelTarget), Price: price(req.ModelPriceForm),
		})
	})
}

func (*ModelCatalog) Correct(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelCorrectRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().Correct(ctx, actor, model_catalog_svc.CorrectInput{
			Target: target(req.ModelTarget), EffectiveFrom: req.PriceDate, Price: price(req.ModelPriceForm),
		})
	})
}

func (*ModelCatalog) DeletePrice(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelDeletePriceRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().DeletePrice(ctx, actor, model_catalog_svc.DeletePriceInput{
			Target: target(req.ModelTarget), EffectiveFrom: req.PriceDate,
		})
	})
}

func (*ModelCatalog) SetContext(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelContextRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().SetContext(ctx, actor, model_catalog_svc.ContextInput{
			Target: target(req.ModelTarget), ContextLength: req.ContextLength, SourceURL: req.SourceURL,
		})
	})
}

func (*ModelCatalog) Restore(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelRemoveRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().Restore(ctx, actor, target(req.ModelTarget))
	})
}

func (*ModelCatalog) Delete(c *gin.Context) {
	write(c, func(ctx context.Context, actor model_catalog_svc.Actor, req *api.ModelRemoveRequest) (*model_catalog_svc.Change, error) {
		return model_catalog_svc.ModelCatalog().Delete(ctx, actor, target(req.ModelTarget))
	})
}

// write 是每个写操作共用的外壳：取操作者、解正文、调服务、写信封。
func write[Req any](
	c *gin.Context, do func(context.Context, model_catalog_svc.Actor, *Req) (*model_catalog_svc.Change, error),
) {
	ctx := c.Request.Context()
	actor, ok := middleware.AdminActor(ctx)
	if !ok {
		// 路由组保证走到这里的请求都有操作者；没有就是装配错了，不能猜一个去写审计。
		logger.Ctx(ctx).Error("model_catalog_ctr: 请求上下文里没有管理员操作者")
		apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
		return
	}
	req := new(Req)
	if err := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)).Decode(req); err != nil {
		field := ""
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) {
			field = typeErr.Field
		}
		invalid(c, []api.ModelFieldError{{Field: field, Code: "invalid"}})
		return
	}
	got, err := do(ctx, model_catalog_svc.Actor{
		ID: actor.ID, Name: actor.Name, Email: actor.Email, IP: actor.IP,
	}, req)
	if err != nil {
		abort(c, err)
		return
	}
	out := &api.ModelChangeResponse{
		RecalculateFrom: got.RecalculateFrom, RecalculatesEarlier: got.RecalculatesEarlier,
		AffectedModels: make([]api.ModelAffected, 0, len(got.Affected)),
	}
	if got.Entry != nil {
		m := item(got.Entry)
		out.Model = &m
	}
	for _, a := range got.Affected {
		out.AffectedModels = append(out.AffectedModels, api.ModelAffected{
			Name: a.Name, PriceChanges: a.PriceChanges, PriceEntry: a.PriceEntry,
			ContextChanges: a.ContextChanges, ContextEntry: a.ContextEntry,
		})
	}
	httputils.HandleResp(c, out)
}

func target(in api.ModelTarget) model_catalog_svc.Target {
	return model_catalog_svc.Target{Name: in.Name, Version: in.Version, DryRun: in.DryRun}
}

func price(in api.ModelPriceForm) model_catalog_svc.PriceInput {
	return model_catalog_svc.PriceInput{
		EffectiveFrom: in.EffectiveFrom, SourceURL: in.SourceURL,
		Cells: usagekit.PriceDraft{
			Input: in.Input, Output: in.Output, CacheRead: in.CacheRead,
			CacheWrite5m: in.CacheWrite5m, CacheWrite1h: in.CacheWrite1h,
		},
	}
}

func item(e *model_catalog_svc.Entry) api.ModelItem {
	out := api.ModelItem{
		Name: e.Name, Series: e.Series, Vendor: e.Vendor, HasBuiltin: e.HasBuiltin,
		PriceAdjusted: e.PriceAdjusted, ContextAdjusted: e.ContextAdjusted, Version: e.Version,
		Prices: make([]api.ModelPrice, 0, len(e.Prices)),
	}
	if e.Context.Length > 0 {
		out.Context = &api.ModelContext{
			Length: e.Context.Length, SourceURL: e.Context.SourceURL, CheckedOn: e.Context.CheckedOn,
		}
	}
	for _, p := range e.Prices {
		out.Prices = append(out.Prices, api.ModelPrice{
			EffectiveFrom: p.EffectiveFrom, State: string(p.State),
			Input: p.Price.Input, Output: p.Price.Output, CacheRead: p.Price.CacheRead,
			CacheWrite5m: p.Price.CacheWrite5m, CacheWrite1h: p.Price.CacheWrite1h,
			SourceURL: p.SourceURL, CheckedOn: p.CheckedOn,
		})
	}
	return out
}

// fieldNames 把 usagekit 的字段名换成请求正文里的键；没列出的两边同名。
var fieldNames = map[usagekit.Field]string{
	usagekit.FieldCacheRead:              "cache_read",
	usagekit.FieldCacheWrite5m:           "cache_write_5m",
	usagekit.FieldCacheWrite1h:           "cache_write_1h",
	usagekit.FieldContextLength:          "context_length",
	model_catalog_svc.FieldEffectiveFrom: "effective_from",
	model_catalog_svc.FieldSourceURL:     "source_url",
	model_catalog_svc.FieldPriceDate:     "price_date",
}

func invalid(c *gin.Context, errs []api.ModelFieldError) {
	apierr.AbortWithData(c, http.StatusBadRequest, code.AdminModelInvalid, api.ModelErrorsData{Errors: errs})
}

// abort 把服务的拒绝翻成各自的业务码，其余是 500。
func abort(c *gin.Context, err error) {
	var (
		fields      *model_catalog_svc.InvalidError
		taken       *model_catalog_svc.NameTakenError
		priceExists *model_catalog_svc.PriceExistsError
	)
	switch {
	case errors.As(err, &fields):
		out := make([]api.ModelFieldError, 0, len(fields.Fields))
		for _, f := range fields.Fields {
			name, ok := fieldNames[f.Field]
			if !ok {
				name = string(f.Field)
			}
			out = append(out, api.ModelFieldError{Field: name, Code: string(f.Reason)})
		}
		invalid(c, out)
	case errors.As(err, &taken):
		apierr.AbortWithData(c, http.StatusConflict, code.AdminModelExists, api.ModelExistsData{Name: taken.Name})
	case errors.As(err, &priceExists):
		apierr.AbortWithData(c, http.StatusConflict, code.AdminModelPriceExists,
			api.ModelPriceExistsData{EffectiveFrom: priceExists.EffectiveFrom})
	case errors.Is(err, model_catalog_svc.ErrConflict):
		apierr.Abort(c, http.StatusConflict, code.AdminModelConflict)
	default:
		logger.Ctx(c.Request.Context()).Error("模型资料的后台请求失败",
			zap.String("path", c.FullPath()), zap.Error(err))
		apierr.Abort(c, http.StatusInternalServerError, code.ServerError)
	}
}
