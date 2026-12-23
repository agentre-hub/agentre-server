package model_catalog_svc

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

func TestAdd_ASeriesPricesModelsThatHadNoneAndIsAudited(t *testing.T) {
	h := newHarness(t)
	require.Equal(t, usagekit.SourceUnpriced, h.price("glm-6", today).Source)

	in := AddInput{Name: " GLM-* ", Vendor: " zhipu ", ContextLength: f(128_000), Price: priceInput("2026-12-01", 0.5, 2)}
	in.Price.Cells.CacheRead = f(0)
	got, err := h.svc.Add(h.ctx, admin, in)
	require.NoError(t, err)
	assert.Equal(t, "2026-12-01", got.RecalculateFrom)
	assert.Equal(t, "glm-*", got.Entry.Name)
	assert.Equal(t, "zhipu", got.Entry.Vendor)
	assert.False(t, got.Entry.HasBuiltin)
	assert.True(t, got.Entry.PriceAdjusted && got.Entry.ContextAdjusted)
	assert.Equal(t, ContextFact{Length: 128_000, SourceURL: source, CheckedOn: today}, got.Entry.Context)
	assert.Equal(t, today, got.Entry.Prices[0].CheckedOn)
	assert.Equal(t, h.entry("glm-*"), *got.Entry, "交回的就是存下来的那一份，版本号可以直接用于下一次保存")

	assert.Equal(t, rate(0.5), h.price("glm-6", today).Price.Input)
	assert.Equal(t, rate(1.4), h.price("glm-5.4", today).Price.Input, "有自己价格的不受影响")

	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, h.tx.Events())
	require.Len(t, h.audit.entries, 1)
	assert.True(t, h.audit.inTx[0])
	e := h.audit.entries[0]
	assert.Equal(t, audit_svc.Entry{
		ActorID: 7, ActorName: "Ada", ActorEmail: "ada@example.com", IP: "203.0.113.9",
		Action: audit_svc.ActionAddModel, ObjectType: audit_svc.ObjectModel, ObjectName: "glm-*", Detail: e.Detail,
	}, e)
	assert.JSONEq(t, `{"name":"glm-*","vendor":"zhipu",
		"context":{"before":null,"after":{"length":128000,"source_url":"https://example.com/pricing"}},
		"prices":[{"before":null,"after":{"effective_from":"2026-12-01","input":0.5,"output":2,
			"cache_read":0,"cache_write_5m":null,"cache_write_1h":null,"source_url":"https://example.com/pricing"}}]}`, e.Detail)
}

func TestAdd_OnlyAnEarlierDateChangesOldBills(t *testing.T) {
	h := newHarness(t)
	for day, want := range map[string]string{"2026-12-22": "2026-12-22", today: "", "2027-02-01": ""} {
		got, err := h.svc.Add(h.ctx, admin, AddInput{Name: "new-model", Vendor: "v", Price: priceInput(day, 1, 2), DryRun: true})
		require.NoError(t, err)
		assert.Equal(t, want, got.RecalculateFrom, day)
	}
}

