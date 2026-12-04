package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sync_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// recordingBody 记下请求正文被读了几次：闸门必须在绑定层读正文之前拒掉这次请求。
type recordingBody struct {
	rest  string
	reads int
}

func newRecordingBody(text string) *recordingBody { return &recordingBody{rest: text} }

func (b *recordingBody) Read(p []byte) (int, error) {
	b.reads++
	if b.rest == "" {
		return 0, io.EOF
	}
	n := copy(p, b.rest)
	b.rest = b.rest[n:]
	return n, nil
}

// desktopWriteSync 记下 service 实际收到的调用。被拒的请求一个都不该出现在这里。
type desktopWriteSync struct{ calls []string }

func (s *desktopWriteSync) Push(context.Context, sync_svc.PushInput) (*sync_svc.PushOutput, error) {
	s.calls = append(s.calls, "push")
	return &sync_svc.PushOutput{}, nil
}

func (s *desktopWriteSync) Pull(context.Context, sync_svc.PullInput) (*sync_svc.PullOutput, error) {
	s.calls = append(s.calls, "pull")
	return &sync_svc.PullOutput{}, nil
}

func (s *desktopWriteSync) ReportLocalPaths(context.Context, sync_svc.LocalPathsInput) error {
	s.calls = append(s.calls, "local-paths")
	return nil
}

func (s *desktopWriteSync) PutAvatar(context.Context, sync_svc.AvatarInput) error {
	s.calls = append(s.calls, "put-avatar")
	return nil
}

func (s *desktopWriteSync) GetAvatar(context.Context, int64, string) (*sync_svc.AvatarOutput, error) {
	s.calls = append(s.calls, "get-avatar")
	return &sync_svc.AvatarOutput{}, nil
}

func (s *desktopWriteSync) PurgeDeviceLocalPaths(context.Context, int64) error { return nil }

func (s *desktopWriteSync) PurgeDeviceSyncObjects(context.Context, int64, string) error {
	return nil
}

func (s *desktopWriteSync) ReclaimExpired(context.Context) (*sync_svc.ReclaimOutput, error) {
	return &sync_svc.ReclaimOutput{}, nil
}

var _ sync_svc.SyncSvc = (*desktopWriteSync)(nil)

// newDesktopWriteRouter 装配真正的路由树，换上记调用次数的同步 service。
func newDesktopWriteRouter(t *testing.T, stub *desktopWriteSync) *gin.Engine {
	t.Helper()
	prev := sync_svc.Default()
	sync_svc.SetDefault(stub)
	t.Cleanup(func() { sync_svc.SetDefault(prev) })
	return newScopeRouter(t)
}

const avatarHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// desktopOnlyWrites 是只接受桌面端写入的三条路由，正文各自合法——否则「桌面端放行」
// 那一条会停在绑定层，分不清是闸门还是校验拒的。
var desktopOnlyWrites = []struct {
	name, path, body, call string
}{
	{"sync push", "/v1/sync/push",
		`{"items":[{"kind":"project","sync_id":"p1","payload":{"name":"a"}}]}`, "push"},
	{"local paths", "/v1/sync/local-paths",
		`{"items":[{"project_sync_id":"p1","path":"/tmp/p1"}]}`, "local-paths"},
	{"avatar upload", "/v1/sync/avatars",
		`{"content_hash":"` + avatarHash + `","content_type":"image/png","content":"AAA"}`, "put-avatar"},
}

// serveRecording 发一条带正文记录的写请求，交回状态码与正文读取次数。
func serveRecording(engine *gin.Engine, method, path, bearer, body string) (*httptest.ResponseRecorder, *recordingBody) {
	rec := newRecordingBody(body)
	req := httptest.NewRequest(method, path, rec)
	req.Header.Set("Content-Type", "application/json")
	testutils.SetSyncVersion(req)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w, rec
}

// 推送、本机路径上报与头像上传只接受桌面端：同一枚凭据在三条路由上得到同一个结论，
// 且被拒时正文一次都没被读、service 一次都没被调。
func TestRouter_DesktopOnlyWrites(t *testing.T) {
	for _, rt := range desktopOnlyWrites {
		t.Run(rt.name+"/desktop device is admitted", func(t *testing.T) {
			stub := &desktopWriteSync{}
			engine := newDesktopWriteRouter(t, stub)
			desktop := bearertest.Issue(device_svc.Principal{
				AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop,
			})
			w, rec := serveRecording(engine, http.MethodPost, rt.path, desktop, rt.body)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Equal(t, []string{rt.call}, stub.calls)
			assert.Positive(t, rec.reads, "放行时正文照常交给绑定层")
		})

		refused := map[string]string{
			"agentred device": device_entity.KindAgentred,
			"web device":      device_entity.KindWeb,
			"unknown kind":    "cassette",
			"missing kind":    "",
		}
		for why, kind := range refused {
			t.Run(rt.name+"/"+why+" is refused with 403 before its body is read", func(t *testing.T) {
				stub := &desktopWriteSync{}
				engine := newDesktopWriteRouter(t, stub)
				token := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 5, Kind: kind})
				w, rec := serveRecording(engine, http.MethodPost, rt.path, token, rt.body)

				require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
				var envelope struct {
					Code int    `json:"code"`
					Msg  string `json:"msg"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), w.Body.String())
				assert.Equal(t, code.Forbidden, envelope.Code)
				assert.Zero(t, rec.reads, "被拒的请求不该读正文")
				assert.Empty(t, stub.calls, "被拒的请求不该到达 service")
			})
		}

		t.Run(rt.name+"/unauthenticated is still 401", func(t *testing.T) {
			stub := &desktopWriteSync{}
			engine := newDesktopWriteRouter(t, stub)
			w, rec := serveRecording(engine, http.MethodPost, rt.path, "", rt.body)
			assert.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
			assert.Zero(t, rec.reads)
			assert.Empty(t, stub.calls)
		})
	}
}

// 拉取与头像读取不是写入：agentred 照旧能读，权限不变。
func TestRouter_AgentredStillReadsSync(t *testing.T) {
	stub := &desktopWriteSync{}
	engine := newDesktopWriteRouter(t, stub)
	agentred := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 9, Kind: device_entity.KindAgentred})

	w, _ := serveRecording(engine, http.MethodGet, "/v1/sync/pull?cursor=0", agentred, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	w, _ = serveRecording(engine, http.MethodGet, "/v1/sync/avatars?content_hash="+strings.Repeat("a", 64), agentred, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.Equal(t, []string{"pull", "get-avatar"}, stub.calls)
}
