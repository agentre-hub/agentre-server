package usage_svc

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc"
)

const monthLayout = "2006-01"

func monthOf(day string) string { return day[:len(monthLayout)] }

func (s *usageSvc) Bill(ctx context.Context, userID int64, month string) (*syncwire.UsageBillAnswer, error) {
	today := s.today()
	month = cmp.Or(month, monthOf(today))
	start, err := time.Parse(monthLayout, month)
	if err != nil || month > monthOf(today) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	from := start.Format(time.DateOnly)
	to := min(start.AddDate(0, 1, -1).Format(time.DateOnly), today)

	var (
		first   string
		rows    []*activity_entity.TokenDailyBucket
		cursors []*activity_entity.TokenCursor
	)
	enabled, err := snapshot(ctx, userID, func(ctx context.Context) (err error) {
		tokens := activity_repo.TokenDaily()
		if first, err = tokens.FirstDay(ctx, activity_repo.DailyQuery{UserID: userID, ToDay: today}); err != nil {
			return err
		}
		// 金额要逐天、逐供应商、逐模型取价，再归到每个排行，所以这些维度一个都不能先合掉。
		if rows, err = sumByDims(ctx, activity_repo.DailyQuery{UserID: userID, FromDay: from, ToDay: to},
			activity_repo.DimDay, activity_repo.DimProvider, activity_repo.DimModel,
			activity_repo.DimAgent, activity_repo.DimProject, activity_repo.DimMachine); err != nil {
			return err
		}
		cursors, err = tokens.ListCursors(ctx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		return &syncwire.UsageBillAnswer{Status: syncwire.UsageNotEnabled}, nil
	}
	refresh(ctx, userID)

	names, err := loadDirectory(ctx, userID)
	if err != nil {
		return nil, err
	}
	machines, err := loadDevices(ctx, userID, rows, cursors)
	if err != nil {
		return nil, err
	}
	// catalog 是共享的只读内容，自定义单价只设在这一份副本上。
	catalog, err := model_catalog_svc.ModelCatalog().Current(ctx)
	if err != nil {
		return nil, err
	}
	if catalog.Custom, err = model_price_svc.ModelPrice().CustomPrices(ctx, userID); err != nil {
		return nil, err
	}

	prices := newPricer(catalog)
	var total billCost
	days, groups := map[string]billCost{}, billGroups{}
	agents, projects, devices := ranking[usagekit.Amount]{}, ranking[usagekit.Amount]{}, ranking[usagekit.Amount]{}
	for _, b := range rows {
		quote := prices.quote(b.ProviderKey, b.ModelKey, b.Day)
		cost := usagekit.Bill(quote, usagekit.Tokens{
			Input: b.InputTokens, Output: b.OutputTokens, CacheRead: b.CacheReadTokens,
			CacheWrite5m: b.CacheWrite5mTokens, CacheWrite1h: b.CacheWrite1hTokens,
		})
		total = total.add(b.ProviderKey, cost)
		days[b.Day] = days[b.Day].add(b.ProviderKey, cost)
		groups.add(b, names.model(b.ModelKey).Name, quote, cost)
		agents.add(names.agent(b.AgentSyncID), cost, usagekit.Amount.Add)
		projects.add(names.project(b.ProjectSyncID), cost, usagekit.Amount.Add)
		devices.add(machines[b.PeerFingerprint], cost, usagekit.Amount.Add)
	}
	return &syncwire.UsageBillAnswer{Status: syncwire.UsageReady, Bill: &syncwire.UsageBill{
		Month: month, ThisMonth: monthOf(today), FirstMonth: monthOf(cmp.Or(first, today)), From: from, To: to,
		Total:     moneyOf(total.providers.Add(total.unbound)),
		Providers: moneyOf(total.providers), Unbound: moneyOf(total.unbound),
		Days: billDays(days), Groups: groups.sorted(names),
		Agents: costRanks(agents), Projects: costRanks(projects), Devices: costRanks(devices),
	}}, nil
}

func moneyOf(a usagekit.Amount) syncwire.UsageMoney {
	return syncwire.UsageMoney{USD: a.String(), Cents: a.Cents(), UnderOneCent: a.UnderOneCent()}
}

// billCost 把费用分成供应商与未绑定供应商两份。
type billCost struct{ providers, unbound usagekit.Amount }

func (c billCost) add(providerKey string, cost usagekit.Amount) billCost {
	if providerKey == "" {
		c.unbound = c.unbound.Add(cost)
	} else {
		c.providers = c.providers.Add(cost)
	}
	return c
}

func billDays(days map[string]billCost) []syncwire.UsageBillDay {
	out := make([]syncwire.UsageBillDay, 0, len(days))
	for day, c := range days {
		out = append(out, syncwire.UsageBillDay{Day: day, Providers: moneyOf(c.providers), Unbound: moneyOf(c.unbound)})
	}
	slices.SortFunc(out, func(a, b syncwire.UsageBillDay) int { return cmp.Compare(a.Day, b.Day) })
	return out
}

func costRanks(t ranking[usagekit.Amount]) []syncwire.UsageCostRank {
	rows := t.sorted(usagekit.Amount.Cmp)
	out := make([]syncwire.UsageCostRank, 0, len(rows))
	for _, r := range rows {
		out = append(out, syncwire.UsageCostRank{UsageRank: r.rank, Cost: moneyOf(r.value)})
	}
	return out
}

type billRow struct {
	model  string
	tokens syncwire.UsageTokens
	cost   usagekit.Amount
	quote  usagekit.Quote
	// quotedOn 是 quote 取自哪一天：月中换过价的，显示最近一天的来源。
	quotedOn string
}

// billGroups 按「供应商 × 整理后的模型名」合并，第一层的键是 provider_key。
type billGroups map[string]map[string]*billRow

func (t billGroups) add(b *activity_entity.TokenDailyBucket, model string, quote usagekit.Quote, cost usagekit.Amount) {
	if t[b.ProviderKey] == nil {
		t[b.ProviderKey] = map[string]*billRow{}
	}
	row := t[b.ProviderKey][model]
	if row == nil {
		row = &billRow{model: model}
		t[b.ProviderKey][model] = row
	}
	row.tokens = addTokens(row.tokens, tokensOf(b))
	row.cost = row.cost.Add(cost)
	if b.Day >= row.quotedOn {
		row.quote, row.quotedOn = quote, b.Day
	}
}

// sorted 按小计从高到低，未绑定供应商的排最后；组内按费用，费用相同的先按用量，与桌面端的
// 「本机」账单一致。
func (t billGroups) sorted(names *directory) []syncwire.UsageBillGroup {
	type group struct {
		provider syncwire.UsageProvider
		cost     usagekit.Amount
		rows     []*billRow
	}
	groups := make([]group, 0, len(t))
	for key, rows := range t {
		g := group{provider: names.provider(key)}
		for _, r := range rows {
			g.cost = g.cost.Add(r.cost)
			g.rows = append(g.rows, r)
		}
		slices.SortFunc(g.rows, func(a, b *billRow) int {
			return cmp.Or(b.cost.Cmp(a.cost), cmp.Compare(totalTokens(b.tokens), totalTokens(a.tokens)), cmp.Compare(a.model, b.model))
		})
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(unboundLast(a.provider)-unboundLast(b.provider), b.cost.Cmp(a.cost),
			cmp.Compare(a.provider.Name, b.provider.Name), cmp.Compare(a.provider.Key, b.provider.Key))
	})
	out := make([]syncwire.UsageBillGroup, 0, len(groups))
	for _, g := range groups {
		rows := make([]syncwire.UsageBillRow, 0, len(g.rows))
		for _, r := range g.rows {
			row := syncwire.UsageBillRow{Model: r.model, Tokens: r.tokens, Cost: moneyOf(r.cost), Source: string(r.quote.Source)}
			if r.quote.Series {
				row.Series = r.quote.Entry
			}
			rows = append(rows, row)
		}
		out = append(out, syncwire.UsageBillGroup{Provider: g.provider, Cost: moneyOf(g.cost), Rows: rows})
	}
	return out
}

func unboundLast(p syncwire.UsageProvider) int {
	if p.Kind == syncwire.UsageKindNone {
		return 1
	}
	return 0
}

// pricer 记住取过的价。规则只有 Catalog.Price 那一份；这里只避免对同一个答案反复去问：一次
// 匹配要扫整张资料表，而账单按「供应商 × 模型 × 天」取价。
type pricer struct {
	catalog usagekit.Catalog
	// changes 是全部官方价的生效日，升序。相邻两个生效日之间，同一个模型的价格不变。
	changes []string
	quotes  map[quoteKey]usagekit.Quote
}

type quoteKey struct {
	provider, model string
	// period 是 changes 里已经生效的条数。
	period int
}

func newPricer(c usagekit.Catalog) *pricer {
	p := &pricer{catalog: c, quotes: map[quoteKey]usagekit.Quote{}}
	for _, m := range c.Models {
		for _, price := range m.Prices {
			p.changes = append(p.changes, price.EffectiveFrom)
		}
	}
	slices.Sort(p.changes)
	p.changes = slices.Compact(p.changes)
	return p
}

func (p *pricer) quote(provider, model, day string) usagekit.Quote {
	period, found := slices.BinarySearch(p.changes, day)
	if found {
		period++
	}
	key := quoteKey{provider, model, period}
	q, ok := p.quotes[key]
	if !ok {
		q = p.catalog.Price(provider, model, day)
		p.quotes[key] = q
	}
	return q
}
