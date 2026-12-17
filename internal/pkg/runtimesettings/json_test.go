package runtimesettings

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// registrationValues 是注册分节的一组非缺省值。
func registrationValues() Values {
	v := Defaults()
	v.RegistrationOpen = false
	v.AllowedEmailDomains = []string{"example.com", "corp.example.org"}
	return v
}

// authValues 是「登录与令牌」分节的一组非缺省值。
func authValues() Values {
	v := Defaults()
	v.SessionTTL = 2 * time.Hour
	v.AccessTTL = 10 * time.Minute
	v.RefreshTTL = 40 * 24 * time.Hour
	v.DeviceCodeTTL = 3 * time.Minute
	v.PollInterval = 2 * time.Second
	v.PasskeyMax = 3
	return v
}

// rateLimitValues 是限流分节的一组非缺省值。
func rateLimitValues() Values {
	v := Defaults()
	v.RateLimit = RateLimit{
		AuthorizePerIP:            1,
		GithubAuthorizePerIP:      2,
		GithubCallbackPerIP:       3,
		PasskeyRegisterPerIP:      4,
		PasskeyRegisterPerAccount: 5,
		PasskeyLoginPerIP:         6,
		IntrospectPerAccount:      7,
		EngineLeasePerDevice:      8,
		AutomationHookPerIP:       9,
		AutomationHookPerToken:    10,
	}
	return v
}

// networkValues 是网络分节的一组非缺省值。
func networkValues() Values {
	v := Defaults()
	v.TrustedProxies = []string{"10.0.0.0/8", "192.168.1.1"}
	v.PortForwardDomain = "fw.example.com"
	return v
}

// releaseValues 是版本检查分节的一组非缺省值。
func releaseValues() Values {
	v := Defaults()
	v.ReleaseEnabled = true
	v.ReleaseBaseURL = "https://updates.example.com/latest.json"
	v.ReleaseCacheTTL = 2 * time.Hour
	return v
}

func TestSectionJSON_GivenDefaultValues_WhenEncoded_ThenSnakeCaseFieldsAndSeconds(t *testing.T) {
	tests := []struct {
		name    string
		section string
		want    string
	}{
		{
			name:    "given defaults when encoding registration then open with an empty list",
			section: SectionRegistration,
			want:    `{"registration_open":true,"allowed_email_domains":[]}`,
		},
		{
			name:    "given defaults when encoding auth then durations in seconds",
			section: SectionAuth,
			want: `{"session_ttl":1209600,"access_ttl":7200,"refresh_ttl":2592000,` +
				`"device_code_ttl":600,"poll_interval":5,"passkey_max":10}`,
		},
		{
			name:    "given defaults when encoding rate limit then all ten quotas",
			section: SectionRateLimit,
			want: `{"authorize_per_ip":3,"github_authorize_per_ip":10,"github_callback_per_ip":10,` +
				`"passkey_register_per_ip":10,"passkey_register_per_account":10,` +
				`"passkey_login_per_ip":10,"introspect_per_account":300,"engine_lease_per_device":60,` +
				`"automation_hook_per_ip":600,"automation_hook_per_token":60}`,
		},
		{
			name:    "given defaults when encoding network then empty lists and domain",
			section: SectionNetwork,
			want:    `{"trusted_proxies":[],"port_forward_domain":""}`,
		},
		{
			name:    "given defaults when encoding release then disabled with an empty url",
			section: SectionRelease,
			want:    `{"release_enabled":false,"release_base_url":"","release_cache_ttl":3600}`,
		},
		{
			name:    "given defaults when encoding git then 5 GiB quota",
			section: SectionGit,
			want:    `{"git_quota_bytes":5368709120}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := SectionJSON(Defaults(), tt.section)
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(raw))
		})
	}
}

func TestSectionJSON_GivenUnknownSection_WhenEncoded_ThenError(t *testing.T) {
	_, err := SectionJSON(Defaults(), "nope")
	require.Error(t, err)
}

func TestApplySection_GivenEncodedSection_WhenAppliedToDefaults_ThenRoundTrips(t *testing.T) {
	tests := []struct {
		name    string
		section string
		values  Values
	}{
		{"given registration values when round tripped then equal", SectionRegistration, registrationValues()},
		{"given auth values when round tripped then equal", SectionAuth, authValues()},
		{"given rate limit values when round tripped then equal", SectionRateLimit, rateLimitValues()},
		{"given network values when round tripped then equal", SectionNetwork, networkValues()},
		{"given release values when round tripped then equal", SectionRelease, releaseValues()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, err := SectionJSON(tt.values, tt.section)
			require.NoError(t, err)

			got, err := ApplySection(Defaults(), tt.section, raw)
			require.NoError(t, err)
			assert.Equal(t, tt.values, got)
		})
	}
}

func TestApplySection_GivenEmptyObject_WhenApplied_ThenKeepsCurrentValues(t *testing.T) {
	cur := authValues()

	got, err := ApplySection(cur, SectionAuth, json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, cur, got)
}

func TestApplySection_GivenOnlySomeFields_WhenApplied_ThenKeepsTheRest(t *testing.T) {
	cur := authValues()
	want := cur
	want.SessionTTL = time.Hour

	got, err := ApplySection(cur, SectionAuth, json.RawMessage(`{"session_ttl":3600}`))
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestApplySection_GivenUnknownField_WhenApplied_ThenError(t *testing.T) {
	_, err := ApplySection(Defaults(), SectionAuth, json.RawMessage(`{"session_ttl_hours":24}`))
	require.Error(t, err)
}

func TestApplySection_GivenUnknownSection_WhenApplied_ThenError(t *testing.T) {
	_, err := ApplySection(Defaults(), "nope", json.RawMessage(`{}`))
	require.Error(t, err)
}

func TestApplySection_GivenWrongType_WhenApplied_ThenError(t *testing.T) {
	tests := []struct {
		name    string
		section string
		raw     string
	}{
		{"given a string for a duration when applied then error", SectionAuth, `{"session_ttl":"14d"}`},
		{"given a float for an integer when applied then error", SectionAuth, `{"passkey_max":1.5}`},
		{"given a number for a boolean when applied then error", SectionRegistration, `{"registration_open":1}`},
		{"given a string for a list when applied then error", SectionNetwork, `{"trusted_proxies":"10.0.0.1"}`},
		{"given an array for a string when applied then error", SectionRelease, `{"release_base_url":[]}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ApplySection(Defaults(), tt.section, json.RawMessage(tt.raw))
			require.Error(t, err)
		})
	}
}

