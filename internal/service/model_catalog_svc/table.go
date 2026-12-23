package model_catalog_svc

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/model_catalog_repo"
)

// anyDay 早于一切生效日期：只关心「归谁管」而不关心哪一天时用它。
const anyDay = "0001-01-01"

// entry 是合并后的一项：内置资料、后台调整，以及由两者得出的当前值。
type entry struct {
	name    string
	vendor  string
	builtin *builtin.Entry                   // nil = 没有内置资料，是后台添加的
	row     *model_catalog_entity.Adjustment // nil = 后台没动过
	prices  []usagekit.DatedPrice            // 按生效日期从旧到新
	context ContextFact
}

func newEntry(b *builtin.Entry, row *model_catalog_entity.Adjustment) (entry, error) {
	e := entry{builtin: b, row: row}
	if b != nil {
		e.name, e.vendor = usagekit.Normalize(b.Name), b.Vendor
		e.prices = b.Prices
		e.context = ContextFact{Length: b.ContextLength, SourceURL: b.ContextSourceURL, CheckedOn: b.ContextCheckedOn}
	} else {
		e.name, e.vendor = row.Name, row.Vendor
	}
	if row != nil {
		prices, adjusted, err := row.PriceList()
		if err != nil {
			return entry{}, err
		}
		if adjusted {
			e.prices = prices
		}
		if row.ContextLength != nil {
			e.context = ContextFact{Length: *row.ContextLength, SourceURL: row.ContextSourceURL, CheckedOn: row.ContextCheckedOn}
		}
	}
	e.prices = sortedPrices(e.prices)
	return e, nil
}

func sortedPrices(prices []usagekit.DatedPrice) []usagekit.DatedPrice {
	return slices.SortedFunc(slices.Values(prices), func(a, b usagekit.DatedPrice) int {
		return cmp.Compare(a.EffectiveFrom, b.EffectiveFrom)
	})
}

func isSeries(name string) bool { return strings.Contains(name, "*") }

// version 是这一项的并发凭据。带上行 id：删掉再加回来的同名一项不会被旧凭据改到。
func (e *entry) version() string {
	if e.row == nil {
		return "0"
	}
	return fmt.Sprintf("%d.%d", e.row.ID, e.row.Version)
}

func (e *entry) model() usagekit.ModelEntry {
	return usagekit.ModelEntry{Name: e.name, Vendor: e.vendor, Prices: e.prices, ContextLength: e.context.Length}
}

func (e *entry) priceIndex(day string) int {
	return slices.IndexFunc(e.prices, func(p usagekit.DatedPrice) bool { return p.EffectiveFrom == day })
}

func (e *entry) view(today string) Entry {
	out := Entry{
		Name: e.name, Series: isSeries(e.name), Vendor: e.vendor, HasBuiltin: e.builtin != nil,
		PriceAdjusted:   e.row != nil && e.row.Prices != nil,
		ContextAdjusted: e.row != nil && e.row.ContextLength != nil,
		Context:         e.context, Version: e.version(),
		Prices: make([]PriceRecord, 0, len(e.prices)),
	}
	current, _ := priceOn(e.prices, today)
	for _, p := range slices.Backward(e.prices) {
		state := PricePast
		switch {
		case p.EffectiveFrom > today:
			state = PricePending
		case p.EffectiveFrom == current.EffectiveFrom:
			state = PriceCurrent
		}
		out.Prices = append(out.Prices, PriceRecord{DatedPrice: p, State: state})
	}
	return out
}

// priceOn 问 usagekit：只看这一张价格表，day 那天用的是哪一条（还没有生效的时是最早一条）。
func priceOn(prices []usagekit.DatedPrice, day string) (usagekit.DatedPrice, bool) {
	const probe = "probe"
	q := usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: probe, Prices: prices}}}.Price("", probe, day)
	if q.Source != usagekit.SourceOfficial {
		return usagekit.DatedPrice{}, false
	}
	i := slices.IndexFunc(prices, func(p usagekit.DatedPrice) bool { return p.EffectiveFrom == q.EffectiveFrom })
	return prices[i], true
}

// covers 问 usagekit：name 这一项（完整名或系列）管不管 model。
func covers(name, model string) bool {
	c := usagekit.Catalog{Models: []usagekit.ModelEntry{{Name: name, Prices: []usagekit.DatedPrice{{EffectiveFrom: anyDay}}}}}
	return c.Price("", model, anyDay).Source == usagekit.SourceOfficial
}

// table 是某一刻的整张表，按名称排好，次序与内置资料和行的先后无关。
type table struct {
	today   string
	entries []entry
}

// load 从库里读调整、叠在内置资料上。
func (s *catalogSvc) load(ctx context.Context) (*table, error) {
	rows, err := model_catalog_repo.Adjustment().ListAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("model_catalog_svc: read adjustments: %w", err)
	}
	byName := make(map[string]*model_catalog_entity.Adjustment, len(rows))
	for _, row := range rows {
		byName[row.Name] = row
	}
	t := &table{today: s.today()}
	add := func(b *builtin.Entry, row *model_catalog_entity.Adjustment) error {
		e, err := newEntry(b, row)
		t.entries = append(t.entries, e)
		return err
	}
	for i := range s.builtins {
		name := usagekit.Normalize(s.builtins[i].Name)
		if err := add(&s.builtins[i], byName[name]); err != nil {
			return nil, err
		}
		delete(byName, name)
	}
	for _, row := range byName {
		if err := add(nil, row); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(t.entries, func(a, b entry) int { return cmp.Compare(a.name, b.name) })
	return t, nil
}

// today 用活跃统计那一套日界：用量按它切天，生效日期也得按它比较。
func (s *catalogSvc) today() string {
	_, loc := activitystats.ServerZone()
	return s.now().In(loc).Format(time.DateOnly)
}

func (t *table) find(name string) *entry {
	name = usagekit.Normalize(name)
	for i := range t.entries {
		if t.entries[i].name == name {
			return &t.entries[i]
		}
	}
	return nil
}

// catalog 是计价与下发用的那一份：两样都没有的项不进去（客户端会因为它拒收整份）。
// without 非空时略去那一项。
func (t *table) catalog(without string) usagekit.Catalog {
	var c usagekit.Catalog
	for i := range t.entries {
		e := &t.entries[i]
		if e.name != without && (len(e.prices) > 0 || e.context.Length > 0) {
			c.Models = append(c.Models, e.model())
		}
	}
	return c
}

// affectedByDeleting 列出去掉 e 之后取值来源会变的模型。e 只要在某一天提供价格，就一定在
// 它最早的生效日、或者在谁都还没生效的时候提供，所以只看这两天。
func (t *table) affectedByDeleting(e *entry) []AffectedModel {
	before, after := t.catalog(""), t.catalog(e.name)
	var out []AffectedModel
	for i := range t.entries {
		model := t.entries[i].name
		if isSeries(model) || !covers(e.name, model) {
			continue
		}
		m := AffectedModel{Name: model}
		if len(e.prices) > 0 {
			m.PriceChanges = before.Price("", model, anyDay).Entry == e.name ||
				before.Price("", model, e.prices[0].EffectiveFrom).Entry == e.name
		}
		if match, ok := before.Context(model); ok {
			m.ContextChanges = match.Entry == e.name
		}
		if m.PriceChanges {
			m.PriceEntry = after.Price("", model, t.today).Entry
		}
		if m.ContextChanges {
			match, _ := after.Context(model)
			m.ContextEntry = match.Entry
		}
		if m.PriceChanges || m.ContextChanges {
			out = append(out, m)
		}
	}
	return out
}
