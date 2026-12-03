package providerkey

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 规格 2026-12-03「加密密钥 › 来源顺序」：显式配置优先，其次 data/secret.key，都没有且库里
// 没有校验值时才生成一把写进 data/secret.key（0600）。库里已有校验值说明在别的副本或之前
// 已经用过一把密钥，这时绝不生成新的，否则已有密文永远打不开。

func keyFilePath(dataDir string) string { return filepath.Join(dataDir, "secret.key") }

func TestResolve_GivenConfiguredKeyAndAKeyFile_ThenConfigWins(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(keyFilePath(dir), []byte(testKey('f')+"\n"), 0o600))

	keys, source, err := Resolve(testKey('c'), nil, dir, false)

	require.NoError(t, err)
	assert.Equal(t, Source{Kind: SourceConfig}, source, "配置优先于文件，且没有路径")
	assert.Equal(t, keyIDOf(t, mustCipher(t, testKey('c'))), keys.currentID)
}

func TestResolve_GivenOnlyAKeyFile_ThenUsesTheFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(keyFilePath(dir), []byte("  "+testKey('f')+"\n"), 0o600))

	keys, source, err := Resolve("  ", nil, dir, false)

	require.NoError(t, err)
	assert.Equal(t, Source{Kind: SourceFile, Path: keyFilePath(dir)}, source)
	assert.Equal(t, keyIDOf(t, mustCipher(t, testKey('f'))), keys.currentID, "文件内容去掉空白后解析")
}

func TestResolve_GivenOldKeys_ThenTheyArePassedThrough(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(keyFilePath(dir), []byte(testKey('c')+"\n"), 0o600))
	old, err := ParseKeys(testKey('a'))
	require.NoError(t, err)
	sealed, err := old.Cipher(PurposeProviderAPIKey).Seal(ref, "sk-secret")
	require.NoError(t, err)

	keys, _, err := Resolve("", []string{testKey('a')}, dir, false)

	require.NoError(t, err)
	assert.True(t, keys.HasOldKeys())
	opened, err := keys.Cipher(PurposeProviderAPIKey).Open(ref, sealed)
	require.NoError(t, err)
	assert.Equal(t, "sk-secret", opened, "旧密钥照常只用来解密")
}

func TestResolve_GivenNothingAndNoCheckValue_ThenGeneratesAKeyFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")

	keys, source, err := Resolve("", nil, dir, false)

	require.NoError(t, err)
	require.NotNil(t, keys)
	assert.Equal(t, Source{Kind: SourceFile, Path: keyFilePath(dir)}, source)

	info, err := os.Stat(keyFilePath(dir))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "密钥文件只有属主可读写")
	raw, err := os.ReadFile(keyFilePath(dir))
	require.NoError(t, err)
	encoded := strings.TrimSpace(string(raw))
	assert.Len(t, encoded, 44, "32 字节的标准 base64")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	assert.Equal(t, keys.masters[keys.currentID], decoded, "文件里就是这把密钥")
}

func TestResolve_GivenAGeneratedKey_ThenALaterCallReadsTheSameOne(t *testing.T) {
	dir := t.TempDir()
	first, _, err := Resolve("", nil, dir, false)
	require.NoError(t, err)

	second, source, err := Resolve("", nil, dir, false)

	require.NoError(t, err)
	assert.Equal(t, first.currentID, second.currentID, "已有文件时读它，不重新生成")
	assert.Equal(t, Source{Kind: SourceFile, Path: keyFilePath(dir)}, source)
}

func TestResolve_GivenCheckValueAndNoKey_ThenRefusesAndCreatesNoFile(t *testing.T) {
	dir := t.TempDir()

	_, _, err := Resolve("", nil, dir, true)

	assert.ErrorIs(t, err, ErrKeyMissing)
	assert.Contains(t, err.Error(), "server.encryption_key")
	_, statErr := os.Stat(keyFilePath(dir))
	assert.ErrorIs(t, statErr, os.ErrNotExist, "已有校验值时绝不生成新密钥")
}

func TestResolve_GivenAnInvalidKeyFile_ThenTheErrorNamesThePathAndNotTheContent(t *testing.T) {
	dir := t.TempDir()
	content := "this-is-not-a-valid-key-0123456789"
	require.NoError(t, os.WriteFile(keyFilePath(dir), []byte(content), 0o600))

	_, _, err := Resolve("", nil, dir, false)

	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidKey)
	assert.Contains(t, err.Error(), keyFilePath(dir), "要说清是哪个文件")
	assert.NotContains(t, err.Error(), content, "错误里不回显文件内容")
}

func TestResolve_GivenConfiguredKeyThatIsInvalid_ThenItDoesNotFallBackToTheFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(keyFilePath(dir), []byte(testKey('f')+"\n"), 0o600))

	_, _, err := Resolve("not-base64", nil, dir, false)

	assert.ErrorIs(t, err, ErrInvalidKey, "配了但配错时直接失败，不悄悄改用文件")
}

func TestResolve_GivenAnUnwritableDataDir_ThenTheErrorSaysWhatToDo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 会绕过目录权限")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	_, _, err := Resolve("", nil, dir, false)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "server.encryption_key", "要么目录可写，要么显式配置密钥")
}

func TestDefaultSource_GivenSet_ThenReportsIt(t *testing.T) {
	t.Cleanup(func() { SetDefaultSource(Source{}) })
	want := Source{Kind: SourceFile, Path: "/tmp/data/secret.key"}

	SetDefaultSource(want)

	assert.Equal(t, want, DefaultSource())
}
