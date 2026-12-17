package automation_ctr

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"unicode/utf8"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	api "github.com/agentre-hub/agentre-server/internal/api/automation"
	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// 本文件是自动化 Webhook 的传输层：管理端三条（查看 / 开启、重新生成、设置签名密钥）
// 与公开入口一条（POST /v1/automations/hook/<token>）。
//
// 管理端走 mux 的标准信封；入口是公开的裸 gin 处理器——它答 `{"eventId": …}` 这一份裸
// JSON 与那个唯一的 404，都是契约明文规定的形状（规格 2026-12-10-automation「Webhook」），
// 套上 code/msg/data 就不对了。入口不读任何凭据，也不做 CORS。

// HookPathPattern 是公开入口的路由（token 是 gin 的路径参数）。前缀与拼地址用的是同一个
// 常量（automation_entity.WebhookPathPrefix），路由与地址不会各写一份字面量。
const HookPathPattern = automation_entity.WebhookPathPrefix + ":token"

// HookNotFoundBody 是入口对一切「这条地址不该收」的唯一应答：token 不认识 / 已经重新
// 生成过、自动化已删除 / 停用 / 关掉了 Webhook。逐字节相同，因此试地址的人分辨不出
// 这个 token 是否曾经存在。
const HookNotFoundBody = `{"error":"not found"}`

// HookUnauthorizedBody 是签名缺失或不匹配。
const HookUnauthorizedBody = `{"error":"invalid signature"}`

// retryAfterSeconds 是入口 429 的退避建议（秒），与限流的计数窗口同一个数。
const retryAfterSeconds = 60

// OpenWebhook 查看 / 开启一条自动化的 Webhook 地址。第一次调用时服务层生成地址。
func (a *Automation) OpenWebhook(c *gin.Context, req *api.WebhookRequest) (*api.WebhookResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return automation_svc.Webhooks().Open(c.Request.Context(), automation_svc.OpenWebhookInput{
		UserID: userID, AutomationSyncID: req.AutomationSyncID,
	})
}

// RotateWebhook 重新生成地址：旧地址立即失效。
func (a *Automation) RotateWebhook(c *gin.Context, req *api.WebhookRotateRequest) (*api.WebhookResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return automation_svc.Webhooks().Rotate(c.Request.Context(), automation_svc.OpenWebhookInput{
		UserID: userID, AutomationSyncID: req.AutomationSyncID,
	})
}

// SetWebhookSecret 设置 / 清除签名密钥（secret 为空 = 清除）。密钥只进请求体：不写日志、
// 不进响应，应答里只有 has_secret。
func (a *Automation) SetWebhookSecret(c *gin.Context, req *api.WebhookSecretRequest) (*api.WebhookResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	return automation_svc.Webhooks().SetSecret(c.Request.Context(), automation_svc.SetWebhookSecretInput{
		UserID: userID, AutomationSyncID: req.AutomationSyncID, Secret: req.Secret,
	})
}

// Hook 是公开入口：POST /v1/automations/hook/<token>。
//
// 没有鉴权、没有 CSRF、没有 CORS——调用方是别人的服务器。请求体交给服务层按共享契约的
// syncwire.AutomationEventBodyLimit（256 KiB）去读：正文大小的判定排在「这条地址收不收」
// 之后，未知 token 的请求因此一个字节都不读（服务层的 readHookBody）。
//
// token 是凭证，所以它不进任何日志：这里连"哪条地址"都不记，日志里只有事件标识。
func (a *Automation) Hook(c *gin.Context) {
	eventID, err := automation_svc.Webhooks().Ingest(c.Request.Context(), automation_svc.IngestHookInput{
		Token:         c.Param("token"),
		Headers:       KeptWebhookHeaders(c.Request.Header),
		Signature:     c.GetHeader("X-Hub-Signature-256"),
		Body:          c.Request.Body,
		ContentLength: c.Request.ContentLength,
	})
	if err != nil {
		writeHookIngestError(c, err)
		return
	}
	c.Data(http.StatusAccepted, "application/json; charset=utf-8", []byte(`{"eventId":`+quoteJSON(eventID)+`}`))
}