func TestAdd_Refusals(t *testing.T) {
	h := newHarness(t)
	fe := func(field usagekit.Field, reason usagekit.Reason) usagekit.FieldError {
		return usagekit.FieldError{Field: field, Reason: reason}
	}
	valid := func() AddInput { return AddInput{Name: "m-1", Vendor: "v", Price: priceInput(today, 1, 2)} }
	for name, tc := range map[string]struct {
		edit func(*AddInput)
		want []usagekit.FieldError
	}{
		"没有名称":   {func(in *AddInput) { in.Name = " " }, []usagekit.FieldError{fe(usagekit.FieldName, usagekit.ReasonRequired)}},
		"名称太长":   {func(in *AddInput) { in.Name = strings.Repeat("a", 129) }, []usagekit.FieldError{fe(usagekit.FieldName, ReasonTooLong)}},
		"系列太宽":   {func(in *AddInput) { in.Name = "*" }, []usagekit.FieldError{fe(usagekit.FieldName, usagekit.ReasonTooBroad)}},
		"没有厂商":   {func(in *AddInput) { in.Vendor = "" }, []usagekit.FieldError{fe(FieldVendor, usagekit.ReasonRequired)}},
		"两样都没填":  {func(in *AddInput) { in.Price.Cells = usagekit.PriceDraft{} }, []usagekit.FieldError{fe(usagekit.FieldContextLength, ReasonNothingToStore)}},
		"没有生效日期": {func(in *AddInput) { in.Price.EffectiveFrom = "" }, []usagekit.FieldError{fe(FieldEffectiveFrom, usagekit.ReasonRequired)}},
		"日期不成立":  {func(in *AddInput) { in.Price.EffectiveFrom = "2026-02-30" }, []usagekit.FieldError{fe(FieldEffectiveFrom, ReasonInvalidDate)}},
		"没有来源":   {func(in *AddInput) { in.Price.SourceURL = "" }, []usagekit.FieldError{fe(FieldSourceURL, usagekit.ReasonRequired)}},
		"来源不是网址": {func(in *AddInput) { in.Price.SourceURL = "javascript:alert(1)" }, []usagekit.FieldError{fe(FieldSourceURL, ReasonInvalidURL)}},
		"来源没有主机": {func(in *AddInput) { in.Price.SourceURL = "https:///pricing" }, []usagekit.FieldError{fe(FieldSourceURL, ReasonInvalidURL)}},
		"一次说清全部": {func(in *AddInput) {
			in.ContextLength = f(999)
			in.Price.Cells = usagekit.PriceDraft{Output: f(-1), CacheRead: f(10_001), CacheWrite1h: f(0.0000001)}
		}, []usagekit.FieldError{
			fe(usagekit.FieldContextLength, usagekit.ReasonOutOfRange),
			fe(usagekit.FieldInput, usagekit.ReasonRequired), fe(usagekit.FieldOutput, usagekit.ReasonOutOfRange),
			fe(usagekit.FieldCacheRead, usagekit.ReasonOutOfRange), fe(usagekit.FieldCacheWrite1h, usagekit.ReasonTooManyDecimals),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			in := valid()
			tc.edit(&in)
			_, err := h.svc.Add(h.ctx, admin, in)
			requireInvalid(t, err, tc.want...)
		})
	}

	in := valid()
	in.Name = "zhipu/GLM-5.4:beta"
	_, err := h.svc.Add(h.ctx, admin, in)
	var taken *NameTakenError
	require.ErrorAs(t, err, &taken)
	assert.Equal(t, "glm-5.4", taken.Name)
	assert.Empty(t, h.tx.Events())
}

// 两位管理员同时添加同一个名称：由唯一键裁决，后到的一方得到「已存在」。
func TestAdd_LosingTheRaceSaysTheNameIsTaken(t *testing.T) {
	h := newHarness(t)
	h.beforeWrite = func() {
		_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput(today, 1, 2)})
		require.NoError(t, err)
	}
	_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput(today, 3, 4)})
	var taken *NameTakenError
	require.ErrorAs(t, err, &taken)
	assert.Equal(t, "m-1", taken.Name)
	assert.Equal(t, rate(1), h.price("m-1", today).Price.Input)
	assert.Len(t, h.audit.entries, 1)
}

func TestReprice_KeepsOldBillsAndRecordsWhatItReplaces(t *testing.T) {
	h := newHarness(t)
	got, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("glm-5.4"), Price: priceInput(today, 3, 9)})
	require.NoError(t, err)
	assert.Empty(t, got.RecalculateFrom)
	assert.Equal(t, []string{"2027-01-01 pending", "2026-12-23 current", "2026-09-01 past", "2026-03-10 past"}, dates(*got.Entry))
	assert.True(t, got.Entry.PriceAdjusted)
	assert.False(t, got.Entry.ContextAdjusted)

	assert.Equal(t, rate(1.4), h.price("glm-5.4", "2026-12-22").Price.Input)
	assert.Equal(t, rate(3), h.price("glm-5.4", today).Price.Input)
	assert.Equal(t, audit_svc.ActionRepriceModel, h.audit.entries[0].Action)
	price := h.detail()["prices"].([]any)[0].(map[string]any)
	assert.Equal(t, "2026-09-01", price["before"].(map[string]any)["effective_from"])
	assert.Equal(t, 1.4, price["before"].(map[string]any)["input"])
	assert.Equal(t, today, price["after"].(map[string]any)["effective_from"])
	assert.NotContains(t, h.detail(), "context")
}

