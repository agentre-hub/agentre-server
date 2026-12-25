package relay_svc

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// commandCounter 按命令名统计,好把「解析路由的那次 GET」和别的往返分开数。
type commandCounter struct {
	mu sync.Mutex
	n  map[string]int
}

func newCommandCounter() *commandCounter { return &commandCounter{n: map[string]int{}} }

func (c *commandCounter) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (c *commandCounter) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		c.mu.Lock()
		c.n[strings.ToLower(cmd.Name())]++
		c.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (c *commandCounter) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		c.mu.Lock()
		for _, cmd := range cmds {
			c.n[strings.ToLower(cmd.Name())]++
		}
		c.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (c *commandCounter) count(name string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[name]
}

// localRig 起单副本形状:浏览器和 daemon 都连在同一个副本上。这是最常见的部署,
// 也是路由解析最该便宜的那一种 —— 答案永远是「就在本机」。
func localRig(t *testing.T) (*redisForwarder, *commandCounter, Route, string, func(), func()) {
	t.Helper()
	mini := miniredis.RunT(t)
	counter := newCommandCounter()
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	client.AddHook(counter)
	config := Config{InstanceID: "server-a", OnlineTTL: 30 * time.Second}
	f := NewRedisForwarder(config, client).(*redisForwarder)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	const channelID = "chan-1"

	ctx := context.Background()
	detachDaemon, err := f.Attach(ctx, route, PeerDaemon, "", &discardingFrameWriter{})
	require.NoError(t, err)
	detachClient, err := f.Attach(ctx, route, PeerClient, channelID, &discardingFrameWriter{})
	require.NoError(t, err)

	var once sync.Once
	dropClient := func() { once.Do(detachClient) }
	return f, counter, route, channelID, dropClient, func() {
		dropClient()
		detachDaemon()
		_ = client.Close()
	}
}

// TestForward_ClientRouteIsResolvedOncePerChannelNotPerFrame
//
// Given 一条已建立的虚拟通道;
// When  daemon 侧连着转发很多帧过来;
// Then  「这条通道的浏览器连在哪个副本」只该解析一次,而不是每帧一次 Redis GET。
//
// 这条路径由 daemon 的读循环**同步**调用:每帧一次 Redis 往返,等于把一整轮流式
// 回复的每个 token 都押在一次网络 RTT 上。而它问的东西在通道存活期间根本不会变
// —— channelID 是客户端 Open() 时随机生成的,一条通道对应一个客户端连接。
func TestForward_ClientRouteIsResolvedOncePerChannelNotPerFrame(t *testing.T) {
	f, counter, route, channelID, _, cleanup := localRig(t)
	defer cleanup()
	ctx := context.Background()

	const frames = 200
	for i := 0; i < frames; i++ {
		require.NoError(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))
	}

	assert.LessOrEqual(t, counter.count("get"), 1,
		"%d 帧解析了 %d 次路由:这是每帧一次 Redis 往返", frames, counter.count("get"))
}

// TestForward_StaleRouteIsReResolvedInsteadOfTrustedForever
//
// 缓存必须自愈。这里直接把一条**陈旧**的答案塞进缓存(白盒:现实里制造它需要浏览器
// 在通道存活期间换副本,而缓存的持有方是另一个副本、没人通知得到它)。
//
// 陈旧的答案投不出去。此时唯一正确的动作是清掉它、重解析一次 —— 否则「省一次往返」
// 就变成了「从此一直投错」,那是拿正确性换往返。
func TestForward_StaleRouteIsReResolvedInsteadOfTrustedForever(t *testing.T) {
	f, counter, route, _, _, cleanup := localRig(t)
	defer cleanup()
	ctx := context.Background()

	// 一条本机根本没有附着的通道,却在缓存里被记成「就在本机」。
	const ghost = "chan-gone"
	f.rememberClientRoute(clientChannelKey(route, ghost), f.instanceID)
	before := counter.count("get")

	require.NoError(t, f.Forward(ctx, route, PeerDaemon, ghost, 2, []byte("x")),
		"通道确实没了是正常情况,不该往上报错")

	assert.Equal(t, before+1, counter.count("get"),
		"投不出去之后必须重解析一次;信了陈旧缓存就再也纠不回来了")
	assert.Empty(t, f.routes[clientChannelKey(route, ghost)].instanceID,
		"陈旧条目要被清掉,不能留着继续骗下一帧")
}

