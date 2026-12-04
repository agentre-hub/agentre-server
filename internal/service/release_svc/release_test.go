package release_svc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// fakeUpstream 记下被调用的次数，并按测试需要返回一个版本号或一次失败。
type fakeUpstream struct {
	calls   int
	version string
	err     error
}

func (f *fakeUpstream) LatestVersion(context.Context) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.version, nil
}

// Given 后台关掉了版本检查；When 端点被问「最新版是多少」；Then 如实回「不知道」，
// 且从不触碰上游——spec 决策 12 的「可配置关闭」不是「关闭了也偷偷问一次」。
func TestLatest_GivenRuntimeSettingsDisabled_ThenAnswersUnknownWithoutTouchingUpstream(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	upstream := &fakeUpstream{version: "1.2.3"}
	svc := New(upstream, client)
	setReleaseSettings(t, false, "", time.Hour)

	latest, found, err := svc.Latest(context.Background())

	require.NoError(t, err)
	assert.False(t, found, "配置关闭时必须如实回不知道")
	assert.Equal(t, Latest{}, latest)
	assert.Equal(t, 0, upstream.calls, "配置关闭时 Latest 不该问上游")
}

// Given 配置开启但还没有一次成功拉取过；When 端点被问；Then 如实回不知道，而不是
// 编一个「已是最新」出来（spec 决策 19）。
func TestLatest_NoSuccessfulPullYet_AnswersUnknown(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := New(&fakeUpstream{version: "1.2.3"}, client)
	setReleaseSettings(t, true, "", time.Hour)

	latest, found, err := svc.Latest(context.Background())

	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, Latest{}, latest)
}

// Given 上游拉取失败；When Pull 被调用；Then 交回错误，且不覆盖缓存——随后 Latest
// 依旧如实回不知道（拉取失败与已是最新必须分得开）。
func TestPull_UpstreamFails_ReturnsErrorAndLeavesLatestUnknown(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	upstream := &fakeUpstream{err: errors.New("upstream unreachable")}
	svc := New(upstream, client)
	setReleaseSettings(t, true, "", time.Hour)

	err := svc.Pull(context.Background())
	require.Error(t, err)

	latest, found, latestErr := svc.Latest(context.Background())
	require.NoError(t, latestErr)
	assert.False(t, found, "拉取失败之后端点必须如实回不知道")
	assert.Equal(t, Latest{}, latest)
}

// Given 一次成功的 Pull；When 端点随后被问；Then 回缓存里的那个版本号——即便问的
// 是另一个副本（同一份 Redis），因为缓存是共享的，不是进程内的。
func TestLatest_AfterOneSuccessfulPull_ReturnsCachedVersion(t *testing.T) {
	mini := testutils.Redis(t)
	replicaA := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = replicaA.Close() })
	replicaB := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = replicaB.Close() })
	svcA := New(&fakeUpstream{version: "1.4.0"}, replicaA)
	svcB := New(&fakeUpstream{version: "9.9.9"}, replicaB)
	setReleaseSettings(t, true, "", time.Hour)

	require.NoError(t, svcA.Pull(context.Background()))

	latest, found, err := svcB.Latest(context.Background())
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "1.4.0", latest.Version, "读到的必须是共享缓存里的那个值，不是这个副本自己的上游")
}

// setReleaseSettings 改一次运行设置里的版本检查三项（开关、来源地址、缓存时长），
// 用例结束时还原。
func setReleaseSettings(t *testing.T, enabled bool, baseURL string, cacheTTL time.Duration) {
	t.Helper()
	prev := runtimesettings.Current()
	t.Cleanup(func() { runtimesettings.Set(prev) })
	v := prev
	v.ReleaseEnabled = enabled
	v.ReleaseBaseURL = baseURL
	v.ReleaseCacheTTL = cacheTTL
	runtimesettings.Set(v)
}