func TestReprice_Refusals(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("glm-5.4"), Price: priceInput("2026-12-22", 3, 9)})
	requireInvalid(t, err, usagekit.FieldError{Field: FieldEffectiveFrom, Reason: ReasonBeforeToday})

	_, err = h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("glm-5.4"), Price: priceInput("2027-01-01", 3, 9)})
	var exists *PriceExistsError
	require.ErrorAs(t, err, &exists)
	assert.Equal(t, "2027-01-01", exists.EffectiveFrom)
	assert.Empty(t, h.tx.Events())
}

func TestCorrect_RecalculatesFromTheEarlierOfTheTwoDates(t *testing.T) {
	for name, tc := range map[string]struct {
		which string
		price PriceInput
		want  string
	}{
		"改已生效的单价":     {"2026-09-01", priceInput("2026-09-01", 1.5, 4.4), "2026-09-01"},
		"往后挪":         {"2026-09-01", priceInput("2026-10-01", 1.4, 4.4), "2026-09-01"},
		"往前挪":         {"2026-09-01", priceInput("2026-05-01", 1.4, 4.4), "2026-05-01"},
		"待生效的改单价":     {"2027-01-01", priceInput("2027-01-01", 9, 9), ""},
		"待生效的挪到更早的将来": {"2027-01-01", priceInput("2026-12-25", 2, 5), ""},
		"待生效的挪到过去":    {"2027-01-01", priceInput("2026-12-01", 2, 5), "2026-12-01"},
		"只改来源":        {"2026-09-01", priceInput("2026-09-01", 1.4, 4.4), ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			in := CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: tc.which, Price: tc.price}
			in.DryRun = true
			preview, err := h.svc.Correct(h.ctx, admin, in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, preview.RecalculateFrom)
			assert.Empty(t, h.tx.Events(), "预演不写库")
			assert.Empty(t, h.audit.entries)
			assert.False(t, h.entry("glm-5.4").PriceAdjusted)

			in.DryRun = false
			got, err := h.svc.Correct(h.ctx, admin, in)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.RecalculateFrom)
			assert.Equal(t, preview.Entry.Prices, got.Entry.Prices)
			assert.Len(t, got.Entry.Prices, 3)
			assert.Equal(t, rate(*tc.price.Cells.Input), h.price("glm-5.4", tc.price.EffectiveFrom).Price.Input)
			assert.Equal(t, audit_svc.ActionCorrectModelPrice, h.audit.entries[0].Action)
			change := h.detail()["prices"].([]any)[0].(map[string]any)
			assert.Equal(t, tc.which, change["before"].(map[string]any)["effective_from"])
			assert.Equal(t, tc.price.EffectiveFrom, change["after"].(map[string]any)["effective_from"])
		})
	}
}

func TestCorrect_Refusals(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01",
		Price: priceInput("2026-03-10", 1, 2)})
	requireInvalid(t, err, usagekit.FieldError{Field: FieldEffectiveFrom, Reason: ReasonDuplicateDate})

	_, err = h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-02",
		Price: priceInput("2026-09-02", 1, 2)})
	assert.ErrorIs(t, err, ErrConflict, "表里没有这一条：页面是旧的")
}

// 原样保存不算改动：不写库、不记审计，也不把内置的一项变成「已调整」。
func TestSavingTheSameValuesWritesNothing(t *testing.T) {
	h := newHarness(t)
	same := priceInput("2026-09-01", 1.4, 4.4)
	same.SourceURL = "https://vendor.example/pricing"
	_, err := h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01", Price: same})
	require.NoError(t, err)
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.5"),
		ContextLength: f(200_000), SourceURL: "https://vendor.example/models"})
	require.NoError(t, err)
	assert.Empty(t, h.tx.Events())
	assert.Empty(t, h.audit.entries)
	assert.False(t, h.entry("glm-5.4").PriceAdjusted)
}

