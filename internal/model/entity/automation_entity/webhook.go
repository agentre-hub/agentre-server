package automation_entity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// 本文件是自动化 Webhook 在 server 一侧的落点（规格 2026-12-10-automation「Webhook」）：
// 地址里的 token、它的摘要、可选的签名密钥，以及请求头裁剪与签名校验的纯函数。
//
// token 是地址即凭证：32 个随机字节的 base64url，明文**不落库**——库里存的是它的
// SHA-256 摘要（按地址查行）和一段密文（把地址一直显示出来要能再拼回去）。签名密钥同
// 样只存密文，从不下发。

// Webhook 地址的契约形状。路径归本仓所有（共享契约只给了管理端点的路径与 DTO，地址由
// server 拼出并下发），所以拼地址与注册路由用的是同一个常量。
const (
	// WebhookPathPrefix 是公开入口的路径前缀，后面直接接 token。
	WebhookPathPrefix = "/v1/automations/hook/"
	// WebhookTokenBytes 是 token 的随机字节数（base64url 之后 43 个字符）。
	WebhookTokenBytes = 32
	// MaxWebhookTokenBytes 是入口接受的最长 token：请求路径里的这一段先按形状挡一遍，
	// 形状不对就不必去查库。留出余量，将来换生成器不必改入口。
	MaxWebhookTokenBytes = 64
	// MaxWebhookSecretBytes 是签名密钥的上限（字节）。
	MaxWebhookSecretBytes = 256
	// MaxWebhookHeaderValueBytes 是保留的每一个请求头取值的上限（字节）。
	MaxWebhookHeaderValueBytes = 1024
	// MaxWebhookHeaders 是一次事件最多保留几个请求头。
	MaxWebhookHeaders = 20
)

// ErrWebhookInvalid 表示一行 webhook 不合契约。错误文本只说是哪个字段（不带取值）：
// 地址本身就是凭证，不能因为一条坏数据把它写进日志或响应。
var ErrWebhookInvalid = errors.New("automation webhook is invalid")

// Webhook 是 automation_webhooks 的一行：一条自动化在 server 上的公开入口。
//
// 身份是（账号, 自动化）——一条自动化只有一条地址，重新生成换的是同一行上的 token。
// TokenDigest 逐字节可比，入口按它查行；TokenSealed / SecretSealed 是 providerkey
// 密文，绑定在（账号, 自动化）上，搬到另一行就打不开。
type Webhook struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// UserID 是这一行所属账号，所有管理端查询都按它圈定范围。
	UserID int64 `gorm:"column:user_id"`
	// AutomationSyncID 指向 sync_objects 里那条 automation 的同步标识。
	AutomationSyncID string `gorm:"column:automation_sync_id"`
	// TokenDigest 是 token 的 SHA-256（十六进制），唯一键的一半：入口只有 token，
	// 没有账号可以限定范围。
	TokenDigest string `gorm:"column:token_digest"`
	// TokenSealed 是 token 明文的密文：地址要一直可见，所以每次现解现拼。
	TokenSealed string `gorm:"column:token_sealed"`
	// SecretSealed 是签名密钥的密文；空串 = 没有设置签名（入口不校验签名）。
	SecretSealed string `gorm:"column:secret_sealed"`

	Createtime int64 `gorm:"column:createtime;default:0"`
	Updatetime int64 `gorm:"column:updatetime;default:0"`
}

func (*Webhook) TableName() string { return "automation_webhooks" }

// HasSecret 报告这一行有没有设置签名密钥。密钥本身从不下发，管理界面只显示这一位。
func (w *Webhook) HasSecret() bool { return w.SecretSealed != "" }

// NewWebhook 校验一行 webhook 并落成实体。token 是刚生成的那一串，sealedToken 是它
// 在 providerkey 下的密文（空密文没有意义：地址拼不出来）。
func NewWebhook(userID int64, automationSyncID, token, sealedToken string, nowMs int64) (*Webhook, error) {
	if userID == 0 {
		return nil, invalidWebhook("user_id")
	}
	if err := opaque("automation_sync_id", automationSyncID, MaxAutomationSyncIDBytes); err != nil {
		return nil, invalidWebhook("automation_sync_id")
	}
	if !ValidWebhookToken(token) {
		return nil, invalidWebhook("token")
	}
	if sealedToken == "" {
		return nil, invalidWebhook("token_sealed")
	}
	return &Webhook{
		UserID:           userID,
		AutomationSyncID: automationSyncID,
		TokenDigest:      WebhookTokenDigest(token),
		TokenSealed:      sealedToken,
		Createtime:       nowMs,
		Updatetime:       nowMs,
	}, nil
}

