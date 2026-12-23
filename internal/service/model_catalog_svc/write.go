package model_catalog_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/model_catalog_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

// auditPrice 与 auditContext 是审计详情里的一侧；留空的缓存格是显式的 null（按输入价计）。
type auditPrice struct {
	EffectiveFrom string         `json:"effective_from"`
	Input         usagekit.Rate  `json:"input"`
	Output        usagekit.Rate  `json:"output"`
	CacheRead     *usagekit.Rate `json:"cache_read"`
	CacheWrite5m  *usagekit.Rate `json:"cache_write_5m"`
	CacheWrite1h  *usagekit.Rate `json:"cache_write_1h"`
	SourceURL     string         `json:"source_url"`
}

type auditContext struct {
	Length    int    `json:"length"`
	SourceURL string `json:"source_url"`
}

// auditChange 是改前 → 改后，某一侧没有值就是 null。
type auditChange[T any] struct {
	Before *T `json:"before"`
	After  *T `json:"after"`
}

type auditDetail struct {
	Name string `json:"name"`
	// Vendor 只在添加与删除时出现。
	Vendor  string                     `json:"vendor,omitempty"`
	Context *auditChange[auditContext] `json:"context,omitempty"`
	Prices  []auditChange[auditPrice]  `json:"prices,omitempty"`
}

func priceChange(before, after *usagekit.DatedPrice) auditChange[auditPrice] {
	side := func(p *usagekit.DatedPrice) *auditPrice {
		if p == nil {
			return nil
		}
		return &auditPrice{
			EffectiveFrom: p.EffectiveFrom, Input: p.Price.Input, Output: p.Price.Output,
			CacheRead: p.Price.CacheRead, CacheWrite5m: p.Price.CacheWrite5m, CacheWrite1h: p.Price.CacheWrite1h,
			SourceURL: p.SourceURL,
		}
	}
	return auditChange[auditPrice]{Before: side(before), After: side(after)}
}

func contextChange(before, after ContextFact) *auditChange[auditContext] {
	if before == after {
		return nil
	}
	side := func(c ContextFact) *auditContext {
		if c.Length == 0 {
			return nil
		}
		return &auditContext{Length: c.Length, SourceURL: c.SourceURL}
	}
	return &auditChange[auditContext]{Before: side(before), After: side(after)}
}

func sameRate(a, b *usagekit.Rate) bool { return a == b || a != nil && b != nil && *a == *b }

func samePrice(a, b usagekit.Price) bool {
	return a.Input == b.Input && a.Output == b.Output && sameRate(a.CacheRead, b.CacheRead) &&
		sameRate(a.CacheWrite5m, b.CacheWrite5m) && sameRate(a.CacheWrite1h, b.CacheWrite1h)
}

// datePair 是同一个生效日在两张价格表里的两条，缺的一侧是 nil。
type datePair struct {
	day           string
	before, after *usagekit.DatedPrice
}

// pairByDate 把两张价格表按生效日对齐，从旧到新。
func pairByDate(before, after []usagekit.DatedPrice) []datePair {
	byDay := map[string]*datePair{}
	at := func(day string) *datePair {
		if byDay[day] == nil {
			byDay[day] = &datePair{day: day}
		}
		return byDay[day]
	}
	for i := range before {
		at(before[i].EffectiveFrom).before = &before[i]
	}
	for i := range after {
		at(after[i].EffectiveFrom).after = &after[i]
	}
	out := make([]datePair, 0, len(byDay))
	for _, p := range byDay {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b datePair) int {
		if a.day < b.day {
			return -1
		}
		return 1
	})
	return out
}

func (p datePair) samePrice() bool {
	return p.before != nil && p.after != nil && samePrice(p.before.Price, p.after.Price)
}

// recalculation 推算价格表从 before 换成 after 后旧账从哪天起重算，填进结果的那两项。
//
// 变动全在将来时旧账通常不变，只有一种例外：一条都还没生效时，计价用的是最早那一条
// （usagekit 的规则），动了它，今天的用量就跟着变。同一条规则也让早于最早生效日的用量随最早
// 那一条变。
func recalculation(before, after []usagekit.DatedPrice, today string) Change {
	pairs := pairByDate(before, after)
	first := slices.IndexFunc(pairs, func(p datePair) bool { return !p.samePrice() })
	if first < 0 {
		return Change{}
	}
	out := Change{RecalculatesEarlier: !samePriceOn(before, after, anyDay)}
	if day := pairs[first].day; day <= today {
		out.RecalculateFrom = day
	} else if !samePriceOn(before, after, today) {
		out.RecalculateFrom = today
	}
	return out
}