func TestDeletePrice_OnlyAPendingOne(t *testing.T) {
	h := newHarness(t)
	got, err := h.svc.DeletePrice(h.ctx, admin, DeletePriceInput{Target: h.target("glm-5.4"), EffectiveFrom: "2027-01-01"})
	require.NoError(t, err)
	assert.Empty(t, got.RecalculateFrom)
	assert.Equal(t, []string{"2026-09-01 current", "2026-03-10 past"}, dates(*got.Entry))
	assert.Equal(t, audit_svc.ActionCorrectModelPrice, h.audit.entries[0].Action)
	change := h.detail()["prices"].([]any)[0].(map[string]any)
	assert.Equal(t, 2.0, change["before"].(map[string]any)["input"])
	assert.Nil(t, change["after"])

	_, err = h.svc.DeletePrice(h.ctx, admin, DeletePriceInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01"})
	requireInvalid(t, err, usagekit.FieldError{Field: FieldPriceDate, Reason: ReasonAlreadyActive})
	_, err = h.svc.DeletePrice(h.ctx, admin, DeletePriceInput{Target: h.target("glm-5.4"), EffectiveFrom: "2027-01-01"})
	assert.ErrorIs(t, err, ErrConflict)
}

// 唯一的一条还没生效时，计价规则已经拿它给今天的用量计价：删掉它，今天的账单就变了。
func TestDeletePrice_TheOnlyPriceIsAlreadyInUse(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput("2027-02-01", 1, 2)})
	require.NoError(t, err)
	require.Equal(t, rate(1), h.price("m-1", today).Price.Input)
	got, err := h.svc.DeletePrice(h.ctx, admin, DeletePriceInput{Target: h.target("m-1"), EffectiveFrom: "2027-02-01"})
	require.NoError(t, err)
	assert.Equal(t, today, got.RecalculateFrom)
	assert.Equal(t, usagekit.SourceUnpriced, h.price("m-1", today).Source)
}

// 一条都还没生效的日子按最早的一条计价：动了最早那一条，生效日之前的账单也跟着变，确认时要
// 说出来；动的不是最早那一条，之前的账单不变。
func TestChangingTheEarliestPrice_AlsoRecalculatesTheDaysBeforeIt(t *testing.T) {
	const before = "2025-06-01"
	add := func(h *harness, from string) Target {
		h.t.Helper()
		_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput(from, 1, 2)})
		require.NoError(h.t, err)
		return h.target("m-1")
	}
	for name, tc := range map[string]struct {
		model string
		do    func(*harness) (*Change, error)
		from  string
		want  bool
	}{
		"添加": {"m-1", func(h *harness) (*Change, error) {
			return h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput("2026-12-01", 1, 2)})
		}, "2026-12-01", true},
		"更正最早的一条": {"glm-5.4", func(h *harness) (*Change, error) {
			return h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-03-10",
				Price: priceInput("2026-03-10", 9, 9)})
		}, "2026-03-10", true},
		"更正后来的一条": {"glm-5.4", func(h *harness) (*Change, error) {
			return h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01",
				Price: priceInput("2026-09-01", 9, 9)})
		}, "2026-09-01", false},
		"后来的一条挪到最早": {"glm-5.4", func(h *harness) (*Change, error) {
			return h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01",
				Price: priceInput("2026-02-01", 9, 9)})
		}, "2026-02-01", true},
		"删除还没生效的唯一一条": {"m-1", func(h *harness) (*Change, error) {
			return h.svc.DeletePrice(h.ctx, admin, DeletePriceInput{Target: add(h, "2027-02-01"), EffectiveFrom: "2027-02-01"})
		}, today, true},
		"删除一项": {"m-1", func(h *harness) (*Change, error) {
			return h.svc.Delete(h.ctx, admin, add(h, "2026-12-01"))
		}, "2026-12-01", true},
		"恢复内置": {"claude-opus-5-6", func(h *harness) (*Change, error) {
			_, err := h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("claude-opus-5-6"), EffectiveFrom: "2026-09-01",
				Price: priceInput("2026-09-01", 9, 9)})
			require.NoError(h.t, err)
			return h.svc.Restore(h.ctx, admin, h.target("claude-opus-5-6"))
		}, "2026-09-01", true},
		// 已有的都还没生效，今天之前一直按它们里最早的一条计价：新的一条更早，旧账就换成它。
		"调价排到最早": {"m-1", func(h *harness) (*Change, error) {
			return h.svc.Reprice(h.ctx, admin, RepriceInput{Target: add(h, "2027-02-01"), Price: priceInput("2027-01-01", 9, 9)})
		}, today, true},
		"调价": {"glm-5.4", func(h *harness) (*Change, error) {
			return h.svc.Reprice(h.ctx, admin, RepriceInput{Target: h.target("glm-5.4"), Price: priceInput(today, 9, 9)})
		}, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			got, err := tc.do(h)
			require.NoError(t, err)
			assert.Equal(t, tc.from, got.RecalculateFrom)
			assert.Equal(t, tc.want, got.RecalculatesEarlier)
			// 与真正的计价对得上：改过之后，生效日之前那天取到的就是新的价格（删掉的变成未定价）。
			quote := h.price(tc.model, before)
			switch name {
			case "更正最早的一条", "后来的一条挪到最早", "调价排到最早":
				assert.Equal(t, rate(9), quote.Price.Input)
			case "删除还没生效的唯一一条", "删除一项":
				assert.Equal(t, usagekit.SourceUnpriced, quote.Source)
			case "更正后来的一条", "调价", "添加":
				assert.Equal(t, rate(1), quote.Price.Input)
			case "恢复内置":
				assert.Equal(t, rate(4), quote.Price.Input)
			}
		})
	}
}

