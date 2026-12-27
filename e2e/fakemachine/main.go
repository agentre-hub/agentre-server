// Command fakemachine 模拟一台通过 /v1/relay/daemon 连上正式 server 的远端机器：
// 使用真实的 pkg/wire（protorpc + relayenvelope + agentrewire）与 pkg/gitkit 应答
// 审阅所需的 git RPC，并记录经中继投递到达的 runtime.run / runtime.steer 消息。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/relayenvelope"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

type recordedMessage struct {
	Kind             string `json:"kind"`
	ConversationID   string `json:"conversation_id"`
	Text             string `json:"text"`
	QueuedID         string `json:"queued_id,omitempty"`
	Mode             string `json:"mode,omitempty"`
	ChangeMode       bool   `json:"change_mode,omitempty"`
	Images           int    `json:"images,omitempty"`
	SourceDevice     string `json:"source_device,omitempty"`
	SourceDeviceName string `json:"source_device_name,omitempty"`
	At               int64  `json:"at"`
}

type machineState struct {
	fingerprint string
	allowedRoot string
	terminals   *fakeTerminalRegistry
	hostRunID   string

	mu       sync.Mutex
	messages []recordedMessage
	session  *fakeSession
	apps     []fakeApp
}

func newMachineState(fingerprint, allowedRoot string) *machineState {
	cleanRoot := ""
	if strings.TrimSpace(allowedRoot) != "" {
		if abs, err := filepath.Abs(allowedRoot); err == nil {
			cleanRoot = abs
		} else {
			cleanRoot = filepath.Clean(allowedRoot)
		}
	}
	return &machineState{
		fingerprint: fingerprint,
		allowedRoot: cleanRoot,
		terminals:   newFakeTerminalRegistry(),
		hostRunID:   strconv.FormatInt(time.Now().UnixNano(), 36),
	}
}

func (s *machineState) recordMessage(msg recordedMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, msg)
}

func (s *machineState) snapshotMessages() []recordedMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedMessage, len(s.messages))
	copy(out, s.messages)
	return out
}

func (s *machineState) resolveRoot(root string) (string, error) {
	trimmed := strings.TrimSpace(root)
	if trimmed == "" {
		return "", rpcerror.ErrInvalidParams
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", rpcerror.ErrInvalidParams
	}
	if s.allowedRoot != "" && abs != s.allowedRoot {
		return "", rpcerror.ErrInvalidParams
	}
	return abs, nil
}

