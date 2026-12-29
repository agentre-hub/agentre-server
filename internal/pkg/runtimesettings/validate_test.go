package runtimesettings

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fieldErrors 是「一个字段、一个原因」的简写。
func fieldErrors(field, code string) []FieldError {
	return []FieldError{{Field: field, Code: code}}
}

// validateCase 是一行校验用例：在缺省值上改一处，断言整个错误列表。
type validateCase struct {
	name       string
	section    string
	mutate     func(*Values)
	publicHost string
	want       []FieldError
}

func runValidateCases(t *testing.T, tests []validateCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Defaults()
			if tt.mutate != nil {
				tt.mutate(&v)
			}
			assert.Equal(t, tt.want, Validate(tt.section, v, tt.publicHost))
		})
	}
}

func TestValidate_GivenDefaults_ThenEverySectionIsValid(t *testing.T) {
	for _, section := range Sections() {
		assert.Empty(t, Validate(section, Defaults(), "app.example.com"), "section %q", section)
	}
}

func TestValidate_GivenAuthDurations_ThenRangeBoundaries(t *testing.T) {
	const day = 24 * time.Hour

	runValidateCases(t, []validateCase{
		{"given session ttl just below an hour when validated then out of range", SectionAuth,
			func(v *Values) { v.SessionTTL = time.Hour - time.Nanosecond }, "", fieldErrors("session_ttl", CodeOutOfRange)},
		{"given session ttl of exactly an hour when validated then valid", SectionAuth,
			func(v *Values) { v.SessionTTL = time.Hour }, "", nil},
		{"given session ttl of exactly 90 days when validated then valid", SectionAuth,
			func(v *Values) { v.SessionTTL = 90 * day }, "", nil},
		{"given session ttl just above 90 days when validated then out of range", SectionAuth,
			func(v *Values) { v.SessionTTL = 90*day + time.Nanosecond }, "", fieldErrors("session_ttl", CodeOutOfRange)},

		{"given access ttl just below five minutes when validated then out of range", SectionAuth,
			func(v *Values) { v.AccessTTL = 5*time.Minute - time.Nanosecond }, "", fieldErrors("access_ttl", CodeOutOfRange)},
		{"given access ttl of exactly five minutes when validated then valid", SectionAuth,
			func(v *Values) { v.AccessTTL = 5 * time.Minute }, "", nil},
		{"given access ttl of exactly a day when validated then valid", SectionAuth,
			func(v *Values) { v.AccessTTL = day }, "", nil},
		{"given access ttl just above a day when validated then out of range", SectionAuth,
			func(v *Values) { v.AccessTTL = day + time.Nanosecond }, "", fieldErrors("access_ttl", CodeOutOfRange)},

		{"given refresh ttl just below a day when validated then out of range", SectionAuth,
			func(v *Values) { v.RefreshTTL = day - time.Nanosecond }, "", fieldErrors("refresh_ttl", CodeOutOfRange)},
		{"given refresh ttl of exactly a day when validated then valid", SectionAuth,
			func(v *Values) { v.RefreshTTL = day }, "", nil},
		{"given refresh ttl of exactly 365 days when validated then valid", SectionAuth,
			func(v *Values) { v.RefreshTTL = 365 * day }, "", nil},
		{"given refresh ttl just above 365 days when validated then out of range", SectionAuth,
			func(v *Values) { v.RefreshTTL = 365*day + time.Nanosecond }, "", fieldErrors("refresh_ttl", CodeOutOfRange)},

		{"given device code ttl just below a minute when validated then out of range", SectionAuth,
			func(v *Values) { v.DeviceCodeTTL = time.Minute - time.Nanosecond }, "", fieldErrors("device_code_ttl", CodeOutOfRange)},
		{"given device code ttl of exactly a minute when validated then valid", SectionAuth,
			func(v *Values) { v.DeviceCodeTTL = time.Minute }, "", nil},
		{"given device code ttl of exactly an hour when validated then valid", SectionAuth,
			func(v *Values) { v.DeviceCodeTTL = time.Hour }, "", nil},
		{"given device code ttl just above an hour when validated then out of range", SectionAuth,
			func(v *Values) { v.DeviceCodeTTL = time.Hour + time.Nanosecond }, "", fieldErrors("device_code_ttl", CodeOutOfRange)},

		{"given poll interval just below a second when validated then out of range", SectionAuth,
			func(v *Values) { v.PollInterval = time.Second - time.Nanosecond }, "", fieldErrors("poll_interval", CodeOutOfRange)},
		{"given poll interval of exactly a second when validated then valid", SectionAuth,
			func(v *Values) { v.PollInterval = time.Second }, "", nil},
		{"given poll interval of exactly a minute when validated then valid", SectionAuth,
			func(v *Values) { v.PollInterval = time.Minute }, "", nil},
		{"given poll interval just above a minute when validated then out of range", SectionAuth,
			func(v *Values) { v.PollInterval = time.Minute + time.Nanosecond }, "", fieldErrors("poll_interval", CodeOutOfRange)},

		{"given passkey max of zero when validated then out of range", SectionAuth,
			func(v *Values) { v.PasskeyMax = 0 }, "", fieldErrors("passkey_max", CodeOutOfRange)},
		{"given passkey max of one when validated then valid", SectionAuth,
			func(v *Values) { v.PasskeyMax = 1 }, "", nil},
		{"given passkey max of 100 when validated then valid", SectionAuth,
			func(v *Values) { v.PasskeyMax = 100 }, "", nil},
		{"given passkey max of 101 when validated then out of range", SectionAuth,
			func(v *Values) { v.PasskeyMax = 101 }, "", fieldErrors("passkey_max", CodeOutOfRange)},
	})
}

