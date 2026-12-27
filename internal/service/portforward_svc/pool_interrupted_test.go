package portforward_svc

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"

	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 本文件测两件事：一份响应正文只送到一半就没了下文时，浏览器必须看到失败；一条连接上同时
// 有多少条流有上限。

const interruptedMapping = int64(3000)

// answeringDialer 拨出来的设备会应答：open 之后发响应头与一块正文，再把流 id 交给用例。
type answeringDialer struct {
	headers map[string]*agentrewire.HeaderValues
	silent  bool
	opened  chan string
	device  *protorpc.Conn
	client  *protorpc.Conn
}

func (d *answeringDialer) DialPortForward(
	context.Context, int64, string, time.Duration,
) (*protorpc.Conn, func(), error) {
	clientTransport, deviceTransport := testutils.NewFramePipe()
	d.client = protorpc.NewConn(clientTransport, protorpc.NewRegistry())
	d.device = protorpc.NewConn(deviceTransport, protorpc.NewRegistry())
	protorpc.RegisterMethod(d.device.Registry(), uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(_ context.Context, request *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			id := request.GetStreamId()
			if !d.silent {
				_ = d.device.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardResponse{
					PortForwardResponse: &agentrewire.PortForwardResponseNotification{StreamId: id, Status: 200, Headers: d.headers},
				}})
				_ = d.device.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardData{
					PortForwardData: &agentrewire.PortForwardDataNotification{StreamId: id, Data: []byte("half")},
				}})
			}
			d.opened <- id
			return &agentrewire.PortForwardOpenResponse{StreamId: id}, nil
		})
	go d.client.Serve(context.Background())
	go d.device.Serve(context.Background())
	return d.client, func() { _ = d.client.Close() }, nil
}

// serveThroughGin 让响应走生产上同一层 gin 的 ResponseWriter。
func serveThroughGin(t *testing.T, pool *Pool) *httptest.Server {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.NoRoute(func(c *gin.Context) {
		handler, release, err := pool.Acquire(c.Request.Context(), testUserID, testFP, interruptedMapping)
		if err != nil {
			c.String(http.StatusBadGateway, err.Error())
			return
		}
		defer release()
		handler.ServeHTTP(c.Writer, c.Request)
	})
	server := httptest.NewServer(engine)
	t.Cleanup(server.Close)
	return server
}

func TestPool_GivenAResponseIsHalfSent_WhenItsConnectionOrMappingEnds_ThenTheBrowserSeesAFailure(t *testing.T) {
	for name, interrupt := range map[string]func(pool *Pool, dialer *answeringDialer){
		"连接断了": func(_ *Pool, dialer *answeringDialer) { _ = dialer.client.Close() },
		"映射被撤销": func(_ *Pool, dialer *answeringDialer) {
			_ = dialer.device.Notify(&agentrewire.RpcNotification{Payload: &agentrewire.RpcNotification_PortForwardRevoked{
				PortForwardRevoked: &agentrewire.PortForwardRevokedNotification{MappingId: interruptedMapping, Reason: "mapping_removed"},
			}})
		},
		"池收工": func(pool *Pool, _ *answeringDialer) { pool.Stop(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			dialer := &answeringDialer{opened: make(chan string, 1)}
			pool := newTestPool(t, dialer, time.Minute)
			response, err := http.Get(serveThroughGin(t, pool).URL) //nolint:noctx // 用例里的一次同步请求
			require.NoError(t, err)
			defer func() { _ = response.Body.Close() }()
			_, err = io.ReadFull(response.Body, make([]byte, len("half")))
			require.NoError(t, err)

			interrupt(pool, dialer)

			_, err = io.ReadAll(response.Body)
			assert.Error(t, err, "正文没送完就断了，浏览器却当成下载完成")
		})
	}
}

func TestPool_GivenAResponseEndsNormally_ThenTheBrowserSeesASuccessAndKeepsItsConnection(t *testing.T) {
	dialer := &answeringDialer{opened: make(chan string, 1)}
	pool := newTestPool(t, dialer, time.Minute)
	server := serveThroughGin(t, pool)
	for range 2 {
		response, err := http.Get(server.URL) //nolint:noctx // 用例里的一次同步请求
		require.NoError(t, err)
		require.NoError(t, dialer.device.Notify(&agentrewire.RpcNotification{
			Payload: &agentrewire.RpcNotification_PortForwardClosed{
				PortForwardClosed: &agentrewire.PortForwardClosedNotification{StreamId: <-dialer.opened, Reason: "eof"},
			},
		}))
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		require.NoError(t, err)
		assert.Equal(t, "half", string(body))
	}
}

// 响应头还没到连接就断了：代理答一张完整的失败页，那张页不能被掐断。
func TestPool_GivenTheConnectionEndsBeforeTheResponse_ThenTheFailurePageArrivesWhole(t *testing.T) {
	dialer := &answeringDialer{opened: make(chan string, 1), silent: true}
	pool := newTestPool(t, dialer, time.Minute)
	server := serveThroughGin(t, pool)
	go func() {
		<-dialer.opened
		time.Sleep(20 * time.Millisecond)
		_ = dialer.client.Close()
	}()
	response, err := http.Get(server.URL) //nolint:noctx // 用例里的一次同步请求
	require.NoError(t, err)
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.NotEmpty(t, body)
	assert.NotEmpty(t, response.Header.Get(portforwardhost.FailureKindHeader))
}

func TestPool_GivenAConnectionCarriesItsMaximumOfStreams_ThenTheNextRequestDialsAnother(t *testing.T) {
	dialer := &stubDialer{}
	pool := newTestPool(t, dialer, time.Minute)
	acquire := func() func() {
		t.Helper()
		_, release, err := pool.Acquire(t.Context(), testUserID, testFP, interruptedMapping)
		require.NoError(t, err)
		return release
	}
	releases := make([]func(), 0, maxStreamsPerConn)
	for range maxStreamsPerConn {
		releases = append(releases, acquire())
	}
	require.Equal(t, 1, dialer.count())

	acquire()
	require.Equal(t, 2, dialer.count(), "第一条已满，再来一条流要另拨")
	acquire()
	require.Equal(t, 2, dialer.count(), "第二条还有空位，不该再拨")

	releases[0]()
	acquire()
	require.Equal(t, 2, dialer.count(), "第一条腾出了位置，先用它")

	pool.Stop(context.Background())
	assert.True(t, dialer.at(0).isClosed())
	assert.True(t, dialer.at(1).isClosed())
}

// 中继那一侧的积压上限要容得下一条连接上全部流的合法在途量，并给每帧开销留出余地。
func TestPool_StreamLimit_KeepsLegalTrafficWithinTheRelayBacklog(t *testing.T) {
	legal := maxStreamsPerConn * int(wirelimits.PortForwardWindowBytes)
	assert.LessOrEqual(t, legal+legal/4, relay_svc.LosslessBacklogBytes)
}