// TestForward_LocalDetachDropsTheCachedRoute 浏览器就挂在本副本时,断开这一刻就该
// 把缓存清掉 —— 最常见的那条路径因此连「陈旧一次」都不会发生。
func TestForward_LocalDetachDropsTheCachedRoute(t *testing.T) {
	f, _, route, channelID, dropClient, cleanup := localRig(t)
	defer cleanup()
	ctx := context.Background()

	require.NoError(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))
	_, ok := f.cachedClientRoute(clientChannelKey(route, channelID))
	require.True(t, ok, "转过一帧之后路由该在缓存里")

	dropClient()

	_, ok = f.cachedClientRoute(clientChannelKey(route, channelID))
	assert.False(t, ok, "本机通道都断了,缓存不该还留着它")
}

// TestForward_CachedRouteExpires 期限是兜底:通道的持有方在**别的**副本上时,断开
// 那一刻没人通知得到这边,只能靠失败自愈与这个期限收场。
func TestForward_CachedRouteExpires(t *testing.T) {
	f, _, route, channelID, _, cleanup := localRig(t)
	defer cleanup()

	now := time.Now()
	f.now = func() time.Time { return now }
	key := clientChannelKey(route, channelID)
	f.rememberClientRoute(key, "server-elsewhere")
	_, ok := f.cachedClientRoute(key)
	require.True(t, ok)

	now = now.Add(clientRouteCacheTTL + time.Second)

	_, ok = f.cachedClientRoute(key)
	assert.False(t, ok, "过了期限就不该再用这份答案")
}

// deadRouteRig 起「浏览器所在副本已经没了」的形状:daemon 连在本副本,而那条虚拟
// 通道的在线登记指着另一个副本 —— 那个副本崩了,所以它的 stream 没有消费者,发过去
// 的帧只会等满投递超时。登记键要到 TTL 才过期,这段窗口正是问题所在。
func deadRouteRig(t *testing.T) (*redisForwarder, *commandCounter, Route, string, func()) {
	t.Helper()
	mini := miniredis.RunT(t)
	counter := newCommandCounter()
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	client.AddHook(counter)
	config := Config{InstanceID: "server-a", OnlineTTL: 30 * time.Second}
	f := NewRedisForwarder(config, client).(*redisForwarder)
	// 用例不该真的等 5 秒 × N。超时时长本身不是这几条用例要钉的东西。
	f.deliveryWait = 50 * time.Millisecond
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}
	const channelID = "chan-orphan"

	ctx := context.Background()
	detachDaemon, err := f.Attach(ctx, route, PeerDaemon, "", &discardingFrameWriter{})
	require.NoError(t, err)
	// 崩掉的那个副本留下的在线登记。
	require.NoError(t, client.Set(ctx, clientChannelKey(route, channelID), "server-dead", time.Minute).Err())

	return f, counter, route, channelID, func() {
		detachDaemon()
		_ = client.Close()
	}
}

/*
重解析出来还是刚刚失败的那个副本,就不该再投一次。

forwardToClient 至多两轮:第一轮可能用了缓存,第二轮一定是刚从 Redis 读回来的。
可它此前**不看**第二轮读回来的是不是同一个副本,直接又投一次 —— 而浏览器所在
副本崩掉的场景下,读回来的必然还是那个死的(登记键要到 TTL 才过期)。于是每一帧
要等满**两次**投递超时,而这条路径跑在 daemon 的读循环上:那台机器上所有会话
一起停摆。

第二次超时是白付的:同一个答案,同一个死副本,不会有不同的结果。
*/
func TestForward_GivenReResolvedToTheSameDeadInstance_ThenDoesNotPayASecondTimeout(t *testing.T) {
	f, counter, route, channelID, cleanup := deadRouteRig(t)
	defer cleanup()

	require.Error(t, f.Forward(context.Background(), route, PeerDaemon, channelID, 2, []byte("x")),
		"投不出去要如实报失败")

	assert.Equal(t, 1, counter.count("xadd"),
		"同一个死副本只该试一次;试第二次是白等一个投递超时")
}