func TestValidate_GivenAuthCrossField_ThenRelationIsEnforced(t *testing.T) {
	runValidateCases(t, []validateCase{
		{"given access ttl equal to refresh ttl when validated then must be less than", SectionAuth,
			func(v *Values) { v.AccessTTL, v.RefreshTTL = 24*time.Hour, 24*time.Hour }, "",
			fieldErrors("access_ttl", CodeMustBeLessThan)},
		{"given access ttl above refresh ttl when validated then must be less than", SectionAuth,
			func(v *Values) { v.AccessTTL, v.RefreshTTL = 24*time.Hour, time.Hour }, "",
			[]FieldError{{"refresh_ttl", CodeOutOfRange}, {"access_ttl", CodeMustBeLessThan}}},
		{"given access ttl below refresh ttl when validated then valid", SectionAuth,
			func(v *Values) { v.AccessTTL, v.RefreshTTL = 23*time.Hour, 24*time.Hour }, "", nil},

		{"given poll interval equal to device code ttl when validated then must be less than", SectionAuth,
			func(v *Values) { v.PollInterval, v.DeviceCodeTTL = time.Minute, time.Minute }, "",
			fieldErrors("poll_interval", CodeMustBeLessThan)},
		{"given poll interval above device code ttl when validated then must be less than", SectionAuth,
			func(v *Values) { v.PollInterval, v.DeviceCodeTTL = 2*time.Minute, time.Minute }, "",
			[]FieldError{{"poll_interval", CodeOutOfRange}, {"poll_interval", CodeMustBeLessThan}}},
		{"given poll interval below device code ttl when validated then valid", SectionAuth,
			func(v *Values) { v.PollInterval, v.DeviceCodeTTL = 59*time.Second, time.Minute }, "", nil},
	})
}

func TestValidate_GivenEmailDomains_ThenEachMustBeADNSName(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		want   []FieldError
	}{
		{"given a plain domain when validated then valid", "example.com", nil},
		{"given a subdomain when validated then valid", "corp.example.org", nil},
		{"given a hyphenated label when validated then valid", "mail-1.example.com", nil},
		{"given a numeric label when validated then valid", "123.example.com", nil},
		{"given a single label when validated then invalid", "example", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given an empty entry when validated then invalid", "", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a leading hyphen when validated then invalid", "-example.com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a trailing hyphen when validated then invalid", "example-.com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given an empty label when validated then invalid", "exa..mple.com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a trailing dot when validated then invalid", "example.com.", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a wildcard when validated then invalid", "*.example.com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given an at sign when validated then invalid", "user@example.com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a 64-character label when validated then invalid", strings.Repeat("a", 64) + ".com", fieldErrors("allowed_email_domains", CodeInvalid)},
		{"given a 63-character label when validated then valid", strings.Repeat("a", 63) + ".com", nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Defaults()
			v.AllowedEmailDomains = []string{tt.domain}
			assert.Equal(t, tt.want, Validate(SectionRegistration, v, ""))
		})
	}
}

