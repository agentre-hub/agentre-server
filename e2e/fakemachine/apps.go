package main

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"slices"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

var errMappingNotDeclared = &rpcerror.Error{Code: rpcerror.CodePortForwardNotDeclared, Message: "mapping not declared"}

// fakeApp 是经控制端口装上的一个程序应用。它自己的页面由假机器现场生成。
type fakeApp struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

func (a fakeApp) wire() *agentrewire.DeviceAppState {
	state := "stopped"
	if a.Running {
		state = "running"
	}
	return &agentrewire.DeviceAppState{
		Id: a.ID, Name: a.Name, Version: "1.0.0", Kind: "program", State: state, Entry: "/", Shareable: true,
	}
}

// page 每次载入给出一个新编号，浏览器据此认出页面有没有重新加载过。
func (a fakeApp) page() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>%[1]s</title>
<body style="margin:0;padding:24px;font:14px system-ui;background:#1f2937;color:#f9fafb">
<h1 style="font-size:18px">%[1]s</h1><p>载入编号 <output></output></p><input aria-label="便条">
<script>document.querySelector("output").textContent = Math.random()</script>
</body></html>`, html.EscapeString(a.Name))
	})
}

// setApps 换掉这台机器上装着的应用。映射 id 按次序给，从 1 起。
func (s *machineState) setApps(apps []fakeApp) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.apps = slices.Clone(apps)
}

func (s *machineState) findApp(id string) (int, *fakeApp) {
	i := slices.IndexFunc(s.apps, func(a fakeApp) bool { return a.ID == id })
	if i < 0 {
		return 0, nil
	}
	return i, &s.apps[i]
}

func registerAppMethods(reg *protorpc.Registry, state *machineState) {
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_APP_LIST),
		func() *agentrewire.AppListRequest { return &agentrewire.AppListRequest{} },
		func(context.Context, *agentrewire.AppListRequest) (*agentrewire.AppListResponse, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			out := &agentrewire.AppListResponse{}
			for _, app := range state.apps {
				out.Apps = append(out.Apps, app.wire())
			}
			return out, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_APP_CONTROL),
		func() *agentrewire.AppControlRequest { return &agentrewire.AppControlRequest{} },
		func(_ context.Context, req *agentrewire.AppControlRequest) (*agentrewire.AppControlResponse, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			_, app := state.findApp(req.GetAppId())
			if app == nil {
				return nil, rpcerror.ErrInvalidParams
			}
			app.Running = req.GetAction() != "stop"
			return &agentrewire.AppControlResponse{App: app.wire()}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_APP_OPEN),
		func() *agentrewire.AppOpenRequest { return &agentrewire.AppOpenRequest{} },
		func(_ context.Context, req *agentrewire.AppOpenRequest) (*agentrewire.AppOpenResponse, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			i, app := state.findApp(req.GetAppId())
			if app == nil || !app.Running {
				return nil, rpcerror.ErrInvalidParams
			}
			return &agentrewire.AppOpenResponse{MappingId: int64(i + 1), Path: "/"}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_OPEN),
		func() *agentrewire.PortForwardOpenRequest { return &agentrewire.PortForwardOpenRequest{} },
		func(ctx context.Context, req *agentrewire.PortForwardOpenRequest) (*agentrewire.PortForwardOpenResponse, error) {
			state.mu.Lock()
			defer state.mu.Unlock()
			i := req.GetMappingId() - 1
			if i < 0 || i >= int64(len(state.apps)) || !state.apps[i].Running {
				return nil, errMappingNotDeclared
			}
			go answerForward(protorpc.ConnFromContext(ctx), req, state.apps[i].page())
			return &agentrewire.PortForwardOpenResponse{StreamId: req.GetStreamId()}, nil
		},
	)

	// 应用的页面一次就发完，用不着按窗口停读；收尾也没有连接要断。
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_ACK),
		func() *agentrewire.PortForwardAckRequest { return &agentrewire.PortForwardAckRequest{} },
		func(context.Context, *agentrewire.PortForwardAckRequest) (*agentrewire.Empty, error) {
			return &agentrewire.Empty{}, nil
		},
	)
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_PORT_FORWARD_CLOSE),
		func() *agentrewire.PortForwardCloseRequest { return &agentrewire.PortForwardCloseRequest{} },
		func(context.Context, *agentrewire.PortForwardCloseRequest) (*agentrewire.Empty, error) {
			return &agentrewire.Empty{}, nil
		},
	)
}

// answerForward 把应用对这次请求的应答按转发流送回去：响应头、正文、收尾。
func answerForward(conn *protorpc.Conn, req *agentrewire.PortForwardOpenRequest, app http.Handler) {
	rec := httptest.NewRecorder()
	app.ServeHTTP(rec, httptest.NewRequest(req.GetMethod(), req.GetPath(), nil))
	headers := map[string]*agentrewire.HeaderValues{}
	for name, values := range rec.Header() {
		headers[name] = &agentrewire.HeaderValues{Values: values}
	}
	id := req.GetStreamId()
	for _, n := range []*agentrewire.RpcNotification{
		{Payload: &agentrewire.RpcNotification_PortForwardResponse{PortForwardResponse: &agentrewire.PortForwardResponseNotification{
			StreamId: id, Status: int32(rec.Code), Headers: headers,
		}}},
		{Payload: &agentrewire.RpcNotification_PortForwardData{PortForwardData: &agentrewire.PortForwardDataNotification{
			StreamId: id, Data: rec.Body.Bytes(),
		}}},
		{Payload: &agentrewire.RpcNotification_PortForwardClosed{PortForwardClosed: &agentrewire.PortForwardClosedNotification{
			StreamId: id, Reason: "eof",
		}}},
	} {
		if conn.Notify(n) != nil {
			return
		}
	}
}
