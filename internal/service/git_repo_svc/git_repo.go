// Package git_repo_svc 管理账号托管的 git 裸仓库、短期 git 凭据、配额与跨副本推锁。
package git_repo_svc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

var (
	// ErrGitUnauthorized 表示 git smart HTTP 凭据缺失、无效、过期或所属账号/设备已停用。
	ErrGitUnauthorized = errors.New("git unauthorized")
	// ErrGitForbidden 表示个人令牌有效但缺少所需的 git:read / git:write 范围。
	ErrGitForbidden = errors.New("git forbidden")
	// ErrRepoNotFound 表示仓库不存在、不属于当前账号或已停用托管。
	ErrRepoNotFound = errors.New("git repo not found")
)

const (
	uniqueKeyUserProject  = "uk_git_repos_user_project"
	maxUpstreamURLBytes   = 1024
	maxUpstreamTokenBytes = 1000
)

// RepoView 是仓库列表与启用答复的领域视图。
type RepoView struct {
	ProjectSyncID     string
	URL               string
	UpstreamURL       string
	UpstreamTokenSet  bool
	DefaultBranch     string
	SizeBytes         int64
	QuotaBytes        int64
	LastSyncAt        int64
	LastSyncOk        bool
	LastSyncError     string
	LastSyncErrorCode string
	UpstreamState     string
	Empty             bool
	Enabled           bool
}

// EnableInput 是启用或更新托管仓库上游配置时的输入。
// UpstreamToken 为 nil 表示保留已存令牌；指向空串表示清除已存令牌。
type EnableInput struct {
	UpstreamURL   string
	UpstreamToken *string
}

// Credential 是签发给桌面端或 agentred 的短期 git 凭据（仅用于 /git/*）。
type Credential struct {
	Username  string
	Password  string
	ExpiresAt int64
}

// GitAuth 是 /git/* Basic 鉴权成功后的调用方身份。
type GitAuth struct {
	AccountID int64
	CanWrite  bool
}

// ResolvedRepo 是 /git/* 定位到的已启用仓库及其安全磁盘路径。
type ResolvedRepo struct {
	ID            int64
	UserID        int64
	ProjectSyncID string
	DefaultBranch string
	SizeBytes     int64
	Dir           string
}

// PATResolver 是解析个人令牌的窄接口，方便单测注入。
type PATResolver interface {
	ResolveBearer(ctx context.Context, token string) (*device_svc.Principal, error)
}

// Config 是构造 gitRepoSvc 的全部外部依赖。
type Config struct {
	DataDir              string
	PublicURL            string
	AllowPrivateUpstream bool
	Redis                *goredis.Client
	CredStore            CredStore
	Gate                 user_svc.AccountGate
	PAT                  PATResolver
	Locker               PushLocker
	UpstreamCipher       *providerkey.Cipher
	LookupIP             safefetch.LookupIPFunc
	SSLCAInfo            string
	SyncTimeout          time.Duration
	CloneTimeout         time.Duration
	SyncConcurrency      int
	Now                  func() int64
}

// GitRepoSvc 是 git 托管领域服务接口。
type GitRepoSvc interface {
	List(ctx context.Context, userID int64) ([]RepoView, error)
	Enable(ctx context.Context, userID int64, projectSyncID string, in EnableInput) (*RepoView, error)
	Disable(ctx context.Context, userID int64, projectSyncID string) error
	Delete(ctx context.Context, userID int64, projectSyncID string) error
	SyncUpstream(ctx context.Context, userID int64, projectSyncID string) (*RepoView, error)
	SyncAllUpstreams(ctx context.Context) error
	PushUpstream(ctx context.Context, userID int64, projectSyncID, base string) (*UpstreamPushStatus, error)
	Heads(ctx context.Context, userID int64, projectSyncID string) (*HeadsResult, error)
	Range(ctx context.Context, userID int64, projectSyncID, base, head string, direct bool) (*RangeResult, error)
	FileAt(ctx context.Context, userID int64, projectSyncID, commit, path string) (*FileResult, error)
	Merge(ctx context.Context, userID int64, projectSyncID string, in MergeInput) (*MergeResult, error)
	EnsureUpstreamTokens(ctx context.Context) error
	PurgeUserDir(ctx context.Context, userID int64) error
	IssueCredential(ctx context.Context, accountID, deviceID int64, deviceKind string) (*Credential, error)
	AuthenticateGit(ctx context.Context, password string, needWrite bool) (*GitAuth, error)
	ResolveRepoForGit(ctx context.Context, accountID int64, projectSyncID string) (*ResolvedRepo, error)
	QuotaUsage(ctx context.Context, accountID int64) (used int64, limit int64, err error)
	RemainingQuota(ctx context.Context, accountID int64) (remaining int64, quota int64, err error)
	RefreshAfterPush(ctx context.Context, repo *ResolvedRepo) error
	LockPush(ctx context.Context, repoID int64) (func(), error)
	LockAccountQuota(ctx context.Context, accountID int64) (func(), error)
	RepoDir(userID, repoID int64) string
	WaitBackground(ctx context.Context) error
	Stop(ctx context.Context)
}

