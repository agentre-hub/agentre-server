package model_catalog_svc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// wireModels 换成下发的形状：厂商、来源与核对日期不下发。
func wireModels(models []usagekit.ModelEntry) []syncwire.ModelCatalogEntry {
	out := make([]syncwire.ModelCatalogEntry, 0, len(models))
	for _, m := range models {
		e := syncwire.ModelCatalogEntry{Name: m.Name, ContextLength: m.ContextLength}
		for _, p := range m.Prices {
			e.Prices = append(e.Prices, syncwire.ModelCatalogPrice{
				EffectiveFrom: p.EffectiveFrom,
				Input:         dollars(&p.Price.Input), Output: dollars(&p.Price.Output),
				CacheRead: dollars(p.Price.CacheRead), CacheWrite5m: dollars(p.Price.CacheWrite5m),
				CacheWrite1h: dollars(p.Price.CacheWrite1h),
			})
		}
		out = append(out, e)
	}
	return out
}

func dollars(r *usagekit.Rate) *float64 {
	if r == nil {
		return nil
	}
	v := r.Float64()
	return &v
}

// wireCatalog 编出整份下发内容。版本号是内容的摘要：表已按名称、价格已按日期排好，
// 各副本对同一份内容算出同一个值。
func wireCatalog(c usagekit.Catalog) (syncwire.ModelCatalog, error) {
	models := wireModels(c.Models)
	raw, err := json.Marshal(models)
	if err != nil {
		return syncwire.ModelCatalog{}, fmt.Errorf("model_catalog_svc: encode catalogue: %w", err)
	}
	sum := sha256.Sum256(raw)
	return syncwire.ModelCatalog{Revision: hex.EncodeToString(sum[:16]), Models: models}, nil
}
