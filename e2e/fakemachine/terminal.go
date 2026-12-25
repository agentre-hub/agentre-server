package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

type fakeTerminal struct {
	id   string
	cwd  string
	cols uint32
	rows uint32
	conn *protorpc.Conn
}

type fakeTerminalRegistry struct {
	mu          sync.Mutex
	allowed     bool
	terminals   map[string]*fakeTerminal
	connWatched map[*protorpc.Conn]struct{}
	processes   map[string][]*agentrewire.SessionProcess
}

func newFakeTerminalRegistry() *fakeTerminalRegistry {
	return &fakeTerminalRegistry{
		allowed:     true,
		terminals:   map[string]*fakeTerminal{},
		connWatched: map[*protorpc.Conn]struct{}{},
		processes:   map[string][]*agentrewire.SessionProcess{},
	}
}

func (s *machineState) setTerminalAllowed(allowed bool) {
	s.terminals.mu.Lock()
	defer s.terminals.mu.Unlock()
	s.terminals.allowed = allowed
}

func (s *machineState) setSessionProcesses(conversationID string, procs []*agentrewire.SessionProcess) {
	s.terminals.mu.Lock()
	defer s.terminals.mu.Unlock()
	cp := make([]*agentrewire.SessionProcess, len(procs))
	copy(cp, procs)
	s.terminals.processes[conversationID] = cp
}

func (r *fakeTerminalRegistry) watchConn(conn *protorpc.Conn) {
	if conn == nil {
		return
	}
	if _, ok := r.connWatched[conn]; ok {
		return
	}
	r.connWatched[conn] = struct{}{}
	go func() {
		<-conn.Done()
		r.mu.Lock()
		delete(r.connWatched, conn)
		for id, term := range r.terminals {
			if term.conn == conn {
				delete(r.terminals, id)
			}
		}
		r.mu.Unlock()
	}()
}

func newFakeTerminalID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "fake_" + hex.EncodeToString(b[:])
}

func registerTerminalAndProcessMethods(reg *protorpc.Registry, state *machineState) {
	tr := state.terminals

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_OPEN),
		func() *agentrewire.TerminalOpenRequest { return &agentrewire.TerminalOpenRequest{} },
		func(ctx context.Context, req *agentrewire.TerminalOpenRequest) (*agentrewire.TerminalOpenResponse, error) {
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if !tr.allowed {
				return nil, &rpcerror.Error{
					Code:    rpcerror.CodeTerminalNotAllowed,
					Message: "this desktop does not allow the console to use its terminal",
				}
			}
			id := req.GetTerminalId()
			if id == "" {
				id = newFakeTerminalID()
			}
			conn := protorpc.ConnFromContext(ctx)
			tr.watchConn(conn)
			tr.terminals[id] = &fakeTerminal{
				id:   id,
				cwd:  req.GetCwd(),
				cols: req.GetCols(),
				rows: req.GetRows(),
				conn: conn,
			}
			return &agentrewire.TerminalOpenResponse{TerminalId: id}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_WRITE),
		func() *agentrewire.TerminalWriteRequest { return &agentrewire.TerminalWriteRequest{} },
		func(_ context.Context, req *agentrewire.TerminalWriteRequest) (*agentrewire.Empty, error) {
			tr.mu.Lock()
			term, ok := tr.terminals[req.GetTerminalId()]
			tr.mu.Unlock()
			if !ok {
				return nil, rpcerror.ErrInvalidParams
			}
			if conn := term.conn; conn != nil {
				data := append([]byte(nil), req.GetData()...)
				_ = conn.Notify(&agentrewire.RpcNotification{
					Payload: &agentrewire.RpcNotification_TerminalData{
						TerminalData: &agentrewire.TerminalDataNotification{
							TerminalId: term.id,
							Data:       data,
						},
					},
				})
			}
			return &agentrewire.Empty{}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_RESIZE),
		func() *agentrewire.TerminalResizeRequest { return &agentrewire.TerminalResizeRequest{} },
		func(_ context.Context, req *agentrewire.TerminalResizeRequest) (*agentrewire.Empty, error) {
			tr.mu.Lock()
			defer tr.mu.Unlock()
			term, ok := tr.terminals[req.GetTerminalId()]
			if !ok {
				return nil, rpcerror.ErrInvalidParams
			}
			term.cols = req.GetCols()
			term.rows = req.GetRows()
			return &agentrewire.Empty{}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_TERMINAL_CLOSE),
		func() *agentrewire.TerminalCloseRequest { return &agentrewire.TerminalCloseRequest{} },
		func(_ context.Context, req *agentrewire.TerminalCloseRequest) (*agentrewire.Empty, error) {
			tr.mu.Lock()
			term, ok := tr.terminals[req.GetTerminalId()]
			if ok {
				delete(tr.terminals, req.GetTerminalId())
			}
			tr.mu.Unlock()
			if ok && term.conn != nil {
				_ = term.conn.Notify(&agentrewire.RpcNotification{
					Payload: &agentrewire.RpcNotification_TerminalExit{
						TerminalExit: &agentrewire.TerminalExitNotification{
							TerminalId: term.id,
							Code:       0,
							Reason:     "killed",
						},
					},
				})
			}
			return &agentrewire.Empty{}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_LIST_SESSION_PROCESSES),
		func() *agentrewire.RuntimeListSessionProcessesRequest {
			return &agentrewire.RuntimeListSessionProcessesRequest{}
		},
		func(_ context.Context, req *agentrewire.RuntimeListSessionProcessesRequest) (*agentrewire.RuntimeListSessionProcessesResponse, error) {
			tr.mu.Lock()
			procs := tr.processes[req.GetConversationId()]
			out := make([]*agentrewire.SessionProcess, len(procs))
			copy(out, procs)
			tr.mu.Unlock()
			return &agentrewire.RuntimeListSessionProcessesResponse{Processes: out}, nil
		},
	)
}
