package providerkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 规格 2026-12-03「加密密钥 › 用途隔离与轮换」：server.encryption_key 是主密钥，
// 每种用途用 HKDF 派生自己的子密钥；不同用途的密文不能互换，同一把主密钥的编号不变。

const (
	purposeA Purpose = "purpose-a"
	purposeB Purpose = "purpose-b"
)

func TestParseKeys_GivenEmpty_ThenNoCipherForAnyPurpose(t *testing.T) {
	keys, err := ParseKeys("  ")
	require.NoError(t, err)
	assert.Nil(t, keys)
	assert.Nil(t, keys.Cipher(PurposeProviderAPIKey))
}

func TestCipher_GivenAPurpose_ThenAnotherPurposeCannotOpenTheValue(t *testing.T) {
	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)

	a, b := keys.Cipher(purposeA), keys.Cipher(purposeB)
	sealed, err := a.Seal(ref, "sk-secret")
	require.NoError(t, err)
	opened, err := a.Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened, "同一用途往返")
	_, err = b.Open(ref, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "另一个用途的密文打不开")

	providerSealed, err := keys.Cipher(PurposeProviderAPIKey).Seal(ref, "sk-secret")
	require.NoError(t, err)
	opened, err = mustCipher(t, testKey('a')).Open(ref, providerSealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened, "ParseKey 就是 provider-api-key 用途")
}

func TestOpen_GivenValueSealedWithTheRawMasterKey_ThenFails(t *testing.T) {
	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)

	_, err = keys.Cipher(PurposeProviderAPIKey).Open(ref, rawMasterSeal(t, testKey('a'), ref, "sk-secret"))

	assert.ErrorIs(t, err, ErrUnopenable, "供应商 key 用的是 HKDF 子密钥，不是主密钥本身")
}

func TestParseKeys_GivenOldMasterKeys_ThenThePurposeCipherOpensThemAndSealsWithTheCurrentKey(t *testing.T) {
	oldKeys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	old := oldKeys.Cipher(PurposeProviderAPIKey)
	sealed, err := old.Seal(ref, "sk-secret")
	require.NoError(t, err)

	keys, err := ParseKeys(testKey('c'), testKey('a'))
	require.NoError(t, err)
	assert.True(t, keys.HasOldKeys())
	current := keys.Cipher(PurposeProviderAPIKey)
	assert.True(t, current.HasOldKeys())
	opened, err := current.Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened)
	assert.True(t, InspectPayload(current, ref, `{"api_key":"`+sealed+`"}`).UsesOldKey,
		"旧主密钥的密文如实报告需要重新加密")

	resealed, err := current.Seal(ref, "sk-secret")
	require.NoError(t, err)
	_, err = old.Open(ref, resealed)
	assert.ErrorIs(t, err, ErrUnopenable, "新密文只用当前主密钥")
}

func TestParseKeys_GivenTheSameMasterKey_ThenTheKeyIDIsUnchangedAcrossPurposes(t *testing.T) {
	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)

	id := keyIDOf(t, mustCipher(t, testKey('a')))
	assert.Equal(t, id, keyIDOf(t, keys.Cipher(purposeA)), "编号仍由主密钥算出")
	assert.Equal(t, id, keyIDOf(t, keys.Cipher(PurposeProviderAPIKey)))
}

// rawMasterSeal 按旧行为用主密钥本身当 AES 密钥加密，证明读的一方用的不是它。
func rawMasterSeal(t *testing.T, encoded string, r Ref, plaintext string) string {
	t.Helper()
	master, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	block, err := aes.NewCipher(master)
	require.NoError(t, err)
	aead, err := cipher.NewGCM(block)
	require.NoError(t, err)
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte(keyIDLabel))
	id := hex.EncodeToString(mac.Sum(nil)[:keyIDBytes])
	nonce := make([]byte, aead.NonceSize())
	_, err = rand.Read(nonce)
	require.NoError(t, err)
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), r.additionalData())
	return sealedPrefix + id + ":" + base64.StdEncoding.EncodeToString(sealed)
}

// 规格 2026-12-03「加密密钥 › 校验」：校验值由主密钥经 HKDF 派生出的「key-check」
// 子密钥算出，单向、不可反推；库里只存它，不存密钥。
func TestCheckValue_GivenAKey_ThenItIsAStableOneWayDigest(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(testKey('a'))
	require.NoError(t, err)
	subkey, err := hkdf.Key(sha256.New, raw, nil, "agentre-server/key-check", keySize)
	require.NoError(t, err)
	mac := hmac.New(sha256.New, subkey)
	mac.Write([]byte("agentre-server/key-check"))

	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	got := keys.CheckValue()

	assert.Equal(t, hex.EncodeToString(mac.Sum(nil)), got, "hex(HMAC-SHA256(子密钥, \"agentre-server/key-check\"))")
	assert.Regexp(t, "^[0-9a-f]{64}$", got)
	assert.Equal(t, got, keys.CheckValue(), "同一把密钥永远算出同一个值")
	assert.NotEqual(t, got, checkValueOf(t, testKey('b')), "换密钥就换校验值")
	assert.NotContains(t, got, base64.StdEncoding.EncodeToString(raw), "校验值里不含密钥原文")
}

// 当前密钥与旧密钥各自算出的校验值用来认出库里的值属于哪一把：两个都不是 = 不符，
// 启动必须失败而不是改写或生成新密钥。
func TestMatchCheck_GivenCurrentOldAndUnknownValues_ThenReportsWhichKeyItIs(t *testing.T) {
	keys, err := ParseKeys(testKey('b'), testKey('a'))
	require.NoError(t, err)
	currentCheck := checkValueOf(t, testKey('b'))
	oldCheck := checkValueOf(t, testKey('a'))

	current, old := keys.MatchCheck(currentCheck)
	assert.True(t, current, "当前密钥")
	assert.False(t, old)

	current, old = keys.MatchCheck(oldCheck)
	assert.False(t, current)
	assert.True(t, old, "旧密钥")

	current, old = keys.MatchCheck(checkValueOf(t, testKey('c')))
	assert.False(t, current, "没配置过的密钥")
	assert.False(t, old)

	current, old = keys.MatchCheck("")
	assert.False(t, current, "空校验值不是任何一把密钥")
	assert.False(t, old)

	var none *Keys
	assert.Empty(t, none.CheckValue())
	current, old = none.MatchCheck(currentCheck)
	assert.False(t, current)
	assert.False(t, old)
}

func checkValueOf(t *testing.T, encoded string) string {
	t.Helper()
	keys, err := ParseKeys(encoded)
	require.NoError(t, err)
	return keys.CheckValue()
}
