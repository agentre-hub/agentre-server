package model_catalog_svc

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/usagekit/builtin"
)

// 与桌面端、agentred 共用的样例：同一份资料编出来逐字节相同，两边就不会各说各话。
func TestWireModels_MatchTheSharedSampleByteForByte(t *testing.T) {
	var sample syncwire.ModelCatalog
	require.NoError(t, json.Unmarshal([]byte(syncwiretest.ModelCatalog), &sample))

	zero, tenth := usagekit.Rate(0), rate(0.1)
	w5, w1 := rate(2.5), rate(4)
	models := wireModels([]usagekit.ModelEntry{
		{Name: "claude-sonnet-5-6", Vendor: "anthropic", ContextLength: 1_000_000, Prices: []usagekit.DatedPrice{
			{EffectiveFrom: "2026-12-21", SourceURL: source, CheckedOn: today, Price: usagekit.Price{
				Input: rate(2), Output: rate(10), CacheRead: &tenth, CacheWrite5m: &w5, CacheWrite1h: &w1,
			}},
			{EffectiveFrom: "2027-01-01", Price: usagekit.Price{Input: 1_234_567, Output: rate(10_000)}},
		}},
		{Name: "qwen3-max", ContextLength: 262_144},
		{Name: "gpt-*-astra", Prices: []usagekit.DatedPrice{
			{EffectiveFrom: "2026-10-01", Price: usagekit.Price{Input: 75_000, Output: 0, CacheRead: &zero}},
		}},
	})
	got, err := json.Marshal(syncwire.ModelCatalog{Revision: sample.Revision, Models: models})
	require.NoError(t, err)
	assert.Equal(t, syncwiretest.ModelCatalog, string(got))
}

// 版本号只随内容变：两个副本、内置资料的排列次序不同，都给同一个值。
func TestRead_RevisionFollowsContentAcrossReplicas(t *testing.T) {
	h := newHarness(t)
	shuffled := fixtures()
	shuffled[0], shuffled[3] = shuffled[3], shuffled[0]
	other := h.replica(shuffled)

	a, err := h.svc.Read(h.ctx, "")
	require.NoError(t, err)
	b, err := other.Read(h.ctx, "")
	require.NoError(t, err)
	assert.Equal(t, a, b)
	require.NotEmpty(t, a.Revision)

	same, err := other.Read(h.ctx, a.Revision)
	require.NoError(t, err)
	assert.Equal(t, &syncwire.ModelCatalog{Revision: a.Revision, Unchanged: true}, same)

	in := h.target("glm-5.5")
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: in, ContextLength: f(300_000), SourceURL: source})
	require.NoError(t, err)
	changed, err := h.svc.Read(h.ctx, a.Revision)
	require.NoError(t, err)
	assert.NotEqual(t, a.Revision, changed.Revision)
	assert.NotEmpty(t, changed.Models)
}

// 真实的内置资料整张发得出去，而且过得了客户端的校验：每一项都有价格或上下文长度。
func TestRead_TheBuiltinDataIsServedWhole(t *testing.T) {
	h := newHarness(t)
	got, err := h.replica(builtin.Entries()).Read(h.ctx, "")
	require.NoError(t, err)
	assert.Len(t, got.Models, len(builtin.Entries()))
	for _, m := range got.Models {
		assert.True(t, m.ContextLength > 0 || len(m.Prices) > 0, m.Name)
	}
}

// 客户端对整份一票否决，空的一项会让它整份不用：两样都没有的不下发，后台仍列得出来。
func TestRead_AnEntryLeftWithNeitherValueIsNotServed(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.5")})
	require.NoError(t, err)

	got, err := h.svc.Read(h.ctx, "")
	require.NoError(t, err)
	for _, m := range got.Models {
		assert.NotEqual(t, "glm-5.5", m.Name)
	}
	e := h.entry("glm-5.5")
	assert.True(t, e.ContextAdjusted)
	assert.Zero(t, e.Context)
}

// 另一个副本上的保存在 10 秒内可见；其间的读不查库。
func TestCurrent_OtherReplicasSeeASaveWithinTenSeconds(t *testing.T) {
	h := newHarness(t)
	other := h.replica(fixtures())
	price := func() usagekit.Quote {
		c, err := other.Current(h.ctx)
		require.NoError(t, err)
		return c.Price("", "claude-opus-5-6", today)
	}
	require.Equal(t, rate(4), price().Price.Input)

	_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("claude-opus-5-6"), Price: priceInput(today, 6, 30)})
	require.NoError(t, err)
	assert.Equal(t, rate(6), h.price("claude-opus-5-6", today).Price.Input, "保存的那个副本立即生效")

	reads := h.reads
	for range 100 {
		price()
	}
	assert.Equal(t, reads, h.reads, "新鲜期内不查库")
	h.clock = h.clock.Add(10 * time.Second)
	assert.Equal(t, rate(6), price().Price.Input)
	assert.Equal(t, reads+1, h.reads)
}

// 没调整过的一半跟随正在运行的版本，调整过的一半不动；价格与上下文长度分别判断。
func TestCurrent_ANewVersionUpdatesOnlyTheUnadjustedHalf(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("claude-opus-5-6"), Price: priceInput(today, 6, 30)})
	require.NoError(t, err)
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{
		Target: h.target("glm-5.4"), ContextLength: f(600_000), SourceURL: source})
	require.NoError(t, err)

	next := fixtures()
	next[0].ContextLength, next[0].Prices = 2_000_000, []usagekit.DatedPrice{dated("2026-12-01", 9, 90)}
	next[2].ContextLength, next[2].Prices = 2_000_000, []usagekit.DatedPrice{dated("2026-12-01", 9, 90)}
	h.svc = h.replica(next)

	assert.Equal(t, rate(6), h.price("claude-opus-5-6", today).Price.Input)
	assert.Equal(t, 2_000_000, h.contextOf("claude-opus-5-6"))
	assert.Equal(t, rate(9), h.price("glm-5.4", today).Price.Input)
	assert.Equal(t, 600_000, h.contextOf("glm-5.4"))
}

