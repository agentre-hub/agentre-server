package git_ctr

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/git_repo_svc"
)

const (
	serviceUploadPack  = "git-upload-pack"
	serviceReceivePack = "git-receive-pack"

	// upload-pack 请求体仅包含 want/have 协商，限制解压后体积防止 gzip 炸弹。
	maxUploadPackRequestBytes = int64(64 * 1024 * 1024)
	// receive-pack 除 packfile 外还有 pkt-line 头与协议帧，给配额留出少量协议余量；
	// 真正的 pack 上限由 git 自己的 receive.maxInputSize 精确卡住。
	receivePackProtocolOverhead = int64(16 * 1024 * 1024)
	maxReceivePackHeaderBytes   = 1 << 20 // 1 MiB：限制命令列表缓冲上限，避免恶意超长头耗尽内存
	maxPktLineBytes             = 65520   // git LARGE_PACKET_MAX
	maxStderrCaptureBytes       = 4096
	gitProcessWaitDelay         = 2 * time.Second
)

var (
	gitProtocolTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+=[A-Za-z0-9._-]+$`)
	errMalformedReceivePack = errors.New("malformed receive-pack command list")
)

// ServeSmartHTTP 处理 /git/*rest 的全部请求：仅支持 smart HTTP，拒绝 dumb 协议与未知路径，
// 避免任何 /git/* 落进 SPA 兜底。
func (g *Git) ServeSmartHTTP(c *gin.Context) {
	// 仅认 Basic 鉴权（忽略用户名，密码为短期 git 凭据或带 git:read/git:write 的个人令牌）。
	// 放在路径解析之前：未携带 Basic 凭据的 /git/* 一律先答 401 + WWW-Authenticate，
	// 避免泄露仓库/子路径形态，也确保会话 cookie 或设备 Bearer 无法打开 /git/*。
	password, hasBasic := parseBasicPassword(c.GetHeader("Authorization"))
	if !hasBasic {
		abortUnauthorized(c)
		return
	}

	svc := g.service()
	if svc == nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}

	projectSyncID, action, ok := parseGitPath(c.Param("rest"))
	if !ok {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	// 判断请求动作、方法与所需读写权限。
	var (
		gitService string
		needWrite  bool
		isInfoRefs bool
	)
	switch action {
	case "info/refs":
		if c.Request.Method != http.MethodGet {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		isInfoRefs = true
		gitService = c.Query("service")
		switch gitService {
		case serviceUploadPack:
			needWrite = false
		case serviceReceivePack:
			needWrite = true
		default:
			// 拒绝 dumb HTTP 协议。
			c.String(http.StatusForbidden, "dumb HTTP protocol is not supported\n")
			return
		}
	case serviceUploadPack:
		if c.Request.Method != http.MethodPost {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		gitService = serviceUploadPack
		needWrite = false
	case serviceReceivePack:
		if c.Request.Method != http.MethodPost {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		gitService = serviceReceivePack
		needWrite = true
	default:
		if isDumbGitSubpath(action) {
			c.String(http.StatusForbidden, "dumb HTTP protocol is not supported\n")
			return
		}
		c.AbortWithStatus(http.StatusNotFound)
		return
	}

	ctx := c.Request.Context()
	auth, err := svc.AuthenticateGit(ctx, password, needWrite)
	switch {
	case errors.Is(err, git_repo_svc.ErrGitUnauthorized):
		if g.limiter != nil && g.limiter.RecordFailure(ctx, ginctx.ClientIP(c)) {
			abortRateLimited(c)
			return
		}
		abortUnauthorized(c)
		return
	case errors.Is(err, git_repo_svc.ErrGitForbidden):
		c.AbortWithStatus(http.StatusForbidden)
		return
	case err != nil:
		logger.Ctx(ctx).Error("git_ctr: authenticate failed", zap.Error(err))
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	repo, err := svc.ResolveRepoForGit(ctx, auth.AccountID, projectSyncID)
	if errors.Is(err, git_repo_svc.ErrRepoNotFound) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if err != nil {
		logger.Ctx(ctx).Error("git_ctr: resolve repo failed", zap.Int64("accountId", auth.AccountID), zap.Error(err))
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	setNoCacheHeaders(c.Writer.Header())
	gitProtocol, _ := validateGitProtocol(c.GetHeader("Git-Protocol"))

	if isInfoRefs {
		g.handleInfoRefs(c, repo, gitService, gitProtocol)
		return
	}
	if gitService == serviceUploadPack {
		g.handleUploadPack(c, repo, gitProtocol)
		return
	}
	g.handleReceivePack(c, svc, repo, auth.AccountID, gitProtocol)
}

func (g *Git) handleInfoRefs(c *gin.Context, repo *git_repo_svc.ResolvedRepo, gitService, gitProtocol string) {
	ctx := c.Request.Context()
	c.Header("Content-Type", "application/x-"+gitService+"-advertisement")
	c.Status(http.StatusOK)

	// Smart HTTP 响应头 pkt-line：protocol v1 与 v2 都需要先写 # service=<svc>\n + flush。
	_, _ = io.WriteString(c.Writer, pktLine("# service="+gitService+"\n")+"0000")

	subcmd := strings.TrimPrefix(gitService, "git-")
	args := baseGitArgs(repo.Dir)
	args = append(args, subcmd, "--stateless-rpc", "--advertise-refs", repo.Dir)
	if err := runGitStreaming(ctx, args, gitProtocol, nil, c.Writer); err != nil && ctx.Err() == nil {
		logger.Ctx(ctx).Warn("git_ctr: info/refs failed",
			zap.Int64("repoId", repo.ID), zap.String("service", gitService), zap.Error(err))
	}
}

func (g *Git) handleUploadPack(c *gin.Context, repo *git_repo_svc.ResolvedRepo, gitProtocol string) {
	ctx := c.Request.Context()
	body, closeBody, err := openRequestBody(c.Request, maxUploadPackRequestBytes)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	defer closeBody()

	c.Header("Content-Type", "application/x-git-upload-pack-result")
	c.Status(http.StatusOK)

	args := baseGitArgs(repo.Dir)
	args = append(args, "upload-pack", "--stateless-rpc", repo.Dir)
	if err := runGitStreaming(ctx, args, gitProtocol, body, c.Writer); err != nil && ctx.Err() == nil {
		logger.Ctx(ctx).Warn("git_ctr: upload-pack failed",
			zap.Int64("repoId", repo.ID), zap.Error(err))
	}
}

func (g *Git) handleReceivePack(c *gin.Context, svc git_repo_svc.GitRepoSvc, repo *git_repo_svc.ResolvedRepo, accountID int64, gitProtocol string) {
	ctx := c.Request.Context()
	unlock, err := svc.LockPush(ctx, repo.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("git_ctr: acquire push lock failed",
			zap.Int64("repoId", repo.ID), zap.Error(err))
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	defer unlock()

	// 拿锁之后重读仓库：排队等锁期间前一次推送可能刚落定默认分支，或仓库已被停用 / 删除；
	// 默认分支保护必须按拿锁后的状态判断。
	repo, err = svc.ResolveRepoForGit(ctx, accountID, repo.ProjectSyncID)
	if errors.Is(err, git_repo_svc.ErrRepoNotFound) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if err != nil {
		logger.Ctx(ctx).Error("git_ctr: re-resolve repo after push lock failed",
			zap.Int64("accountId", accountID), zap.Error(err))
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	remaining, _, err := svc.RemainingQuota(ctx, accountID)
	if err != nil {
		logger.Ctx(ctx).Error("git_ctr: compute remaining quota failed",
			zap.Int64("accountId", accountID), zap.Error(err))
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}

	maxDecompressed := remaining + receivePackProtocolOverhead
	if maxDecompressed < receivePackProtocolOverhead {
		maxDecompressed = receivePackProtocolOverhead
	}
	body, closeBody, err := openRequestBody(c.Request, maxDecompressed)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	defer closeBody()

	// 在写出 200 响应前先解析命令列表（pkt-line 直到 0000）：
	// 1. 畸形输入直接答 400；
	// 2. 仅当本次推送涉及默认分支时才禁止强推与删除，放行特性分支的 amend/rebase 强推与删除。
	headerBytes, refs, err := readReceivePackCommands(body, maxReceivePackHeaderBytes)
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}

	c.Header("Content-Type", "application/x-git-receive-pack-result")
	c.Status(http.StatusOK)

	// 已无剩余配额时用 sideband channel 3 直接回报可读原因，不返回裸 500。
	if remaining <= 0 {
		writeSidebandError(c.Writer, "storage quota exceeded: repository push rejected\n")
		return
	}

	protectDefault := touchesDefaultBranch(refs, repo.DefaultBranch)
	args := receivePackArgs(repo.Dir, remaining, protectDefault)
	replayBody := io.MultiReader(bytes.NewReader(headerBytes), body)
	runErr := runGitStreaming(ctx, args, gitProtocol, replayBody, c.Writer)
	if runErr != nil && ctx.Err() == nil {
		logger.Ctx(ctx).Warn("git_ctr: receive-pack exited with error",
			zap.Int64("repoId", repo.ID), zap.Error(runErr))
	}

	// 推送后重算磁盘占用与默认分支（即便失败也重算一次，保证配额记账与磁盘一致）。
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := svc.RefreshAfterPush(refreshCtx, repo); err != nil {
		logger.Ctx(ctx).Warn("git_ctr: refresh repo metadata failed",
			zap.Int64("repoId", repo.ID), zap.Error(err))
	}
}

func receivePackArgs(repoDir string, maxInputSize int64, protectDefault bool) []string {
	deny := "false"
	if protectDefault {
		deny = "true"
	}
	args := baseGitArgs(repoDir)
	return append(args,
		// 禁止后台脱离式 gc，确保 gc 不会在推锁释放之后继续写仓库目录。
		"-c", "gc.autoDetach=false",
		"-c", "receive.fsckObjects=true",
		"-c", "receive.denyNonFastForwards="+deny,
		"-c", "receive.denyDeletes="+deny,
		"-c", "receive.maxInputSize="+strconv.FormatInt(maxInputSize, 10),
		// 一律按原包保存：默认 unpackLimit=100 时小推送会被拆成松散对象，增量全部还原成
		// 完整对象，磁盘占用可数十倍于 maxInputSize 限住的输入，配额就挡不住了。
		"-c", "receive.unpackLimit=1",
		"receive-pack", "--stateless-rpc", repoDir,
	)
}

// readReceivePackCommands 读取 receive-pack 请求头里的 pkt-line 命令列表（直到 0000），
// 原样保留已读字节以便完整重放给 git，并提取全部目标引用名。
func readReceivePackCommands(r io.Reader, maxBytes int) ([]byte, []string, error) {
	var (
		raw    bytes.Buffer
		refs   []string
		lenBuf [4]byte
	)
	for {
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return nil, nil, errMalformedReceivePack
		}
		if raw.Len()+4 > maxBytes {
			return nil, nil, errMalformedReceivePack
		}
		raw.Write(lenBuf[:])

		pktLen, ok := parsePktLen(lenBuf)
		if !ok {
			return nil, nil, errMalformedReceivePack
		}
		if pktLen == 0 {
			return raw.Bytes(), refs, nil
		}
		if pktLen < 4 || pktLen > maxPktLineBytes {
			return nil, nil, errMalformedReceivePack
		}
		payloadLen := pktLen - 4
		if raw.Len()+payloadLen > maxBytes {
			return nil, nil, errMalformedReceivePack
		}
		payload := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return nil, nil, errMalformedReceivePack
		}
		raw.Write(payload)

		// 浅克隆推送会先列出 "shallow <oid>" 边界，它们不是 ref 更新。
		if oid, isShallow := strings.CutPrefix(strings.TrimSuffix(string(payload), "\n"), "shallow "); isShallow && isGitOID(oid) {
			continue
		}
		ref, ok := parseReceiveCommandRef(payload)
		if !ok {
			return nil, nil, errMalformedReceivePack
		}
		refs = append(refs, ref)
	}
}

func parsePktLen(b [4]byte) (int, bool) {
	v := 0
	for _, c := range b {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= int(c - '0')
		case c >= 'a' && c <= 'f':
			v |= int(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= int(c-'A') + 10
		default:
			return 0, false
		}
	}
	return v, true
}

func parseReceiveCommandRef(payload []byte) (string, bool) {
	if nul := bytes.IndexByte(payload, 0); nul >= 0 {
		payload = payload[:nul]
	}
	line := strings.TrimSuffix(string(payload), "\n")
	parts := strings.Split(line, " ")
	if len(parts) != 3 {
		return "", false
	}
	if !isGitOID(parts[0]) || !isGitOID(parts[1]) || parts[2] == "" {
		return "", false
	}
	return parts[2], true
}

func isGitOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func touchesDefaultBranch(refs []string, defaultBranch string) bool {
	if defaultBranch == "" {
		return false
	}
	target := "refs/heads/" + defaultBranch
	for _, ref := range refs {
		if ref == target {
			return true
		}
	}
	return false
}

func baseGitArgs(repoDir string) []string {
	return []string{
		"-c", "safe.directory=" + repoDir,
		"-c", "core.hooksPath=/dev/null",
		"-c", "transfer.hideRefs=refs/agentre/",
		"-c", "uploadpack.allowAnySHA1InWant=false",
	}
}

func runGitStreaming(ctx context.Context, args []string, gitProtocol string, stdin io.Reader, dst http.ResponseWriter) error {
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // 参数均由服务端严格构造
	cmd.WaitDelay = gitProcessWaitDelay
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=/tmp",
		"TMPDIR=/tmp",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	if gitProtocol != "" {
		env = append(env, "GIT_PROTOCOL="+gitProtocol)
	}
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.Stdout = &flushingWriter{w: dst}
	var stderr limitedBuffer
	stderr.limit = maxStderrCaptureBytes
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.buf.String()); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

type flushingWriter struct {
	w http.ResponseWriter
}

func (f *flushingWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if flusher, ok := f.w.(http.Flusher); ok {
		flusher.Flush()
	}
	return n, err
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	remain := l.limit - l.buf.Len()
	if remain > 0 {
		if len(p) > remain {
			l.buf.Write(p[:remain])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func openRequestBody(r *http.Request, maxDecompressed int64) (io.Reader, func(), error) {
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, func() {}, err
		}
		return io.LimitReader(gz, maxDecompressed), func() { _ = gz.Close() }, nil
	}
	return io.LimitReader(r.Body, maxDecompressed), func() {}, nil
}

func parseGitPath(rest string) (projectSyncID, action string, ok bool) {
	trimmed := strings.TrimPrefix(rest, "/")
	slash := strings.IndexByte(trimmed, '/')
	if slash <= 0 {
		return "", "", false
	}
	repoPart := trimmed[:slash]
	action = trimmed[slash+1:]
	if !strings.HasSuffix(repoPart, ".git") || action == "" {
		return "", "", false
	}
	projectSyncID = strings.TrimSuffix(repoPart, ".git")
	if projectSyncID == "" || strings.Contains(projectSyncID, "..") || strings.ContainsAny(projectSyncID, `/\`) {
		return "", "", false
	}
	return projectSyncID, action, true
}

func isDumbGitSubpath(action string) bool {
	return action == "HEAD" || action == "objects/info/packs" ||
		strings.HasPrefix(action, "objects/") || action == "info/packs"
}

func parseBasicPassword(header string) (string, bool) {
	if !strings.HasPrefix(header, "Basic ") {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(header[len("Basic "):]))
	if err != nil {
		return "", false
	}
	_, password, ok := strings.Cut(string(raw), ":")
	if !ok || password == "" {
		return "", false
	}
	return password, true
}

func validateGitProtocol(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 64 {
		return "", false
	}
	for _, token := range strings.Split(raw, ":") {
		if !gitProtocolTokenPattern.MatchString(token) {
			return "", false
		}
	}
	return raw, true
}

func pktLine(s string) string {
	return fmt.Sprintf("%04x%s", len(s)+4, s)
}

func writeSidebandError(w http.ResponseWriter, msg string) {
	_, _ = io.WriteString(w, pktLine("\x03"+msg)+"0000")
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func abortUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", `Basic realm="agentre"`)
	c.AbortWithStatus(http.StatusUnauthorized)
}

func setNoCacheHeaders(h http.Header) {
	h.Set("Expires", "Fri, 01 Jan 1980 00:00:00 GMT")
	h.Set("Pragma", "no-cache")
	h.Set("Cache-Control", "no-cache, max-age=0, must-revalidate")
}
