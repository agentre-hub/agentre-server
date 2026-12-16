package git_repo_svc

import (
	"context"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func staticLookup(ips ...string) LookupIPFunc {
	return func(_ context.Context, _ string) ([]net.IPAddr, error) {
		out := make([]net.IPAddr, 0, len(ips))
		for _, s := range ips {
			out = append(out, net.IPAddr{IP: net.ParseIP(s)})
		}
		return out, nil
	}
}

func TestValidateAndPinUpstreamURL_RejectsInvalidSchemesAndUserinfo(t *testing.T) {
	ctx := context.Background()
	pubLookup := staticLookup("93.184.216.34")

	cases := []struct {
		name string
		raw  string
	}{
		{"http scheme", "http://github.com/org/repo.git"},
		{"ssh scheme", "ssh://git@github.com/org/repo.git"},
		{"file scheme", "file:///etc/passwd"},
		{"userinfo", "https://user:pass@github.com/org/repo.git"},
		{"username only", "https://token@github.com/org/repo.git"},
		{"empty host", "https:///org/repo.git"},
		{"control char", "https://github.com/org/repo\n.git"},
		{"fragment", "https://github.com/org/repo.git#main"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateAndPinUpstreamURL(ctx, tc.raw, false, pubLookup)
			assert.Error(t, err)
		})
	}
}

func TestValidateAndPinUpstreamURL_BlocksPrivateAndMetadataIPs(t *testing.T) {
	ctx := context.Background()
	blocked := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.5",
		"172.16.0.1",
		"192.168.1.10",
		"169.254.169.254",
		"fe80::1",
		"fc00::1",
		"100.64.0.1",
		"0.0.0.0",
		"::ffff:127.0.0.1",
	}
	for _, ip := range blocked {
		t.Run("deny_"+ip, func(t *testing.T) {
			_, err := validateAndPinUpstreamURL(ctx, "https://git.example.com/org/repo.git", false, staticLookup(ip))
			assert.Error(t, err, "IP %s must be refused when allowPrivateUpstream=false", ip)
		})
	}

	// 允许私有地址开关打开时放行并钉住解析结果
	pinned, err := validateAndPinUpstreamURL(ctx, "https://git.example.com:8443/org/repo.git", true, staticLookup("127.0.0.1"))
	require.NoError(t, err)
	assert.Equal(t, "git.example.com:8443:127.0.0.1", pinned.curloptResolve())
}

func TestValidateAndPinUpstreamURL_PublicIPAndPortPinning(t *testing.T) {
	ctx := context.Background()
	pinned, err := validateAndPinUpstreamURL(ctx, "https://github.com/org/repo.git", false, staticLookup("93.184.216.34"))
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/org/repo.git", pinned.URL)
	assert.Equal(t, "github.com:443:93.184.216.34", pinned.curloptResolve())

	env := pinned.gitEnv(nil)
	assert.Contains(t, env, "GIT_CONFIG_KEY_0=http.followRedirects")
	assert.Contains(t, env, "GIT_CONFIG_VALUE_0=false")
	assert.Contains(t, env, "GIT_CONFIG_KEY_1=http.curloptResolve")
	assert.Contains(t, env, "GIT_CONFIG_VALUE_1=github.com:443:93.184.216.34")
}

func TestSameUpstreamHost(t *testing.T) {
	assert.True(t, sameUpstreamHost("https://github.com/a/b.git", "https://GITHUB.COM:443/c/d.git"))
	assert.False(t, sameUpstreamHost("https://github.com/a/b.git", "https://gitea.example.com/a/b.git"))
	assert.False(t, sameUpstreamHost("https://gitea.example.com:8443/a.git", "https://gitea.example.com:9443/a.git"))
	assert.False(t, sameUpstreamHost("", "https://github.com/a/b.git"))
}

func TestScrubUpstreamDetail_RemovesTokenAndAuthHeader(t *testing.T) {
	tok := "ghp_super_secret_12345"
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + tok))
	raw := "fatal: unable to access: Authorization: Basic " + b64 + " with token " + tok
	scrubbed := scrubUpstreamDetail(raw, tok)
	assert.NotContains(t, scrubbed, tok)
	assert.NotContains(t, scrubbed, b64)
	assert.NotContains(t, scrubbed, "Authorization: Basic "+b64)
}

// 上游 stderr 常带中文 remote: 提示；按字节截断落在多字节字符中间时，utf8mb4 列在严格模式下拒写整条状态。
func TestScrubUpstreamDetail_TruncatesOnRuneBoundary(t *testing.T) {
	scrubbed := scrubUpstreamDetail(strings.Repeat("a", maxSyncDetailBytes-1)+"中文提示", "")
	assert.True(t, utf8.ValidString(scrubbed), "detail must stay valid UTF-8")
	assert.LessOrEqual(t, len(scrubbed), maxSyncDetailBytes)
	assert.Equal(t, strings.Repeat("a", maxSyncDetailBytes-1), scrubbed)
}

func TestValidateAndPinUpstreamURL_PinsAllAddresses(t *testing.T) {
	ctx := context.Background()
	pinned, err := validateAndPinUpstreamURL(
		ctx,
		"https://github.com/org/repo.git",
		false,
		staticLookup("2001:4860:4860::8888", "93.184.216.34"),
	)
	require.NoError(t, err)
	assert.Equal(t, "github.com:443:[2001:4860:4860::8888],93.184.216.34", pinned.curloptResolve())
}

func TestValidateAndPinUpstreamURL_BlocksTransitionAndSpecialIPv6(t *testing.T) {
	ctx := context.Background()
	blocked := []string{
		"64:ff9b::127.0.0.1",
		"64:ff9b:1::1",
		"2002:7f00:1::1",
		"::127.0.0.1",
		"::0.0.0.2",
	}
	for _, ip := range blocked {
		t.Run("deny_"+ip, func(t *testing.T) {
			_, err := validateAndPinUpstreamURL(ctx, "https://git.example.com/org/repo.git", false, staticLookup(ip))
			assert.ErrorIs(t, err, ErrPrivateUpstreamBlocked, "IP %s must be refused when allowPrivateUpstream=false", ip)
		})
	}
}

func TestValidateAndPinUpstreamURL_EmptyLookupReturnsRealError(t *testing.T) {
	ctx := context.Background()
	emptyLookup := func(_ context.Context, _ string) ([]net.IPAddr, error) {
		return nil, nil
	}
	_, err := validateAndPinUpstreamURL(ctx, "https://git.example.com/org/repo.git", false, emptyLookup)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "%!w(<nil>)")
}
