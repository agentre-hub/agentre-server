package providerkey

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 规格 2026-11-25「凭据 › server」：供应商 key 以应用层加密后存储，加密密钥来自 server
// 配置、不进数据库。这里钉住加解密本身：密文与明文可区分、绑定到它所属的账号与供应商、
// 换了密钥或被篡改都打不开，并且错误里不带任何密文或明文。

func testKey(b byte) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
}

func mustCipher(t *testing.T, encoded string) *Cipher {
	t.Helper()
	c, err := ParseKey(encoded)
	require.NoError(t, err)
	require.NotNil(t, c)
	return c
}

var ref = Ref{UserID: 7, SyncID: "prov-1"}

func TestParseKey_GivenEmpty_ThenNotConfigured(t *testing.T) {
	c, err := ParseKey("  ")
	assert.NoError(t, err)
	assert.Nil(t, c, "没配密钥 = 没有 Cipher，而不是一把零值密钥")
}

func TestParseKey_GivenMalformedKey_ThenRejected(t *testing.T) {
	for name, encoded := range map[string]string{
		"not base64":   "not base64 !!",
		"16 bytes":     base64.StdEncoding.EncodeToString(make([]byte, 16)),
		"33 bytes":     base64.StdEncoding.EncodeToString(make([]byte, 33)),
		"64 hex chars": strings.Repeat("ab", 32),
	} {
		t.Run(name, func(t *testing.T) {
			c, err := ParseKey(encoded)
			assert.ErrorIs(t, err, ErrInvalidKey)
			assert.Nil(t, c)
			assert.NotContains(t, err.Error(), encoded, "错误里不回显密钥")
		})
	}
}

func TestSeal_ThenOpenRoundTripsAndCiphertextIsDistinguishable(t *testing.T) {
	c := mustCipher(t, testKey('a'))

	sealed, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)

	assert.True(t, IsSealed(sealed))
	assert.True(t, strings.HasPrefix(sealed, "enc:v1:"))
	assert.NotContains(t, sealed, "sk-secret")
	assert.False(t, IsSealed("sk-secret"))

	opened, err := c.Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened)
}

func TestSeal_GivenSameValueTwice_ThenFreshNonceEachTime(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	first, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)
	second, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)
	assert.NotEqual(t, first, second, "同一个 key 两次加密的密文不同，库里看不出两行是不是同一把 key")
}

// 空 key 就是「没填」，不加密：账号没有 key 时不需要密钥。
func TestSeal_GivenEmpty_ThenStaysEmptyEvenWithoutKey(t *testing.T) {
	var none *Cipher
	sealed, err := none.Seal(ref, "")
	require.NoError(t, err)
	assert.Equal(t, "", sealed)
	opened, err := none.Open(ref, "")
	require.NoError(t, err)
	assert.Equal(t, "", opened)
}

// 上行的值一律当明文：一个长得像密文的值也要再加一层，打开后原样还给它的主人——
// 不然这台设备就能把别人的密文塞进自己账号、再借 server 之手解开。
func TestSeal_GivenValueThatLooksSealed_ThenSealsItAgain(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	inner, err := c.Seal(Ref{UserID: 8, SyncID: "other"}, "sk-other")
	require.NoError(t, err)

	outer, err := c.Seal(ref, inner)
	require.NoError(t, err)
	assert.NotEqual(t, inner, outer)

	opened, err := c.Open(ref, outer)
	require.NoError(t, err)
	assert.Equal(t, inner, opened, "解开的是它上行时那串字面量，不是别人的 key")
}

func TestOpen_GivenWrongKey_ThenFails(t *testing.T) {
	sealed, err := mustCipher(t, testKey('a')).Seal(ref, "sk-secret")
	require.NoError(t, err)

	_, err = mustCipher(t, testKey('b')).Open(ref, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
	assert.NotContains(t, err.Error(), sealed, "错误里不带密文")
}

func TestOpen_GivenTamperedCiphertext_ThenFails(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	sealed, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, "enc:v1:"))
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0x01
	tampered := "enc:v1:" + base64.StdEncoding.EncodeToString(raw)

	_, err = c.Open(ref, tampered)
	assert.ErrorIs(t, err, ErrUnopenable)
}

func TestOpen_GivenTruncatedOrGarbledEnvelope_ThenFails(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	for _, stored := range []string{"enc:v1:", "enc:v1:AAAA", "enc:v1:!!!not-base64"} {
		_, err := c.Open(ref, stored)
		assert.ErrorIs(t, err, ErrUnopenable, stored)
	}
}

// 密文绑定在它所属的（账号, 供应商）上：搬到另一个账号或另一个供应商名下就打不开。
func TestOpen_GivenCiphertextMovedToAnotherAccountOrProvider_ThenFails(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	sealed, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)

	_, err = c.Open(Ref{UserID: 8, SyncID: "prov-1"}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "换了账号")
	_, err = c.Open(Ref{UserID: 7, SyncID: "prov-2"}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "换了供应商")
}

// 升级迁移之前（以及滚动发布时旧副本刚写下）的明文照常读得出来：它没有信封，就是值本身。
func TestOpen_GivenLegacyPlaintext_ThenReturnsItUnchanged(t *testing.T) {
	opened, err := mustCipher(t, testKey('a')).Open(ref, "sk-legacy")
	require.NoError(t, err)
	assert.Equal(t, "sk-legacy", opened)

	var none *Cipher
	opened, err = none.Open(ref, "sk-legacy")
	require.NoError(t, err)
	assert.Equal(t, "sk-legacy", opened)
}

// 没配密钥：写不进非空 key、也读不出密文，绝不退回明文存储。
func TestCipher_GivenNoKeyConfigured_ThenSealAndOpenOfASealedValueFail(t *testing.T) {
	sealed, err := mustCipher(t, testKey('a')).Seal(ref, "sk-secret")
	require.NoError(t, err)

	var none *Cipher
	_, err = none.Seal(ref, "sk-secret")
	assert.ErrorIs(t, err, ErrNotConfigured)
	_, err = none.Open(ref, sealed)
	assert.ErrorIs(t, err, ErrNotConfigured)
}

func TestDefault_ThenReturnsWhatWasSet(t *testing.T) {
	t.Cleanup(func() { SetDefault(nil) })
	assert.Nil(t, Default())
	c := mustCipher(t, testKey('a'))
	SetDefault(c)
	assert.Same(t, c, Default())
}