/*
投不出去的副本要被记住,别每一帧都重新发现一遍。

即便只等一次超时,登记键的整个 TTL 窗口里每一帧都要付这一次 —— 而这条路径是
daemon 读循环上的同步调用。一次就够了:失败过的目的地短期内直接判失败,不再
进入等待。
*/
func TestForward_GivenAnInstanceJustTimedOut_ThenLaterFramesFailFastWithoutWaiting(t *testing.T) {
	f, counter, route, channelID, cleanup := deadRouteRig(t)
	defer cleanup()
	ctx := context.Background()

	require.Error(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))
	before := counter.count("xadd")

	started := time.Now()
	require.Error(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))
	elapsed := time.Since(started)

	assert.Equal(t, before, counter.count("xadd"), "熔断期间不该再往那个副本发帧")
	assert.Less(t, elapsed, f.deliveryWait, "熔断期间不该再等投递超时")
}

/*
一台设备掉线不该连累同一副本上的别的设备。

对方副本活着、只是那台设备的连接没了时,投往它的帧同样要等满超时 —— 它的 stream 已经
没人消费。按副本记熔断的话,接下来十秒里发给**别的设备、别的账号**的帧全部当场失败,
它们的虚拟通道被逐条关掉。
*/
func TestForward_GivenOneDeviceIsGone_ThenOtherDevicesOnTheSameInstanceStillReceive(t *testing.T) {
	mini := miniredis.RunT(t)
	newForwarder := func(instanceID string) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: 30 * time.Second}, client).(*redisForwarder)
	}
	here, there := newForwarder("server-a"), newForwarder("server-b")
	here.deliveryWait = 100 * time.Millisecond
	gone := Route{AccountID: 7, Fingerprint: "fp-gone", InstanceID: "server-b", ConnID: "c1"}
	healthy := Route{AccountID: 8, Fingerprint: "fp-healthy", InstanceID: "server-b", ConnID: "c2"}
	ctx := context.Background()
	detach, err := there.Attach(ctx, healthy, PeerDaemon, "", &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detach)

	require.Error(t, here.Forward(ctx, gone, PeerClient, "", 2, []byte("x")))
	here.deliveryWait = deliveryWaitTimeout
	require.NoError(t, here.Forward(ctx, healthy, PeerClient, "", 2, []byte("x")))
}

/*
一条关掉的通道不该连累同一副本上接着同一台机器的别的通道。

浏览器或命令行一断,执行端发给它的下一帧在那个副本上就没有收件人。那个副本活得好好的,
当场说「没有」就行;要是不作声,发布方等满超时,再把整条 stream 熔断十秒 —— 这十秒里
别的页面的帧全部被丢掉,界面停住。
*/
func TestForward_GivenOneChannelJustClosed_ThenOthersOnTheSameInstanceKeepReceiving(t *testing.T) {
	mini := miniredis.RunT(t)
	newForwarder := func(instanceID string) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: 30 * time.Second}, client).(*redisForwarder)
	}
	here, there := newForwarder("server-a"), newForwarder("server-b")
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "c1"}
	ctx := context.Background()
	detachDaemon, err := here.Attach(ctx, route, PeerDaemon, "", &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detachDaemon)
	page := &recordingFrameWriter{frames: make(chan recordedFrame, 4)}
	detachPage, err := there.Attach(ctx, route, PeerClient, "page", page)
	require.NoError(t, err)
	t.Cleanup(detachPage)
	detachCLI, err := there.Attach(ctx, route, PeerClient, "cli", &discardingFrameWriter{})
	require.NoError(t, err)
	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "cli", 2, []byte("x")))

	detachCLI()
	started := time.Now()
	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "cli", 2, []byte("x")), "关掉的通道是正常情况")
	require.Less(t, time.Since(started), deliveryWaitTimeout/2, "那个副本活着,不该等满超时")

	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "page", 2, []byte("still here")))
	select {
	case got := <-page.frames:
		require.Equal(t, []byte("still here"), got.frame)
	case <-time.After(2 * time.Second):
		t.Fatal("别的页面收不到了")
	}
}

