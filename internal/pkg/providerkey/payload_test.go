package providerkey

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// llm_provider 载荷里 api_key 的加解密：只动键名是 api_key（与 syncwire.GuardPayload
// 同一套归一化，apiKey / api-key 也算）的字符串值，其余键原样。

const plainProvider = `{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[{"model_key":"m","model_id":"claude","context_window":200000}],"reach":{"mode":"any"}}`

func decodeMap(t *testing.T, payload string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(payload), &out))
	return out
}

func TestSealPayload_ThenOnlyTheAPIKeyIsEncryptedAndOpenRestoresIt(t *testing.T) {
	c := mustCipher(t, testKey('a'))

	sealed, err := SealPayload(c, ref, plainProvider)
	require.NoError(t, err)

	assert.NotContains(t, sealed, "sk-secret")
	got := decodeMap(t, sealed)
	assert.True(t, IsSealed(got["api_key"].(string)))
	want := decodeMap(t, plainProvider)
	delete(want, "api_key")
	delete(got, "api_key")
	assert.Equal(t, want, got, "除 api_key 外其余键原样")

	opened, err := OpenPayload(c, ref, sealed)
	require.NoError(t, err)
	assert.JSONEq(t, plainProvider, opened)
}

func TestSealPayload_GivenKeyNamedInAnotherStyleOrNested_ThenSealedToo(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	payload := `{"apiKey":"sk-a","extra":{"api-key":"sk-b","note":"keep"},"list":[{"API_KEY":"sk-c"}]}`

	sealed, err := SealPayload(c, ref, payload)
	require.NoError(t, err)

	for _, plain := range []string{"sk-a", "sk-b", "sk-c"} {
		assert.NotContains(t, sealed, plain)
	}
	assert.Contains(t, sealed, `"keep"`)
	opened, err := OpenPayload(c, ref, sealed)
	require.NoError(t, err)
	assert.JSONEq(t, payload, opened)
}

// 没有 key 要加密的载荷（墓碑、空 key、非字符串值）不需要密钥，也不被改写。
func TestSealPayload_GivenNothingToSeal_ThenUnchangedEvenWithoutKey(t *testing.T) {
	var none *Cipher
	for _, payload := range []string{
		``, `{}`, `{"name":"x","api_key":""}`, `{"name":"x","api_key":null}`, `{"name":"x"}`,
	} {
		sealed, err := SealPayload(none, ref, payload)
		require.NoError(t, err, payload)
		assert.Equal(t, payload, sealed, payload)
	}
}

func TestSealPayload_GivenNoKeyConfigured_ThenFails(t *testing.T) {
	var none *Cipher
	_, err := SealPayload(none, ref, plainProvider)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestSealPayload_GivenUndecodablePayload_ThenFailsWithoutEchoingIt(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	_, err := SealPayload(c, ref, `{"api_key":"sk-secret"`)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sk-secret")
}

// 迁移前的明文载荷照常读：没有密文要解，原样交回（逐字节，不重编码）。
func TestOpenPayload_GivenLegacyPlaintext_ThenReturnedVerbatim(t *testing.T) {
	var none *Cipher
	opened, err := OpenPayload(none, ref, plainProvider)
	require.NoError(t, err)
	assert.Equal(t, plainProvider, opened)
}

func TestOpenPayload_GivenWrongKey_ThenFails(t *testing.T) {
	sealed, err := SealPayload(mustCipher(t, testKey('a')), ref, plainProvider)
	require.NoError(t, err)
	_, err = OpenPayload(mustCipher(t, testKey('b')), ref, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
}

// 升级迁移用的那一版：已加密的值原样保留，只加密还是明文的——跑两遍与跑一遍结果相同。
func TestSealPlaintextPayload_ThenIdempotent(t *testing.T) {
	c := mustCipher(t, testKey('a'))

	first, changed, err := SealPlaintextPayload(c, ref, plainProvider)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NotContains(t, first, "sk-secret")

	second, changed, err := SealPlaintextPayload(c, ref, first)
	require.NoError(t, err)
	assert.False(t, changed, "已经是密文的载荷不再改写")
	assert.Equal(t, first, second)

	opened, err := OpenPayload(c, ref, second)
	require.NoError(t, err)
	assert.JSONEq(t, plainProvider, opened)
}

func TestSealPlaintextPayload_GivenNothingToSeal_ThenUnchangedWithoutKey(t *testing.T) {
	var none *Cipher
	out, changed, err := SealPlaintextPayload(none, ref, `{"name":"x","api_key":""}`)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, `{"name":"x","api_key":""}`, out)
}

func TestSealPlaintextPayload_GivenPlaintextButNoKey_ThenFails(t *testing.T) {
	var none *Cipher
	_, _, err := SealPlaintextPayload(none, ref, plainProvider)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

// StripPayload 给不该拿到 key 的设备用：每一层的 api_key 键整个删掉（不论值的类型），别的键
// 原样；没有可删的键时逐字节原样；解不开时报错且错误里没有载荷内容。
func TestStripPayload(t *testing.T) {
	out, err := StripPayload(`{"name":"x","api_key":"sk-1","nested":[{"apiKey":"sk-2","keep":1}],"Api-Key":null}`)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"x","nested":[{"keep":1}]}`, out)

	plain := `{"name":"x", "base_url":"https://a?b=1&c=2"}`
	out, err = StripPayload(plain)
	require.NoError(t, err)
	assert.Equal(t, plain, out)

	_, err = StripPayload(`{"api_key":"sk-secret"`)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "sk-secret")
}