func TestApplySection_GivenMalformedJSON_WhenApplied_ThenError(t *testing.T) {
	_, err := ApplySection(Defaults(), SectionAuth, json.RawMessage(`{"session_ttl":`))
	require.Error(t, err)
}

// TestApplySection_GivenTrailingData_WhenApplied_ThenError：后半段不会生效，就不能静默收下。
func TestApplySection_GivenTrailingData_WhenApplied_ThenError(t *testing.T) {
	_, err := ApplySection(Defaults(), SectionAuth,
		json.RawMessage(`{"session_ttl":3600}{"session_ttl":7200}`))
	require.Error(t, err)
}

// TestApplySection_GivenMessyLists_WhenApplied_ThenTrimmedLowerCasedAndDeduped 是「Validate
// 看到的永远是干净值」的那一半：规范化发生在写入路径上，不在校验里。
func TestApplySection_GivenMessyLists_WhenApplied_ThenTrimmedLowerCasedAndDeduped(t *testing.T) {
	reg, err := ApplySection(Defaults(), SectionRegistration,
		json.RawMessage(`{"allowed_email_domains":[" Example.COM ","example.com","","Corp.Example.ORG"]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"example.com", "corp.example.org"}, reg.AllowedEmailDomains)

	network, err := ApplySection(Defaults(), SectionNetwork,
		json.RawMessage(`{"trusted_proxies":[" 10.0.0.1 ","10.0.0.1","2001:DB8::/32"],`+
			`"port_forward_domain":" FW.Example.com "}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"10.0.0.1", "2001:db8::/32"}, network.TrustedProxies)
	assert.Equal(t, "fw.example.com", network.PortForwardDomain)

	release, err := ApplySection(Defaults(), SectionRelease,
		json.RawMessage(`{"release_base_url":"  https://updates.example.com/latest  "}`))
	require.NoError(t, err)
	assert.Equal(t, "https://updates.example.com/latest", release.ReleaseBaseURL)
}

func TestApplySection_GivenAnExplicitEmptyList_WhenApplied_ThenClearsTheList(t *testing.T) {
	got, err := ApplySection(registrationValues(), SectionRegistration, json.RawMessage(`{"allowed_email_domains":[]}`))
	require.NoError(t, err)
	assert.Empty(t, got.AllowedEmailDomains)
}

func TestAllSectionsJSON_GivenValues_ThenOneEncodableEntryPerSection(t *testing.T) {
	v := networkValues()

	all := AllSectionsJSON(v)
	require.Len(t, all, len(Sections()))
	for _, section := range Sections() {
		raw, ok := all[section]
		require.True(t, ok, "missing section %q", section)

		want, err := SectionJSON(v, section)
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(raw))
	}
}
