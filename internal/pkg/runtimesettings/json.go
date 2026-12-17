package runtimesettings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrUnknownSection 是分节名不认识；调用方据此回 400，而不是猜一个分节。
var ErrUnknownSection = errors.New("runtimesettings: unknown section")

// 每个分节的 JSON 形状。字段用指针只为一件事：解码时区分「没出现」与「出现了但值等于
// 零值」——没出现的字段保持当前值。编码时每个指针都填上，于是同一份结构定义了唯一的
// snake_case 名字，不再抄第二遍。
type registrationJSON struct {
	RegistrationOpen    *bool     `json:"registration_open"`
	AllowedEmailDomains *[]string `json:"allowed_email_domains"`
}

type authJSON struct {
	SessionTTL    *int64 `json:"session_ttl"`
	AccessTTL     *int64 `json:"access_ttl"`
	RefreshTTL    *int64 `json:"refresh_ttl"`
	DeviceCodeTTL *int64 `json:"device_code_ttl"`
	PollInterval  *int64 `json:"poll_interval"`
	PasskeyMax    *int   `json:"passkey_max"`
}

type rateLimitJSON struct {
	AuthorizePerIP            *int64 `json:"authorize_per_ip"`
	GithubAuthorizePerIP      *int64 `json:"github_authorize_per_ip"`
	GithubCallbackPerIP       *int64 `json:"github_callback_per_ip"`
	PasskeyRegisterPerIP      *int64 `json:"passkey_register_per_ip"`
	PasskeyRegisterPerAccount *int64 `json:"passkey_register_per_account"`
	PasskeyLoginPerIP         *int64 `json:"passkey_login_per_ip"`
	IntrospectPerAccount      *int64 `json:"introspect_per_account"`
	EngineLeasePerDevice      *int64 `json:"engine_lease_per_device"`
	AutomationHookPerIP       *int64 `json:"automation_hook_per_ip"`
	AutomationHookPerToken    *int64 `json:"automation_hook_per_token"`
}

type networkJSON struct {
	TrustedProxies    *[]string `json:"trusted_proxies"`
	PortForwardDomain *string   `json:"port_forward_domain"`
}

type releaseJSON struct {
	ReleaseEnabled  *bool   `json:"release_enabled"`
	ReleaseBaseURL  *string `json:"release_base_url"`
	ReleaseCacheTTL *int64  `json:"release_cache_ttl"`
}

type gitJSON struct {
	GitQuotaBytes *int64 `json:"git_quota_bytes"`
}

// SectionJSON 把 v 的某一个分节编码成 JSON。时长按**整秒**编码；空列表编码成 []，不是 null。
func SectionJSON(v Values, section string) (json.RawMessage, error) {
	var payload any
	switch section {
	case SectionRegistration:
		open, domains := v.RegistrationOpen, nonNil(v.AllowedEmailDomains)
		payload = registrationJSON{RegistrationOpen: &open, AllowedEmailDomains: &domains}
	case SectionAuth:
		session, access, refresh := seconds(v.SessionTTL), seconds(v.AccessTTL), seconds(v.RefreshTTL)
		deviceCode, poll, passkey := seconds(v.DeviceCodeTTL), seconds(v.PollInterval), v.PasskeyMax
		payload = authJSON{
			SessionTTL: &session, AccessTTL: &access, RefreshTTL: &refresh,
			DeviceCodeTTL: &deviceCode, PollInterval: &poll, PasskeyMax: &passkey,
		}
	case SectionRateLimit:
		rl := v.RateLimit
		payload = rateLimitJSON{
			AuthorizePerIP:            &rl.AuthorizePerIP,
			GithubAuthorizePerIP:      &rl.GithubAuthorizePerIP,
			GithubCallbackPerIP:       &rl.GithubCallbackPerIP,
			PasskeyRegisterPerIP:      &rl.PasskeyRegisterPerIP,
			PasskeyRegisterPerAccount: &rl.PasskeyRegisterPerAccount,
			PasskeyLoginPerIP:         &rl.PasskeyLoginPerIP,
			IntrospectPerAccount:      &rl.IntrospectPerAccount,
			EngineLeasePerDevice:      &rl.EngineLeasePerDevice,
			AutomationHookPerIP:       &rl.AutomationHookPerIP,
			AutomationHookPerToken:    &rl.AutomationHookPerToken,
		}
	case SectionNetwork:
		proxies, domain := nonNil(v.TrustedProxies), v.PortForwardDomain
		payload = networkJSON{TrustedProxies: &proxies, PortForwardDomain: &domain}
	case SectionRelease:
		enabled, baseURL, ttl := v.ReleaseEnabled, v.ReleaseBaseURL, seconds(v.ReleaseCacheTTL)
		payload = releaseJSON{ReleaseEnabled: &enabled, ReleaseBaseURL: &baseURL, ReleaseCacheTTL: &ttl}
	case SectionGit:
		quota := v.GitQuotaBytes
		payload = gitJSON{GitQuotaBytes: &quota}
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownSection, section)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("runtimesettings: encode %s: %w", section, err)
	}
	return raw, nil
}

