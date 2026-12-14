package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protocolversion"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

type memPipeChannel struct {
	in   chan []byte
	out  chan []byte
	done chan struct{}
}

func newPipePair() (*memPipeChannel, *memPipeChannel) {
	a2b := make(chan []byte, 32)
	b2a := make(chan []byte, 32)
	a := &memPipeChannel{in: b2a, out: a2b, done: make(chan struct{})}
	b := &memPipeChannel{in: a2b, out: b2a, done: make(chan struct{})}
	return a, b
}

func (c *memPipeChannel) ReadPayload() ([]byte, error) {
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

func (c *memPipeChannel) WritePayload(b []byte) error {
	cp := append([]byte(nil), b...)
	select {
	case <-c.done:
		return os.ErrClosed
	case c.out <- cp:
		return nil
	}
}

func (c *memPipeChannel) Close() error {
	select {
	case <-c.done:
	default:
		close(c.done)
	}
	return nil
}

func (c *memPipeChannel) Done() <-chan struct{} { return c.done }

func initTestRepo(t *testing.T) (dir, baseSHA, headSHA string) {
	t.Helper()
	dir = t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + dir,
			"GIT_AUTHOR_NAME=e2e",
			"GIT_AUTHOR_EMAIL=e2e@example.com",
			"GIT_COMMITTER_NAME=e2e",
			"GIT_COMMITTER_EMAIL=e2e@example.com",
			"GIT_TERMINAL_PROMPT=0",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "greet.txt"), []byte("hello\nworld\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "greet.txt")
	runGit("commit", "-m", "initial commit")
	baseSHA = runGit("rev-parse", "HEAD")

	runGit("checkout", "-b", "feat/review")
	if err := os.WriteFile(filepath.Join(dir, "greet.txt"), []byte("hello\nagentre review\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "greet.txt")
	runGit("commit", "-m", "update greeting")
	headSHA = runGit("rev-parse", "HEAD")
	return dir, baseSHA, headSHA
}

func TestFakeMachineAnswersGitAndRuntimeRPCs(t *testing.T) {
	repoDir, baseSHA, headSHA := initTestRepo(t)
	state := newMachineState("fp-test-machine", repoDir)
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

	authResp, err := wirecall.AuthAccount(ctx, caller, &agentrewire.AuthAccountRequest{
		ProtocolVersion: protocolversion.Protocol(),
	})
	if err != nil {
		t.Fatalf("AuthAccount: %v", err)
	}
	if !authResp.GetOk() || authResp.GetProtocolVersion() != protocolversion.Protocol() {
		t.Fatalf("unexpected AuthAccountResponse: %+v", authResp)
	}

	headsResp, err := wirecall.WorkspaceFsGitHeads(ctx, caller, &agentrewire.WorkspaceFsGitHeadsRequest{
		Root: repoDir,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitHeads: %v", err)
	}
	if headsResp.GetDefaultBase() != "main" || len(headsResp.GetHeads()) < 2 {
		t.Fatalf("unexpected heads: %+v", headsResp)
	}

	rangeResp, err := wirecall.WorkspaceFsGitRange(ctx, caller, &agentrewire.WorkspaceFsGitRangeRequest{
		Root: repoDir,
		Base: "main",
		Head: "feat/review",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitRange: %v", err)
	}
	if rangeResp.GetBaseSha() != baseSHA || rangeResp.GetHead() != headSHA {
		t.Fatalf("range shas = (%s, %s), want (%s, %s)", rangeResp.GetBaseSha(), rangeResp.GetHead(), baseSHA, headSHA)
	}
	if len(rangeResp.GetFiles()) != 1 || rangeResp.GetFiles()[0].GetPath() != "greet.txt" {
		t.Fatalf("unexpected files: %+v", rangeResp.GetFiles())
	}

	fileResp, err := wirecall.WorkspaceFsGitFileAt(ctx, caller, &agentrewire.WorkspaceFsGitFileAtRequest{
		Root:   repoDir,
		Commit: headSHA,
		Path:   "greet.txt",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitFileAt: %v", err)
	}
	if !fileResp.GetExists() || string(fileResp.GetContent()) != "hello\nagentre review\n" {
		t.Fatalf("unexpected file content: exists=%v content=%q", fileResp.GetExists(), string(fileResp.GetContent()))
	}

	missingResp, err := wirecall.WorkspaceFsGitFileAt(ctx, caller, &agentrewire.WorkspaceFsGitFileAtRequest{
		Root:   repoDir,
		Commit: headSHA,
		Path:   "does-not-exist.txt",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitFileAt missing: %v", err)
	}
	if missingResp.GetExists() {
		t.Fatalf("expected missing file to report exists=false")
	}

	badRangeResp, err := wirecall.WorkspaceFsGitRange(ctx, caller, &agentrewire.WorkspaceFsGitRangeRequest{
		Root: repoDir,
		Base: "main",
		Head: "no-such-branch",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitRange bad ref: %v", err)
	}
	if badRangeResp.GetErrorCode() != "ref_not_found" {
		t.Fatalf("bad ref error_code = %q, want ref_not_found", badRangeResp.GetErrorCode())
	}

	runResp, err := wirecall.RuntimeRun(ctx, caller, &agentrewire.RuntimeRunRequest{
		ConversationId: "conv-123",
		UserText:       "请修改第 2 行",
	})
	if err != nil {
		t.Fatalf("RuntimeRun: %v", err)
	}
	if runResp.GetConversationId() != "conv-123" {
		t.Fatalf("RuntimeRun conversation_id = %q, want conv-123", runResp.GetConversationId())
	}

	msgs := state.snapshotMessages()
	if len(msgs) != 1 || msgs[0].ConversationID != "conv-123" || msgs[0].Text != "请修改第 2 行" {
		t.Fatalf("recorded messages = %+v, want 1 message for conv-123", msgs)
	}

	// Merge into main (main is not checked out because HEAD is on feat/review).
	mergeResp, err := wirecall.WorkspaceFsGitMerge(ctx, caller, &agentrewire.WorkspaceFsGitMergeRequest{
		Root:           repoDir,
		Base:           "main",
		Source:         "feat/review",
		ExpectedSource: headSHA,
		Method:         "squash",
		Title:          "squash review",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitMerge: %v", err)
	}
	if mergeResp.GetErrorCode() != "" || mergeResp.GetMergedSha() == "" {
		t.Fatalf("unexpected merge response: %+v", mergeResp)
	}
}