var defaultSvc GitRepoSvc

func Default() GitRepoSvc       { return defaultSvc }
func SetDefault(s GitRepoSvc)   { defaultSvc = s }
func New(cfg Config) GitRepoSvc { return newService(cfg) }

type gitRepoSvc struct {
	dataDir              string
	publicURL            string
	allowPrivateUpstream bool
	creds                CredStore
	gate                 user_svc.AccountGate
	pat                  PATResolver
	locker               PushLocker
	cipher               *providerkey.Cipher
	lookupIP             safefetch.LookupIPFunc
	sslCAInfo            string
	syncTimeout          time.Duration
	cloneTimeout         time.Duration
	syncConcurrency      int
	now                  func() int64
	cloneMu              sync.Mutex
	cloning              map[int64]struct{}
	accountLocksMu       sync.Mutex
	accountLocks         map[int64]*sync.Mutex
	stopped              bool
	bgWg                 sync.WaitGroup
	bgStopCtx            context.Context
	bgCancel             context.CancelFunc
}

func newService(cfg Config) *gitRepoSvc {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = "data/git"
	}
	// git safe.directory 要求绝对路径，构造时一次性规范化。
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	now := cfg.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	creds := cfg.CredStore
	if creds == nil && cfg.Redis != nil {
		creds = newRedisCredStore(cfg.Redis)
	}
	locker := cfg.Locker
	if locker == nil && cfg.Redis != nil {
		locker = newRedisPushLocker(cfg.Redis)
	}
	syncTimeout := cfg.SyncTimeout
	if syncTimeout <= 0 {
		syncTimeout = defaultUpstreamSyncTimeout
	}
	cloneTimeout := cfg.CloneTimeout
	if cloneTimeout <= 0 {
		cloneTimeout = defaultUpstreamCloneTimeout
	}
	syncConcurrency := cfg.SyncConcurrency
	if syncConcurrency <= 0 {
		syncConcurrency = defaultUpstreamSyncConcurrency
	}
	bgStopCtx, bgCancel := context.WithCancel(context.Background())
	return &gitRepoSvc{
		dataDir:              dataDir,
		publicURL:            strings.TrimRight(strings.TrimSpace(cfg.PublicURL), "/"),
		allowPrivateUpstream: cfg.AllowPrivateUpstream,
		creds:                creds,
		gate:                 cfg.Gate,
		pat:                  cfg.PAT,
		locker:               locker,
		cipher:               cfg.UpstreamCipher,
		lookupIP:             cfg.LookupIP,
		sslCAInfo:            cfg.SSLCAInfo,
		syncTimeout:          syncTimeout,
		cloneTimeout:         cloneTimeout,
		syncConcurrency:      syncConcurrency,
		now:                  now,
		cloning:              make(map[int64]struct{}),
		accountLocks:         make(map[int64]*sync.Mutex),
		bgStopCtx:            bgStopCtx,
		bgCancel:             bgCancel,
	}
}

func (s *gitRepoSvc) upstreamCipher() *providerkey.Cipher {
	if s.cipher != nil {
		return s.cipher
	}
	return providerkey.DefaultGitUpstream()
}

func (s *gitRepoSvc) accountGate() user_svc.AccountGate {
	if s.gate != nil {
		return s.gate
	}
	return user_svc.Gate()
}

func (s *gitRepoSvc) patResolver() PATResolver {
	if s.pat != nil {
		return s.pat
	}
	return personal_token_svc.Default()
}

