package portforward_ctr

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 分享变得不可用之后，已经放行的请求也要断。这里两头都是真的：浏览器走真的 HTTP 服务与 gin，
// 转发走真的 portforwardhost.Proxy，对面是一台会应答的设备。

const (
	watchPrefix   = "s-abcdefghijklmnopqrst"
	watchInterval = 20 * time.Millisecond
	watchPatience = 10 * time.Second
)

var errWatchLookup = errors.New("database is down")

// watchAccess 一律放行新请求；复查的结论由用例给。
type watchAccess struct {
	ShareAccess
	checks  atomic.Int64
	verdict func(prefix string, nth int64) error
}

func (a *watchAccess) ResolvePublic(_ context.Context, prefix string) (*app_share_svc.PublicShare, error) {
	return &app_share_svc.PublicShare{Share: &app_share_entity.AppShare{
		ID: 1, UserID: acqUserID, Kind: app_share_entity.KindProgram, Ref: "app-1",
		DeviceFingerprint: acqFingerprint, MappingID: 3, Prefix: prefix, Status: app_share_entity.StatusOn,
	}}, nil
}

func (a *watchAccess) CheckAvailable(_ context.Context, prefix string) error {
	return a.verdict(prefix, a.checks.Add(1))
}

func (a *watchAccess) CheckRateLimit(context.Context, int64, string) (int, bool) { return 0, true }
func (a *watchAccess) RecordOpen(context.Context, int64) error                   { return nil }

// watchDevice 按请求路径决定怎么应答：/ws 升级，/silent 不答响应头，/flood 不停地送，
// 其余答 200 与半截正文。
type watchDevice struct {
	conn   *protorpc.Conn
	closed chan string
	paths  sync.Map
}

func (d *watchDevice) notify(notification *agentrewire.RpcNotification) error {
	return d.conn.Notify(notification)
}

func (d *watchDevice) data(id string, data []byte) error {
	return d.notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
		PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: data},
	}})
}

func (d *watchDevice) open(
	_ context.Context, request *agentrewire.PortForwardOpenRequest,
) (*agentrewire.PortForwardOpenResponse, error) {
	id := request.GetStreamId()
	d.paths.Store(id, request.GetPath())
	if request.GetPath() != "/silent" {
		head := &agentrewire.PortForwardResponseNotification{StreamId: id, Status: http.StatusOK}
		if request.GetPath() == "/ws" {
			head.Status, head.Upgraded = http.StatusSwitchingProtocols, true
		}
		_ = d.notify(&agentrewire.RpcNotification{
			Payload: &agentrewire.RpcNotification_PortForwardResponse{PortForwardResponse: head},
		})
		_ = d.data(id, []byte("half"))
	}
	if request.GetPath() == "/flood" {
		go func() {
			chunk := make([]byte, 256<<10)
			for range 256 {
				if d.data(id, chunk) != nil {
					return
				}
			}
		}()
	}
	return &agentrewire.PortForwardOpenResponse{StreamId: id}, nil
}

type watchHarness struct {
	access *watchAccess
	host   *ShareHost
	device *watchDevice
	server *httptest.Server
	// served 每有一次分享请求处理完就收到一个。
	served chan struct{}
}

func newWatchHarness(t *testing.T, verdict func(prefix string, nth int64) error) *watchHarness {
	t.Helper()
	clientTransport, deviceTransport := testutils.NewFramePipe()
	client := protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	device := &watchDevice{
		conn:   protorpc.NewConn(deviceTransport, protorpc.NewRegistry()),
		closed: make(chan string, 64),
	}
	registry := device.conn.Registry()
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} }, device.open)
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE),
		func() *agentrewire.PortForwardCloseRequest { return &agentrewire.PortForwardCloseRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardCloseRequest) (*agentrewire.Empty, error) {
			path, _ := device.paths.Load(request.GetStreamId())
			device.closed <- fmt.Sprint(path)
			return &agentrewire.Empty{}, nil
		})
	protorpc.RegisterMethod(registry, uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK),
		func() *agentrewire.PortForwardAckRequest { return &agentrewire.PortForwardAckRequest{} },
		func(context.Context, *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
			return &agentrewire.Empty{}, nil
		})
	go client.Serve(context.Background())
	go device.conn.Serve(context.Background())
	proxy := portforwardhost.NewProxy(client, 3, func(string) {},
		portforwardhost.WithFailureRenderer(NewFailureRenderer("https://console.test")))

	h := &watchHarness{access: &watchAccess{verdict: verdict}, device: device, served: make(chan struct{}, 64)}
	forwarder := &countingForwarder{onAcquire: func() (http.Handler, func(), error) {
		return proxy, func() {}, nil
	}}
	h.host = NewShareHost(New(stubDevices{}, stubPresence{online: true}, forwarder), h.access, true)
	h.host.watch.interval = watchInterval

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.NoRoute(func(c *gin.Context) {
		defer func() { h.served <- struct{}{} }()
		prefix := c.GetHeader("Test-Prefix")
		if prefix == "" {
			prefix = watchPrefix
		}
		h.host.Dispatch(c, prefix)
	})
	h.server = httptest.NewServer(engine)
	t.Cleanup(func() {
		_ = client.Close()
		_ = device.conn.Close()
		h.server.Close()
	})
	return h
}

