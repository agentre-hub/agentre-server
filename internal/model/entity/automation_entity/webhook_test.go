package automation_entity

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 地址里的 token 就是凭证：32 个随机字节的 base64url（43 个字符、无填充），既进地址也
// 进摘要。这里钉住它的形状、随机性与「摘要不是 token 本身」。
func TestNewWebhookToken_Then32RandomBytesBase64URL(t *testing.T) {
	seen := make(map[string]struct{}, 32)
	for range 32 {
		token, err := NewWebhookToken()
		require.NoError(t, err)
		raw, err := base64.RawURLEncoding.DecodeString(token)
		require.NoError(t, err, "必须是 URL 安全、无填充的 base64")
		assert.Len(t, raw, WebhookTokenBytes)
		assert.NoError(t, rawOnlyURLSafe(token))
		assert.True(t, ValidWebhookToken(token))
		_, duplicate := seen[token]
		assert.False(t, duplicate, "两次生成不该撞上")
		seen[token] = struct{}{}
	}
}

// 入口拿到的 token 来自 URL，先按形状挡一遍：不是 43 个 URL 安全字符就不必去查库。
func TestValidWebhookToken_GivenMalformedValues_ThenFalse(t *testing.T) {
	// 固定 32 字节（0xfb/0xff 交替），标准 base64 必然含 '+' 与 '/'，避免随机字节凑巧
	// 落在 base64url 字母表里导致用例偶发失败。
	raw := bytes.Repeat([]byte{0xfb, 0xff}, WebhookTokenBytes/2)
	valid := base64.RawURLEncoding.EncodeToString(raw)
	require.True(t, ValidWebhookToken(valid))

	for name, token := range map[string]string{
		"empty":         "",
		"too short":     valid[:len(valid)-1],
		"too long":      valid + "A",
		"padding":       valid[:len(valid)-1] + "=",
		"standard b64":  base64.RawStdEncoding.EncodeToString(raw),
		"whitespace":    valid[:len(valid)-1] + " ",
		"newline":       valid + "\n",
		"embedded crlf": valid[:10] + "\r\n" + valid[10:],
		"non-canonical": valid[:len(valid)-1] + "B",
		"control char":  valid[:len(valid)-1] + "\x00",
		"way over size": strings.Repeat("A", MaxWebhookTokenBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			assert.False(t, ValidWebhookToken(token), token)
		})
	}
}

// 摘要只用来按 token 查行：它是 token 的 SHA-256 十六进制，长度固定、逐字节可比，而库
// 里存的摘要反推不出 token。
func TestWebhookTokenDigest_ThenStableHexNotTheToken(t *testing.T) {
	token, err := NewWebhookToken()
	require.NoError(t, err)

	digest := WebhookTokenDigest(token)
	assert.Len(t, digest, 64)
	assert.NotEqual(t, token, digest)
	assert.Equal(t, digest, WebhookTokenDigest(token), "同一个 token 永远同一个摘要")
	other, err := NewWebhookToken()
	require.NoError(t, err)
	assert.NotEqual(t, digest, WebhookTokenDigest(other))
}

// 地址 = 公网地址（去掉结尾斜杠）+ 契约路径 + token。地址一直可见，所以每次都由封存的
// token 现拼，不另存一份明文。
func TestWebhookURL_ThenPublicURLPlusContractPathPlusToken(t *testing.T) {
	assert.Equal(t, "https://app.example.com/v1/automations/hook/tok",
		WebhookURL("https://app.example.com", "tok"))
	assert.Equal(t, "https://app.example.com/v1/automations/hook/tok",
		WebhookURL("https://app.example.com/", "tok"))
	assert.Equal(t, "http://docker.local:8443/v1/automations/hook/tok",
		WebhookURL("http://docker.local:8443", "tok"))
	assert.Equal(t, WebhookPathPrefix+"tok", WebhookURL("", "tok"))
}

// 签名密钥上限 256 字节：空串是「清除」，超长就地拒绝（不截断——截断过的密钥只会让
// 每一个请求都对不上，排查看不出原因）。
func TestValidWebhookSecret(t *testing.T) {
	assert.True(t, ValidWebhookSecret(""))
	assert.True(t, ValidWebhookSecret("s3cr3t"))
	assert.True(t, ValidWebhookSecret(strings.Repeat("a", MaxWebhookSecretBytes)))
	assert.False(t, ValidWebhookSecret(strings.Repeat("a", MaxWebhookSecretBytes+1)))
}