// RepoDir 仅由整数 userID 与 repoID 拼出裸仓库路径，绝不拼接请求文本。
func (s *gitRepoSvc) RepoDir(userID, repoID int64) string {
	return filepath.Join(s.userDir(userID), strconv.FormatInt(repoID, 10)+".git")
}

func (s *gitRepoSvc) userDir(userID int64) string {
	return filepath.Join(s.dataDir, strconv.FormatInt(userID, 10))
}

func (s *gitRepoSvc) repoURL(projectSyncID string) string {
	if s.publicURL == "" {
		return "/git/" + projectSyncID + ".git"
	}
	return s.publicURL + "/git/" + projectSyncID + ".git"
}

func (s *gitRepoSvc) toView(row *git_repo_entity.GitRepo) RepoView {
	syncErr := row.LastSyncErrorDetail
	if syncErr == "" {
		syncErr = row.LastSyncErrorCode
	}
	return RepoView{
		ProjectSyncID:     row.ProjectSyncID,
		URL:               s.repoURL(row.ProjectSyncID),
		UpstreamURL:       row.UpstreamURL,
		UpstreamTokenSet:  row.UpstreamTokenEnc != "",
		DefaultBranch:     row.DefaultBranch,
		SizeBytes:         row.SizeBytes,
		QuotaBytes:        runtimesettings.Current().GitQuotaBytes,
		LastSyncAt:        row.LastSyncAt,
		LastSyncOk:        row.LastSyncOk,
		LastSyncError:     syncErr,
		LastSyncErrorCode: row.LastSyncErrorCode,
		UpstreamState:     row.UpstreamState,
		Empty:             row.DefaultBranch == "",
		Enabled:           row.IsEnabled(),
	}
}

func (s *gitRepoSvc) List(ctx context.Context, userID int64) ([]RepoView, error) {
	rows, err := git_repo_repo.GitRepo().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]RepoView, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.toView(row))
	}
	return out, nil
}