func TestSetContext(t *testing.T) {
	h := newHarness(t)
	got, err := h.svc.SetContext(h.ctx, admin, ContextInput{
		Target: h.target("glm-5.4"), ContextLength: f(600_000), SourceURL: source})
	require.NoError(t, err)
	assert.Empty(t, got.RecalculateFrom)
	assert.True(t, got.Entry.ContextAdjusted)
	assert.False(t, got.Entry.PriceAdjusted)
	assert.Equal(t, 600_000, h.contextOf("glm-5.4"))
	assert.Equal(t, audit_svc.ActionChangeModelContext, h.audit.entries[0].Action)
	assert.Equal(t, map[string]any{"name": "glm-5.4", "context": map[string]any{
		"before": map[string]any{"length": 1_000_000.0, "source_url": "https://vendor.example/models"},
		"after":  map[string]any{"length": 600_000.0, "source_url": source},
	}}, h.detail())

	// 清空表示不知道，来源随之清空。
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.4"), SourceURL: source})
	require.NoError(t, err)
	assert.Zero(t, h.contextOf("glm-5.4"))
	assert.Zero(t, h.entry("glm-5.4").Context)
	assert.Nil(t, h.detail()["context"].(map[string]any)["after"])

	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.4"), ContextLength: f(1500.5)})
	requireInvalid(t, err,
		usagekit.FieldError{Field: usagekit.FieldContextLength, Reason: usagekit.ReasonNotInteger},
		usagekit.FieldError{Field: FieldSourceURL, Reason: usagekit.ReasonRequired})
}

func TestRestore_DiscardsEveryAdjustmentOfTheEntry(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Correct(h.ctx, admin, CorrectInput{Target: h.target("glm-5.4"), EffectiveFrom: "2026-09-01",
		Price: priceInput("2026-09-01", 7, 8)})
	require.NoError(t, err)
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.4"), ContextLength: f(600_000), SourceURL: source})
	require.NoError(t, err)

	in := h.target("glm-5.4")
	_, err = h.svc.Delete(h.ctx, admin, in)
	require.ErrorIs(t, err, ErrConflict, "有内置资料的只能恢复")
	got, err := h.svc.Restore(h.ctx, admin, in)
	require.NoError(t, err)
	assert.Equal(t, "2026-09-01", got.RecalculateFrom)
	assert.False(t, got.Entry.PriceAdjusted || got.Entry.ContextAdjusted)
	assert.Equal(t, rate(1.4), h.price("glm-5.4", today).Price.Input)
	assert.Equal(t, 1_000_000, h.contextOf("glm-5.4"))
	assert.Empty(t, h.rows)

	last := h.audit.entries[len(h.audit.entries)-1]
	assert.Equal(t, audit_svc.ActionRestoreModel, last.Action)
	prices := h.detail()["prices"].([]any)
	require.Len(t, prices, 1, "只列真正变了的那一条")
	assert.Equal(t, 7.0, prices[0].(map[string]any)["before"].(map[string]any)["input"])
	assert.Equal(t, 1.4, prices[0].(map[string]any)["after"].(map[string]any)["input"])
	assert.Contains(t, h.detail(), "context")
}

