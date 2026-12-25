package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/portforwardhost"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

func newAppsConn(t *testing.T, state *machineState) *protorpc.Conn {
	t.Helper()
	clientCh, serverCh := newPipePair()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = clientCh.Close()
		_ = serverCh.Close()
	})
	server := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverCh), newRegistry(state).Clone())
	client := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientCh), protorpc.NewRegistry())
	go server.Serve(ctx)
	go client.Serve(ctx)
	return client
}

// 页面经真实的转发宿主端打开：启动后拿到映射，按映射读到应用自己的页面；停止后打不开。
func TestFakeMachineAppOpensThroughForwarding(t *testing.T) {
	ctx := context.Background()
	state := newMachineState("fp-apps", "")
	state.setApps([]fakeApp{{ID: "vnc", Name: "远程桌面"}})
	conn := newAppsConn(t, state)
	caller := wirecall.On(conn)

	list, err := wirecall.AppList(ctx, caller, &agentrewire.AppListRequest{})
	if err != nil || len(list.GetApps()) != 1 {
		t.Fatalf("AppList = %v, %v; want one app", list, err)
	}
	if app := list.GetApps()[0]; app.GetState() != "stopped" || app.GetKind() != "program" || app.GetName() != "远程桌面" {
		t.Fatalf("app = %v; want a stopped program app", app)
	}
	if _, err := wirecall.AppOpen(ctx, caller, &agentrewire.AppOpenRequest{AppId: "vnc"}); err == nil {
		t.Fatal("AppOpen on a stopped app succeeded")
	}

	started, err := wirecall.AppControl(ctx, caller, &agentrewire.AppControlRequest{AppId: "vnc", Action: "start"})
	if err != nil || started.GetApp().GetState() != "running" {
		t.Fatalf("AppControl start = %v, %v; want running", started, err)
	}
	opened, err := wirecall.AppOpen(ctx, caller, &agentrewire.AppOpenRequest{AppId: "vnc"})
	if err != nil {
		t.Fatalf("AppOpen: %v", err)
	}

	proxy := portforwardhost.NewProxy(conn, opened.GetMappingId(), nil)
	defer proxy.Close()
	res := httptest.NewRecorder()
	proxy.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/", nil))
	body, _ := io.ReadAll(res.Result().Body)
	if res.Code != http.StatusOK || !strings.Contains(string(body), "远程桌面") {
		t.Fatalf("GET / = %d %q; want the app page", res.Code, body)
	}

	other := portforwardhost.NewProxy(conn, opened.GetMappingId()+1, nil)
	defer other.Close()
	res = httptest.NewRecorder()
	other.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/", nil))
	if res.Code == http.StatusOK {
		t.Fatal("an unknown mapping was forwarded")
	}
}