func (s *gitRepoSvc) Enable(ctx context.Context, userID int64, projectSyncID string, in EnableInput) (*RepoView, error) {
	projectSyncID = strings.TrimSpace(projectSyncID)
	if projectSyncID == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	upstreamURL := strings.TrimSpace(in.UpstreamURL)
	if len(upstreamURL) > maxUpstreamURLBytes {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if in.UpstreamToken != nil && len(*in.UpstreamToken) > maxUpstreamTokenBytes {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if upstreamURL == "" && in.UpstreamToken != nil && *in.UpstreamToken != "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if upstreamURL != "" {
		pinned, err := safefetch.Resolve(ctx, upstreamURL, s.allowPrivateUpstream, s.lookupIP)
		if err != nil {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		if len(pinned.URL) > maxUpstreamURLBytes {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		upstreamURL = pinned.URL
	}

	// 项目必须存在、未删除且属于当前账号。
	proj, err := sync_repo.SyncObject().Find(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if proj == nil || proj.DeletedAt != 0 || proj.Kind != syncwire.KindProject {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}

	now := s.now()
	existing, err := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return s.enableExisting(ctx, userID, existing, upstreamURL, in.UpstreamToken, now)
	}

	tokenEnc, err := s.resolveUpstreamTokenEnc(userID, projectSyncID, "", "", upstreamURL, in.UpstreamToken)
	if err != nil {
		return nil, err
	}
	initialState := git_repo_entity.UpstreamStateNone
	if upstreamURL != "" {
		initialState = git_repo_entity.UpstreamStateCloning
	}

	row := &git_repo_entity.GitRepo{
		UserID:           userID,
		ProjectSyncID:    projectSyncID,
		UpstreamURL:      upstreamURL,
		UpstreamTokenEnc: tokenEnc,
		UpstreamState:    initialState,
		Status:           git_repo_entity.StatusEnabled,
		Createtime:       now,
		Updatetime:       now,
	}
	if err := git_repo_repo.GitRepo().Create(ctx, row); err != nil {
		// 并发首次启用撞上唯一键时，败者回查并复用胜者建好的仓库。
		if dberr.IsDuplicateKey(err, uniqueKeyUserProject) {
			winner, findErr := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
			if findErr != nil {
				return nil, findErr
			}
			if winner != nil {
				return s.enableExisting(ctx, userID, winner, upstreamURL, in.UpstreamToken, now)
			}
		}
		return nil, err
	}
	if err := s.ensureBareRepo(ctx, userID, row.ID); err != nil {
		// 磁盘初始化失败时回收刚建好的元数据行，避免留下悬空记录。
		_, _ = git_repo_repo.GitRepo().Delete(ctx, row.ID)
		return nil, err
	}
	if row.UpstreamURL != "" {
		// 首次克隆（默认分支为空）在受追踪的后台协程中异步执行，Enable 立即返回 cloning。
		s.startFirstClone(ctx, row.ID)
	}
	v := s.toView(row)
	return &v, nil
}

func (s *gitRepoSvc) enableExisting(
	ctx context.Context,
	userID int64,
	existing *git_repo_entity.GitRepo,
	upstreamURL string,
	upstreamToken *string,
	now int64,
) (*RepoView, error) {
	if !existing.IsEnabled() {
		if err := git_repo_repo.GitRepo().UpdateStatus(ctx, existing.ID, git_repo_entity.StatusEnabled, now); err != nil {
			return nil, err
		}
		existing.Status = git_repo_entity.StatusEnabled
		existing.Updatetime = now
	}
	if err := s.ensureBareRepo(ctx, userID, existing.ID); err != nil {
		return nil, err
	}

	tokenEnc, err := s.resolveUpstreamTokenEnc(userID, existing.ProjectSyncID, existing.UpstreamURL, existing.UpstreamTokenEnc, upstreamURL, upstreamToken)
	if err != nil {
		return nil, err
	}
	upstreamChanged := upstreamURL != existing.UpstreamURL || tokenEnc != existing.UpstreamTokenEnc
	needMarkCloning := upstreamURL != "" && existing.DefaultBranch == "" && existing.UpstreamState != git_repo_entity.UpstreamStateCloning
	if upstreamChanged || needMarkCloning {
		nextState := git_repo_entity.UpstreamStateNone
		if upstreamURL != "" {
			if existing.DefaultBranch == "" {
				nextState = git_repo_entity.UpstreamStateCloning
			} else if existing.UpstreamState == git_repo_entity.UpstreamStatePendingPush && sameUpstreamHost(existing.UpstreamURL, upstreamURL) {
				nextState = git_repo_entity.UpstreamStatePendingPush
			} else {
				nextState = git_repo_entity.UpstreamStateOK
			}
		}
		if err := git_repo_repo.GitRepo().UpdateUpstreamConfig(ctx, existing.ID, upstreamURL, tokenEnc, nextState, now); err != nil {
			return nil, err
		}
		existing.UpstreamURL = upstreamURL
		existing.UpstreamTokenEnc = tokenEnc
		existing.UpstreamState = nextState
		existing.Updatetime = now
		if upstreamURL == "" {
			existing.LastSyncAt = 0
			existing.LastSyncOk = false
			existing.LastSyncErrorCode = ""
			existing.LastSyncErrorDetail = ""
			existing.PendingPushBranch = ""
		} else if nextState != git_repo_entity.UpstreamStatePendingPush {
			existing.PendingPushBranch = ""
		}
	}
	if existing.UpstreamURL != "" {
		if existing.DefaultBranch == "" {
			s.startFirstClone(ctx, existing.ID)
		} else if upstreamChanged {
			s.syncBestEffortOnEnable(ctx, existing)
		}
	}
	v := s.toView(existing)
	return &v, nil
}

// resolveUpstreamTokenEnc 按契约 C5 解析更新后的密文令牌：
// - 未传（nil）：同主机保留原密文，换主机或清空上游则丢弃原令牌；
// - 显式空串（""）：清除令牌；
// - 非空明文：使用 PurposeGitUpstreamToken 子密钥加密。
func (s *gitRepoSvc) resolveUpstreamTokenEnc(
	userID int64,
	projectSyncID string,
	prevURL, prevEnc, newURL string,
	newToken *string,
) (string, error) {
	if newURL == "" {
		return "", nil
	}
	if newToken == nil {
		if sameUpstreamHost(prevURL, newURL) {
			return prevEnc, nil
		}
		return "", nil
	}
	if *newToken == "" {
		return "", nil
	}
	cipher := s.upstreamCipher()
	if cipher == nil {
		return "", providerkey.ErrNotConfigured
	}
	return cipher.Seal(providerkey.Ref{UserID: userID, SyncID: projectSyncID}, *newToken)
}

func (s *gitRepoSvc) syncBestEffortOnEnable(ctx context.Context, row *git_repo_entity.GitRepo) {
	unlock, err := s.LockPush(ctx, row.ID)
	if err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: lock failed on enable sync",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	defer unlock()

	reloaded, err := s.reloadRepoUnderLock(ctx, row.ID, true)
	if err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: reload failed on enable sync",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	if reloaded == nil {
		return
	}
	_ = s.syncLocked(ctx, reloaded)
	*row = *reloaded
}

func (s *gitRepoSvc) Disable(ctx context.Context, userID int64, projectSyncID string) error {
	row, err := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
	if err != nil {
		return err
	}
	if row == nil {
		return i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if row.IsDisabled() {
		return nil
	}
	return git_repo_repo.GitRepo().UpdateStatus(ctx, row.ID, git_repo_entity.StatusDisabled, s.now())
}

func (s *gitRepoSvc) Delete(ctx context.Context, userID int64, projectSyncID string) error {
	row, err := git_repo_repo.GitRepo().FindByProject(ctx, userID, projectSyncID)
	if err != nil {
		return err
	}
	if row == nil {
		return i18n.NewNotFoundError(ctx, code.NotFound)
	}
	unlock, err := s.LockPush(ctx, row.ID)
	if err != nil {
		return err
	}
	defer unlock()

	if _, err := git_repo_repo.GitRepo().Delete(ctx, row.ID); err != nil {
		return err
	}
	if err := os.RemoveAll(s.RepoDir(userID, row.ID)); err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc.Delete: remove repo dir failed",
			zap.Int64("userId", userID), zap.Int64("repoId", row.ID), zap.Error(err))
		return err
	}
	return nil
}

func (s *gitRepoSvc) PurgeUserDir(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return nil
	}
	if err := os.RemoveAll(s.userDir(userID)); err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc.PurgeUserDir: remove user git dir failed",
			zap.Int64("userId", userID), zap.Error(err))
		return err
	}
	return nil
}