// 只改过上下文长度的一项，恢复内置不碰账单。
func TestRestore_WithoutAPriceChangeLeavesBillsAlone(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.4"), ContextLength: f(600_000), SourceURL: source})
	require.NoError(t, err)
	got, err := h.svc.Restore(h.ctx, admin, h.target("glm-5.4"))
	require.NoError(t, err)
	assert.Empty(t, got.RecalculateFrom)
	_, err = h.svc.Restore(h.ctx, admin, h.target("glm-5.4"))
	assert.ErrorIs(t, err, ErrConflict, "没有可丢弃的调整")
}

func TestDelete_NamesTheModelsThatFallBack(t *testing.T) {
	h := newHarness(t)
	add := func(name string, length *float64, price PriceInput) {
		t.Helper()
		price.SourceURL = source
		_, err := h.svc.Add(h.ctx, admin, AddInput{Name: name, Vendor: "v", ContextLength: length, Price: price})
		require.NoError(t, err)
	}
	add("glm-*", nil, priceInput("2026-10-01", 1, 2))
	add("glm-5*", f(500_000), priceInput("2026-11-01", 3, 4))
	add("glm-7", f(300_000), PriceInput{})
	add("glm-5.6", f(300_000), PriceInput{})

	in := h.target("glm-5*")
	in.DryRun = true
	got, err := h.svc.Delete(h.ctx, admin, in)
	require.NoError(t, err)
	assert.Equal(t, "2026-11-01", got.RecalculateFrom)
	assert.Nil(t, got.Entry)
	assert.Equal(t, []AffectedModel{
		{Name: "glm-5.5", PriceChanges: true, PriceEntry: "glm-*"},
		{Name: "glm-5.6", PriceChanges: true, PriceEntry: "glm-*"},
	}, got.Affected, "有自己价格的 glm-5.4 与归更宽系列管的 glm-7 不受影响")
	assert.Equal(t, "glm-5*", h.entry("glm-5*").Name, "预演不删")

	in.DryRun = false
	_, err = h.svc.Delete(h.ctx, admin, in)
	require.NoError(t, err)
	assert.Equal(t, "glm-*", h.price("glm-5.5", today).Entry)
	last := h.audit.entries[len(h.audit.entries)-1]
	assert.Equal(t, audit_svc.ActionDeleteModel, last.Action)
	assert.Equal(t, "v", h.detail()["vendor"])

	// 删掉一个完整模型名：受影响的就是它自己，没有系列接手时变为未定价。
	add("solo-1", f(300_000), priceInput(today, 1, 2))
	got, err = h.svc.Delete(h.ctx, admin, h.target("solo-1"))
	require.NoError(t, err)
	assert.Equal(t, []AffectedModel{{Name: "solo-1", PriceChanges: true, ContextChanges: true}}, got.Affected)

	in = h.target("glm-5.5")
	_, err = h.svc.Delete(h.ctx, admin, in)
	assert.ErrorIs(t, err, ErrConflict, "内置的一项删不掉")
}

