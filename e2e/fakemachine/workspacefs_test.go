package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
	"github.com/agentre-hub/agentre/pkg/wire/wirecall"
)

func TestFakeMachineAnswersWorkspaceFsRPCs(t *testing.T) {
	repoDir, _, _ := initTestRepo(t)

	// 添加子目录、普通文件、忽略规则与未提交改动，覆盖 listDir / searchFiles / gitChanges / gitState。
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("ignored.log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "ignored.log"), []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "src", "app.ts"), []byte("export const ok = true;\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "greet.txt"), []byte("hello\nmodified\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	state := newMachineState("fp-workspacefs", repoDir)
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

	// 1. listDir（不带忽略项：跳过 .git 和 ignored.log）
	listResp, err := wirecall.WorkspaceFsListDir(ctx, caller, &agentrewire.WorkspaceFsListDirRequest{
		Root:           repoDir,
		RelPath:        "",
		IncludeIgnored: false,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsListDir: %v", err)
	}
	names := make(map[string]*agentrewire.WorkspaceFsEntry, len(listResp.GetEntries()))
	for _, e := range listResp.GetEntries() {
		names[e.GetName()] = e
	}
	if _, hasGit := names[".git"]; hasGit {
		t.Fatalf(".git should be hidden from listDir")
	}
	if _, hasIgnored := names["ignored.log"]; hasIgnored {
		t.Fatalf("ignored.log should be filtered when include_ignored=false")
	}
	if srcEntry, ok := names["src"]; !ok || !srcEntry.GetIsDir() {
		t.Fatalf("expected src dir entry, got %+v", names)
	}

	// listDir（带忽略项：显示 ignored.log 且标记 git_ignored）
	listWithIgnored, err := wirecall.WorkspaceFsListDir(ctx, caller, &agentrewire.WorkspaceFsListDirRequest{
		Root:           repoDir,
		RelPath:        "",
		IncludeIgnored: true,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsListDir(includeIgnored): %v", err)
	}
	foundIgnored := false
	for _, e := range listWithIgnored.GetEntries() {
		if e.GetName() == "ignored.log" && e.GetGitIgnored() {
			foundIgnored = true
		}
	}
	if !foundIgnored {
		t.Fatalf("expected ignored.log with git_ignored=true, got %+v", listWithIgnored.GetEntries())
	}

	// listDir 越界拒绝
	_, err = wirecall.WorkspaceFsListDir(ctx, caller, &agentrewire.WorkspaceFsListDirRequest{
		Root:    repoDir,
		RelPath: "../outside",
	})
	if err == nil {
		t.Fatalf("expected path escape to fail")
	}
	var rpcErr *rpcerror.Error
	if !asRPCError(err, &rpcErr) || rpcErr.Code != rpcerror.CodeWorkspaceFSPathRefused {
		t.Fatalf("expected CodeWorkspaceFSPathRefused, got %v", err)
	}

	// 2. searchFiles
	searchResp, err := wirecall.WorkspaceFsSearchFiles(ctx, caller, &agentrewire.WorkspaceFsSearchFilesRequest{
		Root:           repoDir,
		Query:          "APP",
		IncludeIgnored: false,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsSearchFiles: %v", err)
	}
	if len(searchResp.GetHits()) != 1 || searchResp.GetHits()[0].GetPath() != "src/app.ts" {
		t.Fatalf("unexpected search hits: %+v", searchResp.GetHits())
	}

	// 3. gitChanges
	changesResp, err := wirecall.WorkspaceFsGitChanges(ctx, caller, &agentrewire.WorkspaceFsGitChangesRequest{
		Root:  repoDir,
		Scope: "uncommitted",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitChanges: %v", err)
	}
	if changesResp.GetNotARepo() {
		t.Fatalf("expected git repo, got not_a_repo=true")
	}
	changeByPath := make(map[string]string, len(changesResp.GetChanges()))
	for _, c := range changesResp.GetChanges() {
		changeByPath[c.GetPath()] = c.GetStatus()
	}
	if changeByPath["greet.txt"] != "modified" {
		t.Fatalf("expected greet.txt modified, got %+v", changeByPath)
	}
	if changeByPath["src/app.ts"] != "untracked" {
		t.Fatalf("expected src/app.ts untracked, got %+v", changeByPath)
	}

	// 4. gitState
	stateResp, err := wirecall.WorkspaceFsGitState(ctx, caller, &agentrewire.WorkspaceFsGitStateRequest{
		Root: repoDir,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitState: %v", err)
	}
	if stateResp.GetNotARepo() || stateResp.GetBranch() != "feat/review" || stateResp.GetDirty() < 2 {
		t.Fatalf("unexpected git state: %+v", stateResp)
	}
}

func TestFakeMachineWorkspaceFsNonRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	state := newMachineState("fp-nonrepo", dir)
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

	changesResp, err := wirecall.WorkspaceFsGitChanges(ctx, caller, &agentrewire.WorkspaceFsGitChangesRequest{
		Root:  dir,
		Scope: "uncommitted",
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitChanges: %v", err)
	}
	if !changesResp.GetNotARepo() {
		t.Fatalf("expected not_a_repo=true for non-git dir")
	}

	stateResp, err := wirecall.WorkspaceFsGitState(ctx, caller, &agentrewire.WorkspaceFsGitStateRequest{
		Root: dir,
	})
	if err != nil {
		t.Fatalf("WorkspaceFsGitState: %v", err)
	}
	if !stateResp.GetNotARepo() {
		t.Fatalf("expected not_a_repo=true for non-git dir")
	}
}

func asRPCError(err error, target **rpcerror.Error) bool {
	if err == nil {
		return false
	}
	if re, ok := err.(*rpcerror.Error); ok {
		*target = re
		return true
	}
	return false
}