// dial 自己写请求行，拿到的是裸连接：断没断看得最直接。
func (h *watchHarness) dial(t *testing.T, path, headers string) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", h.server.Listener.Addr().String()) //nolint:noctx // 用例里的一次本机拨号
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(watchPatience)))
	_, err = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n%s\r\n", path, headers)
	require.NoError(t, err)
	return conn, bufio.NewReader(conn)
}

// openSocket 建一条升级过的连接，并等到应用的第一批字节。
func (h *watchHarness) openSocket(t *testing.T, headers string) *bufio.Reader {
	t.Helper()
	_, reader := h.dial(t, "/ws", "Connection: Upgrade\r\nUpgrade: websocket\r\n"+headers)
	line, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Contains(t, line, "101")
	_, err = reader.ReadString('\n')
	require.NoError(t, err)
	_, err = io.ReadFull(reader, make([]byte, len("half")))
	require.NoError(t, err)
	return reader
}

func (h *watchHarness) waitServed(t *testing.T) {
	t.Helper()
	select {
	case <-h.served:
	case <-time.After(watchPatience):
		require.FailNow(t, "请求还挂着")
	}
}

func unavailableWhen(flag *atomic.Bool) func(string, int64) error {
	return func(string, int64) error {
		if flag.Load() {
			return app_share_svc.ErrPublicUnavailable
		}
		return nil
	}
}

// 同一个分享的几条长连接一起断，而且只为它们查一次；别的分享的连接不受影响。
func TestShareWatch_GivenTheShareStopsBeingAvailable_ThenItsOpenSocketsAreCutByOneCheck(t *testing.T) {
	const other = "s-234567abcdefghijklmn"
	var off atomic.Bool
	var after atomic.Int64
	h := newWatchHarness(t, func(prefix string, _ int64) error {
		if prefix != other && off.Load() {
			after.Add(1)
			return app_share_svc.ErrPublicUnavailable
		}
		return nil
	})
	sockets := make([]*bufio.Reader, 0, 5)
	for range 5 {
		sockets = append(sockets, h.openSocket(t, ""))
	}
	unrelated := h.openSocket(t, "Test-Prefix: "+other+"\r\n")

	off.Store(true)
	for _, socket := range sockets {
		_, err := io.ReadAll(socket)
		require.NoError(t, err, "应当是连接断开，不是等到超时")
		assert.Equal(t, "/ws", <-h.device.closed, "设备那一侧的流也要收掉")
	}
	assert.Equal(t, int64(1), after.Load(), "五条连接只该查一次")

	var id string
	h.device.paths.Range(func(key, _ any) bool {
		if h.device.data(key.(string), []byte("more")) == nil {
			id = key.(string)
		}
		return true
	})
	require.NotEmpty(t, id)
	more := make([]byte, len("more"))
	_, err := io.ReadFull(unrelated, more)
	require.NoError(t, err)
	assert.Equal(t, "more", string(more))
}

// 下载到一半被断开，浏览器必须看到失败，不能把半截文件当成下载完成。
func TestShareWatch_GivenADownloadIsHalfSent_ThenCuttingItLooksLikeAFailure(t *testing.T) {
	var off atomic.Bool
	h := newWatchHarness(t, unavailableWhen(&off))
	browser := http.Client{Timeout: watchPatience}
	response, err := browser.Get(h.server.URL + "/file") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	_, err = io.ReadFull(response.Body, make([]byte, len("half")))
	require.NoError(t, err)

	off.Store(true)
	_, err = io.ReadAll(response.Body)
	assert.ErrorIs(t, err, io.ErrUnexpectedEOF, "应当是连接断开，不是等到超时")
	h.waitServed(t)
}

// 浏览器不收了、写正卡着的时候也断得开。
func TestShareWatch_GivenTheVisitorStoppedReading_ThenTheRequestStillEnds(t *testing.T) {
	var off atomic.Bool
	h := newWatchHarness(t, unavailableWhen(&off))
	conn, reader := h.dial(t, "/flood", "")
	_, err := reader.ReadString('\n')
	require.NoError(t, err)
	time.Sleep(200 * time.Millisecond) // 让写端把两头的缓冲都填满
	require.Empty(t, h.served, "请求应当还开着")

	off.Store(true)
	h.waitServed(t)
	_ = conn.Close()
}

// 响应头还没到就断：访客看到的是链接不可用那一页，不是一个空的 200。
func TestShareWatch_GivenNoResponseYet_ThenTheVisitorSeesTheUnavailablePage(t *testing.T) {
	h := newWatchHarness(t, func(string, int64) error { return app_share_svc.ErrPublicUnavailable })
	browser := http.Client{Timeout: watchPatience}
	response, err := browser.Get(h.server.URL + "/silent") //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, response.StatusCode)
	assert.Contains(t, string(body), "这个分享不可用")
}