// HookMethodNotAllowed 是入口上非 POST 的那几种方法的答案：405 + Allow: POST。它不读正文、
// 不做 CORS，也不消耗限流配额之外的任何东西（同一个路由组上的两道限流照常先跑）。
func (a *Automation) HookMethodNotAllowed(c *gin.Context) {
	c.Header("Allow", http.MethodPost)
	writeHookError(c, http.StatusMethodNotAllowed, "")
}

// writeHookIngestError 把服务层的结论译成入口的那几种应答。未知 / 失效的地址与签名不对
// 各有一种固定正文；其余（收件箱排满 429、内部错误）按状态码答一句不含任何内容的话。
func writeHookIngestError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, automation_svc.ErrHookTooLarge):
		writeHookError(c, http.StatusRequestEntityTooLarge, "")
		return
	case errors.Is(err, automation_svc.ErrHookNotFound):
		c.Data(http.StatusNotFound, "application/json; charset=utf-8", []byte(HookNotFoundBody))
		return
	case errors.Is(err, automation_svc.ErrHookUnauthorized):
		c.Data(http.StatusUnauthorized, "application/json; charset=utf-8", []byte(HookUnauthorizedBody))
		return
	}
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) && httpErr.Status >= 400 && httpErr.Status < 500 {
		// 收件箱排满（429）这类「稍后再试」：状态码是调用方要的，正文只说一句，不带内容。
		// 429 一律补上 Retry-After——来源据此退避，而不是立刻重投把队列压得更满。
		if httpErr.Status == http.StatusTooManyRequests {
			c.Header("Retry-After", strconv.Itoa(retryAfterSeconds))
		}
		writeHookError(c, httpErr.Status, httpErr.Msg)
		return
	}
	// 内部错误：记一行日志（不带 token、请求头与正文），对外只答 500。
	logger.Ctx(c.Request.Context()).Warn("automation_ctr.Hook: ingest failed", zap.Error(err))
	writeHookError(c, http.StatusInternalServerError, "")
}

// writeHookError 写入口的裸错误应答：`{"error":"…"}`。message 为空时按状态码给一句。
func writeHookError(c *gin.Context, status int, message string) {
	if message == "" {
		message = http.StatusText(status)
	}
	c.Data(status, "application/json; charset=utf-8", []byte(`{"error":`+quoteJSON(message)+`}`))
}

// KeptWebhookHeaders 按契约裁剪请求头：只留 Content-Type、User-Agent、X-GitHub-Event、
// X-GitHub-Delivery 与别的平台的 X-*-Event / X-*-Delivery；签名、Cookie、Authorization
// 一律不留；每个取值截到 1 KiB（按 rune 边界），至多留 20 个。
//
// 名字取自 net/http 的规范化形式（X-GitHub-Event → X-Github-Event）：下游按大小写不敏感
// 取值，第一份按原样拼出来的表单在这里已经拿不回来了。
func KeptWebhookHeaders(headers http.Header) map[string]string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		if automation_entity.KeptWebhookHeader(name) {
			names = append(names, name)
		}
	}
	// 排序只为一件事：请求头多于上限时留下哪 20 个是确定的，不随 map 的迭代顺序变。
	sort.Strings(names)
	if len(names) > automation_entity.MaxWebhookHeaders {
		names = names[:automation_entity.MaxWebhookHeaders]
	}
	out := make(map[string]string, len(names))
	for _, name := range names {
		values := headers[name]
		if len(values) == 0 {
			continue
		}
		// 多行（同一名字的多个取值）只留第一行：事件只需要一个取值，拼接会造出一个
		// 谁也没发过的头。
		out[name] = truncateHeaderValue(values[0], automation_entity.MaxWebhookHeaderValueBytes)
	}
	return out
}

// truncateHeaderValue 把取值截到 limit 字节以内，不切开多字节字符。只退回上限处被劈开的
// 多字节尾段（最多 3 字节），避免前段出现非法字节时把整条取值抹空。
func truncateHeaderValue(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// quoteJSON 把一个字符串写成 JSON 字面量（带引号）。入口的应答是手写的裸 JSON，转义走
// encoding/json 而不是拼引号——事件标识来自服务层，仍然不该由手写转义兜底。
func quoteJSON(s string) string {
	encoded, _ := json.Marshal(s) // 字符串的 Marshal 不会失败（非法 UTF-8 只会被替换）
	return string(encoded)
}