func TestValidate_GivenTooManyEmailDomains_ThenTooMany(t *testing.T) {
	makeDomains := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("d%d.example.com", i)
		}
		return out
	}

	v := Defaults()
	v.AllowedEmailDomains = makeDomains(100)
	assert.Empty(t, Validate(SectionRegistration, v, ""))

	v.AllowedEmailDomains = makeDomains(101)
	assert.Equal(t, fieldErrors("allowed_email_domains", CodeTooMany), Validate(SectionRegistration, v, ""))
}

func TestValidate_GivenRateLimits_ThenBoundsAreOneToTenThousand(t *testing.T) {
	setters := []struct {
		field string
		set   func(*RateLimit, int64)
	}{
		{"authorize_per_ip", func(r *RateLimit, n int64) { r.AuthorizePerIP = n }},
		{"github_authorize_per_ip", func(r *RateLimit, n int64) { r.GithubAuthorizePerIP = n }},
		{"github_callback_per_ip", func(r *RateLimit, n int64) { r.GithubCallbackPerIP = n }},
		{"passkey_register_per_ip", func(r *RateLimit, n int64) { r.PasskeyRegisterPerIP = n }},
		{"passkey_register_per_account", func(r *RateLimit, n int64) { r.PasskeyRegisterPerAccount = n }},
		{"passkey_login_per_ip", func(r *RateLimit, n int64) { r.PasskeyLoginPerIP = n }},
		{"introspect_per_account", func(r *RateLimit, n int64) { r.IntrospectPerAccount = n }},
		{"engine_lease_per_device", func(r *RateLimit, n int64) { r.EngineLeasePerDevice = n }},
		{"automation_hook_per_ip", func(r *RateLimit, n int64) { r.AutomationHookPerIP = n }},
		{"automation_hook_per_token", func(r *RateLimit, n int64) { r.AutomationHookPerToken = n }},
	}

	for _, s := range setters {
		t.Run(fmt.Sprintf("given %s when zero then out of range", s.field), func(t *testing.T) {
			v := Defaults()
			s.set(&v.RateLimit, 0)
			assert.Equal(t, fieldErrors(s.field, CodeOutOfRange), Validate(SectionRateLimit, v, ""))
		})
		t.Run(fmt.Sprintf("given %s when one then valid", s.field), func(t *testing.T) {
			v := Defaults()
			s.set(&v.RateLimit, 1)
			assert.Empty(t, Validate(SectionRateLimit, v, ""))
		})
		t.Run(fmt.Sprintf("given %s when ten thousand then valid", s.field), func(t *testing.T) {
			v := Defaults()
			s.set(&v.RateLimit, 10000)
			assert.Empty(t, Validate(SectionRateLimit, v, ""))
		})
		t.Run(fmt.Sprintf("given %s when ten thousand and one then out of range", s.field), func(t *testing.T) {
			v := Defaults()
			s.set(&v.RateLimit, 10001)
			assert.Equal(t, fieldErrors(s.field, CodeOutOfRange), Validate(SectionRateLimit, v, ""))
		})
	}
}

func TestValidate_GivenTrustedProxies_ThenEachMustBeAnIPOrCIDR(t *testing.T) {
	tests := []struct {
		name  string
		proxy string
		want  []FieldError
	}{
		{"given an IPv4 address when validated then valid", "10.0.0.1", nil},
		{"given an IPv4 CIDR when validated then valid", "10.0.0.0/8", nil},
		{"given an IPv6 address when validated then valid", "2001:db8::1", nil},
		{"given an IPv6 CIDR when validated then valid", "2001:db8::/32", nil},
		{"given a loopback address when validated then valid", "::1", nil},
		{"given a hostname when validated then invalid", "proxy.example.com", fieldErrors("trusted_proxies", CodeInvalid)},
		{"given an out-of-range octet when validated then invalid", "10.0.0.256", fieldErrors("trusted_proxies", CodeInvalid)},
		{"given an IPv4 prefix above 32 when validated then invalid", "10.0.0.0/33", fieldErrors("trusted_proxies", CodeInvalid)},
		{"given an IPv6 prefix above 128 when validated then invalid", "2001:db8::/129", fieldErrors("trusted_proxies", CodeInvalid)},
		{"given an empty entry when validated then invalid", "", fieldErrors("trusted_proxies", CodeInvalid)},
		{"given a doubled slash when validated then invalid", "10.0.0.1/8/8", fieldErrors("trusted_proxies", CodeInvalid)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Defaults()
			v.TrustedProxies = []string{tt.proxy}
			assert.Equal(t, tt.want, Validate(SectionNetwork, v, ""))
		})
	}
}