// samePriceOn 报告两张价格表在 day 那天是不是用同一个单价；都没有价格也算相同。
func samePriceOn(before, after []usagekit.DatedPrice, day string) bool {
	was, hadPrice := priceOn(before, day)
	is, hasPrice := priceOn(after, day)
	return hadPrice == hasPrice && samePrice(was.Price, is.Price)
}

// change 是一次写操作要做的事。after 是写入之后的那一项，nil 表示它从表里消失；
// row 是要写的行，nil 表示删掉 before 的那一行。
type change struct {
	action string
	detail auditDetail
	before *entry
	after  *entry
	row    *model_catalog_entity.Adjustment
	result Change
}

// locate 找到要改的那一项，并确认它仍是打开表单时的样子。
func (s *catalogSvc) locate(ctx context.Context, in Target) (*table, *entry, error) {
	t, err := s.load(ctx)
	if err != nil {
		return nil, nil, err
	}
	e := t.find(in.Name)
	if e == nil || e.version() != in.Version {
		return nil, nil, ErrConflict
	}
	return t, e, nil
}

// draft 抄一份这一项的行供修改；后台没动过的内置项从空行开始。
func (e *entry) draft() *model_catalog_entity.Adjustment {
	if e.row == nil {
		return &model_catalog_entity.Adjustment{Name: e.name, Vendor: e.vendor}
	}
	row := *e.row
	return &row
}

func setContext(row *model_catalog_entity.Adjustment, c ContextFact) {
	row.ContextLength, row.ContextSourceURL, row.ContextCheckedOn = &c.Length, c.SourceURL, c.CheckedOn
}

// save 把改动与审计写在同一个事务里：记不下的管理操作不执行。预演到此为止，只交回结果。
func (s *catalogSvc) save(ctx context.Context, actor Actor, today string, c change, dryRun bool) (*Change, error) {
	if !dryRun {
		detail, err := json.Marshal(c.detail)
		if err != nil {
			return nil, fmt.Errorf("model_catalog_svc: encode audit detail: %w", err)
		}
		err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
			txCtx := db.WithContextDB(ctx, tx)
			if err := s.write(txCtx, actor, c); err != nil {
				return err
			}
			return s.audit.Record(txCtx, audit_svc.Entry{
				ActorID: actor.ID, ActorName: actor.Name, ActorEmail: actor.Email, IP: actor.IP,
				Action: c.action, ObjectType: audit_svc.ObjectModel, ObjectName: c.detail.Name,
				Detail: string(detail),
			})
		})
		// 提交报错也不代表没落库，一律让本进程重读。
		s.generation.Add(1)
		if err != nil {
			return nil, err
		}
	}
	return result(today, c), nil
}

func result(today string, c change) *Change {
	out := c.result
	if c.after != nil {
		view := c.after.view(today)
		out.Entry = &view
	}
	return &out
}

func (s *catalogSvc) write(ctx context.Context, actor Actor, c change) error {
	repo, now := model_catalog_repo.Adjustment(), s.now().UnixMilli()
	if c.row == nil {
		return refusedUnless(repo.Delete(ctx, c.before.row.ID, c.before.row.Version))
	}
	if err := c.row.Check(); err != nil {
		return err
	}
	c.row.UpdatedBy, c.row.Updatetime = actor.ID, now
	if c.row.ID != 0 {
		if err := refusedUnless(repo.Update(ctx, c.row)); err != nil {
			return err
		}
		c.row.Version++
		return nil
	}
	c.row.Version, c.row.Createtime = 1, now
	err := repo.Create(ctx, c.row)
	if !errors.Is(err, model_catalog_repo.ErrNameTaken) {
		return err
	}
	if c.before == nil {
		return &NameTakenError{Name: c.row.Name}
	}
	return ErrConflict
}

// refusedUnless 把「条件写入一行也没碰到」翻成并发冲突。
func refusedUnless(written bool, err error) error {
	if err == nil && !written {
		return ErrConflict
	}
	return err
}

