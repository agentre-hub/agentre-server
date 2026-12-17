package automation

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// Webhook 管理端的三个端点：查看 / 开启地址、重新生成地址、设置 / 清除签名密钥（规格
// 2026-12-10-automation「Webhook」）。线上结构归共享 module pkg/syncwire 所有，本包只留
// 带 mux.Meta 的路由信封；路径与 syncwire 的常量逐字对上（webhook_test.go 守着）。
//
// 三条都只给浏览器会话（带 CSRF）与账号里的桌面端：地址即凭证，cli 设备与个人 token 在
// 路由组上就 403。应答一律带 Cache-Control: no-store。

// WebhookRequest 查看 / 开启一条自动化的地址：第一次调用时 server 生成地址。
type WebhookRequest struct {
	mux.Meta `path:"/v1/automations/webhook" method:"POST"`
	syncwire.AutomationWebhookRequest
}

// WebhookResponse 是地址一直可见的那一份数据：地址 + 「设没设签名密钥」（密钥本身从不下发）。
type WebhookResponse = syncwire.AutomationWebhook

// WebhookRotateRequest 重新生成地址：旧地址立即失效。
type WebhookRotateRequest struct {
	mux.Meta `path:"/v1/automations/webhook/rotate" method:"POST"`
	syncwire.AutomationWebhookRequest
}

// WebhookSecretRequest 设置 / 清除签名密钥（secret 为空 = 清除）。密钥只进请求体，
// 不进日志、不进响应。
type WebhookSecretRequest struct {
	mux.Meta `path:"/v1/automations/webhook/secret" method:"POST"`
	syncwire.AutomationWebhookSecretRequest
}
