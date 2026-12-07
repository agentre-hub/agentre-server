package testutils

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// sessionCookieName 与 session.CookieName 同一个值。这里不 import session：session 自己
// 的测试也依赖 testutils，直接引会成环。名字写错时所有走这个 helper 的用例都会认不到会话，
// 失败是响的。
const sessionCookieName = "server_session"

// DecodeEnvelope 解开 `{code, data}` 信封，把 data 反序列化进 into；code 非 0 直接失败并把
// 原始 body 打进错误信息。agent_session / workspace / sessionimport 三个 controller 包
// 原本各抄了一份一模一样的实现。
func DecodeEnvelope(t *testing.T, resp *http.Response, into any) {
	t.Helper()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var envelope struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Equal(t, 0, envelope.Code, "response body: %s", body)
	require.NoError(t, json.Unmarshal(envelope.Data, into))
}

// PostJSON 发一个 JSON POST：cookie / csrf 为空时对应头不带。真实浏览器给同源请求带
// Sec-Fetch-Site，加固层（middleware.originOK）据此放行，所以这里也带上。
func PostJSON(t *testing.T, url, cookie, csrf, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	require.NoError(t, err)
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}
