package git_repo_svc

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

const (
	upstreamAuthUsername = "x-access-token"
	maxSyncDetailBytes   = 512
)

var authHeaderPattern = regexp.MustCompile(`(?i)Authorization:\s*\S+(?:\s+\S+)?`)

type gitConfigPair struct {
	Key   string
	Value string
}

// pinnedGitEnv 生成用于访问该上游的隔离环境，通过 http.followRedirects=false 与
// http.curloptResolve 钉住本次 DNS 解析结果，避免重定向与 DNS 重绑定绕过私网校验。
func pinnedGitEnv(target safefetch.Target, extraConfigs []gitConfigPair) []string {
	configs := make([]gitConfigPair, 0, 2+len(extraConfigs))
	configs = append(configs,
		gitConfigPair{Key: "http.followRedirects", Value: "false"},
		gitConfigPair{Key: "http.curloptResolve", Value: target.CurloptResolve()},
	)
	configs = append(configs, extraConfigs...)

	env := cleanGitEnv()
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(configs)))
	for i, kv := range configs {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv.Key),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv.Value),
		)
	}
	return env
}

// sameUpstreamHost 比较两个上游地址是否指向同一个 host:port（忽略大小写与默认 443 端口）。
func sameUpstreamHost(a, b string) bool {
	ha, pa, okA := normalizedHostPort(a)
	hb, pb, okB := normalizedHostPort(b)
	return okA && okB && ha == hb && pa == pb
}

func normalizedHostPort(raw string) (host, port string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return "", "", false
	}
	port = u.Port()
	if port == "" {
		port = "443"
	}
	return strings.ToLower(u.Hostname()), port, true
}

// scrubUpstreamDetail 清除可能残留的令牌明文、Base64 凭据与 Authorization 头，并限制长度。
func scrubUpstreamDetail(detail, token string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	if token != "" {
		detail = strings.ReplaceAll(detail, token, "[REDACTED]")
		b1 := base64.StdEncoding.EncodeToString([]byte(upstreamAuthUsername + ":" + token))
		detail = strings.ReplaceAll(detail, b1, "[REDACTED]")
		b2 := base64.StdEncoding.EncodeToString([]byte(":" + token))
		detail = strings.ReplaceAll(detail, b2, "[REDACTED]")
	}
	detail = authHeaderPattern.ReplaceAllString(detail, "Authorization: [REDACTED]")
	if len(detail) > maxSyncDetailBytes {
		// 按字符边界截断：落在多字节字符中间会产出非法 UTF-8，utf8mb4 列在严格模式下拒写整条状态。
		cut := maxSyncDetailBytes
		for cut > 0 && !utf8.RuneStart(detail[cut]) {
			cut--
		}
		detail = detail[:cut]
	}
	return detail
}