func (s *catalogSvc) Add(ctx context.Context, actor Actor, in AddInput) (*Change, error) {
	today := s.today()
	name, errs := checkName(in.Name)
	vendor, vendorErrs := checkVendor(in.Vendor)
	errs = append(errs, vendorErrs...)
	row := &model_catalog_entity.Adjustment{Name: name, Vendor: vendor}
	c := change{action: audit_svc.ActionAddModel, detail: auditDetail{Name: name, Vendor: vendor}, row: row}

	hasPrice := in.Price.Cells != (usagekit.PriceDraft{})
	if in.ContextLength == nil && !hasPrice {
		errs = append(errs, fieldError(usagekit.FieldContextLength, ReasonNothingToStore)...)
	}
	if in.ContextLength != nil {
		fact, contextErrs := checkContext(in.ContextLength, in.Price.SourceURL, today)
		errs = append(errs, contextErrs...)
		setContext(row, fact)
		c.detail.Context = contextChange(ContextFact{}, fact)
	}
	if hasPrice {
		price, priceErrs := checkPrice(in.Price, today)
		errs = append(errs, priceErrs...)
		if err := row.SetPriceList([]usagekit.DatedPrice{price}); err != nil {
			return nil, err
		}
		c.detail.Prices = []auditChange[auditPrice]{priceChange(nil, &price)}
		if price.EffectiveFrom < today {
			c.result = Change{RecalculateFrom: price.EffectiveFrom, RecalculatesEarlier: true}
		}
	}
	if len(errs) > 0 {
		return nil, &InvalidError{Fields: uniqueFields(errs)}
	}

	t, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	if existing := t.find(name); existing != nil {
		return nil, &NameTakenError{Name: existing.name}
	}
	after, err := newEntry(nil, row)
	if err != nil {
		return nil, err
	}
	c.after = &after
	return s.save(ctx, actor, today, c, in.DryRun)
}

// uniqueFields 去掉同一字段的重复错误：来源网址由价格与上下文长度共用，会被各判一次。
func uniqueFields(errs []usagekit.FieldError) []usagekit.FieldError {
	seen := map[usagekit.Field]bool{}
	return slices.DeleteFunc(errs, func(e usagekit.FieldError) bool {
		dup := seen[e.Field]
		seen[e.Field] = true
		return dup
	})
}

// changePrices 把 e 的价格表换成 prices 并保存；recalculates 说明旧账从哪天起重算。
func (s *catalogSvc) changePrices(
	ctx context.Context, actor Actor, t *table, e *entry, prices []usagekit.DatedPrice,
	action string, audited auditChange[auditPrice], recalculates Change, dryRun bool,
) (*Change, error) {
	row := e.draft()
	if err := row.SetPriceList(sortedPrices(prices)); err != nil {
		return nil, err
	}
	after, err := newEntry(e.builtin, row)
	if err != nil {
		return nil, err
	}
	return s.save(ctx, actor, t.today, change{
		action: action, before: e, after: &after, row: row,
		detail: auditDetail{Name: e.name, Prices: []auditChange[auditPrice]{audited}},
		result: recalculates,
	}, dryRun)
}

