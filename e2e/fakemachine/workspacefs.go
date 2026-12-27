package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/protorpc"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"
)

var (
	errWorkspacePathRefused = &rpcerror.Error{
		Code:    rpcerror.CodeWorkspaceFSPathRefused,
		Message: "workspacefs: path refused",
	}
	errWorkspaceNotFound = &rpcerror.Error{
		Code:    rpcerror.CodeWorkspaceFSNotFound,
		Message: "workspacefs: not found",
	}
)

func registerWorkspaceFsMethods(reg *protorpc.Registry, state *machineState) {
	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_LIST_DIR),
		func() *agentrewire.WorkspaceFsListDirRequest { return &agentrewire.WorkspaceFsListDirRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsListDirRequest) (*agentrewire.WorkspaceFsListDirResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			targetDir, err := resolveRelWithinRoot(root, req.GetRelPath())
			if err != nil {
				return nil, err
			}
			dirEntries, err := os.ReadDir(targetDir)
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					return nil, errWorkspaceNotFound
				}
				return nil, err
			}

			isRepo := isGitWorkTree(ctx, root)
			relPaths := make([]string, 0, len(dirEntries))
			for _, de := range dirEntries {
				if de.Name() == ".git" {
					continue
				}
				rel, err := filepath.Rel(root, filepath.Join(targetDir, de.Name()))
				if err == nil {
					relPaths = append(relPaths, filepath.ToSlash(rel))
				}
			}
			ignored := map[string]bool{}
			if isRepo && len(relPaths) > 0 {
				ignored = gitCheckIgnored(ctx, root, relPaths)
			}

			entries := make([]*agentrewire.WorkspaceFsEntry, 0, len(dirEntries))
			for _, de := range dirEntries {
				name := de.Name()
				if name == ".git" {
					continue
				}
				rel, err := filepath.Rel(root, filepath.Join(targetDir, name))
				if err != nil {
					continue
				}
				isIgnored := ignored[filepath.ToSlash(rel)]
				if isIgnored && !req.GetIncludeIgnored() {
					continue
				}
				info, infoErr := de.Info()
				var size, modTime int64
				if infoErr == nil {
					if !de.IsDir() {
						size = info.Size()
					}
					modTime = info.ModTime().Unix()
				}
				entries = append(entries, &agentrewire.WorkspaceFsEntry{
					Name:       name,
					IsDir:      de.IsDir(),
					Size:       size,
					ModTime:    modTime,
					Symlink:    de.Type()&fs.ModeSymlink != 0,
					GitIgnored: isIgnored,
				})
			}

			sort.Slice(entries, func(i, j int) bool {
				if entries[i].GetIsDir() != entries[j].GetIsDir() {
					return entries[i].GetIsDir()
				}
				return entries[i].GetName() < entries[j].GetName()
			})

			return &agentrewire.WorkspaceFsListDirResponse{
				Path:    targetDir,
				Entries: entries,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_SEARCH_FILES),
		func() *agentrewire.WorkspaceFsSearchFilesRequest { return &agentrewire.WorkspaceFsSearchFilesRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsSearchFilesRequest) (*agentrewire.WorkspaceFsSearchFilesResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			query := strings.ToLower(strings.TrimSpace(req.GetQuery()))
			if query == "" {
				return &agentrewire.WorkspaceFsSearchFilesResponse{}, nil
			}
			isRepo := isGitWorkTree(ctx, root)
			var hits []*agentrewire.WorkspaceFsSearchHit
			err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return nil
				}
				if p == root {
					return nil
				}
				if d.Name() == ".git" {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return nil
				}
				slashRel := filepath.ToSlash(rel)
				if !req.GetIncludeIgnored() && isRepo {
					if gitCheckIgnored(ctx, root, []string{slashRel})[slashRel] {
						if d.IsDir() {
							return filepath.SkipDir
						}
						return nil
					}
				}
				if strings.Contains(strings.ToLower(d.Name()), query) {
					hits = append(hits, &agentrewire.WorkspaceFsSearchHit{
						Path:  slashRel,
						IsDir: d.IsDir(),
					})
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return &agentrewire.WorkspaceFsSearchFilesResponse{Hits: hits}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_CHANGES),
		func() *agentrewire.WorkspaceFsGitChangesRequest { return &agentrewire.WorkspaceFsGitChangesRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitChangesRequest) (*agentrewire.WorkspaceFsGitChangesResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			if !isGitWorkTree(ctx, root) {
				return &agentrewire.WorkspaceFsGitChangesResponse{NotARepo: true}, nil
			}
			out, err := runGitBytes(ctx, root, "status", "--porcelain=v1", "-z", "-uall")
			if err != nil {
				return nil, err
			}
			tokens := bytes.Split(out, []byte{0})
			var changes []*agentrewire.WorkspaceFsChange
			for i := 0; i < len(tokens); i++ {
				tok := string(tokens[i])
				if len(tok) < 4 {
					continue
				}
				xy := tok[:2]
				filePath := tok[3:]
				oldPath := ""
				status := classifyPorcelain(xy)
				if status == "renamed" && i+1 < len(tokens) {
					oldPath = string(tokens[i+1])
					i++
				}
				changes = append(changes, &agentrewire.WorkspaceFsChange{
					Path:    filePath,
					OldPath: oldPath,
					Status:  status,
				})
			}
			return &agentrewire.WorkspaceFsGitChangesResponse{
				Changes: changes,
			}, nil
		},
	)

	protorpc.RegisterMethod(
		reg,
		uint32(agentrewire.RpcMethod_RPC_METHOD_WORKSPACE_FS_GIT_STATE),
		func() *agentrewire.WorkspaceFsGitStateRequest { return &agentrewire.WorkspaceFsGitStateRequest{} },
		func(ctx context.Context, req *agentrewire.WorkspaceFsGitStateRequest) (*agentrewire.WorkspaceFsGitStateResponse, error) {
			root, err := state.resolveRoot(req.GetRoot())
			if err != nil {
				return nil, err
			}
			if !isGitWorkTree(ctx, root) {
				return &agentrewire.WorkspaceFsGitStateResponse{NotARepo: true}, nil
			}
			branch, _ := runGitString(ctx, root, "symbolic-ref", "--short", "HEAD")
			statusOut, _ := runGitString(ctx, root, "status", "--porcelain=v1")
			dirty := 0
			for _, line := range strings.Split(statusOut, "\n") {
				if strings.TrimSpace(line) != "" {
					dirty++
				}
			}
			var ahead, behind int32
			var hasUpstream bool
			if abOut, err := runGitString(ctx, root, "rev-list", "--left-right", "--count", "@{upstream}...HEAD"); err == nil {
				fields := strings.Fields(abOut)
				if len(fields) == 2 {
					b, _ := strconv.Atoi(fields[0])
					a, _ := strconv.Atoi(fields[1])
					behind = int32(b)
					ahead = int32(a)
					hasUpstream = true
				}
			}
			commonDir, _ := runGitString(ctx, root, "rev-parse", "--git-common-dir")
			if commonDir != "" && !filepath.IsAbs(commonDir) {
				commonDir = filepath.Clean(filepath.Join(root, commonDir))
			}
			return &agentrewire.WorkspaceFsGitStateResponse{
				Branch:      branch,
				Dirty:       int32(dirty),
				Ahead:       ahead,
				Behind:      behind,
				HasUpstream: hasUpstream,
				CommonDir:   commonDir,
			}, nil
		},
	)
}

