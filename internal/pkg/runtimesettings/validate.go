package runtimesettings

import (
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// 校验失败的原因码：后台据此显示就地错误，前端按码翻译。
const (
	CodeInvalid          = "invalid"
	CodeTooMany          = "too_many"
	CodeOutOfRange       = "out_of_range"
	CodeMustBeLessThan   = "must_be_less_than"
	CodeTrustAll         = "trust_all"
	CodeSameAsPublicHost = "same_as_public_host"
	CodeUnknownSection   = "unknown_section"
)

// 取值范围（规格 2026-12-03「设置」表）。
const (
	minSessionTTL = time.Hour
	maxSessionTTL = 90 * 24 * time.Hour

	minAccessTTL = 5 * time.Minute
	maxAccessTTL = 24 * time.Hour

	minRefreshTTL = 24 * time.Hour
	maxRefreshTTL = 365 * 24 * time.Hour

	minDeviceCodeTTL = time.Minute
	maxDeviceCodeTTL = time.Hour

	minPollInterval = time.Second
	maxPollInterval = time.Minute

	minPasskeyMax = 1
	maxPasskeyMax = 100

	minRateLimit = 1
	maxRateLimit = 10000

	maxEmailDomains   = 100
	maxTrustedProxies = 50

	minReleaseCacheTTL = 5 * time.Minute
	maxReleaseCacheTTL = 24 * time.Hour

	minGitQuotaBytes = int64(1024 * 1024)               // 1 MiB
	maxGitQuotaBytes = int64(1024 * 1024 * 1024 * 1024) // 1 TiB
)

// FieldError 是一个字段的校验失败：Field 是 JSON 里的字段名，Code 是原因码。
type FieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// Validate 校验一个分节的字段，返回每个不合法字段一条错误（同一字段不重复报）。
//
// 只判 section 自己的字段：一次保存只涉及一个分节，别的分节此刻是什么样与这次保存无关。
// publicHost 是公开地址的主机名，只给「端口转发域名不能等于它」用。分节不认识时返回一条
// Field=分节名、Code=unknown_section 的错误——不认识的分节不能当成「没有错误」。
func Validate(section string, v Values, publicHost string) []FieldError {
	switch section {
	case SectionRegistration:
		return validateRegistration(v)
	case SectionAuth:
		return validateAuth(v)
	case SectionRateLimit:
		return validateRateLimit(v)
	case SectionNetwork:
		return validateNetwork(v, publicHost)
	case SectionRelease:
		return validateRelease(v)
	case SectionGit:
		return validateGit(v)
	default:
		return []FieldError{{Field: section, Code: CodeUnknownSection}}
	}
}

func validateRegistration(v Values) []FieldError {
	if len(v.AllowedEmailDomains) > maxEmailDomains {
		return []FieldError{{Field: "allowed_email_domains", Code: CodeTooMany}}
	}
	for _, domain := range v.AllowedEmailDomains {
		if !validDNSName(domain) {
			return []FieldError{{Field: "allowed_email_domains", Code: CodeInvalid}}
		}
	}
	return nil
}

func validateAuth(v Values) []FieldError {
	var errs []FieldError
	if outOfRange(v.SessionTTL, minSessionTTL, maxSessionTTL) {
		errs = append(errs, FieldError{Field: "session_ttl", Code: CodeOutOfRange})
	}
	if outOfRange(v.AccessTTL, minAccessTTL, maxAccessTTL) {
		errs = append(errs, FieldError{Field: "access_ttl", Code: CodeOutOfRange})
	}
	if outOfRange(v.RefreshTTL, minRefreshTTL, maxRefreshTTL) {
		errs = append(errs, FieldError{Field: "refresh_ttl", Code: CodeOutOfRange})
	}
	if outOfRange(v.DeviceCodeTTL, minDeviceCodeTTL, maxDeviceCodeTTL) {
		errs = append(errs, FieldError{Field: "device_code_ttl", Code: CodeOutOfRange})
	}
	if outOfRange(v.PollInterval, minPollInterval, maxPollInterval) {
		errs = append(errs, FieldError{Field: "poll_interval", Code: CodeOutOfRange})
	}
	if v.PasskeyMax < minPasskeyMax || v.PasskeyMax > maxPasskeyMax {
		errs = append(errs, FieldError{Field: "passkey_max", Code: CodeOutOfRange})
	}
	// 两条跨项约束：访问令牌要短于刷新令牌，轮询间隔要短于授权码有效期。
	if v.AccessTTL >= v.RefreshTTL {
		errs = append(errs, FieldError{Field: "access_ttl", Code: CodeMustBeLessThan})
	}
	if v.PollInterval >= v.DeviceCodeTTL {
		errs = append(errs, FieldError{Field: "poll_interval", Code: CodeMustBeLessThan})
	}
	return errs
}

func validateRateLimit(v Values) []FieldError {
	quotas := []struct {
		field string
		value int64
	}{
		{"authorize_per_ip", v.RateLimit.AuthorizePerIP},
		{"github_authorize_per_ip", v.RateLimit.GithubAuthorizePerIP},
		{"github_callback_per_ip", v.RateLimit.GithubCallbackPerIP},
		{"passkey_register_per_ip", v.RateLimit.PasskeyRegisterPerIP},
		{"passkey_register_per_account", v.RateLimit.PasskeyRegisterPerAccount},
		{"passkey_login_per_ip", v.RateLimit.PasskeyLoginPerIP},
		{"introspect_per_account", v.RateLimit.IntrospectPerAccount},
		{"engine_lease_per_device", v.RateLimit.EngineLeasePerDevice},
		{"automation_hook_per_ip", v.RateLimit.AutomationHookPerIP},
		{"automation_hook_per_token", v.RateLimit.AutomationHookPerToken},
	}
	var errs []FieldError
	for _, q := range quotas {
		if q.value < minRateLimit || q.value > maxRateLimit {
			errs = append(errs, FieldError{Field: q.field, Code: CodeOutOfRange})
		}
	}
	return errs
}

func validateNetwork(v Values, publicHost string) []FieldError {
	var errs []FieldError
	if len(v.TrustedProxies) > maxTrustedProxies {
		errs = append(errs, FieldError{Field: "trusted_proxies", Code: CodeTooMany})
	} else {
		for _, proxy := range v.TrustedProxies {
			if code := proxyError(proxy); code != "" {
				errs = append(errs, FieldError{Field: "trusted_proxies", Code: code})
				break
			}
		}
	}

	if v.PortForwardDomain != "" {
		if !validForwardDomain(v.PortForwardDomain) {
			errs = append(errs, FieldError{Field: "port_forward_domain", Code: CodeInvalid})
		} else if coversHost(v.PortForwardDomain, publicHost) {
			// 端口转发域不能等于公开地址、也不能是它的上级域：转发分发按 Host 落在转发域
			// 及其子域上的请求整条接走，控制台自己（连同改回这项设置的后台）就打不开了。
			errs = append(errs, FieldError{Field: "port_forward_domain", Code: CodeSameAsPublicHost})
		}
	}
	return errs
}

// longestForwardLabel 是会拼进转发域的最长标签：分享标签 "s-" 加 20 位。
const longestForwardLabel = 22

// validForwardDomain 判转发域的写法：一个域名，或者「*-后缀.域名」（标签与后缀同在一段，
// 见 portforward_svc/domain.go）。后者把 * 换成最长的标签之后仍须是合法域名。
func validForwardDomain(domain string) bool {
	suffix, sameLabel := strings.CutPrefix(domain, "*")
	if !sameLabel {
		return validDNSName(domain)
	}
	return strings.HasPrefix(suffix, "-") && !strings.HasPrefix(suffix, "-.") &&
		validDNSName(strings.Repeat("a", longestForwardLabel)+suffix)
}

// coversHost 判 host 是否落在 domain 上：相等，或者是它的子域；「*-后缀.域名」则是带着
// 这个后缀。大小写不敏感。
func coversHost(domain, host string) bool {
	domain = strings.ToLower(domain)
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if suffix, ok := strings.CutPrefix(domain, "*"); ok {
		return strings.HasSuffix(host, suffix)
	}
	return host != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

func validateRelease(v Values) []FieldError {
	var errs []FieldError
	if v.ReleaseBaseURL != "" && !validHTTPURL(v.ReleaseBaseURL) {
		errs = append(errs, FieldError{Field: "release_base_url", Code: CodeInvalid})
	}
	if outOfRange(v.ReleaseCacheTTL, minReleaseCacheTTL, maxReleaseCacheTTL) {
		errs = append(errs, FieldError{Field: "release_cache_ttl", Code: CodeOutOfRange})
	}
	return errs
}

func validateGit(v Values) []FieldError {
	if v.GitQuotaBytes < minGitQuotaBytes || v.GitQuotaBytes > maxGitQuotaBytes {
		return []FieldError{{Field: "git_quota_bytes", Code: CodeOutOfRange}}
	}
	return nil
}

func outOfRange(d, min, max time.Duration) bool {
	return d < min || d > max
}

// proxyError 判一条可信代理：IP 或 CIDR；「所有地址」的写法一律拒绝（0.0.0.0/0、::/0，
// 以及任何前缀长度为 0 的等价写法）。空串表示通过。
func proxyError(proxy string) string {
	if strings.Contains(proxy, "/") {
		prefix, err := netip.ParsePrefix(proxy)
		if err != nil {
			return CodeInvalid
		}
		if prefix.Bits() == 0 {
			return CodeTrustAll
		}
		return ""
	}
	if _, err := netip.ParseAddr(proxy); err != nil {
		return CodeInvalid
	}
	return ""
}

// validDNSName 判一个域名：至少两级标签（「example」不算域名），每级 1—63 个字母、数字或
// 连字符且不以连字符开头结尾，总长不超过 253。大小写不敏感。
func validDNSName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			switch {
			case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-':
			default:
				return false
			}
		}
	}
	return true
}

// validHTTPURL 判一个绝对 http(s) 地址。
func validHTTPURL(raw string) bool {
	if strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.Host != ""
}