func (s *gitRepoSvc) ResolveRepoForGit(ctx context.Context, accountID int64, projectSyncID string) (*ResolvedRepo, error) {
	if accountID <= 0 || projectSyncID == "" {
		return nil, ErrRepoNotFound
	}
	row, err := git_repo_repo.GitRepo().FindByProject(ctx, accountID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if row == nil || !row.IsEnabled() {
		return nil, ErrRepoNotFound
	}
	return &ResolvedRepo{
		ID:            row.ID,
		UserID:        row.UserID,
		ProjectSyncID: row.ProjectSyncID,
		DefaultBranch: row.DefaultBranch,
		SizeBytes:     row.SizeBytes,
		Dir:           s.RepoDir(row.UserID, row.ID),
	}, nil
}

// QuotaUsage 返回账号当前合并存储占用（托管 git 仓库 + 审阅附件）与配额上限，
// 全站推送预检、附件上传预检与后台用量统一沿用这一口径。
func (s *gitRepoSvc) QuotaUsage(ctx context.Context, accountID int64) (int64, int64, error) {
	quota := runtimesettings.Current().GitQuotaBytes
	gitUsed, err := git_repo_repo.GitRepo().SumSizeByUser(ctx, accountID)
	if err != nil {
		return 0, quota, err
	}
	var attUsed int64
	if attUsage := attachment_repo.Usage(); attUsage != nil {
		attUsed, err = attUsage.SumSizeByAccount(ctx, accountID)
		if err != nil {
			return 0, quota, err
		}
	}
	return gitUsed + attUsed, quota, nil
}

func (s *gitRepoSvc) RemainingQuota(ctx context.Context, accountID int64) (int64, int64, error) {
	used, quota, err := s.QuotaUsage(ctx, accountID)
	if err != nil {
		return 0, quota, err
	}
	rem := quota - used
	if rem < 0 {
		rem = 0
	}
	return rem, quota, nil
}

func (s *gitRepoSvc) RefreshAfterPush(ctx context.Context, repo *ResolvedRepo) error {
	sizeBytes, err := dirSizeBytes(repo.Dir)
	if err != nil {
		return err
	}
	branch := s.detectDefaultBranch(ctx, repo.Dir, repo.DefaultBranch)
	return git_repo_repo.GitRepo().UpdateSizeAndBranch(ctx, repo.ID, sizeBytes, branch, s.now())
}

// ensureBareRepo 以「临时目录初始化 + 原子重命名」的方式建出裸仓库，崩溃不留半成品目录。
func (s *gitRepoSvc) ensureBareRepo(ctx context.Context, userID, repoID int64) error {
	target := s.RepoDir(userID, repoID)
	if _, err := os.Stat(filepath.Join(target, "HEAD")); err == nil {
		return nil
	}
	parent := s.userDir(userID)
	if err := os.MkdirAll(parent, 0o750); err != nil {
		return fmt.Errorf("git_repo_svc: mkdir user dir: %w", err)
	}
	tmpDir, err := os.MkdirTemp(parent, ".tmp-init-*")
	if err != nil {
		return fmt.Errorf("git_repo_svc: mktemp: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	cmd := exec.CommandContext(ctx, "git", "init", "--bare", "--quiet", tmpDir) //nolint:gosec // 参数均由服务端构造
	cmd.Env = cleanGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git_repo_svc: git init --bare: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	// 托管裸仓库禁止任何 hook。
	_ = os.RemoveAll(filepath.Join(tmpDir, "hooks"))

	if err := os.Rename(tmpDir, target); err != nil {
		if _, statErr := os.Stat(filepath.Join(target, "HEAD")); statErr == nil {
			return nil
		}
		return fmt.Errorf("git_repo_svc: rename bare repo: %w", err)
	}
	cleanup = false
	return nil
}

func (s *gitRepoSvc) detectDefaultBranch(ctx context.Context, dir, current string) string {
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir,
		// lstrip=2 而不是 short：分支与标签同名时 short 会写成 heads/<name>。
		"for-each-ref", "--format=%(refname:lstrip=2)", "refs/heads") //nolint:gosec // dir 为服务端整数路径
	cmd.Env = cleanGitEnv()
	out, err := cmd.Output()
	if err != nil {
		return current
	}
	var branches []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		// 存不进 default_branch 列的超长分支名不能当默认分支：写入失败会连同 size_bytes 一起丢。
		if line = strings.TrimSpace(line); line != "" && storableBranchName(line) {
			branches = append(branches, line)
		}
	}
	if len(branches) == 0 {
		return ""
	}
	sort.Strings(branches)
	chosen := ""
	if current != "" {
		for _, b := range branches {
			if b == current {
				chosen = current
				break
			}
		}
	}
	if chosen == "" {
		for _, pref := range []string{"main", "master"} {
			for _, b := range branches {
				if b == pref {
					chosen = pref
					break
				}
			}
			if chosen != "" {
				break
			}
		}
	}
	if chosen == "" {
		chosen = branches[0]
	}
	// 让裸仓库 HEAD 指向实际存在的默认分支，clone 时无需额外指定分支。
	setHead := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir,
		"symbolic-ref", "HEAD", "refs/heads/"+chosen) //nolint:gosec // chosen 来自 git 自己的 refs/heads
	setHead.Env = cleanGitEnv()
	var stderr bytes.Buffer
	setHead.Stderr = &stderr
	if err := setHead.Run(); err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: update HEAD failed",
			zap.String("branch", chosen), zap.Error(err))
	}
	return chosen
}

// maxBranchNameRunes 与 git_repos.default_branch / pending_push_branch 的 varchar(255) 一致。
const maxBranchNameRunes = 255

func storableBranchName(name string) bool {
	return utf8.RuneCountInString(name) <= maxBranchNameRunes
}

// isPlainBranchName 判断 name 是否是一个合法的分支名本身（不是 main~1 / main^ 这类修订表达式）。
func isPlainBranchName(ctx context.Context, name string) bool {
	if name == "" || strings.HasPrefix(name, "-") || !storableBranchName(name) {
		return false
	}
	cmd := exec.CommandContext(ctx, "git", "check-ref-format", "refs/heads/"+name) //nolint:gosec // 只做格式校验，不触碰仓库
	cmd.Env = cleanGitEnv()
	return cmd.Run() == nil
}

func dirSizeBytes(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != root && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func cleanGitEnv() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=/tmp",
		"TMPDIR=/tmp",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	}
	return env
}