// Given 后台关掉了版本检查；When 定时任务触发 Pull；Then 一个上游请求都不发——
// 规格「设置」的版本检查开关由运行设置决定，不重启就生效，因此这一条判据每次拉取
// 都要重新读，不能停在构造时的那一份值上。
func TestPull_GivenRuntimeSettingsDisabled_ThenNoUpstreamRequest(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	upstream := &fakeUpstream{version: "1.2.3"}
	svc := New(upstream, client)
	setReleaseSettings(t, false, "", time.Hour)

	err := svc.Pull(context.Background())

	require.NoError(t, err)
	assert.Equal(t, 0, upstream.calls, "后台关掉之后下一次 Pull 就不该再问上游")
}

// Given 后台开了版本检查、缓存时长改成 7 分钟；When Pull 与 Latest 各来一次；Then
// 上游被问一次、缓存按运行设置里的时长存活、Latest 立刻看得到这个答案。
func TestPullAndLatest_GivenRuntimeSettingsEnabled_ThenPullsAndCachesWithRuntimeTTL(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	upstream := &fakeUpstream{version: "2.0.0"}
	svc := New(upstream, client)
	setReleaseSettings(t, true, "", 7*time.Minute)

	require.NoError(t, svc.Pull(context.Background()))

	assert.Equal(t, 1, upstream.calls, "后台开了之后下一次 Pull 就要真的问上游")
	assert.Equal(t, 7*time.Minute, mini.TTL(cacheKey), "缓存时长取这次拉取时生效的运行设置")

	latest, found, err := svc.Latest(context.Background())
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "2.0.0", latest.Version)
}

// Given 缓存里已经有一次成功拉取的答案、随后后台关掉了版本检查；When Latest 被问；
// Then 如实回不知道——关掉之后旧答案不能再从缓存里冒出来。
func TestLatest_GivenRuntimeSettingsDisabledAfterAPull_ThenUnknown(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := New(&fakeUpstream{version: "1.4.0"}, client)
	setReleaseSettings(t, true, "", time.Hour)
	require.NoError(t, svc.Pull(context.Background()))

	setReleaseSettings(t, false, "", time.Hour)
	latest, found, err := svc.Latest(context.Background())

	require.NoError(t, err)
	assert.False(t, found)
	assert.Equal(t, Latest{}, latest)
}

// Given 上游地址由运行设置给出；When 后台把它换到另一个镜像；Then 下一次 Pull 请求的
// 就是新地址（决策 12：「内网部署可以指向自己的镜像」），不用重启。
func TestPull_GivenBaseURLChanged_ThenNextRequestGoesToNewTarget(t *testing.T) {
	mini := testutils.Redis(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	mirrorA := newMirror(t, "1.4.0")
	mirrorB := newMirror(t, "1.5.0")
	svc := New(NewGithubUpstream(), client)

	setReleaseSettings(t, true, mirrorA.URL, time.Hour)
	require.NoError(t, svc.Pull(context.Background()))
	latest, found, err := svc.Latest(context.Background())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "1.4.0", latest.Version)

	setReleaseSettings(t, true, mirrorB.URL, time.Hour)
	require.NoError(t, svc.Pull(context.Background()))
	latest, found, err = svc.Latest(context.Background())
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "1.5.0", latest.Version, "换了来源地址之后，下一次请求必须发到新地址")
	assert.Equal(t, int64(1), mirrorB.hits.Load(), "新地址应当真的收到一次请求")
}

// newMirror 起一个与 GitHub releases/latest 同形状的应答（{"tag_name": "v..."}）。
func newMirror(t *testing.T, version string) *mirrorServer {
	t.Helper()
	m := &mirrorServer{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"tag_name": "v%s"}`, version)
	}))
	t.Cleanup(m.Close)
	return m
}

type mirrorServer struct {
	*httptest.Server
	// 请求数与断言发生在两个 goroutine 上，按原子量记，-race 下也站得住。
	hits atomic.Int64
}

// 来源地址为空是缺省形态（GitHub Releases），不是「不发请求」。
func TestResolveBaseURL_GivenEmpty_ThenGithubDefault(t *testing.T) {
	assert.Equal(t, DefaultBaseURL, resolveBaseURL(""))
	assert.Equal(t, "https://mirror.example/latest", resolveBaseURL("https://mirror.example/latest"))
}
