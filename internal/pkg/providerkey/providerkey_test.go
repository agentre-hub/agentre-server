package providerkey

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"regexp"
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
	_, err = c.Open(ref, tamper(t, sealed))
	assert.ErrorIs(t, err, ErrUnopenable)
}

func TestOpen_GivenTruncatedOrGarbledEnvelope_ThenFails(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	prefix := "enc:v1:" + keyIDOf(t, c) + ":"
	for _, stored := range []string{
		"enc:v1:", "enc:v1:AAAA", "enc:v1:!!!not-base64", prefix, prefix + "AAAA", prefix + "!!!not-base64",
	} {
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

// 没有信封的值不是本包写下的：一律当数据损坏，不当 key 交出去，错误里也不回显它。空值
// 仍然是「没填 key」。
func TestOpen_GivenValueThatIsNotCiphertext_ThenFailsWithoutEchoingIt(t *testing.T) {
	var none *Cipher
	for name, c := range map[string]*Cipher{"configured": mustCipher(t, testKey('a')), "not configured": none} {
		t.Run(name, func(t *testing.T) {
			opened, err := c.Open(ref, "sk-plaintext")
			require.ErrorIs(t, err, ErrUnopenable)
			assert.Empty(t, opened)
			assert.NotContains(t, err.Error(), "sk-plaintext")

			opened, err = c.Open(ref, "")
			assert.NoError(t, err)
			assert.Empty(t, opened)
		})
	}
}

// keyIDOf 从一段新密文的信封里取出当前密钥的编号。
func keyIDOf(t *testing.T, c *Cipher) string {
	t.Helper()
	sealed, err := c.Seal(ref, "probe")
	require.NoError(t, err)
	m := regexp.MustCompile(`^enc:v1:([0-9a-f]{16}):`).FindStringSubmatch(sealed)
	require.Len(t, m, 2, "密文带着 16 位十六进制的密钥编号")
	return m[1]
}

// tamper 翻转密文正文的最后一个字节，信封与密钥编号不动。
func tamper(t *testing.T, sealed string) string {
	t.Helper()
	i := strings.LastIndex(sealed, ":") + 1
	raw, err := base64.StdEncoding.DecodeString(sealed[i:])
	require.NoError(t, err)
	raw[len(raw)-1] ^= 0x01
	return sealed[:i] + base64.StdEncoding.EncodeToString(raw)
}

// 密钥编号由密钥单向算出：同一把密钥总是同一个编号、不同密钥编号不同；它既不是密钥的
// 片段，也不是密钥的裸哈希。
func TestSeal_ThenCiphertextCarriesAOneWayKeyID(t *testing.T) {
	a := keyIDOf(t, mustCipher(t, testKey('a')))

	assert.Equal(t, a, keyIDOf(t, mustCipher(t, testKey('a'))))
	assert.NotEqual(t, a, keyIDOf(t, mustCipher(t, testKey('b'))))
	raw := []byte(strings.Repeat("a", 32))
	plainHash := sha256.Sum256(raw)
	assert.NotContains(t, hex.EncodeToString(raw), a)
	assert.NotContains(t, hex.EncodeToString(plainHash[:]), a)
}

// 轮换：旧密钥只用来解密，新密文一律用当前密钥。
func TestParseKey_GivenOldKeys_ThenOpensWithThemButSealsOnlyWithTheCurrentKey(t *testing.T) {
	first, second, current := mustCipher(t, testKey('a')), mustCipher(t, testKey('b')), mustCipher(t, testKey('c'))
	c, err := ParseKey(testKey('c'), testKey('a'), testKey('b'))
	require.NoError(t, err)

	for _, old := range []*Cipher{first, second} {
		sealed, err := old.Seal(ref, "sk-secret")
		require.NoError(t, err)
		opened, err := c.Open(ref, sealed)
		require.NoError(t, err)
		assert.Equal(t, "sk-secret", opened)
		_, err = c.Open(Ref{UserID: 8, SyncID: ref.SyncID}, sealed)
		assert.ErrorIs(t, err, ErrUnopenable, "旧密文同样绑在它的账号上")
	}
	sealed, err := c.Seal(ref, "sk-secret")
	require.NoError(t, err)
	opened, err := current.Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened)
	_, err = first.Open(ref, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
}

// 编号决定用哪把密钥：把一段密文的编号换成另一把已配置密钥的，仍然打不开。
func TestOpen_GivenKeyIDSwappedToAnotherConfiguredKey_ThenFails(t *testing.T) {
	a, b := mustCipher(t, testKey('a')), mustCipher(t, testKey('b'))
	c, err := ParseKey(testKey('b'), testKey('a'))
	require.NoError(t, err)
	sealed, err := a.Seal(ref, "sk-secret")
	require.NoError(t, err)

	_, err = c.Open(ref, strings.Replace(sealed, keyIDOf(t, a), keyIDOf(t, b), 1))

	assert.ErrorIs(t, err, ErrUnopenable)
}

func TestParseKey_GivenOldKeys_ThenHasOldKeysCountsOnlyKeysOtherThanTheCurrentOne(t *testing.T) {
	var none *Cipher
	assert.False(t, none.HasOldKeys())
	assert.Equal(t, 0, none.OldKeyCount(), "没配密钥时没有旧密钥")
	for name, tc := range map[string]struct {
		old  []string
		want bool
		// count 是后台概览显示的「旧密钥 N 把」：只数除当前密钥之外的那几把。
		count int
	}{
		"none":             {nil, false, 0},
		"blank entries":    {[]string{"", "  "}, false, 0},
		"same as current":  {[]string{testKey('a')}, false, 0},
		"a different one":  {[]string{"", testKey('b')}, true, 1},
		"current plus old": {[]string{testKey('a'), testKey('b')}, true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := ParseKey(testKey('a'), tc.old...)
			require.NoError(t, err)
			assert.Equal(t, tc.want, c.HasOldKeys())
			assert.Equal(t, tc.count, c.OldKeyCount())
		})
	}
}

// 两把旧密钥时计数是 2：轮换留下的旧钥可以一把一把移除，概览要的是把数。
func TestOldKeyCount_GivenTwoOldKeys_ThenTwo(t *testing.T) {
	c, err := ParseKey(testKey('a'), testKey('b'), testKey('c'))
	require.NoError(t, err)
	assert.Equal(t, 2, c.OldKeyCount())
}

func TestParseKey_GivenMalformedOldKey_ThenRejectedWithoutEchoingIt(t *testing.T) {
	c, err := ParseKey(testKey('a'), testKey('b'), "not-a-key")
	require.ErrorIs(t, err, ErrInvalidKey)
	assert.Nil(t, c)
	assert.NotContains(t, err.Error(), "not-a-key")
}

// 只配旧密钥、没配当前密钥：没有一把能写新密文的密钥，是配置错误，不当成「没配」放过去。
func TestParseKey_GivenOldKeysWithoutCurrentKey_ThenRejected(t *testing.T) {
	c, err := ParseKey("", testKey('b'))
	assert.ErrorIs(t, err, ErrCurrentKeyMissing)
	assert.Nil(t, c)

	c, err = ParseKey("", " ", "")
	assert.NoError(t, err, "空条目等于没配旧密钥")
	assert.Nil(t, c)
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

// 密文除了绑在（账号, 同步标识）上，还绑在「它属于哪一类对象」上。同一个用途、同一对
// 标识下，一段自动化 Webhook 的密文当供应商 key 递进来也打不开：两个域各有自己的
// 用途，用途之外再加一层对象标签，搬家的那条路就彻底堵死了。
func TestOpen_GivenCiphertextOfAnotherObject_ThenFails(t *testing.T) {
	c := mustCipher(t, testKey('a'))
	sealed, err := c.Seal(Ref{UserID: 7, SyncID: "01JAUTO1", Object: RefObjectAutomationWebhook},
		"hook-token")
	require.NoError(t, err)

	_, err = c.Open(Ref{UserID: 7, SyncID: "01JAUTO1"}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "零值的 Object 是供应商 key 那一类")
	_, err = c.Open(Ref{UserID: 7, SyncID: "01JAUTO2", Object: RefObjectAutomationWebhook}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "换了自动化")
}

// 每种用途派生自己的子密钥，而派生本身是纯函数，不改任何包级全局状态：只有显式安装
// （SetDefaultKeys / SetDefault）才会把一套主密钥装进进程，清空默认（SetDefault(nil) 或
// SetDefaultKeys(nil)）必须同时清空 CipherFor。
func TestCipherFor_GivenExplicitInstallation_ThenDerivingHasNoSideEffectAndClearResetsBoth(t *testing.T) {
	SetDefault(nil)
	t.Cleanup(func() { SetDefault(nil) })

	// 只派生不安装：Default 与 CipherFor 都保持 nil。
	keysA, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	providerA := keysA.Cipher(PurposeProviderAPIKey)
	require.NotNil(t, providerA)
	assert.Nil(t, Default(), "派生不能偷偷装进默认 Cipher")
	assert.Nil(t, CipherFor(PurposeAutomationWebhook), "派生不能偷偷装进全局密钥集")

	// 显式安装 A：Default 是供应商 key 用途，CipherFor 在同一套主密钥上派生别的用途。
	SetDefaultKeys(keysA)
	require.NotNil(t, Default())
	hook := CipherFor(PurposeAutomationWebhook)
	require.NotNil(t, hook)

	hookRef := Ref{UserID: 7, SyncID: "01JAUTO1", Object: RefObjectAutomationWebhook}
	sealed, err := hook.Seal(hookRef, "hook-token")
	require.NoError(t, err)
	_, err = Default().Open(hookRef, sealed)
	assert.ErrorIs(t, err, ErrUnopenable, "另一个用途的子密钥解不开它")
	opened, err := hook.Open(hookRef, sealed)
	require.NoError(t, err)
	assert.Equal(t, "hook-token", opened)

	// 之后再从另一套密钥 B 派生，不得覆盖已安装的 A。
	keysB, err := ParseKeys(testKey('b'))
	require.NoError(t, err)
	_ = keysB.Cipher(PurposeProviderAPIKey)
	_ = keysB.Cipher(PurposeAutomationWebhook)
	openedAgain, err := CipherFor(PurposeAutomationWebhook).Open(hookRef, sealed)
	require.NoError(t, err, "派生别的密钥集不得覆盖已装好的主密钥集")
	assert.Equal(t, "hook-token", openedAgain)

	// SetDefault(nil) 必须同时清掉 Default 与 CipherFor。
	SetDefault(nil)
	assert.Nil(t, Default())
	assert.Nil(t, CipherFor(PurposeAutomationWebhook), "清空默认后 CipherFor 也必须是 nil")

	// 通过 SetDefault 装入由 ParseKey 派生的 Cipher 时，CipherFor 与之保持同一套主密钥集。
	SetDefault(providerA)
	require.NotNil(t, CipherFor(PurposeAutomationWebhook))
	openedViaDefault, err := CipherFor(PurposeAutomationWebhook).Open(hookRef, sealed)
	require.NoError(t, err)
	assert.Equal(t, "hook-token", openedViaDefault)

	// SetDefaultKeys(nil) 同样同时清空两处。
	SetDefaultKeys(nil)
	assert.Nil(t, Default())
	assert.Nil(t, CipherFor(PurposeAutomationWebhook))
}

// Inspect 与 Reseal 面向单个密文列（如 automation_webhooks.token_sealed / secret_sealed）：
// 判据与载荷级 InspectPayload / ResealPayload 完全一致。
func TestCipher_InspectAndResealSingleValue(t *testing.T) {
	oldKeys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	curKeys, err := ParseKeys(testKey('b'))
	require.NoError(t, err)
	rotKeys, err := ParseKeys(testKey('b'), testKey('a'))
	require.NoError(t, err)
	foreignKeys, err := ParseKeys(testKey('c'))
	require.NoError(t, err)

	oldC := oldKeys.Cipher(PurposeAutomationWebhook)
	curC := curKeys.Cipher(PurposeAutomationWebhook)
	rotC := rotKeys.Cipher(PurposeAutomationWebhook)
	foreignC := foreignKeys.Cipher(PurposeAutomationWebhook)
	var none *Cipher

	hookRef := Ref{UserID: 7, SyncID: "01JAUTO1", Object: RefObjectAutomationWebhook}
	otherRef := Ref{UserID: 8, SyncID: "01JAUTO1", Object: RefObjectAutomationWebhook}

	seal := func(c *Cipher, r Ref, v string) string {
		s, err := c.Seal(r, v)
		require.NoError(t, err)
		return s
	}
	oldSealed := seal(oldC, hookRef, "hook-token")
	curSealed := seal(curC, hookRef, "hook-token")
	foreignSealed := seal(foreignC, hookRef, "hook-token")
	foreignID := keyIDOf(t, foreignC)
	wrongPurpose := seal(oldKeys.Cipher(PurposeProviderAPIKey), hookRef, "hook-token")

	assert.Equal(t, Inspection{}, none.Inspect(hookRef, ""), "空串视为未填")
	assert.Equal(t, Inspection{}, rotC.Inspect(hookRef, curSealed))
	assert.Equal(t, Inspection{UsesOldKey: true}, rotC.Inspect(hookRef, oldSealed))
	assert.Equal(t, Inspection{MissingKeyID: foreignID}, rotC.Inspect(hookRef, foreignSealed))
	assert.Equal(t, Inspection{MissingKeyID: foreignID}, none.Inspect(hookRef, foreignSealed))
	assert.Equal(t, Inspection{Damaged: true}, rotC.Inspect(hookRef, "plain-token"))
	assert.Equal(t, Inspection{Damaged: true}, none.Inspect(hookRef, "plain-token"))
	assert.Equal(t, Inspection{Damaged: true}, rotC.Inspect(hookRef, "enc:v1:AAAA"))
	assert.Equal(t, Inspection{Damaged: true}, rotC.Inspect(hookRef, tamper(t, curSealed)))
	assert.Equal(t, Inspection{Damaged: true}, rotC.Inspect(hookRef, seal(curC, otherRef, "hook-token")))
	assert.Equal(t, Inspection{UsesOldKey: true, Damaged: true}, rotC.Inspect(hookRef, tamper(t, oldSealed)))
	assert.Equal(t, Inspection{UsesOldKey: true, Damaged: true}, rotC.Inspect(hookRef, wrongPurpose))

	// Reseal：只有旧密钥且打得开的值才换到当前密钥；其余一律原样且 changed=false。
	resealed, changed, err := rotC.Reseal(hookRef, oldSealed)
	require.NoError(t, err)
	assert.True(t, changed)
	opened, err := curC.Open(hookRef, resealed)
	require.NoError(t, err, "换过之后只靠当前密钥就打得开")
	assert.Equal(t, "hook-token", opened)

	for name, val := range map[string]string{
		"empty":           "",
		"already current": curSealed,
		"corrupt old":     tamper(t, oldSealed),
		"plaintext":       "plain-token",
		"foreign":         foreignSealed,
		"wrong purpose":   wrongPurpose,
	} {
		out, did, err := rotC.Reseal(hookRef, val)
		require.NoError(t, err, name)
		assert.False(t, did, name)
		assert.Equal(t, val, out, name)
	}
}