func TestValidate_GivenTrustedProxiesThatMeanEveryAddress_ThenTrustAll(t *testing.T) {
	for _, proxy := range []string{"0.0.0.0/0", "::/0", "::0/0", "1.2.3.4/0"} {
		t.Run(fmt.Sprintf("given %s when validated then trust all", proxy), func(t *testing.T) {
			v := Defaults()
			v.TrustedProxies = []string{proxy}
			assert.Equal(t, fieldErrors("trusted_proxies", CodeTrustAll), Validate(SectionNetwork, v, ""))
		})
	}
}

func TestValidate_GivenTooManyTrustedProxies_ThenTooMany(t *testing.T) {
	makeProxies := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("10.0.%d.%d", i/256, i%256)
		}
		return out
	}

	v := Defaults()
	v.TrustedProxies = makeProxies(50)
	assert.Empty(t, Validate(SectionNetwork, v, ""))

	v.TrustedProxies = makeProxies(51)
	assert.Equal(t, fieldErrors("trusted_proxies", CodeTooMany), Validate(SectionNetwork, v, ""))
}

func TestValidate_GivenPortForwardDomain_ThenRules(t *testing.T) {
	runValidateCases(t, []validateCase{
		{"given an empty domain when validated then port forwarding stays off", SectionNetwork,
			nil, "app.example.com", nil},
		{"given a subdomain of another host when validated then valid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "fw.example.com" }, "app.example.com", nil},
		{"given a single label when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "fw" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a leading hyphen when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "-fw.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a port when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "fw.example.com:8080" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a wildcard when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given the public host itself when validated then same as public host", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "app.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeSameAsPublicHost)},
		{"given the public host in another case when validated then same as public host", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "app.example.com" }, "APP.Example.COM", fieldErrors("port_forward_domain", CodeSameAsPublicHost)},
		// 公开地址落在转发域之下时，控制台自己的 Host 会被按转发子域整条接走（Dispatch 答 404），
		// 连改回这项设置的后台也打不开。
		{"given a parent domain of the public host when validated then same as public host", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeSameAsPublicHost)},
		{"given a parent domain of the public host in another case when validated then same as public host", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "Example.com" }, "APP.EXAMPLE.COM", fieldErrors("port_forward_domain", CodeSameAsPublicHost)},
		{"given a domain that only shares a suffix string when validated then valid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "ample.com" }, "app.example.com", nil},
		// 「*-后缀.域名」：前缀与后缀同在一段标签里，*.域名 的证书就能覆盖。
		{"given a same-label pattern when validated then valid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-fw.example.com" }, "app.example.com", nil},
		{"given a pattern without a hyphen when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*fw.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a pattern with an empty suffix when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a pattern without a parent domain when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-fw" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given two wildcards when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-*.example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given a suffix that leaves no room for a share label when validated then invalid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-" + strings.Repeat("a", 41) + ".example.com" }, "app.example.com", fieldErrors("port_forward_domain", CodeInvalid)},
		{"given the longest suffix a share label still fits when validated then valid", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-" + strings.Repeat("a", 40) + ".example.com" }, "app.example.com", nil},
		{"given a pattern matching the public host when validated then same as public host", SectionNetwork,
			func(v *Values) { v.PortForwardDomain = "*-fw.example.com" }, "App-FW.example.com", fieldErrors("port_forward_domain", CodeSameAsPublicHost)},
	})
}

func TestValidate_GivenReleaseBaseURL_ThenEmptyOrAbsoluteHTTP(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want []FieldError
	}{
		{"given an empty url when validated then upstream default", "", nil},
		{"given an https url when validated then valid", "https://updates.example.com/latest.json", nil},
		{"given an http url when validated then valid", "http://updates.example.com", nil},
		{"given a relative path when validated then invalid", "updates/latest.json", fieldErrors("release_base_url", CodeInvalid)},
		{"given a scheme-relative url when validated then invalid", "//updates.example.com", fieldErrors("release_base_url", CodeInvalid)},
		{"given a non-http scheme when validated then invalid", "ftp://updates.example.com", fieldErrors("release_base_url", CodeInvalid)},
		{"given a missing host when validated then invalid", "https://", fieldErrors("release_base_url", CodeInvalid)},
		{"given a space in the host when validated then invalid", "https://updates example.com", fieldErrors("release_base_url", CodeInvalid)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Defaults()
			v.ReleaseBaseURL = tt.url
			assert.Equal(t, tt.want, Validate(SectionRelease, v, ""))
		})
	}
}