// NewWebhookToken 生成一串地址 token：32 个随机字节的 base64url（无填充）。熵来自
// crypto/rand——这串就是凭证，拿不到随机源时宁可让调用失败，也不退回时间或自增。
func NewWebhookToken() (string, error) {
	raw := make([]byte, WebhookTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// ValidWebhookToken 判一串 token 的形状：恰好 WebhookTokenBytes 个字节的标准无填充
// base64url（不含换行，尾部零填充位严格为 0）。URL 里的这一段先按形状挡一遍，形状不对就不必
// 查库（也照样回那个唯一的 404）。
func ValidWebhookToken(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(WebhookTokenBytes) || len(token) > MaxWebhookTokenBytes {
		return false
	}
	if strings.ContainsAny(token, "\r\n") {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return false
	}
	return len(raw) == WebhookTokenBytes
}

// WebhookTokenDigest 是 token 的摘要（SHA-256 十六进制）。token 本身是 256 位随机数，
// 摘要反推不出它；库里只存摘要，按地址查行只靠它。
func WebhookTokenDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// WebhookURL 拼出对外地址：公网地址（去掉结尾斜杠）+ 契约路径 + token。
func WebhookURL(publicURL, token string) string {
	return strings.TrimRight(publicURL, "/") + WebhookPathPrefix + token
}

// ValidWebhookSecret 判签名密钥的长度上限。空串是合法的——它是「清除签名」。
func ValidWebhookSecret(secret string) bool { return len(secret) <= MaxWebhookSecretBytes }

// WebhookSignaturePrefix 是 GitHub 的 X-Hub-Signature-256 前缀。
const WebhookSignaturePrefix = "sha256="

// SignWebhookBody 算一次请求的签名：HMAC-SHA256(密钥, 原始正文)，十六进制、带
// "sha256=" 前缀。正文是请求体原样——先解析再序列化会算出一个永远对不上的签名。
func SignWebhookBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return WebhookSignaturePrefix + hex.EncodeToString(mac.Sum(nil))
}

// VerifyWebhookSignature 判请求头里的签名对不对：前缀必须是 sha256=，余下是 HMAC 的
// 十六进制（大小写都算）。比对是常量时间的（hmac.Equal），缺失、改一位、换算法都不算。
func VerifyWebhookSignature(secret string, body []byte, signature string) bool {
	if secret == "" {
		return false
	}
	encoded, ok := strings.CutPrefix(signature, WebhookSignaturePrefix)
	if !ok {
		return false
	}
	provided, err := hex.DecodeString(encoded)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), provided)
}

// KeptWebhookHeader 判一个请求头留不留（名字不区分大小写，传进来前已转小写）。
//
// 只留能说明「这是什么事件」的那几个：Content-Type、User-Agent、X-GitHub-Event、
// X-GitHub-Delivery，以及别的平台的 X-*-Event / X-*-Delivery。签名、Cookie 与
// Authorization 一律不留——它们是凭据，事件正文里也不该出现。
func KeptWebhookHeader(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "content-type", "user-agent", "x-github-event", "x-github-delivery":
		return true
	}
	rest, ok := strings.CutPrefix(name, "x-")
	if !ok {
		return false
	}
	for _, suffix := range []string{"-event", "-delivery"} {
		if middle, found := strings.CutSuffix(rest, suffix); found && middle != "" {
			return true
		}
	}
	return false
}

// invalidWebhookFieldError 是「哪个字段不合契约」。做成类型是为了让调用方把字段名拼成
// 一句给机器看的话，而不必去解错误文本。
type invalidWebhookFieldError struct{ field string }

func (e *invalidWebhookFieldError) Error() string {
	return "automation webhook is invalid: " + e.field
}

func (e *invalidWebhookFieldError) Is(target error) bool { return target == ErrWebhookInvalid }

// invalidWebhook 造一条「哪个字段不合契约」的错误。不带取值。
func invalidWebhook(field string) error { return &invalidWebhookFieldError{field: field} }
