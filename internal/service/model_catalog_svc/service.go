package model_catalog_svc

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

const (
	// maxAge 是本进程那份资料的保质期，从开始读库的那一刻算起：别的副本保存之后，最迟
	// 这么久本副本就会重读，满足「10 秒内所有副本使用新值」。没人读的时候不查库。
	maxAge = 5 * time.Second
	// loadTimeout 是一次重读的上限。
	loadTimeout = 5 * time.Second
)

// snapshot 是读一次库得到的只读内容。
type snapshot struct {
	loadedAt   time.Time
	generation int64
	catalog    usagekit.Catalog
	wire       syncwire.ModelCatalog
}

type catalogSvc struct {
	audit    audit_svc.AuditSvc
	builtins []builtin.Entry
	now      func() time.Time

	snap atomic.Pointer[snapshot]
	// generation 在本进程每次保存后加一：保存之前开始的重读不能冒充保存之后的内容。
	generation atomic.Int64
	loads      singleflight.Group
}

// New 构造一个用程序自带初始资料的服务。
func New(audit audit_svc.AuditSvc) ModelCatalogSvc { return newSvc(audit) }

func newSvc(audit audit_svc.AuditSvc) *catalogSvc {
	return &catalogSvc{audit: audit, builtins: builtin.Entries(), now: time.Now}
}

func (s *catalogSvc) Current(ctx context.Context) (usagekit.Catalog, error) {
	snap, err := s.current(ctx)
	if err != nil {
		return usagekit.Catalog{}, err
	}
	return snap.catalog, nil
}

func (s *catalogSvc) Read(ctx context.Context, revision string) (*syncwire.ModelCatalog, error) {
	snap, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	if revision == snap.wire.Revision {
		return &syncwire.ModelCatalog{Revision: revision, Unchanged: true}, nil
	}
	return &snap.wire, nil
}

// current 交出还在保质期内的那一份，过期就重读。同时到的请求只读一次库；读不出来时如实
// 报错，不拿过期的价格继续算账。
func (s *catalogSvc) current(ctx context.Context) (*snapshot, error) {
	generation := s.generation.Load()
	if snap := s.fresh(generation); snap != nil {
		return snap, nil
	}
	v, err, _ := s.loads.Do(strconv.FormatInt(generation, 10), func() (any, error) {
		// 看过缓存之后、排上队之前，上一次重读可能刚好结束。
		if snap := s.fresh(generation); snap != nil {
			return snap, nil
		}
		// 结果由同时到的请求共用，不能因为领头那个请求断开就一起失败。
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
		defer cancel()
		snap := &snapshot{loadedAt: s.now(), generation: generation}
		t, err := s.load(ctx)
		if err != nil {
			return nil, err
		}
		snap.catalog = t.catalog("")
		if snap.wire, err = wireCatalog(snap.catalog); err != nil {
			return nil, err
		}
		s.snap.Store(snap)
		return snap, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*snapshot), nil
}

// fresh 是缓存着的那一份；过期了、或早于第 generation 次保存时为 nil。
func (s *catalogSvc) fresh(generation int64) *snapshot {
	if snap := s.snap.Load(); snap != nil && snap.generation == generation && s.now().Sub(snap.loadedAt) < maxAge {
		return snap
	}
	return nil
}

func (s *catalogSvc) List(ctx context.Context, query string) (*List, error) {
	t, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	query = strings.TrimSpace(query)
	needle := strings.ToLower(query)
	// 带 * 的是在找一个系列，不是一个模型名。
	isModel := query != "" && !isSeries(query)
	out := &List{Today: t.today, Entries: []Entry{}}
	for i := range t.entries {
		e := &t.entries[i]
		if strings.Contains(e.name, needle) || strings.Contains(strings.ToLower(e.vendor), needle) ||
			isModel && covers(e.name, query) {
			out.Entries = append(out.Entries, e.view(t.today))
		}
	}
	slices.SortStableFunc(out.Entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Vendor), strings.ToLower(b.Vendor)), seriesFirst(a, b))
	})
	if isModel {
		out.Match = t.match(query)
	}
	return out, nil
}

func seriesFirst(a, b Entry) int {
	switch {
	case a.Series == b.Series:
		return 0
	case a.Series:
		return -1
	default:
		return 1
	}
}

func (t *table) match(model string) *Match {
	c := t.catalog("")
	var m Match
	if q := c.Price("", model, t.today); q.Source == usagekit.SourceOfficial {
		m.Price = &PriceMatch{Entry: q.Entry, Series: q.Series, EffectiveFrom: q.EffectiveFrom}
	}
	if found, ok := c.Context(model); ok {
		m.Context = &ContextMatch{Entry: found.Entry, Series: found.Series, Length: found.Length}
	}
	if m == (Match{}) {
		return nil
	}
	return &m
}

func (s *catalogSvc) PreviewName(ctx context.Context, raw string) (*NamePreview, error) {
	name, errs := checkName(raw)
	if len(errs) > 0 {
		return nil, &InvalidError{Fields: errs}
	}
	t, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := &NamePreview{Name: name, Series: isSeries(name)}
	if existing := t.find(name); existing != nil {
		out.Existing = existing.name
	}
	if !out.Series {
		return out, nil
	}
	// 假设这个系列两样都有：价格与上下文长度各自会不会轮到它，由 usagekit 判。
	c := t.catalog(name)
	c.Models = append(c.Models, usagekit.ModelEntry{
		Name: name, ContextLength: 1, Prices: []usagekit.DatedPrice{{EffectiveFrom: anyDay}},
	})
	for i := range t.entries {
		e := &t.entries[i]
		if isSeries(e.name) || !covers(name, e.name) {
			continue
		}
		context, _ := c.Context(e.name)
		out.Models = append(out.Models, SeriesModel{
			Name: e.name, Vendor: e.vendor,
			OwnPrice: len(e.prices) > 0, OwnContext: e.context.Length > 0,
			UsesPrice:   c.Price("", e.name, t.today).Entry == name,
			UsesContext: context.Entry == name,
		})
	}
	return out, nil
}