func TestValidate_GivenReleaseCacheTTL_ThenBounds(t *testing.T) {
	runValidateCases(t, []validateCase{
		{"given cache ttl just below five minutes when validated then out of range", SectionRelease,
			func(v *Values) { v.ReleaseCacheTTL = 5*time.Minute - time.Nanosecond }, "", fieldErrors("release_cache_ttl", CodeOutOfRange)},
		{"given cache ttl of exactly five minutes when validated then valid", SectionRelease,
			func(v *Values) { v.ReleaseCacheTTL = 5 * time.Minute }, "", nil},
		{"given cache ttl of exactly a day when validated then valid", SectionRelease,
			func(v *Values) { v.ReleaseCacheTTL = 24 * time.Hour }, "", nil},
		{"given cache ttl just above a day when validated then out of range", SectionRelease,
			func(v *Values) { v.ReleaseCacheTTL = 24*time.Hour + time.Nanosecond }, "", fieldErrors("release_cache_ttl", CodeOutOfRange)},
	})
}

// TestValidate_GivenOneBrokenSection_ThenOtherSectionsAreNotJudged 钉住「一次保存只涉及一个
// 分节」：别的分节此刻是什么样，不影响这一次的判断。
func TestValidate_GivenOneBrokenSection_ThenOtherSectionsAreNotJudged(t *testing.T) {
	v := Defaults()
	v.SessionTTL = 0
	v.ReleaseBaseURL = "not a url"

	assert.Empty(t, Validate(SectionRegistration, v, ""))
	assert.Empty(t, Validate(SectionNetwork, v, ""))
}

func TestValidate_GivenUnknownSection_ThenUnknownSection(t *testing.T) {
	assert.Equal(t, fieldErrors("nope", CodeUnknownSection), Validate("nope", Defaults(), ""))
}

// TestValidate_GivenAFieldError_ThenItsFieldIsAJSONKeyOfTheSection 钉住 Field 的定义：它必须
// 是 SectionJSON 交出的那个名字，否则前端拿到的错误对不上任何输入框。用「所有字段同时不合法」
// 一次覆盖每个字段名。
func TestValidate_GivenAFieldError_ThenItsFieldIsAJSONKeyOfTheSection(t *testing.T) {
	tests := []struct {
		name       string
		section    string
		mutate     func(*Values)
		publicHost string
	}{
		{"given a broken registration section then every field name is a json key", SectionRegistration,
			func(v *Values) { v.AllowedEmailDomains = []string{"bad"} }, ""},
		{"given a broken auth section then every field name is a json key", SectionAuth,
			func(v *Values) {
				v.SessionTTL, v.AccessTTL, v.RefreshTTL = 0, 0, 0
				v.DeviceCodeTTL, v.PollInterval, v.PasskeyMax = 0, 0, 0
			}, ""},
		{"given a broken rate limit section then every field name is a json key", SectionRateLimit,
			func(v *Values) { v.RateLimit = RateLimit{} }, ""},
		{"given a broken network section then every field name is a json key", SectionNetwork,
			func(v *Values) {
				v.TrustedProxies = []string{"not-an-ip"}
				v.PortForwardDomain = "-bad.example"
			}, ""},
		{"given a broken release section then every field name is a json key", SectionRelease,
			func(v *Values) { v.ReleaseBaseURL, v.ReleaseCacheTTL = "not a url", 0 }, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := Defaults()
			tt.mutate(&v)
			errs := Validate(tt.section, v, tt.publicHost)
			require.NotEmpty(t, errs)

			raw, err := SectionJSON(Defaults(), tt.section)
			require.NoError(t, err)
			var fields map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &fields))

			for _, e := range errs {
				require.Contains(t, fields, e.Field, "%q is not a JSON field of %s", e.Field, tt.section)
			}
		})
	}
}