func (s *catalogSvc) Reprice(ctx context.Context, actor Actor, in RepriceInput) (*Change, error) {
	today := s.today()
	price, errs := checkPrice(in.Price, today)
	if len(checkDate(in.Price.EffectiveFrom)) == 0 && price.EffectiveFrom < today {
		errs = append(errs, fieldError(FieldEffectiveFrom, ReasonBeforeToday)...)
	}
	if len(errs) > 0 {
		return nil, &InvalidError{Fields: errs}
	}
	t, e, err := s.locate(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	if e.priceIndex(price.EffectiveFrom) >= 0 {
		return nil, &PriceExistsError{EffectiveFrom: price.EffectiveFrom}
	}
	var replaced *usagekit.DatedPrice
	if p, ok := priceOn(e.prices, price.EffectiveFrom); ok {
		replaced = &p
	}
	prices := append(slices.Clone(e.prices), price)
	// 生效日不早于今天，旧账不变。例外是已有的都还没生效、新的一条又排到最早：旧账一直按最早
	// 的一条计价，这时照样要确认。
	var recalculates Change
	if len(e.prices) > 0 {
		if r := recalculation(e.prices, prices, today); r.RecalculatesEarlier {
			recalculates = r
		}
	}
	return s.changePrices(ctx, actor, t, e, prices,
		audit_svc.ActionRepriceModel, priceChange(replaced, &price), recalculates, in.DryRun)
}

func (s *catalogSvc) Correct(ctx context.Context, actor Actor, in CorrectInput) (*Change, error) {
	price, errs := checkPrice(in.Price, s.today())
	if len(errs) > 0 {
		return nil, &InvalidError{Fields: errs}
	}
	t, e, err := s.locate(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	i := e.priceIndex(in.EffectiveFrom)
	if i < 0 {
		return nil, ErrConflict
	}
	if other := e.priceIndex(price.EffectiveFrom); other >= 0 && other != i {
		return nil, &InvalidError{Fields: fieldError(FieldEffectiveFrom, ReasonDuplicateDate)}
	}
	old := e.prices[i]
	if old.EffectiveFrom == price.EffectiveFrom && old.SourceURL == price.SourceURL && samePrice(old.Price, price.Price) {
		return result(t.today, change{after: e}), nil
	}
	prices := slices.Clone(e.prices)
	prices[i] = price
	return s.changePrices(ctx, actor, t, e, prices, audit_svc.ActionCorrectModelPrice,
		priceChange(&old, &price), recalculation(e.prices, prices, t.today), in.DryRun)
}

func (s *catalogSvc) DeletePrice(ctx context.Context, actor Actor, in DeletePriceInput) (*Change, error) {
	t, e, err := s.locate(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	i := e.priceIndex(in.EffectiveFrom)
	if i < 0 {
		return nil, ErrConflict
	}
	if in.EffectiveFrom <= t.today {
		return nil, &InvalidError{Fields: fieldError(FieldPriceDate, ReasonAlreadyActive)}
	}
	old := e.prices[i]
	prices := slices.Delete(slices.Clone(e.prices), i, i+1)
	return s.changePrices(ctx, actor, t, e, prices, audit_svc.ActionCorrectModelPrice,
		priceChange(&old, nil), recalculation(e.prices, prices, t.today), in.DryRun)
}

func (s *catalogSvc) SetContext(ctx context.Context, actor Actor, in ContextInput) (*Change, error) {
	fact, errs := checkContext(in.ContextLength, in.SourceURL, s.today())
	if len(errs) > 0 {
		return nil, &InvalidError{Fields: errs}
	}
	t, e, err := s.locate(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	if e.context.Length == fact.Length && e.context.SourceURL == fact.SourceURL {
		return result(t.today, change{after: e}), nil
	}
	row := e.draft()
	setContext(row, fact)
	after, err := newEntry(e.builtin, row)
	if err != nil {
		return nil, err
	}
	return s.save(ctx, actor, t.today, change{
		action: audit_svc.ActionChangeModelContext, before: e, after: &after, row: row,
		detail: auditDetail{Name: e.name, Context: contextChange(e.context, fact)},
	}, in.DryRun)
}

func (s *catalogSvc) Restore(ctx context.Context, actor Actor, in Target) (*Change, error) {
	t, e, err := s.locate(ctx, in)
	if err != nil {
		return nil, err
	}
	// 没有内置资料的只能删除，没有调整的无可恢复：两种都说明页面是旧的。
	if e.builtin == nil || e.row == nil {
		return nil, ErrConflict
	}
	after, err := newEntry(e.builtin, nil)
	if err != nil {
		return nil, err
	}
	c := change{
		action: audit_svc.ActionRestoreModel, before: e, after: &after,
		detail: auditDetail{Name: e.name, Context: contextChange(e.context, after.context)},
		result: recalculation(e.prices, after.prices, t.today),
	}
	for _, p := range pairByDate(e.prices, after.prices) {
		if !p.samePrice() || p.before.SourceURL != p.after.SourceURL {
			c.detail.Prices = append(c.detail.Prices, priceChange(p.before, p.after))
		}
	}
	return s.save(ctx, actor, t.today, c, in.DryRun)
}

func (s *catalogSvc) Delete(ctx context.Context, actor Actor, in Target) (*Change, error) {
	t, e, err := s.locate(ctx, in)
	if err != nil {
		return nil, err
	}
	if e.builtin != nil {
		return nil, ErrConflict
	}
	c := change{
		action: audit_svc.ActionDeleteModel, before: e,
		detail: auditDetail{Name: e.name, Vendor: e.vendor, Context: contextChange(e.context, ContextFact{})},
		result: recalculation(e.prices, nil, t.today),
	}
	c.result.Affected = t.affectedByDeleting(e)
	for i := range e.prices {
		c.detail.Prices = append(c.detail.Prices, priceChange(&e.prices[i], nil))
	}
	return s.save(ctx, actor, t.today, c, in.DryRun)
}
