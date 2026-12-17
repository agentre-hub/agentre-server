package automation

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
)

// Webhook 三条管理端点的路径归共享契约所有：gin 标签写不了常量引用，这里逐字对上
// syncwire 的常量，桌面端与网页端照常量发请求，两边不各写一份字面量。
func TestAutomationWebhookRoutesMatchTheSyncwireContract(t *testing.T) {
	path, method := routeOf(&WebhookRequest{})
	assert.Equal(t, syncwire.PathAutomationWebhook, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&WebhookRotateRequest{})
	assert.Equal(t, syncwire.PathAutomationWebhookRotate, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&WebhookSecretRequest{})
	assert.Equal(t, syncwire.PathAutomationWebhookSecret, path)
	assert.Equal(t, "POST", method)
}
