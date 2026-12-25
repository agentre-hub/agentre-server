package plugin_ui_svc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
)

const (
	gitKillGrace        = 5 * time.Second
	maxRemoteRefsBytes  = 1 << 20
	gitAttributesNoArch = "* -export-ignore -export-subst\n"
)

// gitRepo 是一次取回用的临时裸仓库；网络只经它自己的代理。
type gitRepo struct {
	ctx    context.Context
	dir    string
	url    string
	env    []string
	proxy  *safefetch.Proxy
	limits limits
}

func (s *pluginUISvc) openRepo(ctx context.Context, cancel context.CancelCauseFunc, workDir, url string) (*gitRepo, error) {
	proxy, err := s.dialer.StartProxy(ctx, s.limits.compressed, cancel)
	if err != nil {
		return nil, err
	}
	g := &gitRepo{ctx: ctx, dir: filepath.Join(workDir, "repo"), url: url, proxy: proxy, limits: s.limits}
	config := []string{
		"http.proxy=" + proxy.URL(),
		"credential.helper=",
		"core.hooksPath=" + os.DevNull,
		"submodule.recurse=false",
		// 取回后不在后台整理，否则目录删掉时它还在跑。
		"gc.auto=0",
		"maintenance.auto=false",
		// 对象不逐个解开落盘；大文件流式处理，不整个读进内存。
		"fetch.unpackLimit=1",
		"core.bigFileThreshold=16m",
		"pack.threads=1",
	}
	if s.cfg.SSLCAInfo != "" {
		config = append(config, "http.sslCAInfo="+s.cfg.SSLCAInfo)
	}
	g.env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + workDir,
		"TMPDIR=" + workDir,
		"LC_ALL=C",
		"GIT_DIR=" + g.dir,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_LITERAL_PATHSPECS=1",
		// 明文 http 只会来自跳转；放它走到代理，由代理以「地址不被接受」拒绝。
		"GIT_ALLOW_PROTOCOL=https:http",
		// 单次分配的上限：很小的增量能还原出很大的对象，别让它吃光服务端内存。
		"GIT_ALLOC_LIMIT=64m",
		fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(config)),
	}
	for i, kv := range config {
		key, value, _ := strings.Cut(kv, "=")
		g.env = append(g.env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, value))
	}
	if err := g.init(); err != nil {
		g.close()
		return nil, err
	}
	return g, nil
}

func (g *gitRepo) close() { g.proxy.Close() }

func (g *gitRepo) init() error {
	if _, err := g.output(0, "init", "--quiet", "--bare", "--template="); err != nil {
		return err
	}
	// 仓库里的打包规则会改掉或漏掉文件，取到的必须与检出的一致。
	info := filepath.Join(g.dir, "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(info, "attributes"), []byte(gitAttributesNoArch), 0o600)
}

// resolve 找出 ref（空表示默认分支）此刻指向的提交。
func (g *gitRepo) resolve(ref string) (string, error) {
	candidates := []string{"HEAD"}
	if ref != "" {
		// 带注释的标签取它指向的提交；标签优先于同名分支。
		candidates = []string{ref + "^{}", ref, "refs/tags/" + ref + "^{}", "refs/tags/" + ref, "refs/heads/" + ref}
	}
	out, err := g.output(maxRemoteRefsBytes, append([]string{"ls-remote", "--quiet", "--", g.url}, candidates...)...)
	if err != nil {
		return "", err
	}
	refs := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if fields := strings.Fields(line); len(fields) == 2 && commitPattern.MatchString(fields[0]) {
			refs[fields[1]] = fields[0]
		}
	}
	for _, name := range candidates {
		if commit := refs[name]; commit != "" {
			return commit, nil
		}
	}
	return "", fmt.Errorf("%w: ref not found", errUnavailable)
}

func (g *gitRepo) fetch(commit string) error {
	_, err := g.output(0, "fetch", "--quiet", "--depth=1", "--no-tags", "--no-recurse-submodules", "--", g.url, commit)
	return err
}

func (g *gitRepo) readFile(commit, name string, limit int64) ([]byte, error) {
	return g.output(limit, "cat-file", "blob", commit+":"+name)
}

// extract 把提交里 subPath 目录的内容解到 dst。经 tar 流而不检出：与压缩包共用同一套
// 上限与路径核对，也不会运行仓库指定的过滤器。
func (g *gitRepo) extract(commit, subPath, dst string) error {
	args := []string{"archive", "--format=tar", commit}
	if subPath != "" {
		if kind, err := g.output(64, "cat-file", "-t", commit+":"+subPath); err != nil || string(kind) != "tree\n" {
			return manifestProblem(subPath, "", "no such directory in the repository")
		}
		args = append(args, "--", subPath)
	}
	treeDir := filepath.Join(filepath.Dir(dst), "tree")
	if err := os.Mkdir(treeDir, 0o700); err != nil {
		return err
	}

	ctx, stop := context.WithCancel(g.ctx)
	defer stop()
	cmd := g.command(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	extractErr := extractTar(ctx, stdout, treeDir, g.limits)
	if extractErr == nil {
		// tar 读到结束标记就停。Wait 等 git 退出才收管道，不读完后面补齐的零，git 可能一直卡在写上。
		_, extractErr = io.Copy(io.Discard, stdout)
	}
	if extractErr != nil {
		stop()
	}
	waitErr := cmd.Wait()
	if extractErr != nil && !errors.Is(extractErr, errBadArchive) {
		return extractErr
	}
	if waitErr != nil || extractErr != nil {
		return fmt.Errorf("%w: git archive failed", errUnavailable)
	}

	if err := os.Remove(dst); err != nil {
		return err
	}
	return os.Rename(filepath.Join(treeDir, filepath.FromSlash(subPath)), dst)
}

func (g *gitRepo) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // 不经 shell；来源地址、ref、提交与路径已逐项核对
	cmd.Env = g.env
	// git 会再起传输与索引子进程，要一起结束。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = gitKillGrace
	return cmd
}

// output 运行 git 并返回标准输出；超过 limit 返回 ErrTooLarge。标准错误可能带着来源地址，不保留。
func (g *gitRepo) output(limit int64, args ...string) ([]byte, error) {
	ctx, stop := context.WithCancel(g.ctx)
	defer stop()
	cmd := g.command(ctx, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	_, readErr := io.Copy(&out, &countingReader{ctx: ctx, r: stdout, remain: limit})
	if readErr != nil {
		stop()
	}
	waitErr := cmd.Wait()
	if errors.Is(readErr, safefetch.ErrTooLarge) {
		return nil, readErr
	}
	if waitErr != nil || readErr != nil {
		return nil, fmt.Errorf("%w: git %s failed", errUnavailable, args[0])
	}
	return out.Bytes(), nil
}
