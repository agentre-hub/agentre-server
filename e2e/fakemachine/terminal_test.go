package main

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

func TestFakeMachineTerminalEchoAndLifecycle(t *testing.T) {
	state := newMachineState("fp-term", "")
	reg := newRegistry(state)

	clientCh, serverCh := newPipePair()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dataCh := make(chan *agentrewire.TerminalDataNotification, 4)
	exitCh := make(chan *agentrewire.TerminalExitNotification, 4)
	clientReg := protorpc.NewRegistry()
	clientReg.SubscribeNotification(func(_ context.Context, n *agentrewire.RpcNotification) error {
		switch p := n.GetPayload().(type) {
		case *agentrewire.RpcNotification_TerminalData:
			dataCh <- p.TerminalData
		case *agentrewire.RpcNotification_TerminalExit:
			exitCh <- p.TerminalExit
		}
		return nil
	})

	serverConn := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverCh), reg.Clone())
	clientConn := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientCh), clientReg)
	go serverConn.Serve(ctx)
	go clientConn.Serve(ctx)
	defer func() {
		_ = clientCh.Close()
		_ = serverCh.Close()
	}()

	caller := wirecall.On(clientConn)

	openResp, err := wirecall.TerminalOpen(ctx, caller, &agentrewire.TerminalOpenRequest{
		TerminalId:     "t-1",
		ConversationId: "conv-1",
		Cwd:            "/tmp",
		Cols:           80,
		Rows:           24,
	})
	if err != nil {
		t.Fatalf("TerminalOpen: %v", err)
	}
	if openResp.GetTerminalId() != "t-1" {
		t.Fatalf("terminal_id = %q, want t-1", openResp.GetTerminalId())
	}

	// 写入包含非 UTF-8 原始字节，确认原样二进制回显。
	wantBytes := []byte{0xe4, 0xb8, 'o', 'k', '\n'}
	if _, err := wirecall.TerminalWrite(ctx, caller, &agentrewire.TerminalWriteRequest{
		TerminalId: "t-1",
		Data:       wantBytes,
	}); err != nil {
		t.Fatalf("TerminalWrite: %v", err)
	}
	select {
	case got := <-dataCh:
		if got.GetTerminalId() != "t-1" || !bytes.Equal(got.GetData(), wantBytes) {
			t.Fatalf("echo = (%q, %x), want (t-1, %x)", got.GetTerminalId(), got.GetData(), wantBytes)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for TerminalDataNotification")
	}

	if _, err := wirecall.TerminalResize(ctx, caller, &agentrewire.TerminalResizeRequest{
		TerminalId: "t-1",
		Cols:       120,
		Rows:       40,
	}); err != nil {
		t.Fatalf("TerminalResize: %v", err)
	}

	if _, err := wirecall.TerminalClose(ctx, caller, &agentrewire.TerminalCloseRequest{
		TerminalId:        "t-1",
		CancelPendingOpen: true,
	}); err != nil {
		t.Fatalf("TerminalClose: %v", err)
	}
	select {
	case got := <-exitCh:
		if got.GetTerminalId() != "t-1" {
			t.Fatalf("exit terminal_id = %q, want t-1", got.GetTerminalId())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for TerminalExitNotification")
	}
}

func TestFakeMachineTerminalNotAllowedAndProcesses(t *testing.T) {
	state := newMachineState("fp-proc", "")
	state.setTerminalAllowed(false)
	state.setSessionProcesses("conv-1", []*agentrewire.SessionProcess{
		{Pid: 42, Command: "vite", Ports: []uint32{5173}},
	})
	reg := newRegistry(state)

	clientCh, serverCh := newPipePair()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	serverConn := protorpc.NewConn(protorpc.NewPayloadFrameConn(serverCh), reg.Clone())
	clientConn := protorpc.NewConn(protorpc.NewPayloadFrameConn(clientCh), protorpc.NewRegistry())
	go serverConn.Serve(ctx)
	go clientConn.Serve(ctx)
	defer func() {
		_ = clientCh.Close()
		_ = serverCh.Close()
	}()

	caller := wirecall.On(clientConn)

	_, err := wirecall.TerminalOpen(ctx, caller, &agentrewire.TerminalOpenRequest{
		TerminalId: "t-denied",
	})
	var rpcErr *rpcerror.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != rpcerror.CodeTerminalNotAllowed {
		t.Fatalf("expected CodeTerminalNotAllowed (-32090), got %v", err)
	}

	procsResp, err := wirecall.RuntimeListSessionProcesses(ctx, caller, &agentrewire.RuntimeListSessionProcessesRequest{
		ConversationId: "conv-1",
	})
	if err != nil {
		t.Fatalf("RuntimeListSessionProcesses: %v", err)
	}
	if len(procsResp.GetProcesses()) != 1 || procsResp.GetProcesses()[0].GetCommand() != "vite" {
		t.Fatalf("unexpected processes: %+v", procsResp.GetProcesses())
	}
}
