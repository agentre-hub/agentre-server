package portforward_ctr

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

var (
	// completeHTMLDocRe 判定已存 HTML 是否已自带 <!doctype> 或 <html> 文档外壳。
	completeHTMLDocRe = regexp.MustCompile(`(?i)<(?:!doctype\b|html(?:[\s>/]|$))`)
	// headOpenTagRe 匹配完整文档里的第一个 <head> 开始标签（不误匹配 <header>）。
	headOpenTagRe = regexp.MustCompile(`(?i)<head(?:\s[^>]*)?>`)
)

// sharedWebBaseCSS 为 HTML 片段提供默认排版与浅/深色 design tokens
// （取值对齐 @agentre-hub/agentre-ui 的 styles/tokens.css）。
const sharedWebBaseCSS = `:root{color-scheme:light dark;` +
	`--background:#fafafa;--foreground:#18181b;--muted-foreground:#65656d;` +
	`--primary:#3b6896;--primary-soft:#eef4fa;` +
	`--field-fill:color-mix(in oklab,var(--foreground) 5%,transparent);--border:#e4e4e7}` +
	`@media (prefers-color-scheme:dark){:root{` +
	`--background:#18191b;--foreground:#e8e8e9;--muted-foreground:#909399;` +
	`--primary:#5b8dbf;--primary-soft:#1a2738;` +
	`--field-fill:color-mix(in oklab,var(--foreground) 5%,transparent);--border:#2d2e31}}` +
	`*,*::before,*::after{box-sizing:border-box}` +
	`body{margin:0 auto;max-width:56rem;padding:1.5rem 1.25rem;` +
	`background:var(--background);color:var(--foreground);` +
	`font:16px/1.6 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif}`

const sharedWebFragmentTemplate = `<!DOCTYPE html>
<html lang="%s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>%s</title>
<style>%s</style>
%s</head>
<body>
%s
</body>
</html>
`

func buildSharedWebUIScript(en bool) string {
	msg := "访客不能使用"
	if en {
		msg = "Not available to visitors"
	}
	return `<script>(function(){var msg="` + msg + `",t,el;` +
		`function showToast(){var host=document.body||document.documentElement;if(!host)return;` +
		`if(!el){el=document.createElement("div");el.setAttribute("role","status");el.setAttribute("aria-live","polite");` +
		`el.style.cssText="position:fixed;left:50%;bottom:24px;transform:translateX(-50%);padding:8px 16px;border-radius:8px;background:#18181b;color:#fafafa;font:14px/1.4 system-ui,-apple-system,sans-serif;box-shadow:0 4px 16px rgba(0,0,0,.22);z-index:2147483647;pointer-events:none;opacity:0;transition:opacity .15s";` +
		`host.appendChild(el)}el.textContent=msg;el.style.opacity="1";clearTimeout(t);` +
		`t=setTimeout(function(){if(el)el.style.opacity="0"},2500)}` +
		`function openLink(u){try{var p=new URL(String(u));` +
		`if(p.protocol==="http:"||p.protocol==="https:"){window.open(p.href,"_blank","noopener,noreferrer")}}catch(_){}}` +
		`Object.defineProperty(window,"ui",{value:Object.freeze({sendMessage:function(){showToast()},openLink:openLink}),writable:false,configurable:false})})();</script>`
}

// renderSharedWebHTML 把网页应用分享里存的 HTML 渲染为可独立打开的完整文档：
//   - 无 <html>/<!doctype> 时自动包一层完整 HTML5 文档，附带语言、视口、转义后的分享标题与浅/深色基础样式变量；
//   - 无论片段还是完整文档，都在作者脚本之前注入不可写的 window.ui（sendMessage 弹可访问提示，openLink 仅允许 http(s) 并带 noopener）；
//   - 完整文档有 <head> 时紧跟在 <head> 后注入，无 <head> 时前置到文档最开头。
func renderSharedWebHTML(rawHTML, title, acceptLang string) string {
	en := preferEnglish(acceptLang)
	script := buildSharedWebUIScript(en)

	if !completeHTMLDocRe.MatchString(rawHTML) {
		lang := "zh-CN"
		if en {
			lang = "en"
		}
		return fmt.Sprintf(sharedWebFragmentTemplate, lang, html.EscapeString(title), sharedWebBaseCSS, script, rawHTML)
	}

	if loc := headOpenTagRe.FindStringIndex(rawHTML); loc != nil {
		var b strings.Builder
		b.Grow(len(rawHTML) + len(script))
		b.WriteString(rawHTML[:loc[1]])
		b.WriteString(script)
		b.WriteString(rawHTML[loc[1]:])
		return b.String()
	}
	return script + rawHTML
}
