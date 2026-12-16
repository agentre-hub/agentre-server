package automation_svc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 本文件是自动化 Webhook 的服务端：管理端（查看 / 开启 / 重新生成地址、设置签名密钥）与
// 公开入口（POST /v1/automations/hook/<token>）。server 从不执行自动化：入口只把请求体
// 与裁剪后的几个请求头写成一条 webhook 收件箱事件。
//
// 地址里的 token 就是凭证，所以它**不进日志**：本文件从不打印 token、密文、签名或请求体，
// 日志里只有账号、自动化同步标识与事件标识。

// WebhookConfig 是 Webhook 地址的部署期配置。
type WebhookConfig struct {
	// PublicURL 是这个部署对外的地址（server.public_url）。空串 = 发不出地址。
	PublicURL string
	// Cipher 是 Webhook 用途的加密密钥。nil 时按 providerkey.CipherFor 现取：主密钥只在
	// engine_svc.InstallMasterKey 里落地一次，各用途在那套密钥上派生自己的子密钥，而
	// bootstrap 装配这里时它还没有校验过。
	Cipher *providerkey.Cipher
}

var webhookCfg atomic.Pointer[WebhookConfig]

// SetWebhookConfig 装配 Webhook 地址的部署期配置，由 bootstrap.RegisterDefaults 按
// server.public_url 调用。零值 = 这个部署发不出地址。
func SetWebhookConfig(cfg WebhookConfig) { webhookCfg.Store(&cfg) }

// currentWebhookConfig 取当前那份配置；没装配过时是零值。
func currentWebhookConfig() WebhookConfig {
	if cfg := webhookCfg.Load(); cfg != nil {
		return *cfg
	}
	return WebhookConfig{}
}

// ErrHookNotFound 是入口对「这条地址没有对应的自动化」的唯一答案：token 不认识 / 已经
// 重新生成过、自动化已删除 / 停用 / 关掉了 Webhook，全都走这一条，响应逐字节相同——否则
// 试地址的人就能靠响应分辨「这个 token 曾经存在」。
var ErrHookNotFound = errors.New("automation webhook not found")

// ErrHookUnauthorized 是签名缺失或不匹配：设了签名密钥之后，只有签对的请求才算数。
var ErrHookUnauthorized = errors.New("automation webhook signature mismatch")

// ErrHookTooLarge 是请求体超过共享契约的上限（syncwire.AutomationEventBodyLimit，256 KiB）。
// 声明了长度的按长度当场拒，分块传的读满上限加一字节就停——两种都不把整份正文读进来。
var ErrHookTooLarge = errors.New("automation webhook body is too large")

// WebhookSvc 是自动化 Webhook 的服务端：管理端三条与公开入口一条。
type WebhookSvc interface {
	// Open 查看 / 首次开启一条自动化的地址：没有这一行时生成 token 落库，有就直接解出
	// 封存的 token 拼回地址。只有开了「Webhook」触发的存活自动化才谈得上地址。
	Open(ctx context.Context, in OpenWebhookInput) (*syncwire.AutomationWebhook, error)
	// Rotate 重新生成地址：同一行换一个新 token，旧地址立即失效。
	Rotate(ctx context.Context, in OpenWebhookInput) (*syncwire.AutomationWebhook, error)
	// SetSecret 设置 / 清除签名密钥（空串 = 清除）。密钥只存密文，应答只有 has_secret。
	SetSecret(ctx context.Context, in SetWebhookSecretInput) (*syncwire.AutomationWebhook, error)
	// Ingest 收下一条公开入口的请求：按 token 的摘要找行、校验签名、写成一条 webhook
	// 收件箱事件，交回事件标识。认证信息（账号、自动化）全部来自那一行。
	Ingest(ctx context.Context, in IngestHookInput) (string, error)
}

// OpenWebhookInput 是一次「查看 / 开启」或「重新生成」。账号取自已验证的凭据。
type OpenWebhookInput struct {
	UserID           int64
	AutomationSyncID string
}

