package portforward_ctr

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// shareRequestCtxKey 标记该 HTTP 请求来自匿名分享分支并携带一次代理是否失败的状态。
// 共享代理（portforwardhost.Proxy）按映射缓存并被账号本人与访客共用，NewFailureRenderer
// 借此把两条路径的失败页彻底隔开：访客侧绝不透露设备名、目标地址或控制台链接，同时在代理
// 失败时抑制本次打开计数。
type shareRequestCtxKey struct{}

type shareRequestState struct {
	proxyFailed bool
}

func withShareRequest(ctx context.Context, state *shareRequestState) context.Context {
	return context.WithValue(ctx, shareRequestCtxKey{}, state)
}

func shareRequestFromContext(ctx context.Context) (*shareRequestState, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(shareRequestCtxKey{}).(*shareRequestState)
	return v, ok && v != nil
}

// preferEnglish 按 Accept-Language 决定匿名分享静态页输出英文还是中文（缺省中文）。
// 解析每个带可选 q 权重的语言项，比较首个最高有效权重里 en 与 zh 的先后。
func preferEnglish(acceptLang string) bool {
	bestZH, bestEN := -1.0, -1.0
	for _, part := range strings.Split(acceptLang, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag := part
		q := 1.0
		if semi := strings.IndexByte(part, ';'); semi >= 0 {
			tag = strings.TrimSpace(part[:semi])
			for _, param := range strings.Split(part[semi+1:], ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "q") {
					if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
						q = parsed
					} else {
						q = 0
					}
				}
			}
		}
		if q <= 0 {
			continue
		}
		lower := strings.ToLower(tag)
		switch {
		case lower == "zh" || strings.HasPrefix(lower, "zh-"):
			if q > bestZH {
				bestZH = q
			}
		case lower == "en" || strings.HasPrefix(lower, "en-"):
			if q > bestEN {
				bestEN = q
			}
		}
	}
	return bestEN > bestZH
}

const shareStaticPageTemplate = `<!DOCTYPE html>
<html lang="%s">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex">
<title>%s</title>
<style>
:root{color-scheme:light dark}
body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;
background:#f6f7f8;color:#16181d;
font:16px/1.7 system-ui,-apple-system,"PingFang SC","Microsoft YaHei",sans-serif}
main{max-width:26rem;width:100%%;padding:2rem 1.5rem;box-sizing:border-box}
h1{margin:0 0 .75rem;font-size:1.375rem;font-weight:600}
p{margin:0 0 1.25rem;color:#4b525c}
a.btn,button{display:inline-block;padding:.55rem 1.125rem;border-radius:.5rem;font-size:.9375rem;
text-decoration:none;border:1px solid #16181d;background:#16181d;color:#fff;cursor:pointer}
input[type=password]{width:100%%;box-sizing:border-box;padding:.6rem .75rem;margin:0 0 .875rem;
border-radius:.5rem;border:1px solid #cfd4dc;background:#fff;color:inherit;font-size:1rem}
.err{color:#b42318;font-size:.9375rem;margin:0 0 1rem}
@media (prefers-color-scheme:dark){
body{background:#111317;color:#e6e8ea}
p{color:#a2a9b3}
a.btn,button{background:#e6e8ea;border-color:#e6e8ea;color:#111317}
input[type=password]{background:#1b1f26;border-color:#31353c}
.err{color:#f97066}
}
</style>
</head>
<body>
<main>
%s
</main>
</body>
</html>
`

func writeSharePage(w http.ResponseWriter, status int, lang, title, mainHTML string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'")
	h.Del("Content-Length")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, fmt.Sprintf(shareStaticPageTemplate, lang, html.EscapeString(title), mainHTML))
}

func writeShareText(w http.ResponseWriter, status int, text string) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Del("Content-Length")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text+"\n")
}

// writeShareUnavailablePage 是所有失效情形（不存在、已关闭、已过期、账号停用、设备移除、应用删除）
// 共用的唯一响应：状态码与静态页完全一致。
func writeShareUnavailablePage(w http.ResponseWriter, r *http.Request) {
	if preferEnglish(r.Header.Get("Accept-Language")) {
		writeSharePage(w, http.StatusNotFound, "en", "This share is unavailable",
			"<h1>This share is unavailable</h1><p>This link does not exist, has been closed, or has expired.</p>")
		return
	}
	writeSharePage(w, http.StatusNotFound, "zh-CN", "这个分享不可用",
		"<h1>这个分享不可用</h1><p>链接不存在、已关闭或已过期。</p>")
}

// writeShareAppUnavailablePage 是程序应用目标离线或未运行时的访客提示页，不透露任何设备或控制台信息。
func writeShareAppUnavailablePage(w http.ResponseWriter, r *http.Request) {
	if preferEnglish(r.Header.Get("Accept-Language")) {
		writeSharePage(w, http.StatusServiceUnavailable, "en", "This app is currently unavailable",
			`<h1>This app is currently unavailable. Please try again later.</h1><p>The app is not responding right now.</p><a class="btn" href="">Refresh</a>`)
		return
	}
	writeSharePage(w, http.StatusServiceUnavailable, "zh-CN", "这个应用现在打不开，稍后再试",
		`<h1>这个应用现在打不开，稍后再试</h1><p>应用暂时没有响应，请稍后刷新页面重试。</p><a class="btn" href="">刷新</a>`)
}

type sharePasswordNotice int

const (
	sharePasswordNoticeNone sharePasswordNotice = iota
	sharePasswordNoticeInvalid
	sharePasswordNoticeLocked
)

// writeSharePasswordPage 渲染分享密码输入表单。不展示分享标题或任何账号/设备信息，保持恒定形态。
func writeSharePasswordPage(
	w http.ResponseWriter, r *http.Request, status int, returnPath string, notice sharePasswordNotice,
) {
	en := preferEnglish(r.Header.Get("Accept-Language"))
	escapedReturn := html.EscapeString(returnPath)

	var lang, title, heading, placeholder, submit, errText string
	if en {
		lang = "en"
		title = "Password required"
		heading = "Password required"
		placeholder = "Enter password"
		submit = "Continue"
		switch notice {
		case sharePasswordNoticeInvalid:
			errText = "Incorrect password. Please try again."
		case sharePasswordNoticeLocked:
			errText = "Too many incorrect attempts. Please try again in 10 minutes."
		}
	} else {
		lang = "zh-CN"
		title = "需要密码才能访问"
		heading = "需要密码才能访问"
		placeholder = "请输入访问密码"
		submit = "继续"
		switch notice {
		case sharePasswordNoticeInvalid:
			errText = "密码不正确，请重试。"
		case sharePasswordNoticeLocked:
			errText = "输入错误次数过多，请 10 分钟后再试。"
		}
	}

	var errBlock string
	if errText != "" {
		errBlock = `<p class="err" role="alert">` + html.EscapeString(errText) + `</p>`
	}
	body := fmt.Sprintf(
		`<h1>%s</h1>%s<form method="post" action="%s"><input type="hidden" name="return" value="%s"><input type="password" name="password" placeholder="%s" autocomplete="current-password" required autofocus><button type="submit">%s</button></form>`,
		html.EscapeString(heading), errBlock, shareAuthPath, escapedReturn, html.EscapeString(placeholder), html.EscapeString(submit),
	)
	writeSharePage(w, status, lang, title, body)
}