// ApplySection 把一个分节的 JSON 合进 cur：没出现的字段保持 cur 的值，不认识的字段与类型
// 不符的字段都是错误。列表与域名在这里规范化（去空白、小写、去重），所以 Validate 看到的
// 永远是干净值。
func ApplySection(cur Values, section string, raw json.RawMessage) (Values, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	out := cur

	switch section {
	case SectionRegistration:
		var p registrationJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		if p.RegistrationOpen != nil {
			out.RegistrationOpen = *p.RegistrationOpen
		}
		if p.AllowedEmailDomains != nil {
			out.AllowedEmailDomains = normalizeList(*p.AllowedEmailDomains)
		}
	case SectionAuth:
		var p authJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		setDuration(&out.SessionTTL, p.SessionTTL)
		setDuration(&out.AccessTTL, p.AccessTTL)
		setDuration(&out.RefreshTTL, p.RefreshTTL)
		setDuration(&out.DeviceCodeTTL, p.DeviceCodeTTL)
		setDuration(&out.PollInterval, p.PollInterval)
		if p.PasskeyMax != nil {
			out.PasskeyMax = *p.PasskeyMax
		}
	case SectionRateLimit:
		var p rateLimitJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		setInt64(&out.RateLimit.AuthorizePerIP, p.AuthorizePerIP)
		setInt64(&out.RateLimit.GithubAuthorizePerIP, p.GithubAuthorizePerIP)
		setInt64(&out.RateLimit.GithubCallbackPerIP, p.GithubCallbackPerIP)
		setInt64(&out.RateLimit.PasskeyRegisterPerIP, p.PasskeyRegisterPerIP)
		setInt64(&out.RateLimit.PasskeyRegisterPerAccount, p.PasskeyRegisterPerAccount)
		setInt64(&out.RateLimit.PasskeyLoginPerIP, p.PasskeyLoginPerIP)
		setInt64(&out.RateLimit.IntrospectPerAccount, p.IntrospectPerAccount)
		setInt64(&out.RateLimit.EngineLeasePerDevice, p.EngineLeasePerDevice)
		setInt64(&out.RateLimit.AutomationHookPerIP, p.AutomationHookPerIP)
		setInt64(&out.RateLimit.AutomationHookPerToken, p.AutomationHookPerToken)
	case SectionNetwork:
		var p networkJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		if p.TrustedProxies != nil {
			out.TrustedProxies = normalizeList(*p.TrustedProxies)
		}
		if p.PortForwardDomain != nil {
			out.PortForwardDomain = strings.ToLower(strings.TrimSpace(*p.PortForwardDomain))
		}
	case SectionRelease:
		var p releaseJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		if p.ReleaseEnabled != nil {
			out.ReleaseEnabled = *p.ReleaseEnabled
		}
		if p.ReleaseBaseURL != nil {
			out.ReleaseBaseURL = strings.TrimSpace(*p.ReleaseBaseURL)
		}
		setDuration(&out.ReleaseCacheTTL, p.ReleaseCacheTTL)
	case SectionGit:
		var p gitJSON
		if err := decodeSection(dec, section, &p); err != nil {
			return cur, err
		}
		setInt64(&out.GitQuotaBytes, p.GitQuotaBytes)
	default:
		return cur, fmt.Errorf("%w: %q", ErrUnknownSection, section)
	}

	return out, nil
}

// AllSectionsJSON 是每个分节的 JSON，键即分节名。
func AllSectionsJSON(v Values) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(Sections()))
	for _, section := range Sections() {
		// 分节名来自本包的常量，编码不会失败。
		raw, err := SectionJSON(v, section)
		if err != nil {
			continue
		}
		out[section] = raw
	}
	return out
}

// decodeSection 解一个分节的对象，并拒绝尾部多余的 JSON（不静默丢掉一段没生效的值）。
func decodeSection(dec *json.Decoder, section string, dst any) error {
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("runtimesettings: decode %s: %w", section, err)
	}
	if dec.More() {
		return fmt.Errorf("runtimesettings: decode %s: unexpected trailing data", section)
	}
	return nil
}

// seconds 把时长换成整秒（JSON 里的单位）。
func seconds(d time.Duration) int64 {
	return int64(d / time.Second)
}

func setDuration(dst *time.Duration, secs *int64) {
	if secs != nil {
		*dst = time.Duration(*secs) * time.Second
	}
}

func setInt64(dst *int64, v *int64) {
	if v != nil {
		*dst = *v
	}
}

// nonNil 让编码出来的列表是 [] 而不是 null。
func nonNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// normalizeList 去空白、去空项、统一小写、去重（保留首次出现的顺序）。结果为空时是 nil，
// 于是「空名单」只有一种表示。
func normalizeList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, item := range in {
		s := strings.ToLower(strings.TrimSpace(item))
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