// 签名按 GitHub 的 X-Hub-Signature-256：HMAC-SHA256(密钥, 原始正文) 的十六进制，带
// "sha256=" 前缀。比对必须是常量时间的，且缺失、改一位、换算法、缺前缀都不算匹配。
func TestVerifyWebhookSignature(t *testing.T) {
	secret := "s3cr3t"
	body := []byte(`{"action":"opened"}`)
	signature := SignWebhookBody(secret, body)
	assert.True(t, strings.HasPrefix(signature, "sha256="))

	assert.True(t, VerifyWebhookSignature(secret, body, signature))
	assert.True(t, VerifyWebhookSignature(secret, body, "sha256="+strings.ToUpper(strings.TrimPrefix(signature, "sha256="))),
		"十六进制大小写都算匹配")

	assert.False(t, VerifyWebhookSignature(secret, body, ""), "缺失")
	assert.False(t, VerifyWebhookSignature(secret, []byte(`{"action":"closed"}`), signature), "正文变了")
	assert.False(t, VerifyWebhookSignature("other", body, signature), "密钥变了")
	assert.False(t, VerifyWebhookSignature(secret, body, strings.TrimPrefix(signature, "sha256=")), "缺前缀")
	assert.False(t, VerifyWebhookSignature(secret, body, "sha1="+strings.TrimPrefix(signature, "sha256=")), "换算法")
	assert.False(t, VerifyWebhookSignature(secret, body, signature+"00"), "多一位")
}

// 请求头裁剪：只留能说明「这是什么事件」的那几个。签名、Cookie、Authorization 一律不
// 落库——它们是凭据，事件正文里也不该出现。比较按小写判，因为 HTTP 头名不区分大小写。
func TestKeptWebhookHeader(t *testing.T) {
	for _, name := range []string{
		"content-type", "user-agent", "x-github-event", "x-github-delivery",
		"x-gitlab-event", "x-gitea-delivery",
	} {
		assert.True(t, KeptWebhookHeader(name), name)
	}
	for _, name := range []string{
		"", "accept", "x-forwarded-for", "x-hub-signature-256", "x-hub-signature",
		"cookie", "authorization", "proxy-authorization", "set-cookie",
		"x-github-hook-installation-target-id", "x-event", "x-",
	} {
		assert.False(t, KeptWebhookHeader(name), name)
	}
	// 大小写不影响判定，也不影响「不许留」。
	assert.True(t, KeptWebhookHeader("Content-Type"))
	assert.False(t, KeptWebhookHeader("X-Hub-Signature-256"))
	assert.False(t, KeptWebhookHeader("Cookie"))
}

// 一行 webhook 的身份是（账号, 自动化）：一台自动化只有一条地址，靠这两个字段之外的
// 唯一键成立。token 的明文不落库，只有摘要与密文。
func TestNewWebhook_ThenDigestSealedAndNoPlaintext(t *testing.T) {
	token, err := NewWebhookToken()
	require.NoError(t, err)
	row, err := NewWebhook(7, "01JAUTO1", token, "enc:v1:sealed", 1700000000000)
	require.NoError(t, err)
	assert.Equal(t, int64(7), row.UserID)
	assert.Equal(t, "01JAUTO1", row.AutomationSyncID)
	assert.Equal(t, WebhookTokenDigest(token), row.TokenDigest)
	assert.Equal(t, "enc:v1:sealed", row.TokenSealed)
	assert.Empty(t, row.SecretSealed)
	assert.False(t, row.HasSecret())
	assert.Equal(t, int64(1700000000000), row.Createtime)
	assert.Equal(t, "automation_webhooks", row.TableName())

	for name, bad := range map[string][2]string{
		"no user":     {"", "01JAUTO1"},
		"no sync id":  {"7", ""},
		"bad token":   {"7", "01JAUTO1"},
		"too long id": {"7", strings.Repeat("x", MaxAutomationSyncIDBytes+1)},
	} {
		t.Run(name, func(t *testing.T) {
			userID := int64(7)
			if bad[0] == "" {
				userID = 0
			}
			invalidToken := token
			if name == "bad token" {
				invalidToken = "not a token"
			}
			_, err := NewWebhook(userID, bad[1], invalidToken, "enc:v1:sealed", 1)
			assert.ErrorIs(t, err, ErrWebhookInvalid)
		})
	}
}

// rawOnlyURLSafe 只允许 base64url 的字母表。
func rawOnlyURLSafe(token string) error {
	for i := range len(token) {
		c := token[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return assert.AnError
		}
	}
	return nil
}
