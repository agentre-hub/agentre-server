package providerkey

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitUpstreamTokenPurpose_IsolatedFromProviderAPIKey(t *testing.T) {
	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)

	gitCipher := keys.Cipher(PurposeGitUpstreamToken)
	provCipher := keys.Cipher(PurposeProviderAPIKey)
	r := Ref{UserID: 9, SyncID: "proj-sync-1"}

	sealed, err := gitCipher.Seal(r, "ghp_secret_upstream_token")
	require.NoError(t, err)
	assert.True(t, IsSealed(sealed))
	assert.NotContains(t, sealed, "ghp_secret_upstream_token")

	// 同用途、同 Ref 可解开
	plain, err := gitCipher.Open(r, sealed)
	require.NoError(t, err)
	assert.Equal(t, "ghp_secret_upstream_token", plain)

	// 换用途（provider-api-key）打不开
	_, err = provCipher.Open(r, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)

	// 换账号或项目打不开
	_, err = gitCipher.Open(Ref{UserID: 10, SyncID: "proj-sync-1"}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
	_, err = gitCipher.Open(Ref{UserID: 9, SyncID: "proj-sync-2"}, sealed)
	assert.ErrorIs(t, err, ErrUnopenable)
}

func TestDefaultKeysAndGitUpstreamSingleton(t *testing.T) {
	prevKeys := DefaultKeys()
	prevGit := DefaultGitUpstream()
	t.Cleanup(func() {
		SetDefaultKeys(prevKeys)
		SetDefaultGitUpstream(prevGit)
	})

	keys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	SetDefaultKeys(keys)
	SetDefaultGitUpstream(keys.Cipher(PurposeGitUpstreamToken))

	assert.Same(t, keys, DefaultKeys())
	require.NotNil(t, DefaultGitUpstream())

	r := Ref{UserID: 1, SyncID: "p1"}
	sealed, err := DefaultGitUpstream().Seal(r, "tok-1")
	require.NoError(t, err)
	plain, err := DefaultGitUpstream().Open(r, sealed)
	require.NoError(t, err)
	assert.Equal(t, "tok-1", plain)
}

func TestInspectAndResealValue(t *testing.T) {
	oldKeys, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	oldCipher := oldKeys.Cipher(PurposeGitUpstreamToken)

	rotKeys, err := ParseKeys(testKey('b'), testKey('a'))
	require.NoError(t, err)
	rotCipher := rotKeys.Cipher(PurposeGitUpstreamToken)

	newOnlyKeys, err := ParseKeys(testKey('b'))
	require.NoError(t, err)
	newOnlyCipher := newOnlyKeys.Cipher(PurposeGitUpstreamToken)

	r := Ref{UserID: 5, SyncID: "proj-1"}
	sealedOld, err := oldCipher.Seal(r, "tok-old")
	require.NoError(t, err)

	// 空值无异常
	assert.Equal(t, Inspection{}, InspectValue(rotCipher, r, ""))

	// 旧密钥识别为 UsesOldKey
	insp := InspectValue(rotCipher, r, sealedOld)
	assert.True(t, insp.UsesOldKey)
	assert.False(t, insp.Damaged)
	assert.Empty(t, insp.MissingKeyID)

	// ResealValue 换成当前密钥
	resealed, changed, err := ResealValue(rotCipher, r, sealedOld)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NotEqual(t, sealedOld, resealed)

	// 换完后仅靠新密钥即可解开，且再次 ResealValue 是幂等无操作
	plain, err := newOnlyCipher.Open(r, resealed)
	require.NoError(t, err)
	assert.Equal(t, "tok-old", plain)

	again, changed, err := ResealValue(rotCipher, r, resealed)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, resealed, again)

	// 缺旧密钥时 MissingKeyID 非空
	missing := InspectValue(newOnlyCipher, r, sealedOld)
	assert.NotEmpty(t, missing.MissingKeyID)

	// 非密文标记为 Damaged
	damaged := InspectValue(rotCipher, r, "plain-not-sealed")
	assert.True(t, damaged.Damaged)
}
