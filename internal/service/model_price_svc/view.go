package model_price_svc

// 「单价」视图的组装，与桌面端同一套口径（agentre usage_view_svc/prices.go）：匹配与取价全部
// 经 usagekit，浏览器拿到的是结果，自己不做匹配。

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
)

// 一组供应商的种类。
const (
	// ProviderNone 是没绑定供应商的那一组。
	ProviderNone = "none"
	// ProviderDeleted 是账号里已经没有的供应商。
	ProviderDeleted = "deleted"
)

// Provider 是单价里一组的身份；现存的供应商 Kind 为空。
type Provider struct {
	Key  string
	Kind string
	Name string
}

// PriceGroup 是一家供应商的单价：自定义的系列在前，其后是模型。
type PriceGroup struct {
	Provider Provider
	Rows     []PriceRow
}

// PriceRow 是一个模型，或一条自定义的系列价。
type PriceRow struct {
	// Name 是整理后的模型名，或系列的写法；保存与清除都用它。
	Name   string
	Series bool
	// Covers 是本组按这条系列计价的模型数，只有系列行填。
	Covers int
	Source usagekit.Source
	// PricedBy 是模型按系列计价时那条系列的写法。
	PricedBy string
	// Price 是今天生效的单价，未定价时为空。
	Price *usagekit.Price
	// Clearable 表示这一行自己就是一条自定义单价。
	Clearable bool
	// AfterClear 是可清除的模型行清除之后落到的来源。
	AfterClear usagekit.Source
}

// PreviewInput 问一个还没保存的系列写法会管到谁。
type PreviewInput struct {
	UserID      int64
	ProviderKey string
	Pattern     string
	// Model 是正在编辑的那个模型，列表里没有它也算进本组。
	Model string
}

// SeriesPreview 是预览结果，三个名单都只含本组的模型。
type SeriesPreview struct {
	// Problem 是不能保存的原因，空 = 可以。
	Problem usagekit.Reason
	// Applies 会用上这个价格。
	Applies []string
	// OwnPriced 符合写法，但单独定过价。
	OwnPriced []string
	// OtherSeries 符合写法，但按另一条更具体的系列计价。
	OtherSeries []string
}

// liveProvider 是账号里现存的一家供应商，只读得出名字与模型——载荷里的 key 是密文，这里不碰。
type liveProvider struct {
	key, name  string
	createtime int64
	models     []string // 已启用的
}

// modelSet 是 provider_key → 整理后的模型名。
type modelSet map[string]map[string]struct{}

func (m modelSet) add(provider, model string) {
	if m[provider] == nil {
		m[provider] = map[string]struct{}{}
	}
	if name := usagekit.Normalize(model); name != "" {
		m[provider][name] = struct{}{}
	}
}

// account 是组装视图要的账号数据。
type account struct {
	custom []usagekit.CustomPrice
	// providers 按建立先后。
	providers []liveProvider
	// models 是各家用过的、已启用的，以及单独定过价的模型。
	models modelSet
}

func loadAccount(ctx context.Context, userID int64) (*account, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID,
		[]string{syncwire.KindLLMProvider, syncwire.KindModelPrice})
	if err != nil {
		return nil, err
	}
	out := &account{custom: customPrices(ctx, userID, rows), providers: liveProviders(rows), models: modelSet{}}
	used, err := activity_repo.TokenDaily().ListUsedModels(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, b := range used {
		out.models.add(b.ProviderKey, b.ModelKey)
	}
	for _, p := range out.providers {
		for _, m := range p.models {
			out.models.add(p.key, m)
		}
	}
	for _, p := range out.custom {
		if isSeries(p.Name) {
			out.models.add(p.ProviderKey, "") // 只有系列价的供应商也要有这一组
		} else {
			out.models.add(p.ProviderKey, p.Name)
		}
	}
	return out, nil
}

func liveProviders(rows []*sync_entity.SyncObject) []liveProvider {
	var out []liveProvider
	for _, row := range rows {
		if row.Kind != syncwire.KindLLMProvider {
			continue
		}
		var p struct {
			Name   string                      `json:"name"`
			Models []syncwire.LLMProviderModel `json:"models"`
		}
		// 解不开的载荷仍算现存的供应商，只是没有名字与模型。
		_ = json.Unmarshal([]byte(row.Payload), &p)
		live := liveProvider{key: row.SyncID, name: p.Name, createtime: row.Createtime}
		for _, m := range p.Models {
			if m.Enabled {
				live.models = append(live.models, m.ModelID)
			}
		}
		out = append(out, live)
	}
	slices.SortFunc(out, func(a, b liveProvider) int {
		return cmp.Or(cmp.Compare(a.createtime, b.createtime), cmp.Compare(a.key, b.key))
	})
	return out
}

// position 是供应商在现存名单里的位置，不在其中时为 len。
func (a *account) position(key string) int {
	if i := slices.IndexFunc(a.providers, func(p liveProvider) bool { return p.key == key }); i >= 0 {
		return i
	}
	return len(a.providers)
}

func (a *account) provider(key string) Provider {
	if key == "" {
		return Provider{Kind: ProviderNone}
	}
	if i := a.position(key); i < len(a.providers) {
		return Provider{Key: key, Name: a.providers[i].name}
	}
	return Provider{Key: key, Kind: ProviderDeleted}
}

