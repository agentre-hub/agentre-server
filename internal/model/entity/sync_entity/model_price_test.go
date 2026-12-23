package sync_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"
)

func TestParseModelPrice(t *testing.T) {
	got, err := ParseModelPrice([]byte(`{"provider_key":" relay ","name":" GPT-6* ","input":1.5,"output":7,"cache_read":0}`))
	require.NoError(t, err)
	assert.Equal(t, "relay", got.ProviderKey)
	assert.Equal(t, "GPT-6*", got.Name)
	assert.Equal(t, usagekit.Rate(1_500_000), got.Price.Input)
	require.NotNil(t, got.Price.CacheRead, "0 是免费，与没填不同")
	assert.Nil(t, got.Price.CacheWrite5m)

	_, err = ParseModelPrice([]byte(`{"provider_key":"p","name":"m","input":1}`))
	var invalid *usagekit.FieldError
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, usagekit.FieldOutput, invalid.Field)

	_, err = ParseModelPrice([]byte(`{"name":"m","input":1,"output":1}`))
	assert.ErrorIs(t, err, syncwire.ErrPayloadMissingField)
}

func TestModelPriceKey_NormalisesBothParts(t *testing.T) {
	assert.Equal(t, syncwire.ModelPriceKey("relay", "claude-opus-5"),
		ModelPriceKey(" relay", "anthropic/Claude-Opus-5-20261001"))
}