func resolveRelWithinRoot(root, relPath string) (string, error) {
	if relPath == "" {
		return root, nil
	}
	if filepath.IsAbs(relPath) {
		return "", errWorkspacePathRefused
	}
	joined := filepath.Clean(filepath.Join(root, relPath))
	rel, err := filepath.Rel(root, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errWorkspacePathRefused
	}
	return joined, nil
}

func isGitWorkTree(ctx context.Context, dir string) bool {
	out, err := runGitString(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

func gitCheckIgnored(ctx context.Context, root string, relPaths []string) map[string]bool {
	ignored := make(map[string]bool)
	if len(relPaths) == 0 {
		return ignored
	}
	cmd := exec.CommandContext(ctx, "git", "check-ignore", "--stdin", "-z")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(strings.Join(relPaths, "\x00") + "\x00")
	out, _ := cmd.Output()
	for _, tok := range bytes.Split(out, []byte{0}) {
		if len(tok) > 0 {
			ignored[string(tok)] = true
		}
	}
	return ignored
}

func runGitBytes(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	return cmd.Output()
}

func runGitString(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := runGitBytes(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func classifyPorcelain(xy string) string {
	if xy == "??" {
		return "untracked"
	}
	if strings.Contains(xy, "R") {
		return "renamed"
	}
	if strings.Contains(xy, "D") {
		return "deleted"
	}
	if strings.Contains(xy, "A") {
		return "added"
	}
	return "modified"
}