// 上传到一半也断得开。
func TestShareWatch_GivenAnUploadInProgress_ThenItIsCut(t *testing.T) {
	var off atomic.Bool
	h := newWatchHarness(t, unavailableWhen(&off))
	conn, reader := h.dial(t, "/silent", "Content-Length: 100\r\n")
	_, err := io.WriteString(conn, "first part")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return h.access.checks.Load() > 0 }, watchPatience, time.Millisecond)

	off.Store(true)
	h.waitServed(t)
	_, err = io.ReadAll(reader)
	assert.NoError(t, err, "应当是连接断开，不是等到超时")
}

// 查不成不等于不可用：偶尔几次不断；连续 maxShareCheckFailures 次才断。
func TestShareWatch_GivenChecksFail_ThenOnlyAnUnbrokenRunOfFailuresCuts(t *testing.T) {
	limit := int64(maxShareCheckFailures)
	h := newWatchHarness(t, func(_ string, nth int64) error {
		if nth%limit == 0 && nth <= 3*limit {
			return nil // 每次都差一次就到上限时查成了
		}
		return errWatchLookup
	})
	socket := h.openSocket(t, "")
	_, err := io.ReadAll(socket)
	require.NoError(t, err)
	assert.Equal(t, 4*limit, h.access.checks.Load())
}

// 一次复查挂住也算没查成，不能让它把后面的复查都堵住。
func TestShareWatch_GivenChecksHang_ThenTheyCountAsFailures(t *testing.T) {
	h := newWatchHarness(t, nil)
	h.host.watch.checkTimeout = watchInterval
	h.host.watch.check = func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}
	_, err := io.ReadAll(h.openSocket(t, ""))
	assert.NoError(t, err)
}

// deadlineWriter 记下有没有人动过它的写期限。
type deadlineWriter struct {
	http.ResponseWriter
	touched bool
}

func (w *deadlineWriter) SetWriteDeadline(time.Time) error {
	w.touched = true
	return nil
}

// 请求刚结束复查才说要断：这条 TCP 连接已经在服务下一个请求，不能动它。
func TestShareCut_GivenTheRequestIsOver_ThenItsConnectionIsLeftAlone(t *testing.T) {
	w := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	cut := &shareCut{cancel: func() {}, w: w}
	assert.False(t, cut.finish(newShareResponseWriter(w, "", nil), httptest.NewRequest(http.MethodGet, "/", nil)))
	cut.cut()
	assert.False(t, w.touched)
}

// 请求都结束之后不再为这个分享复查。
func TestShareWatch_GivenNobodyIsConnected_ThenNothingIsChecked(t *testing.T) {
	h := newWatchHarness(t, func(string, int64) error { return nil })
	conn, reader := h.dial(t, "/file", "")
	_, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Eventually(t, func() bool { return h.access.checks.Load() > 1 }, watchPatience, time.Millisecond)
	_ = conn.Close()
	h.waitServed(t)

	h.host.watch.mu.Lock()
	assert.Empty(t, h.host.watch.shares)
	h.host.watch.mu.Unlock()
	time.Sleep(2 * watchInterval) // 已经起跑的那一次先收完
	settled := h.access.checks.Load()
	time.Sleep(5 * watchInterval)
	assert.Equal(t, settled, h.access.checks.Load())
}

func TestShareWatch_DefaultsMeetThePromisedDelay(t *testing.T) {
	watch := NewShareHost(nil, &watchAccess{}, true).watch
	assert.LessOrEqual(t, watch.interval, 15*time.Second)
	assert.LessOrEqual(t, time.Duration(maxShareCheckFailures)*watch.interval, time.Minute)
	assert.Less(t, watch.checkTimeout, watch.interval)
}

// 访客写什么都冒充不了本系统写给应用的头：大小写、下划线写法、在 Connection 里点名都不行。
func TestStripShareForwardHeaders_GivenForgedHeaders_ThenOnlyOursRemain(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header = http.Header{
		"X-Agentre-Visitor":    {"0"},
		"X-Agentre-App-Access": {"forged"},
		"X_Agentre_App_Access": {"forged"},
		"x_agentre-visitor":    {"0"},
		"X.agentre.Visitor":    {"0"},
		"Connection":           {"keep-alive, X-Agentre-Visitor", "x_agentre_app_access"},
		"X-Agentrex":           {"kept"},
		"Accept":               {"text/html"},
	}
	stripShareForwardHeaders(request)
	assert.Equal(t, http.Header{
		"X-Agentre-Visitor": {"1"},
		"Connection":        {"keep-alive"},
		"X-Agentrex":        {"kept"},
		"Accept":            {"text/html"},
	}, request.Header)

	upgrade := httptest.NewRequest(http.MethodGet, "/", strings.NewReader(""))
	upgrade.Header = http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}}
	stripShareForwardHeaders(upgrade)
	assert.Equal(t, []string{"Upgrade"}, upgrade.Header.Values("Connection"))
}
