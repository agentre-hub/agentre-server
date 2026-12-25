package git_repo_svc

import (
	"context"
	"encoding/base64"
	"net"
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

func staticLookup(ips ...string) safefetch.LookupIPFunc {
	return func(_ context.Context, _ string) ([]net.IPAddr, error) {
		out := make([]net.IPAddr, 0, len(ips))
		for _, s := range ips {
			out = append(out, net.IPAddr{IP: net.ParseIP(s)})
		}
		return out, nil
	}
}

func TestPinnedGitEnv_ForbidsRedirectsAndPinsTheResolvedAddress(t *testing.T) {
	env := pinnedGitEnv(safefetch.Target{
		Host: "github.com", Port: "443", IPs: []netip.Addr{netip.MustParseAddr("93.184.216.34")},
	}, nil)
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