func TestList_ShowsEachPriceStateWithSeriesFirstWithinAVendor(t *testing.T) {
	h := newHarness(t)
	list, err := h.svc.List(h.ctx, "")
	require.NoError(t, err)
	assert.Equal(t, today, list.Today)
	assert.Nil(t, list.Match)

	var names []string
	for _, e := range list.Entries {
		names = append(names, e.Name)
	}
	assert.Equal(t, []string{"claude-opus-5-*", "claude-opus-5-6", "glm-5.4", "glm-5.5"}, names)

	glm := h.entry("glm-5.4")
	assert.Equal(t, []string{"2027-01-01 pending", "2026-09-01 current", "2026-03-10 past"}, dates(glm))
	assert.Equal(t, "https://vendor.example/pricing", glm.Prices[0].SourceURL)
	assert.Equal(t, "2026-12-22", glm.Prices[0].CheckedOn)
	assert.True(t, glm.HasBuiltin)
	assert.False(t, glm.PriceAdjusted || glm.ContextAdjusted)
	assert.True(t, list.Entries[0].Series)
}

func TestList_Search(t *testing.T) {
	h := newHarness(t)
	names := func(q string) (out []string, m *Match) {
		list, err := h.svc.List(h.ctx, q)
		require.NoError(t, err)
		for _, e := range list.Entries {
			out = append(out, e.Name)
		}
		return out, list.Match
	}

	got, match := names(" GLM-5 ")
	assert.Equal(t, []string{"glm-5.4", "glm-5.5"}, got)
	assert.Nil(t, match)

	got, _ = names("anthropic")
	assert.Equal(t, []string{"claude-opus-5-*", "claude-opus-5-6"}, got)

	// 完整模型名：另列出它符合的系列，并说明两样各取自哪一行。
	got, match = names("anthropic/claude-opus-5-7-20261201")
	assert.Equal(t, []string{"claude-opus-5-*"}, got)
	require.NotNil(t, match)
	assert.Equal(t, &PriceMatch{Entry: "claude-opus-5-*", Series: true, EffectiveFrom: "2026-09-01"}, match.Price)
	assert.Equal(t, &ContextMatch{Entry: "claude-opus-5-*", Series: true, Length: 1_000_000}, match.Context)

	// 有自己的一行、但那一行没有价格：价格来自系列，上下文长度来自它自己。
	_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "claude-opus-5-8", Vendor: "anthropic", ContextLength: f(500_000),
		Price: PriceInput{SourceURL: source}})
	require.NoError(t, err)
	got, match = names("claude-opus-5-8")
	assert.Equal(t, []string{"claude-opus-5-*", "claude-opus-5-8"}, got)
	assert.Equal(t, "claude-opus-5-*", match.Price.Entry)
	assert.Equal(t, &ContextMatch{Entry: "claude-opus-5-8", Length: 500_000}, match.Context)

	got, match = names("nothing-like-this")
	assert.Empty(t, got)
	assert.Nil(t, match)
}

func TestPreviewName(t *testing.T) {
	h := newHarness(t)
	got, err := h.svc.PreviewName(h.ctx, "glm-*")
	require.NoError(t, err)
	assert.Equal(t, &NamePreview{Name: "glm-*", Series: true, Models: []SeriesModel{
		{Name: "glm-5.4", Vendor: "zhipu", OwnPrice: true, OwnContext: true},
		{Name: "glm-5.5", Vendor: "zhipu", OwnContext: true, UsesPrice: true},
	}}, got)

	// 自己没有价格、但已经被更具体的系列管着：不会改用这个系列的。
	_, err = h.svc.Add(h.ctx, admin, AddInput{Name: "claude-opus-5-8", Vendor: "anthropic", ContextLength: f(500_000),
		Price: PriceInput{SourceURL: source}})
	require.NoError(t, err)
	got, err = h.svc.PreviewName(h.ctx, "claude*")
	require.NoError(t, err)
	require.Len(t, got.Models, 2)
	assert.Equal(t, SeriesModel{Name: "claude-opus-5-8", Vendor: "anthropic", OwnContext: true}, got.Models[1])

	got, err = h.svc.PreviewName(h.ctx, "Zhipu/GLM-5.4")
	require.NoError(t, err)
	assert.Equal(t, &NamePreview{Name: "glm-5.4", Existing: "glm-5.4"}, got)

	_, err = h.svc.PreviewName(h.ctx, "a*")
	requireInvalid(t, err, usagekit.FieldError{Field: usagekit.FieldName, Reason: usagekit.ReasonTooBroad})
	_, err = h.svc.PreviewName(h.ctx, " ")
	requireInvalid(t, err, usagekit.FieldError{Field: usagekit.FieldName, Reason: usagekit.ReasonRequired})
}

// 过期的那一刻同时到一批请求，只读一次库。
func TestCurrent_ConcurrentReadsShareOneLoad(t *testing.T) {
	h := newHarness(t)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			_, err := h.svc.Current(h.ctx)
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.Equal(t, 1, h.reads)
}