// 同上,但关掉的是那个副本上接着这台机器的最后一条通道:它的消费者随之停了,没有人回执。登记既然已经
// 删掉,就不是那个副本够不着;熔断的话,紧接着在那里打开的页面连握手应答都收不到。
func TestForward_GivenTheLastChannelOfAnInstanceClosed_ThenAPageOpenedNextStillReceives(t *testing.T) {
	mini := miniredis.RunT(t)
	newForwarder := func(instanceID string) *redisForwarder {
		client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
		t.Cleanup(func() { _ = client.Close() })
		return NewRedisForwarder(Config{InstanceID: instanceID, OnlineTTL: 30 * time.Second}, client).(*redisForwarder)
	}
	here, there := newForwarder("server-a"), newForwarder("server-b")
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: "server-a", ConnID: "c1"}
	ctx := context.Background()
	detachCLI, err := there.Attach(ctx, route, PeerClient, "cli", &discardingFrameWriter{})
	require.NoError(t, err)
	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "cli", 2, []byte("x")))

	detachCLI()
	here.deliveryWait = 100 * time.Millisecond
	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "cli", 2, []byte("x")))
	here.deliveryWait = deliveryWaitTimeout

	page := &recordingFrameWriter{frames: make(chan recordedFrame, 1)}
	detachPage, err := there.Attach(ctx, route, PeerClient, "page", page)
	require.NoError(t, err)
	t.Cleanup(detachPage)
	require.NoError(t, here.Forward(ctx, route, PeerDaemon, "page", 2, []byte("hello")))
	require.Equal(t, []byte("hello"), receiveRecordedFrame(t, page.frames).frame)
}

// 熔断是**短期**的:副本可能只是抖了一下,或者同一个实例 ID 重新上线。过了窗口
// 就要重新试一次,否则一次瞬时故障会把这个目的地永久拉黑。
func TestForward_GivenTheBreakerWindowPassed_ThenTriesTheInstanceAgain(t *testing.T) {
	f, counter, route, channelID, cleanup := deadRouteRig(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now()
	f.now = func() time.Time { return now }

	require.Error(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))
	before := counter.count("xadd")

	now = now.Add(unreachableTTL + time.Second)
	require.Error(t, f.Forward(ctx, route, PeerDaemon, channelID, 2, []byte("x")))

	assert.Greater(t, counter.count("xadd"), before, "过了熔断窗口必须重新试一次")
}

/*
通道登记的 TTL 不该跟 daemon 在线态共用同一个数。

它俩问的是两件事:daemon 在线态是「这台机器还连着吗」,续期靠对端的心跳,慢一点
无所谓;而 relay:client:* 是「这条通道的浏览器在哪个副本」,续期是本副本自己的
goroutine 干的 —— 这个副本**崩掉**之后,这条登记就是纯粹的误导:daemon 会照着
它一直往一个死副本投,直到 TTL 到期。

所以它该短。短到什么程度由「本地续期够不够得上」决定,而不是由在线态那个数决定。
*/
func TestClientPresence_UsesItsOwnShorterTTLThanDaemonPresence(t *testing.T) {
	mini := miniredis.RunT(t)
	client := goredis.NewClient(&goredis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	config := Config{InstanceID: "server-a", OnlineTTL: 30 * time.Second}
	f := NewRedisForwarder(config, client).(*redisForwarder)
	route := Route{AccountID: 7, Fingerprint: "fp-daemon", InstanceID: config.InstanceID}

	ctx := context.Background()
	detachDaemon, err := f.Attach(ctx, route, PeerDaemon, "", &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detachDaemon)
	detachClient, err := f.Attach(ctx, route, PeerClient, "chan-1", &discardingFrameWriter{})
	require.NoError(t, err)
	t.Cleanup(detachClient)

	ttl, err := client.TTL(ctx, clientChannelKey(route, "chan-1")).Result()
	require.NoError(t, err)
	assert.LessOrEqual(t, ttl, clientPresenceTTL,
		"通道登记该用自己那个更短的 TTL,而不是 daemon 在线态的 30 秒")
	assert.Less(t, clientPresenceTTL, config.OnlineTTL,
		"这个数存在的意义就是比在线态短:副本崩掉后的误导窗口跟着变短")
}
