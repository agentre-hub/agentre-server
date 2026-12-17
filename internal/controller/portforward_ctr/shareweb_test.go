package portforward_ctr

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderSharedWebHTML_FragmentWrappedWithTokensAndUI(t *testing.T) {
	fragment := `<div id="app">Hi</div><script>window.ui.sendMessage("hi")</script>`

	// 默认中文
	zhDoc := renderSharedWebHTML(fragment, `Calc <1> & "2"`, "zh-CN,zh;q=0.9")
	assert.True(t, strings.HasPrefix(zhDoc, "<!DOCTYPE html>"))
	assert.Contains(t, zhDoc, `<html lang="zh-CN">`)
	assert.Contains(t, zhDoc, `<meta charset="utf-8">`)
	assert.Contains(t, zhDoc, `<meta name="viewport" content="width=device-width,initial-scale=1">`)
	assert.Contains(t, zhDoc, `<title>Calc &lt;1&gt; &amp; &#34;2&#34;</title>`)
	assert.Contains(t, zhDoc, `color-scheme:light dark`)
	assert.Contains(t, zhDoc, `system-ui`)
	assert.Contains(t, zhDoc, `max-width:`)

	// 浅色与深色 design tokens（来自 @agentre-hub/agentre-ui tokens.css）
	for _, token := range []string{
		"--background:#fafafa",
		"--foreground:#18181b",
		"--muted-foreground:#65656d",
		"--primary:#3b6896",
		"--primary-soft:#eef4fa",
		"--field-fill:color-mix(in oklab,var(--foreground) 5%,transparent)",
		"--border:#e4e4e7",
		"@media (prefers-color-scheme:dark)",
		"--background:#18191b",
		"--foreground:#e8e8e9",
		"--muted-foreground:#909399",
		"--primary:#5b8dbf",
		"--primary-soft:#1a2738",
		"--border:#2d2e31",
	} {
		assert.Contains(t, zhDoc, token)
	}

	// window.ui 定义在作者脚本之前，不可写，带可访问 toast 与 http(s)+noopener openLink
	uiIdx := strings.Index(zhDoc, `Object.defineProperty(window,"ui"`)
	authorIdx := strings.Index(zhDoc, `window.ui.sendMessage("hi")`)
	require.Greater(t, uiIdx, 0)
	require.Greater(t, authorIdx, uiIdx, "window.ui script must be injected before author scripts")
	assert.Contains(t, zhDoc, "writable:false")
	assert.Contains(t, zhDoc, "访客不能使用")
	assert.Contains(t, zhDoc, `role`)
	assert.Contains(t, zhDoc, `aria-live`)
	assert.Contains(t, zhDoc, `noopener`)
	assert.Contains(t, zhDoc, `http:`)
	assert.Contains(t, zhDoc, `https:`)

	// 英文 Accept-Language 切换 lang 与 toast 文案
	enDoc := renderSharedWebHTML(fragment, "Calc", "en-US,en;q=0.9,zh;q=0.5")
	assert.Contains(t, enDoc, `<html lang="en">`)
	assert.Contains(t, enDoc, "Not available to visitors")
	assert.NotContains(t, enDoc, "访客不能使用")
}

func TestRenderSharedWebHTML_CompleteDocumentWithHeadInjectsAfterHead(t *testing.T) {
	raw := `<!doctype html><html><HEAD data-x="1"><script>window.ui.openLink("https://example.com")</script></HEAD><body><p>ok</p></body></html>`
	out := renderSharedWebHTML(raw, "Ignored Title", "en-US")

	// 不重复包裹文档
	assert.Equal(t, 1, strings.Count(strings.ToLower(out), "<!doctype"))
	assert.Equal(t, 1, strings.Count(strings.ToLower(out), "<html"))

	headEnd := strings.Index(out, `<HEAD data-x="1">`) + len(`<HEAD data-x="1">`)
	uiIdx := strings.Index(out, `Object.defineProperty(window,"ui"`)
	authorIdx := strings.Index(out, `window.ui.openLink("https://example.com")`)
	assert.Greater(t, uiIdx, headEnd-1)
	assert.Less(t, uiIdx, authorIdx, "window.ui script must appear right after <head> and before author scripts")
	assert.True(t, strings.HasPrefix(out[headEnd:], "<script>"), "script must be injected immediately after <head>")
}

func TestRenderSharedWebHTML_CompleteDocumentWithoutHeadPrependsScript(t *testing.T) {
	// <header> 不得被误认为 <head>
	raw := `<!doctype html><header>Top</header><script>window.ui.sendMessage("x")</script>`
	out := renderSharedWebHTML(raw, "No Head", "zh-CN")

	assert.Equal(t, 1, strings.Count(strings.ToLower(out), "<!doctype"))
	assert.True(t, strings.HasPrefix(out, "<script>"), "without <head>, script must be prepended before everything")
	uiIdx := strings.Index(out, `Object.defineProperty(window,"ui"`)
	doctypeIdx := strings.Index(strings.ToLower(out), "<!doctype")
	assert.Greater(t, uiIdx, 0)
	assert.Less(t, uiIdx, doctypeIdx)
}