func newRegistry(state *machineState) *protorpc.Registry {
	reg := protorpc.NewRegistry()

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_AUTH_ACCOUNT),
		func() *agentrewire.AuthAccountRequest { return &agentrewire.AuthAccountRequest{} },
		func(_ context.Context, _ *agentrewire.AuthAccountRequest) (*agentrewire.AuthAccountResponse, error) {
			return &agentrewire.AuthAccountResponse{
				Ok:              true,
				InstanceUuid:    "fakemachine-" + state.fingerprint,
				ProtocolVersion: protocolversion.Protocol(),
				PeerFingerprint: state.fingerprint,
				HostRunId:       state.hostRunID,
			}, nil
		},
	)

	registerSessionMethods(reg, state)
	registerWorkspaceFsMethods(reg, state)
	registerTerminalAndProcessMethods(reg, state)
	registerAppMethods(reg, state)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_RUN),
		func() *agentrewire.RuntimeRunRequest { return &agentrewire.RuntimeRunRequest{} },
		func(_ context.Context, req *agentrewire.RuntimeRunRequest) (*agentrewire.RuntimeRunResponse, error) {
			state.recordMessage(recordedMessage{
				Kind:             "run",
				ConversationID:   req.GetConversationId(),
				Text:             req.GetUserText(),
				SourceDevice:     req.GetSourceDevice(),
				SourceDeviceName: req.GetSourceDeviceName(),
				At:               time.Now().UnixMilli(),
			})
			state.mu.Lock()
			defer state.mu.Unlock()
			if session := state.findSession(req.GetConversationId()); session != nil {
				session.startTurn(req.GetUserText())
			}
			return &agentrewire.RuntimeRunResponse{
				ConversationId: req.GetConversationId(),
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_RUNTIME_STEER),
		func() *agentrewire.RuntimeSteerRequest { return &agentrewire.RuntimeSteerRequest{} },
		func(_ context.Context, req *agentrewire.RuntimeSteerRequest) (*agentrewire.RuntimeSteerResponse, error) {
			state.recordMessage(recordedMessage{
				Kind:           "steer",
				ConversationID: req.GetConversationId(),
				Text:           req.GetText(),
				QueuedID:       req.GetQueuedId(),
				Mode:           req.GetMode(),
				ChangeMode:     req.GetChangeMode(),
				Images:         countImages(req.GetUserBlocks()),
				At:             time.Now().UnixMilli(),
			})
			state.mu.Lock()
			defer state.mu.Unlock()
			if session := state.findSession(req.GetConversationId()); session != nil {
				return session.steer(req)
			}
			// 没打开的会话只记录投递，回执照「等当前步骤结束」给。
			return &agentrewire.RuntimeSteerResponse{
				QueuedId:    req.GetQueuedId(),
				Cancellable: true,
				Mode:        defaultString(req.GetMode(), modeInsert),
				State:       stateWaitingStep,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_HEADS),
		func() *agentrewire.WorkspaceFsGitHeadsRequest { return &agentrewire.WorkspaceFsGitHeadsRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitHeadsRequest) (*agentrewire.WorkspaceFsGitHeadsResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			repo := gitkit.Repo{Dir: root}
			heads, err := repo.Heads(ctx)
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitHeadsResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
					}, nil
				}
				return nil, err
			}
			out := make([]*agentrewire.WorkspaceFsGitHead, len(heads))
			defaultBase := ""
			for i, h := range heads {
				out[i] = &agentrewire.WorkspaceFsGitHead{
					Name:    h.Name,
					Sha:     h.SHA,
					Current: h.Current,
				}
				if h.Name == "main" {
					defaultBase = "main"
				} else if h.Name == "master" && defaultBase == "" {
					defaultBase = "master"
				}
			}
			if defaultBase == "" && len(heads) > 0 {
				defaultBase = heads[0].Name
			}
			return &agentrewire.WorkspaceFsGitHeadsResponse{
				Heads:       out,
				DefaultBase: defaultBase,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_RANGE),
		func() *agentrewire.WorkspaceFsGitRangeRequest { return &agentrewire.WorkspaceFsGitRangeRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitRangeRequest) (*agentrewire.WorkspaceFsGitRangeResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			base := strings.TrimSpace(req.GetBase())
			head := strings.TrimSpace(req.GetHead())
			if base == "" || head == "" {
				return nil, rpcerror.ErrInvalidParams
			}
			repo := gitkit.Repo{Dir: root}
			baseSHA, err := repo.Resolve(ctx, base)
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitRangeResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
					}, nil
				}
				return nil, err
			}
			mode := gitkit.RangeMergeBase
			if req.GetDirect() {
				mode = gitkit.RangeDirect
			}
			rng, err := repo.Changes(ctx, base, head, mode)
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitRangeResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
					}, nil
				}
				return nil, err
			}
			commits, err := repo.Commits(ctx, rng.MergeBase, rng.Head)
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitRangeResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
					}, nil
				}
				return nil, err
			}
			files := make([]*agentrewire.WorkspaceFsGitRangeFile, len(rng.Files))
			for i, f := range rng.Files {
				files[i] = &agentrewire.WorkspaceFsGitRangeFile{
					Path:    f.Path,
					OldPath: f.OldPath,
					Status:  f.Status,
					Added:   int32(f.Added),
					Deleted: int32(f.Deleted),
					Binary:  f.Binary,
					OldSize: f.OldSize,
					NewSize: f.NewSize,
				}
			}
			protoCommits := make([]*agentrewire.WorkspaceFsGitCommit, len(commits))
			for i, c := range commits {
				protoCommits[i] = &agentrewire.WorkspaceFsGitCommit{
					Sha:     c.SHA,
					Subject: c.Subject,
					Author:  c.Author,
					At:      c.At,
				}
			}
			return &agentrewire.WorkspaceFsGitRangeResponse{
				MergeBase: rng.MergeBase,
				Head:      rng.Head,
				BaseSha:   baseSHA,
				Files:     files,
				Commits:   protoCommits,
				Truncated: rng.Truncated,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_FILE_AT),
		func() *agentrewire.WorkspaceFsGitFileAtRequest { return &agentrewire.WorkspaceFsGitFileAtRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitFileAtRequest) (*agentrewire.WorkspaceFsGitFileAtResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			repo := gitkit.Repo{Dir: root}
			content, exists, tooLarge, err := repo.FileAt(ctx, req.GetCommit(), req.GetPath())
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitFileAtResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
					}, nil
				}
				return nil, err
			}
			return &agentrewire.WorkspaceFsGitFileAtResponse{
				Content:  content,
				Exists:   exists,
				TooLarge: tooLarge,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_MERGE),
		func() *agentrewire.WorkspaceFsGitMergeRequest { return &agentrewire.WorkspaceFsGitMergeRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitMergeRequest) (*agentrewire.WorkspaceFsGitMergeResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			repo := gitkit.Repo{Dir: root}
			res, err := repo.MergeIntoRef(ctx, gitkit.MergeSpec{
				Base:           req.GetBase(),
				Source:         req.GetSource(),
				ExpectedSource: req.GetExpectedSource(),
				Method:         req.GetMethod(),
				Title:          req.GetTitle(),
				Body:           req.GetBody(),
				Author: gitkit.Ident{
					Name:  defaultString(req.GetAuthorName(), "Agentre E2E"),
					Email: defaultString(req.GetAuthorEmail(), "e2e@agentre.invalid"),
				},
			})
			if err != nil {
				var ge *gitkit.Error
				if errors.As(err, &ge) {
					return &agentrewire.WorkspaceFsGitMergeResponse{
						ErrorCode: ge.Code,
						Detail:    ge.Detail,
						Files:     ge.Files,
					}, nil
				}
				return nil, err
			}
			return &agentrewire.WorkspaceFsGitMergeResponse{
				MergedSha: res.SHA,
				Pushed:    false,
			}, nil
		},
	)

	return reg
}

