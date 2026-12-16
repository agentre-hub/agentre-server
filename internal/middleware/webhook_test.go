package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
)

// 请求日志里的处理链顺序是硬事实：cago 的日志中间件在进入处理链的第一时间就把 URL.Path
// 记进 path 字段，业务中间件那时还没跑。InstallBeforeRequestLog 因此必须把脱敏插到它
// **前面**——这里用一个先记下 URL.Path 的中间件模拟那条日志。
func TestInstallBeforeRequestLog_ThenThePathIsRedactedBeforeTheLoggerRuns(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	logged := ""
	r.Use(func(c *gin.Context) { // 模拟 cago 的请求日志：进入时读一次 URL.Path
		logged = c.Request.URL.Path
		c.Next()
	})
	InstallBeforeRequestLog(r, RedactPathToken(automation_entity.WebhookPathPrefix))

	var param string
	r.POST(automation_entity.WebhookPathPrefix+":token", func(c *gin.Context) {
		param = c.Param("token")
		c.String(http.StatusOK, "ok")
	})

	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+token, nil)
	req.URL.RawPath = automation_entity.WebhookPathPrefix + token
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, automation_entity.WebhookPathPrefix+"<redacted>", logged, "日志里不能出现 token")
	assert.NotContains(t, logged, token)
	assert.Empty(t, req.URL.RawPath, "RawPath 也必须清空，不能残留原始凭证")
	assert.Equal(t, token, param, "路由参数照旧是原值，处理器拿得到真 token")
}

// 别的路径一个字符都不改：这条中间件只管入口那一条前缀。
func TestRedactPathToken_GivenAnotherPath_ThenUnchanged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	InstallBeforeRequestLog(r, RedactPathToken(automation_entity.WebhookPathPrefix))
	seen := ""
	r.POST("/v1/automations/hook", func(c *gin.Context) {
		seen = c.Request.URL.Path
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/automations/hook", nil))

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "/v1/automations/hook", seen, "裸前缀不是入口，没有凭证可脱敏")
}

// 「立即运行」与 Webhook 管理只给浏览器会话与桌面端：cli 设备、个人 token 与 agentred
// 在路由组上就 403，被拒的请求也到不了处理器。
func TestRequireDesktopOrSession(t *testing.T) {
	cases := map[string]struct {
		kind string
		want int
	}{
		"browser session": {"", http.StatusOK},
		"desktop":         {device_entity.KindDesktop, http.StatusOK},
		"cli":             {device_entity.KindCLI, http.StatusForbidden},
		"agentred":        {device_entity.KindAgentred, http.StatusForbidden},
		"personal token":  {"personal_token", http.StatusForbidden},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.POST("/x", func(c *gin.Context) {
				if tt.kind != "" {
					ginctx.SetDevice(c, 3, tt.kind)
				}
				c.Next()
			}, RequireDesktopOrSession(), func(c *gin.Context) { c.String(http.StatusOK, "reached") })

			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/x", nil))

			assert.Equal(t, tt.want, w.Code)
			if tt.want == http.StatusOK {
				assert.Equal(t, "reached", w.Body.String())
			} else {
				assert.NotContains(t, w.Body.String(), "reached")
			}
		})
	}
}

// 按 token 限流的计数键是**摘要**：Redis 里因此永远不会出现地址里的那串凭证。
func TestByHookTokenDigest_ThenKeyedByDigest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, automation_entity.WebhookPathPrefix+token, nil)
	c.Params = gin.Params{{Key: "token", Value: token}}

	key, subject := byHookTokenDigest(c)
	assert.True(t, subject)
	assert.Equal(t, automation_entity.WebhookTokenDigest(token), key)
	assert.NotContains(t, key, token)

	empty, subject := byHookTokenDigest(&gin.Context{})
	assert.False(t, subject, "拿不到 token 时不限流，交给入口答那个唯一的 404")
	assert.Empty(t, empty)

	malformedCtx, _ := gin.CreateTestContext(httptest.NewRecorder())
	malformedCtx.Params = gin.Params{{Key: "token", Value: "not-a-valid-token"}}
	badKey, badSubject := byHookTokenDigest(malformedCtx)
	assert.False(t, badSubject, "形状不对的 token 不进按 token 限流桶")
	assert.Empty(t, badKey)
}
