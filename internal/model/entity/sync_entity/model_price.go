package sync_entity

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 自定义单价（kind=model_price，规格 2026-12-22-token-usage「单价」）的取值规则只在这里
// 落一次：设备上行与控制台保存都经它校验。规则本身归 usagekit，与桌面端同一份。

// NewModelPrice 校验一条单价，交回整理好的那一份（首尾空白已去掉）。不合法时返回
// *usagekit.FieldError，指出是哪个字段。
func NewModelPrice(providerKey, name string, draft usagekit.PriceDraft) (usagekit.CustomPrice, error) {
	name = strings.TrimSpace(name)
	key := usagekit.Normalize(name)
	if key == "" {
		return usagekit.CustomPrice{}, &usagekit.FieldError{Field: usagekit.FieldName, Reason: usagekit.ReasonRequired}
	}
	if strings.Contains(key, "*") {
		if err := usagekit.ValidatePattern(name); err != nil {
			return usagekit.CustomPrice{}, err
		}
	}
	price, err := usagekit.ValidatePrice(draft)
	if err != nil {
		return usagekit.CustomPrice{}, err
	}
	return usagekit.CustomPrice{ProviderKey: strings.TrimSpace(providerKey), Name: name, Price: price}, nil
}

// ParseModelPrice 按 NewModelPrice 的规则读一份 model_price 载荷。
func ParseModelPrice(payload []byte) (usagekit.CustomPrice, error) {
	// 不直接解进 syncwire.ModelPricePayload：它的输入与输出是值类型，缺席会变成 0 元。
	var p struct {
		ProviderKey  *string  `json:"provider_key"`
		Name         string   `json:"name"`
		Input        *float64 `json:"input"`
		Output       *float64 `json:"output"`
		CacheRead    *float64 `json:"cache_read"`
		CacheWrite5m *float64 `json:"cache_write_5m"`
		CacheWrite1h *float64 `json:"cache_write_1h"`
	}
	if err := json.Unmarshal(payload, &p); err != nil {
		return usagekit.CustomPrice{}, fmt.Errorf("decode model price payload: %w", err)
	}
	// 空串是「未绑定供应商」，缺席不是。
	if p.ProviderKey == nil {
		return usagekit.CustomPrice{}, syncwire.ErrPayloadMissingField
	}
	return NewModelPrice(*p.ProviderKey, p.Name, usagekit.PriceDraft{
		Input: p.Input, Output: p.Output,
		CacheRead: p.CacheRead, CacheWrite5m: p.CacheWrite5m, CacheWrite1h: p.CacheWrite1h,
	})
}

// ModelPriceKey 是一条单价在账号内的自然键（放在 scope_sync_id 列）。
func ModelPriceKey(providerKey, name string) string {
	return syncwire.ModelPriceKey(strings.TrimSpace(providerKey), usagekit.Normalize(name))
}