func countImages(blocks []*agentrewire.StoredBlock) int {
	count := 0
	for _, block := range blocks {
		if block.GetType() == "image" {
			count++
		}
	}
	return count
}

func defaultString(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fallback
}

// relayChannel 将中继物理连接上按通道号拆出的字节流适配为 protorpc.PayloadChannel。
type relayChannel struct {
	id    string
	in    chan []byte
	done  chan struct{}
	once  sync.Once
	write func(channelID string, payload []byte) error
}

func (c *relayChannel) ReadPayload() ([]byte, error) {
	select {
	case <-c.done:
		return nil, os.ErrClosed
	case b, ok := <-c.in:
		if !ok {
			return nil, os.ErrClosed
		}
		return b, nil
	}
}

func (c *relayChannel) WritePayload(payload []byte) error {
	select {
	case <-c.done:
		return os.ErrClosed
	default:
	}
	return c.write(c.id, payload)
}

func (c *relayChannel) Close() error {
	c.once.Do(func() {
		close(c.done)
		_ = c.write(c.id, nil)
	})
	return nil
}

func (c *relayChannel) closeRemote() {
	c.once.Do(func() {
		close(c.done)
	})
}

func (c *relayChannel) Done() <-chan struct{} { return c.done }

func relayDaemonWSURL(serverURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported server URL scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/v1/relay/daemon"
	u.RawQuery = ""
	return u.String(), nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "fakemachine: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("fakemachine", flag.ContinueOnError)
	serverURL := fs.String("server-url", "", "server base HTTP URL")
	token := fs.String("token", os.Getenv("FAKEMACHINE_ACCESS_TOKEN"), "device access token")
	fingerprint := fs.String("fingerprint", "fakemachine", "device fingerprint")
	repoDir := fs.String("repo-dir", "", "allowed git repository root")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*serverURL) == "" || strings.TrimSpace(*token) == "" {
		return errors.New("--server-url and --token (or FAKEMACHINE_ACCESS_TOKEN) are required")
	}

	wsEndpoint, err := relayDaemonWSURL(*serverURL)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	header := http.Header{}
	header.Set("Authorization", "Bearer "+*token)
	dialer := websocket.Dialer{
		Subprotocols:     []string{protorpc.Subprotocol},
		HandshakeTimeout: 10 * time.Second,
	}
	wsConn, resp, err := dialer.DialContext(ctx, wsEndpoint, header)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return fmt.Errorf("dial relay daemon: %w", err)
	}
	defer func() { _ = wsConn.Close() }()
	wsConn.SetReadLimit(protorpc.MaxFrameBytes + relayenvelope.MaxEnvelopeBytes)

	state := newMachineState(*fingerprint, *repoDir)
	registry := newRegistry(state)

	var writeMu sync.Mutex
	writeEnvelope := func(channelID string, payload []byte) error {
		frame, err := relayenvelope.Wrap(channelID, payload)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = wsConn.SetWriteDeadline(time.Now().Add(30 * time.Second))
		return wsConn.WriteMessage(websocket.BinaryMessage, frame)
	}

	// 启动本地回环控制端口，供 E2E 用例轮询收到的消息而无需固定等待。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen control port: %w", err)
	}
	defer func() { _ = ln.Close() }()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/messages", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": state.snapshotMessages()})
	})
	// 打开一条运行中会话 / 让它当前这一轮正常结束。
	mux.HandleFunc("POST /session", func(w http.ResponseWriter, r *http.Request) {
		var spec sessionSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil || spec.ConversationID == "" {
			http.Error(w, "conversation_id is required", http.StatusBadRequest)
			return
		}
		state.openSession(spec)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /session/finish-turn", func(w http.ResponseWriter, _ *http.Request) {
		state.finishTurn()
		w.WriteHeader(http.StatusNoContent)
	})
	// 换掉这台机器上装着的程序应用。
	mux.HandleFunc("POST /apps", func(w http.ResponseWriter, r *http.Request) {
		var apps []fakeApp
		if err := json.NewDecoder(r.Body).Decode(&apps); err != nil {
			http.Error(w, "an app list is required", http.StatusBadRequest)
			return
		}
		state.setApps(apps)
		w.WriteHeader(http.StatusNoContent)
	})
	ctrlSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		_ = ctrlSrv.Serve(ln)
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = ctrlSrv.Shutdown(shutdownCtx)
	}()

	// 通知父进程：已连上 /v1/relay/daemon 且控制端口已就绪。
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"ready":       true,
		"control_url": "http://" + ln.Addr().String(),
	}); err != nil {
		return err
	}

	go func() {
		<-ctx.Done()
		_ = wsConn.Close()
	}()

	var chMu sync.Mutex
	channels := map[string]*relayChannel{}
	defer func() {
		chMu.Lock()
		for _, ch := range channels {
			ch.closeRemote()
		}
		chMu.Unlock()
	}()

	for {
		msgType, frame, err := wsConn.ReadMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return nil
		}
		if msgType != websocket.BinaryMessage {
			continue
		}
		channelID, payload, err := relayenvelope.Unwrap(frame)
		if err != nil {
			continue
		}
		// 保留通道（~signal 等）由服务端推送账号信号，不建立 RPC 会话。
		if strings.HasPrefix(channelID, "~") {
			continue
		}
		if len(payload) == 0 {
			chMu.Lock()
			if ch, ok := channels[channelID]; ok {
				delete(channels, channelID)
				ch.closeRemote()
			}
			chMu.Unlock()
			continue
		}

		chMu.Lock()
		ch, ok := channels[channelID]
		if !ok {
			ch = &relayChannel{
				id:    channelID,
				in:    make(chan []byte, 64),
				done:  make(chan struct{}),
				write: writeEnvelope,
			}
			channels[channelID] = ch
			rpcConn := protorpc.NewConn(protorpc.NewPayloadFrameConn(ch), registry.Clone())
			go func(id string, c *relayChannel, conn *protorpc.Conn) {
				conn.Serve(ctx)
				chMu.Lock()
				if cur, exists := channels[id]; exists && cur == c {
					delete(channels, id)
				}
				chMu.Unlock()
			}(channelID, ch, rpcConn)
		}
		chMu.Unlock()

		cp := append([]byte(nil), payload...)
		select {
		case ch.in <- cp:
		case <-ch.done:
		case <-ctx.Done():
			return nil
		}
	}
}
