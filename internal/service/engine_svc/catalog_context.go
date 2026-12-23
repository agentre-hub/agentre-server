package engine_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
)

// ContextWindows 按模型名查模型资料里的上下文长度；资料里没有的名字不在答复里（不猜）。
// 匹配规则（完整名、系列、[1m]）归 usagekit，浏览器不自己匹配。
func ContextWindows(ctx context.Context, models []string) (map[string]int, error) {
	catalog, err := model_catalog_svc.ModelCatalog().Current(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	for _, model := range models {
		if model == "" {
			continue
		}
		if found, ok := catalog.Context(model); ok {
			out[model] = found.Length
		}
	}
	return out, nil
}

// addCatalogContext 给控制台视图补上每个模型在资料里的长度。原样存的 ContextWindow 不动
// （空 = 跟随）；下发给执行端的快照与租约不经这里，由执行端拿自己的资料解析。
//
// 资料读不出来只少一个占位数字，不该让供应商列表或一次已提交的写入失败。
func addCatalogContext(ctx context.Context, views ...*ProviderView) {
	var names []string
	for _, v := range views {
		for _, m := range v.Models {
			names = append(names, m.ModelID)
		}
	}
	if len(names) == 0 {
		return
	}
	lengths, err := ContextWindows(ctx, names)
	if err != nil {
		logger.Ctx(ctx).Warn("engine_svc: read model catalog for context windows failed", zap.Error(err))
		return
	}
	for _, v := range views {
		for i := range v.Models {
			v.Models[i].CatalogContextWindow = int64(lengths[v.Models[i].ModelID])
		}
	}
}
