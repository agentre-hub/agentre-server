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

// 存着的 key 不是密文：整份载荷打不开，而不是把明文当 key 交出去；空 key 照常打开。
func TestOpenPayload_GivenPlaintextKey_ThenFailsButEmptyKeyOpensVerbatim(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	opened, err := OpenPayload(c, ref, plainProvider)
	require.ErrorIs(t, err, ErrUnopenable)
	assert.Empty(t, opened)
	assert.NotContains(t, err.Error(), "sk-secret")

	var none *Cipher
	for _, payload := range []string{``, `{}`, `{"name":"x", "api_key":""}`, `{"name":"x","api_key":null}`} {
		opened, err := OpenPayload(none, ref, payload)
		require.NoError(t, err, payload)
		assert.Equal(t, payload, opened)
	}
}

func TestOpenPayload_GivenWrongKey_ThenFails(t *testing.T) {
	sealed, err := SealPayload(mustCipher(t, testKey('a')), ref, plainProvider)
	require.NoError(t, err)
	_, err = OpenPayload(mustCipher(t, testKey('b')), ref, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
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

func sealValue(t *testing.T, c *Cipher, value string) string {
	t.Helper()
	sealed, err := c.Seal(ref, value)
	require.NoError(t, err)
	return sealed
}

func payloadWith(t *testing.T, keys ...string) string {
	t.Helper()
	list := make([]map[string]string, 0, len(keys))
	for _, key := range keys {
		list = append(list, map[string]string{"api_key": key})
	}
	out, err := json.Marshal(map[string]any{"name": "x", "list": list})
	require.NoError(t, err)
	return string(out)
}

// InspectPayload 是启动检查的判据：密钥编号认不认得、有没有还在用旧密钥的、有没有损坏的。
func TestInspectPayload(t *testing.T) {
	old, current, foreign := mustCipher(t, testKey('a')), mustCipher(t, testKey('b')), mustCipher(t, testKey('c'))
	rotating, err := ParseKey(testKey('b'), testKey('a'))
	require.NoError(t, err)
	var none *Cipher
	elsewhere, err := current.Seal(Ref{UserID: 8, SyncID: ref.SyncID}, "sk-other")
	require.NoError(t, err)
	foreignID := keyIDOf(t, foreign)

	for name, tc := range map[string]struct {
		c       *Cipher
		payload string
		want    Inspection
	}{
		"nothing stored, no key configured": {none, `{"name":"x","api_key":""}`, Inspection{}},
		"empty tombstone payload":           {none, `{}`, Inspection{}},
		"sealed with the current key":       {rotating, payloadWith(t, sealValue(t, current, "k")), Inspection{}},
		"sealed with an old key":            {rotating, payloadWith(t, sealValue(t, old, "k")), Inspection{UsesOldKey: true}},
		"unknown key id":                    {rotating, payloadWith(t, sealValue(t, foreign, "k")), Inspection{MissingKeyID: foreignID}},
		"unknown key id, garbled body":      {rotating, payloadWith(t, "enc:v1:"+foreignID+":!!!"), Inspection{MissingKeyID: foreignID}},
		"sealed, no key configured":         {none, payloadWith(t, sealValue(t, foreign, "k")), Inspection{MissingKeyID: foreignID}},
		"plaintext":                         {rotating, payloadWith(t, "sk-plain"), Inspection{Damaged: true}},
		"plaintext, no key configured":      {none, payloadWith(t, "sk-plain"), Inspection{Damaged: true}},
		"envelope without a key id":         {none, payloadWith(t, "enc:v1:AAAA"), Inspection{Damaged: true}},
		"malformed key id":                  {rotating, payloadWith(t, "enc:v1:XYZ:AAAA"), Inspection{Damaged: true}},
		"corrupt under the current key":     {rotating, payloadWith(t, tamper(t, sealValue(t, current, "k"))), Inspection{Damaged: true}},
		"moved from another account":        {rotating, payloadWith(t, elsewhere), Inspection{Damaged: true}},
		"corrupt under an old key":          {rotating, payloadWith(t, tamper(t, sealValue(t, old, "k"))), Inspection{UsesOldKey: true, Damaged: true}},
		"several values in one payload": {
			rotating, payloadWith(t, sealValue(t, current, "k"), sealValue(t, old, "k"), "sk-plain"),
			Inspection{UsesOldKey: true, Damaged: true},
		},
		"undecodable payload": {rotating, `{"api_key":`, Inspection{Damaged: true}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, InspectPayload(tc.c, ref, tc.payload))
		})
	}
}

// ResealPayload 只把旧密钥加密、且打得开的值换成当前密钥：其余的值（当前密钥的、损坏的、
// 不是密文的、编号认不得的）一个字节都不动。
func TestResealPayload_ThenOnlyOpenableOldValuesMoveToTheCurrentKey(t *testing.T) {
	old, current := mustCipher(t, testKey('a')), mustCipher(t, testKey('b'))
	rotating, err := ParseKey(testKey('b'), testKey('a'))
	require.NoError(t, err)
	kept := []string{
		sealValue(t, current, "sk-current"),
		tamper(t, sealValue(t, old, "sk-broken")),
		"sk-plain",
		sealValue(t, mustCipher(t, testKey('c')), "sk-foreign"),
	}

	out, changed, err := ResealPayload(rotating, ref, payloadWith(t, append([]string{sealValue(t, old, "sk-old")}, kept...)...))

	require.NoError(t, err)
	assert.True(t, changed)
	list := decodeMap(t, out)["list"].([]any)
	require.Len(t, list, 5)
	opened, err := current.Open(ref, list[0].(map[string]any)["api_key"].(string))
	require.NoError(t, err, "换过之后只靠当前密钥就打得开")
	assert.Equal(t, "sk-old", opened)
	for i, want := range kept {
		assert.Equal(t, want, list[i+1].(map[string]any)["api_key"])
	}

	again, changed, err := ResealPayload(rotating, ref, out)
	require.NoError(t, err)
	assert.False(t, changed, "换过的再来一次就没有可换的")
	assert.Equal(t, out, again)
}

func TestResealPayload_ThenOtherKeysAreUntouched(t *testing.T) {
	sealed, err := SealPayload(mustCipher(t, testKey('a')), ref, plainProvider)
	require.NoError(t, err)
	rotating, err := ParseKey(testKey('b'), testKey('a'))
	require.NoError(t, err)

	out, changed, err := ResealPayload(rotating, ref, sealed)
	require.NoError(t, err)
	assert.True(t, changed)
	opened, err := OpenPayload(mustCipher(t, testKey('b')), ref, out)
	require.NoError(t, err)
	assert.JSONEq(t, plainProvider, opened)
}