// SetWebhookSecretInput 是设置 / 清除签名密钥；Secret 为空 = 清除。
type SetWebhookSecretInput struct {
	UserID           int64
	AutomationSyncID string
	Secret           string
}

// IngestHookInput 是一条公开入口的请求：token 来自路径，Headers 是**已经裁剪过**的那
// 几个请求头，Signature 是 X-Hub-Signature-256 的原值。
//
// Body 是请求体的读取器而不是已经读好的一段字节：正文上限（共享契约的 256 KiB）要排在
// 「这条地址收不收」之后判——未知 token 的请求一个字节都不该读。所以读正文这一步也在
// 本服务里，顺序是「找行 → 收不收 → 正文大小 → 签名 → 入队」。
type IngestHookInput struct {
	Token     string
	Headers   map[string]string
	Signature string
	// Body 是请求体原文；nil 按空正文处理（等价于传一个空读者）。
	Body io.Reader
	// ContentLength 是请求声明的正文长度（-1 = 未知，如分块传输）。超限时不必读它。
	ContentLength int64
}

// Webhook 地址的两个唯一键，与迁移里的键名逐字相同：撞到哪一个决定怎么办——另一份
// 并发请求刚建好就回读它，token 摘要碰撞就换一个 token 重试。
const (
	webhookIdentityIndex = "uk_automation_webhooks_identity"
	webhookDigestIndex   = "uk_automation_webhooks_digest"
	// webhookCreateAttempts 是首次开启时「摘要碰撞」的重试次数。32 个随机字节撞上同一
	// 个摘要的概率可以忽略，这里只是不让它变成一次 500。
	webhookCreateAttempts = 3
)

type webhookSvc struct {
	// now 是 server 的当前时刻（毫秒），注入而不是就地 time.Now()。
	now func() int64
	// newToken 生成地址 token。注入是为了让测试与黄金样本拿得到确定的取值。
	newToken func() (string, error)
}

func newWebhookSvc(now func() int64, newToken func() (string, error)) *webhookSvc {
	return &webhookSvc{now: now, newToken: newToken}
}

// NewWebhookSvc 造一份可注入时钟与 token 生成器的服务（黄金样本与接口测试用）。
func NewWebhookSvc(now func() int64, newToken func() (string, error)) WebhookSvc {
	return newWebhookSvc(now, newToken)
}

var defaultWebhooks WebhookSvc = NewWebhookSvc(
	func() int64 { return time.Now().UnixMilli() },
	automation_entity.NewWebhookToken,
)

// Webhooks 取自动化 Webhook 服务。
func Webhooks() WebhookSvc { return defaultWebhooks }

// SetWebhooks 让控制器与接口测试注入替身；传 nil 恢复成默认实现。
func SetWebhooks(s WebhookSvc) {
	if s == nil {
		defaultWebhooks = NewWebhookSvc(
			func() int64 { return time.Now().UnixMilli() },
			automation_entity.NewWebhookToken,
		)
		return
	}
	defaultWebhooks = s
}