func (s *modelPriceSvc) List(ctx context.Context, userID int64) ([]PriceGroup, error) {
	acct, err := loadAccount(ctx, userID)
	if err != nil {
		return nil, err
	}
	catalog, err := model_catalog_svc.ModelCatalog().Current(ctx)
	if err != nil {
		return nil, err
	}
	_, loc := activitystats.ServerZone()
	today := s.now().In(loc).Format(time.DateOnly)
	out := make([]PriceGroup, 0, len(acct.models))
	for key, names := range acct.models {
		// catalog 是这一轮的副本：资料本身是共享的只读内容，自定义价只设在副本上。
		own := catalog
		own.Custom = ownPrices(acct.custom, key)
		if rows := priceRows(own, key, names, today); len(rows) > 0 {
			out = append(out, PriceGroup{Provider: acct.provider(key), Rows: rows})
		}
	}
	// 现存的按建立先后，已删除的在后，未绑定的排最后。
	unbound := func(p Provider) int {
		if p.Kind == ProviderNone {
			return 1
		}
		return 0
	}
	slices.SortFunc(out, func(a, b PriceGroup) int {
		return cmp.Or(
			cmp.Compare(unbound(a.Provider), unbound(b.Provider)),
			cmp.Compare(acct.position(a.Provider.Key), acct.position(b.Provider.Key)),
			cmp.Compare(a.Provider.Key, b.Provider.Key),
		)
	})
	return out, nil
}

// isSeries 看整理后的名字：厂商前缀里的 * 不算，那是一个普通模型名。
func isSeries(name string) bool { return strings.Contains(usagekit.Normalize(name), "*") }

// ownPrices 是一家供应商的自定义单价。
func ownPrices(custom []usagekit.CustomPrice, provider string) []usagekit.CustomPrice {
	return slices.DeleteFunc(slices.Clone(custom), func(p usagekit.CustomPrice) bool { return p.ProviderKey != provider })
}

// priceRows 要求 catalog.Custom 只含这家供应商的自定义价。
func priceRows(catalog usagekit.Catalog, provider string, names map[string]struct{}, today string) []PriceRow {
	covers := map[string]int{}
	models := make([]PriceRow, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		quote := catalog.Price(provider, name, today)
		row := PriceRow{Name: name, Source: quote.Source}
		if quote.Series {
			row.PricedBy = quote.Entry
		}
		if quote.Source != usagekit.SourceUnpriced {
			row.Price = &quote.Price
		}
		if quote.Source == usagekit.SourceCustom {
			if quote.Series {
				covers[quote.Entry]++
			} else {
				without := catalog
				without.Custom = slices.DeleteFunc(slices.Clone(catalog.Custom), func(p usagekit.CustomPrice) bool {
					return usagekit.Normalize(p.Name) == name
				})
				row.Clearable = true
				row.AfterClear = without.Price(provider, name, today).Source
			}
		}
		models = append(models, row)
	}
	var series []PriceRow
	for _, p := range catalog.Custom { // 已按名字排好
		if isSeries(p.Name) {
			series = append(series, PriceRow{
				Name: p.Name, Series: true, Covers: covers[p.Name], Source: usagekit.SourceCustom,
				Price: &p.Price, Clearable: true,
			})
		}
	}
	return append(series, models...)
}

func (s *modelPriceSvc) PreviewSeries(ctx context.Context, in PreviewInput) (*SeriesPreview, error) {
	out := &SeriesPreview{Applies: []string{}, OwnPriced: []string{}, OtherSeries: []string{}}
	var invalid *usagekit.FieldError
	if err := usagekit.ValidatePattern(in.Pattern); errors.As(err, &invalid) {
		out.Problem = invalid.Reason
		return out, nil
	}
	acct, err := loadAccount(ctx, in.UserID)
	if err != nil {
		return nil, err
	}
	provider := strings.TrimSpace(in.ProviderKey)
	own := ownPrices(acct.custom, provider)
	key := usagekit.Normalize(in.Pattern)
	if slices.ContainsFunc(own, func(p usagekit.CustomPrice) bool { return usagekit.Normalize(p.Name) == key }) {
		out.Problem = ReasonDuplicate
		return out, nil
	}
	acct.models.add(provider, in.Model)
	// 当作已经存下来去取价，结果就是保存之后的归属。
	candidate := usagekit.CustomPrice{ProviderKey: provider, Name: key}
	alone := usagekit.Catalog{Custom: []usagekit.CustomPrice{candidate}}
	saved := usagekit.Catalog{Custom: append(own, candidate)}
	for _, name := range slices.Sorted(maps.Keys(acct.models[provider])) {
		if alone.Price(provider, name, "").Source != usagekit.SourceCustom {
			continue // 不符合这个写法
		}
		switch quote := saved.Price(provider, name, ""); {
		case !quote.Series:
			out.OwnPriced = append(out.OwnPriced, name)
		case quote.Entry != key:
			out.OtherSeries = append(out.OtherSeries, name)
		default:
			out.Applies = append(out.Applies, name)
		}
	}
	return out, nil
}