func TestConcurrentSaves_TheLaterOneIsRefused(t *testing.T) {
	// 两人先后保存：第二个拿的是旧版本。
	h := newHarness(t)
	for _, name := range []string{"claude-opus-5-6", "glm-5.4"} {
		stale := h.target(name)
		_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: stale, Price: priceInput("2026-12-30", 6, 30)})
		require.NoError(t, err)
		_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: stale, ContextLength: f(5000), SourceURL: source})
		require.ErrorIs(t, err, ErrConflict)
	}

	// 删掉再加回来的同名一项不是原来那一项。
	_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput(today, 1, 2)})
	require.NoError(t, err)
	stale := h.target("m-1")
	_, err = h.svc.Delete(h.ctx, admin, stale)
	require.NoError(t, err)
	_, err = h.svc.Reprice(h.ctx, admin, RepriceInput{Target: stale, Price: priceInput("2026-12-30", 6, 30)})
	require.ErrorIs(t, err, ErrConflict)
	_, err = h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput(today, 1, 2)})
	require.NoError(t, err)
	_, err = h.svc.Reprice(h.ctx, admin, RepriceInput{Target: stale, Price: priceInput("2026-12-30", 6, 30)})
	require.ErrorIs(t, err, ErrConflict)

	// 两人同时保存：都读到了同一个版本，数据库只让一个写进去，另一个连审计也不留。
	races := map[string]func(Target) error{
		"新建": func(in Target) error {
			_, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: in, ContextLength: f(5000), SourceURL: source})
			return err
		},
		"修改": func(in Target) error {
			_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: in, Price: priceInput("2028-01-01", 6, 30)})
			return err
		},
		"删除": func(in Target) error { _, err := h.svc.Restore(h.ctx, admin, in); return err },
	}
	for name, entry := range map[string]string{"新建": "glm-5.5", "修改": "glm-5.4", "删除": "claude-opus-5-6"} {
		t.Run(name, func(t *testing.T) {
			in := h.target(entry)
			h.beforeWrite = func() {
				_, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: in, ContextLength: f(7000), SourceURL: source})
				require.NoError(t, err)
			}
			audited := len(h.audit.entries)
			require.ErrorIs(t, races[name](in), ErrConflict)
			assert.Len(t, h.audit.entries, audited+1, "只有先保存的那一次记了审计")
			assert.Equal(t, 7000, h.contextOf(entry))
		})
	}
}

func TestEveryWriteFailsWhenTheAuditCannotBeWritten(t *testing.T) {
	h := newHarness(t)
	_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-1", Vendor: "v", Price: priceInput("2027-01-01", 1, 2)})
	require.NoError(t, err)
	_, err = h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("glm-5.5"), ContextLength: f(5000), SourceURL: source})
	require.NoError(t, err)
	added, adjusted := h.target("m-1"), h.target("glm-5.5")

	h.audit.err = assert.AnError
	for name, op := range map[string]func() error{
		"添加": func() error {
			_, err := h.svc.Add(h.ctx, admin, AddInput{Name: "m-2", Vendor: "v", Price: priceInput(today, 1, 2)})
			return err
		},
		"调价": func() error {
			_, err := h.svc.Reprice(h.ctx, admin, RepriceInput{Target: added, Price: priceInput(today, 1, 2)})
			return err
		},
		"更正": func() error {
			_, err := h.svc.Correct(h.ctx, admin, CorrectInput{Target: added, EffectiveFrom: "2027-01-01", Price: priceInput(today, 1, 2)})
			return err
		},
		"上下文": func() error { _, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: adjusted}); return err },
		"恢复":  func() error { _, err := h.svc.Restore(h.ctx, admin, adjusted); return err },
		"删除":  func() error { _, err := h.svc.Delete(h.ctx, admin, added); return err },
	} {
		t.Run(name, func(t *testing.T) {
			before := len(h.tx.Events())
			// 内存表不会回滚，存一份再放回去；真正的回滚由事务事件证明。
			rows := map[int64]any{}
			for id, row := range h.rows {
				rows[id] = row
			}
			require.ErrorIs(t, op(), assert.AnError)
			assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, h.tx.Events()[before:])
			h.restoreRows(rows)
		})
	}
}

// 不合表列的行在落库之前就拒绝，不留审计；内置资料的厂商名不经表单校验，只有这一道。
func TestARowThatDoesNotFitTheTableIsNotWritten(t *testing.T) {
	h := newHarness(t)
	h.svc.builtins = append(h.svc.builtins, builtinEntry(strings.Repeat("v", 65), "long-vendor", 200_000))

	_, err := h.svc.SetContext(h.ctx, admin, ContextInput{Target: h.target("long-vendor"), ContextLength: f(5000), SourceURL: source})

	require.ErrorIs(t, err, model_catalog_entity.ErrInvalid)
	assert.Empty(t, h.rows)
	assert.Empty(t, h.audit.entries)
}
