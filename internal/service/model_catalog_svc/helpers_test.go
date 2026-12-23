package model_catalog_svc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/model_catalog_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/model_catalog_repo/mock_model_catalog_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	today  = "2026-12-23"
	source = "https://example.com/pricing"
)

var admin = Actor{ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.9"}

func f(v float64) *float64 { return &v }

func rate(v float64) usagekit.Rate { return usagekit.Rate(v * 1_000_000) }

func dated(from string, input, output float64) usagekit.DatedPrice {
	return usagekit.DatedPrice{
		EffectiveFrom: from, Price: usagekit.Price{Input: rate(input), Output: rate(output)},
		SourceURL: "https://vendor.example/pricing", CheckedOn: "2026-12-22",
	}
}

func builtinEntry(vendor, name string, length int, prices ...usagekit.DatedPrice) builtin.Entry {
	e := builtin.Entry{ModelEntry: usagekit.ModelEntry{Name: name, Vendor: vendor, ContextLength: length, Prices: prices}}
	if length > 0 {
		e.ContextSourceURL, e.ContextCheckedOn = "https://vendor.example/models", "2026-12-22"
	}
	return e
}

// fixtures 是一份小的初始资料：一个系列与它管着的型号、一项带历史与待生效价格的、
// 一项只有上下文长度的。
func fixtures() []builtin.Entry {
	return []builtin.Entry{
		builtinEntry("anthropic", "claude-opus-5-6", 1_000_000, dated("2026-09-01", 4, 20)),
		builtinEntry("anthropic", "claude-opus-5-*", 1_000_000, dated("2026-09-01", 4, 20)),
		builtinEntry("zhipu", "glm-5.4", 1_000_000,
			dated("2026-03-10", 1, 3), dated("2026-09-01", 1.4, 4.4), dated("2027-01-01", 2, 5)),
		builtinEntry("zhipu", "glm-5.5", 200_000),
	}
}

type stubAudit struct {
	audit_svc.AuditSvc
	entries []audit_svc.Entry
	inTx    []bool
	err     error
}

func (a *stubAudit) Record(ctx context.Context, e audit_svc.Entry) error {
	a.entries = append(a.entries, e)
	a.inTx = append(a.inTx, hubtest.InTransaction(ctx))
	return a.err
}

// harness 是一个（或几个）副本加上它们共用的那张表。仓储是 mockgen 的 mock，行为由 rows
// 这份内存表给出，条件写入的语义与真实仓储一致。
type harness struct {
	t     *testing.T
	ctx   context.Context
	tx    *hubtest.TxLog
	audit *stubAudit
	svc   *catalogSvc
	clock time.Time
	rows  map[int64]model_catalog_entity.Adjustment
	next  int64
	reads int
	// beforeWrite 在一次条件写入落库之前执行，用来插进另一位管理员的保存。
	beforeWrite func()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctx, txlog := hubtest.TxDatabase(t)
	_, loc := activitystats.ServerZone()
	h := &harness{
		t: t, ctx: ctx, tx: txlog, audit: &stubAudit{},
		clock: time.Date(2026, 12, 23, 10, 0, 0, 0, loc),
		rows:  map[int64]model_catalog_entity.Adjustment{},
	}
	ctrl := gomock.NewController(t)
	repo := mock_model_catalog_repo.NewMockAdjustmentRepo(ctrl)
	model_catalog_repo.RegisterAdjustment(repo)
	t.Cleanup(func() { model_catalog_repo.RegisterAdjustment(nil) })

	repo.EXPECT().ListAll(gomock.Any()).DoAndReturn(func(context.Context) ([]*model_catalog_entity.Adjustment, error) {
		h.reads++
		var out []*model_catalog_entity.Adjustment
		for id := int64(1); id <= h.next; id++ {
			if row, ok := h.rows[id]; ok {
				out = append(out, &row)
			}
		}
		return out, nil
	}).AnyTimes()
	repo.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, a *model_catalog_entity.Adjustment) error {
		require.True(t, hubtest.InTransaction(ctx))
		h.race()
		for _, row := range h.rows {
			if row.Name == a.Name {
				return model_catalog_repo.ErrNameTaken
			}
		}
		h.next++
		a.ID = h.next
		h.rows[a.ID] = *a
		return nil
	}).AnyTimes()
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, a *model_catalog_entity.Adjustment) (bool, error) {
		require.True(t, hubtest.InTransaction(ctx))
		h.race()
		if row, ok := h.rows[a.ID]; !ok || row.Version != a.Version {
			return false, nil
		}
		row := *a
		row.Version++
		h.rows[a.ID] = row
		return true, nil
	}).AnyTimes()
	repo.EXPECT().Delete(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, id, version int64) (bool, error) {
		require.True(t, hubtest.InTransaction(ctx))
		h.race()
		if row, ok := h.rows[id]; !ok || row.Version != version {
			return false, nil
		}
		delete(h.rows, id)
		return true, nil
	}).AnyTimes()

	h.svc = h.replica(fixtures())
	return h
}

func (h *harness) race() {
	if run := h.beforeWrite; run != nil {
		h.beforeWrite = nil
		run()
	}
}

// replica 造一个共用同一张表与同一个时钟的副本。
func (h *harness) replica(builtins []builtin.Entry) *catalogSvc {
	s := newSvc(h.audit)
	s.builtins = builtins
	s.now = func() time.Time { return h.clock }
	return s
}

func (h *harness) entry(name string) Entry {
	h.t.Helper()
	list, err := h.svc.List(h.ctx, "")
	require.NoError(h.t, err)
	for _, e := range list.Entries {
		if e.Name == name {
			return e
		}
	}
	h.t.Fatalf("表里没有 %s", name)
	return Entry{}
}

func (h *harness) target(name string) Target {
	return Target{Name: name, Version: h.entry(name).Version}
}

// price 是今天之前 / 之后某天某个模型的取价，经生产上计价要走的那条路。
func (h *harness) price(model, day string) usagekit.Quote {
	h.t.Helper()
	c, err := h.svc.Current(h.ctx)
	require.NoError(h.t, err)
	return c.Price("", model, day)
}

func (h *harness) contextOf(model string) int {
	h.t.Helper()
	c, err := h.svc.Current(h.ctx)
	require.NoError(h.t, err)
	m, _ := c.Context(model)
	return m.Length
}

func (h *harness) detail() map[string]any {
	h.t.Helper()
	require.NotEmpty(h.t, h.audit.entries)
	var out map[string]any
	require.NoError(h.t, json.Unmarshal([]byte(h.audit.entries[len(h.audit.entries)-1].Detail), &out))
	return out
}

func priceInput(from string, input, output float64) PriceInput {
	return PriceInput{
		EffectiveFrom: from, SourceURL: source,
		Cells: usagekit.PriceDraft{Input: f(input), Output: f(output)},
	}
}

func dates(e Entry) []string {
	var out []string
	for _, p := range e.Prices {
		out = append(out, p.EffectiveFrom+" "+string(p.State))
	}
	return out
}

func requireInvalid(t *testing.T, err error, want ...usagekit.FieldError) {
	t.Helper()
	var invalid *InvalidError
	require.ErrorAs(t, err, &invalid)
	require.Equal(t, want, invalid.Fields)
}

func (h *harness) restoreRows(rows map[int64]any) {
	h.rows = map[int64]model_catalog_entity.Adjustment{}
	for id, row := range rows {
		h.rows[id] = row.(model_catalog_entity.Adjustment)
	}
}
