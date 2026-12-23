package model_catalog_entity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func TestAdjustment_Check(t *testing.T) {
	for name, tc := range map[string]struct {
		in *Adjustment
		ok bool
	}{
		"完整模型名":  {&Adjustment{Name: "gpt-6-astra", Vendor: "openai"}, true},
		"系列":     {&Adjustment{Name: "gpt-*-astra"}, true},
		"没有名称":   {&Adjustment{Vendor: "openai"}, false},
		"没整理过":   {&Adjustment{Name: "OpenAI/GPT-6"}, false},
		"名称超出列宽": {&Adjustment{Name: strings.Repeat("a", MaxNameLength+1)}, false},
		"厂商超出列宽": {&Adjustment{Name: "a1", Vendor: strings.Repeat("厂", MaxVendorLength+1)}, false},
		"nil":    {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.in.Check()
			if tc.ok {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, ErrInvalid)
		})
	}
}

// 没动过（NULL）与动过之后一条都不剩（[]）是两回事：前者跟随内置，后者没有价格。
func TestAdjustment_PriceListKeepsUntouchedApartFromEmptied(t *testing.T) {
	a := &Adjustment{Name: "m1"}
	prices, adjusted, err := a.PriceList()
	require.NoError(t, err)
	assert.False(t, adjusted)
	assert.Empty(t, prices)

	require.NoError(t, a.SetPriceList(nil))
	prices, adjusted, err = a.PriceList()
	require.NoError(t, err)
	assert.True(t, adjusted)
	assert.Empty(t, prices)
}

// 留空的缓存格读回来仍是留空（按输入价计），0 仍是 0；六位小数不走样。
func TestAdjustment_PriceListRoundTripsExactly(t *testing.T) {
	zero := usagekit.Rate(0)
	want := []usagekit.DatedPrice{{
		EffectiveFrom: "2026-12-22",
		Price:         usagekit.Price{Input: 1_234_567, Output: 10_000_000_000, CacheRead: &zero},
		SourceURL:     "https://example.com/pricing", CheckedOn: "2026-12-22",
	}}
	a := &Adjustment{Name: "m1"}
	require.NoError(t, a.SetPriceList(want))
	got, _, err := a.PriceList()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