func (s *webhookSvc) Open(ctx context.Context, in OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	if in.UserID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	cfg, cipher, err := s.issuer(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.manageable(ctx, in.UserID, in.AutomationSyncID); err != nil {
		return nil, err
	}
	existing, err := automation_repo.Webhook().Find(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return s.answer(ctx, cfg, cipher, existing)
	}
	return s.create(ctx, cfg, cipher, in)
}

// create 首次开启：生成 token、封存它、落一行。并发首次开启时后到的那个撞在身份唯一键
// 上——回读先写下的那一行，两个调用方拿到同一个地址。
func (s *webhookSvc) create(
	ctx context.Context, cfg WebhookConfig, cipher *providerkey.Cipher, in OpenWebhookInput,
) (*syncwire.AutomationWebhook, error) {
	var lastErr error
	for attempt := 0; attempt < webhookCreateAttempts; attempt++ {
		token, err := s.newToken()
		if err != nil {
			return nil, err
		}
		sealed, err := cipher.Seal(webhookRef(in.UserID, in.AutomationSyncID), token)
		if err != nil {
			return nil, err
		}
		row, err := automation_entity.NewWebhook(in.UserID, in.AutomationSyncID, token, sealed, s.now())
		if err != nil {
			// token 由本服务生成，落到这里只可能是生成器给了不合契约的一串。
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		err = automation_repo.Webhook().Create(ctx, row)
		if err == nil {
			return s.answer(ctx, cfg, cipher, row)
		}
		if dberr.IsDuplicateKey(err, webhookIdentityIndex) {
			winner, ferr := automation_repo.Webhook().Find(ctx, in.UserID, in.AutomationSyncID)
			if ferr != nil {
				return nil, ferr
			}
			if winner != nil {
				return s.answer(ctx, cfg, cipher, winner)
			}
		}
		if !dberr.IsDuplicateKey(err, webhookDigestIndex) {
			return nil, err
		}
		lastErr = err
	}
	logger.Ctx(ctx).Warn("automation_svc.Open: webhook token digest collided too many times",
		zap.Int64("userId", in.UserID), zap.String("automationSyncId", in.AutomationSyncID), zap.Int("attempts", webhookCreateAttempts))
	return nil, lastErr
}

func (s *webhookSvc) Rotate(ctx context.Context, in OpenWebhookInput) (*syncwire.AutomationWebhook, error) {
	if in.UserID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	cfg, cipher, err := s.issuer(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.manageable(ctx, in.UserID, in.AutomationSyncID); err != nil {
		return nil, err
	}
	row, err := automation_repo.Webhook().Find(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		// 没有这一行就没有「旧地址」可换：先开一次地址。
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	token, err := s.newToken()
	if err != nil {
		return nil, err
	}
	sealed, err := cipher.Seal(webhookRef(in.UserID, in.AutomationSyncID), token)
	if err != nil {
		return nil, err
	}
	nowMs := s.now()
	changed, err := automation_repo.Webhook().Rotate(ctx, in.UserID, in.AutomationSyncID,
		automation_entity.WebhookTokenDigest(token), sealed, nowMs)
	if err != nil {
		return nil, err
	}
	if !changed {
		// 两次读之间这一行没了（自动化刚被删）：不假装成功。
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row.TokenDigest = automation_entity.WebhookTokenDigest(token)
	row.TokenSealed = sealed
	row.Updatetime = nowMs
	return &syncwire.AutomationWebhook{
		URL:       automation_entity.WebhookURL(cfg.PublicURL, token),
		HasSecret: row.HasSecret(),
	}, nil
}

func (s *webhookSvc) SetSecret(ctx context.Context, in SetWebhookSecretInput) (*syncwire.AutomationWebhook, error) {
	if in.UserID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	if !automation_entity.ValidWebhookSecret(in.Secret) {
		return nil, i18n.NewError(ctx, code.AutomationWebhookSecretTooLong)
	}
	cfg, cipher, err := s.issuer(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.manageable(ctx, in.UserID, in.AutomationSyncID); err != nil {
		return nil, err
	}
	row, err := automation_repo.Webhook().Find(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	// 签名密钥本来就是空时再次清空：幂等直接返回，不发无变化的 UPDATE（MySQL 默认
	// RowsAffected 只计值变化的行，同毫秒重复清空会误判成 404）。
	if in.Secret == "" && !row.HasSecret() {
		return s.answer(ctx, cfg, cipher, row)
	}
	sealed, err := cipher.Seal(webhookRef(in.UserID, in.AutomationSyncID), in.Secret)
	if err != nil {
		return nil, err
	}
	nowMs := s.now()
	changed, err := automation_repo.Webhook().SetSecret(ctx, in.UserID, in.AutomationSyncID, sealed, nowMs)
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	row.SecretSealed = sealed
	row.Updatetime = nowMs
	return s.answer(ctx, cfg, cipher, row)
}

func (s *webhookSvc) Ingest(ctx context.Context, in IngestHookInput) (string, error) {
	// 形状都不对的 token 不必查库：它照样得到那个唯一的 404。
	if !automation_entity.ValidWebhookToken(in.Token) {
		return "", ErrHookNotFound
	}
	row, err := automation_repo.Webhook().FindByDigest(ctx, automation_entity.WebhookTokenDigest(in.Token))
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", ErrHookNotFound
	}
	// 账号与自动化只来自这一行：入口没有别的身份来源。
	accepting, err := s.accepting(ctx, row.UserID, row.AutomationSyncID)
	if err != nil {
		return "", err
	}
	if !accepting {
		return "", ErrHookNotFound
	}
	// 正文大小排在「这条地址收不收」之后：未知 token 的请求一个字节都不读。
	body, err := readHookBody(ctx, in)
	if err != nil {
		return "", err
	}
	if row.SecretSealed != "" {
		secret, err := s.openSecret(ctx, row)
		if err != nil {
			return "", err
		}
		if !automation_entity.VerifyWebhookSignature(secret, body, in.Signature) {
			return "", ErrHookUnauthorized
		}
	}
	result, err := Inbox().Enqueue(ctx, EnqueueInboxInput{
		UserID:           row.UserID,
		AutomationSyncID: row.AutomationSyncID,
		Source:           syncwire.AutomationEventSourceWebhook,
		Headers:          in.Headers,
		Body:             body,
	})
	if err != nil {
		// Enqueue 对「自动化不在了 / 没有执行设备」答 404：入口把它们收进同一个答案里。
		var httpErr *httputils.Error
		if errors.As(err, &httpErr) && httpErr.Status == http.StatusNotFound {
			return "", ErrHookNotFound
		}
		return "", err
	}
	return result.EventID, nil
}

// readHookBody 读一次入口的请求体，并把它挡在共享契约的上限以内：声明了长度的按长度
// 当场拒，分块传的读满上限加一字节就停。超限一律 ErrHookTooLarge，一个字节都不进事件。
func readHookBody(ctx context.Context, in IngestHookInput) ([]byte, error) {
	limit := int64(syncwire.AutomationEventBodyLimit)
	if in.ContentLength > limit {
		return nil, ErrHookTooLarge
	}
	if in.Body == nil {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(in.Body, limit+1))
	if err != nil {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusBadRequest, code.InvalidParameter)
	}
	if int64(len(body)) > limit {
		return nil, ErrHookTooLarge
	}
	return body, nil
}

// currentWebhookCipher 交回 Webhook 用途的加密密钥：配置里显式注入了就用它（测试），
// 否则按 providerkey.CipherFor 从已校验的主密钥集上现派生（生产）。
func currentWebhookCipher() *providerkey.Cipher {
	if cipher := currentWebhookConfig().Cipher; cipher != nil {
		return cipher
	}
	return providerkey.CipherFor(providerkey.PurposeAutomationWebhook)
}

// issuer 交出这次要用的部署期配置与加密密钥。公网地址拼不出来、或没装加密密钥（地址要
// 封存 token 才存得下）都是「这个部署此刻发不出地址」——同一条可读错误，界面据此提示，
// 而不是给出一个打不开的半截地址。
func (s *webhookSvc) issuer(ctx context.Context) (WebhookConfig, *providerkey.Cipher, error) {
	cfg := currentWebhookConfig()
	if !validPublicURL(cfg.PublicURL) {
		return cfg, nil, i18n.NewErrorWithStatus(ctx, http.StatusServiceUnavailable, code.AutomationWebhookUnavailable)
	}
	cipher := currentWebhookCipher()
	if cipher == nil {
		return cfg, nil, i18n.NewErrorWithStatus(ctx, http.StatusServiceUnavailable, code.AutomationWebhookUnavailable)
	}
	return cfg, cipher, nil
}

// validPublicURL 判公网地址能不能拿来拼地址：绝对 http(s)、带主机名。
func validPublicURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// manageable 确认这条自动化在当前载荷里存在、而且开着「Webhook」触发：地址只在它开着的
// 时候存在。已停用的自动化照常能看、能改地址（停用只是不再触发），但读了已删除的载荷
// 与不认识的载荷一律 404。
func (s *webhookSvc) manageable(
	ctx context.Context, userID int64, automationSyncID string,
) (*syncwire.AutomationPayload, error) {
	obj, err := sync_repo.SyncObject().Find(ctx, userID, automationSyncID)
	if err != nil {
		return nil, err
	}
	payload, ok := automationPayload(obj)
	if !ok {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if !payload.WebhookEnabled {
		return nil, i18n.NewError(ctx, code.AutomationWebhookDisabled)
	}
	return payload, nil
}

// accepting 判入口收不收这条自动化的请求：存活、启用、开着 Webhook 且已指定执行设备
// 四件都成立才算。false 由入口译成那个唯一的 404（不透露是哪种原因）。
func (s *webhookSvc) accepting(
	ctx context.Context, userID int64, automationSyncID string,
) (bool, error) {
	obj, err := sync_repo.SyncObject().Find(ctx, userID, automationSyncID)
	if err != nil {
		return false, err
	}
	payload, ok := automationPayload(obj)
	return ok && payload.Enabled && payload.WebhookEnabled &&
		strings.TrimSpace(payload.ExecutionDeviceFingerprint) != "", nil
}

// answer 把一行投影成管理界面的那一份数据：地址由公网地址 + 契约路径 + 解出的 token
// 现拼，密钥只回答「设了没设」。
func (s *webhookSvc) answer(
	ctx context.Context, cfg WebhookConfig, cipher *providerkey.Cipher, row *automation_entity.Webhook,
) (*syncwire.AutomationWebhook, error) {
	token, err := cipher.Open(webhookRef(row.UserID, row.AutomationSyncID), row.TokenSealed)
	if err != nil {
		// 解不开只可能是数据被改坏了或密钥换了：记一行日志（不带密文与 token），回内部错误，
		// 绝不用一段猜出来的东西拼地址。
		logger.Ctx(ctx).Warn("automation_svc.Open: cannot open the sealed webhook token",
			zap.Int64("userId", row.UserID), zap.String("automationSyncId", row.AutomationSyncID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.OperationFailed)
	}
	return &syncwire.AutomationWebhook{
		URL:       automation_entity.WebhookURL(cfg.PublicURL, token),
		HasSecret: row.HasSecret(),
	}, nil
}

// openSecret 解开这一行的签名密钥。解不开同样只记日志、回内部错误——把它当成「没有签名」
// 会让一条本该校验的地址静默地接受任何请求。
func (s *webhookSvc) openSecret(ctx context.Context, row *automation_entity.Webhook) (string, error) {
	cipher := currentWebhookCipher()
	secret, err := cipher.Open(webhookRef(row.UserID, row.AutomationSyncID), row.SecretSealed)
	if err != nil {
		logger.Ctx(ctx).Warn("automation_svc.Ingest: cannot open the sealed webhook secret",
			zap.Int64("userId", row.UserID), zap.String("automationSyncId", row.AutomationSyncID), zap.Error(err))
		return "", i18n.NewInternalError(ctx, code.OperationFailed)
	}
	return secret, nil
}

// webhookRef 是一段 Webhook 密文所属的那个对象：账号 + 自动化 + 它自己的对象类别。搬到
// 另一行（换账号、换自动化）就打不开。
func webhookRef(userID int64, automationSyncID string) providerkey.Ref {
	return providerkey.Ref{
		UserID: userID, SyncID: automationSyncID, Object: providerkey.RefObjectAutomationWebhook,
	}
}
