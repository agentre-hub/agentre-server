package git_repo_svc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/agentre-hub/agentre/pkg/gitkit"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/safefetch"
	"github.com/agentre-hub/agentre-server/internal/repository/git_repo_repo"
)

const (
	// 上游推回状态（契约 C5）。
	UpstreamResultNone   = "none"
	UpstreamResultOK     = "ok"
	UpstreamResultFailed = "failed"

	// 上游失败分类码（契约 C5）。
	UpstreamErrDiverged   = "diverged"
	UpstreamErrAuthFailed = "auth_failed"
	UpstreamErrNetwork    = "network"
	UpstreamErrRejected   = "rejected"

	defaultUpstreamSyncTimeout     = 5 * time.Minute
	defaultUpstreamCloneTimeout    = 15 * time.Minute
	defaultUpstreamSyncConcurrency = 4
	upstreamScanBatch              = 100
	statusWriteTimeout             = 10 * time.Second
)

// detachedWriteCtx 派生脱离调用方取消与超时的写库上下文，保留日志与追踪值，
// 确保上游操作超时或请求中途断开后仍能落库状态（如 failed / pending_push）。
func detachedWriteCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), statusWriteTimeout)
}

// reloadRepoUnderLock 在已持有仓库锁后按主键重读最新元数据；
// 若等待锁期间仓库被删除、停用，或在 requireUpstream 为真时被移除上游，返回 (nil, nil) 静默停止。
func (s *gitRepoSvc) reloadRepoUnderLock(ctx context.Context, repoID int64, requireUpstream bool) (*git_repo_entity.GitRepo, error) {
	row, err := git_repo_repo.GitRepo().Find(ctx, repoID)
	if err != nil {
		return nil, err
	}
	if row == nil || !row.IsEnabled() {
		return nil, nil
	}
	if requireUpstream && row.UpstreamURL == "" {
		return nil, nil
	}
	return row, nil
}

func (s *gitRepoSvc) timeoutForSync(row *git_repo_entity.GitRepo) time.Duration {
	if row != nil && row.DefaultBranch == "" {
		return s.cloneTimeout
	}
	return s.syncTimeout
}

// WaitBackground 等待全部已启动的后台首次克隆协程退出，供测试与关机流程同步等待。
func (s *gitRepoSvc) WaitBackground(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.bgWg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop 取消正在执行的后台克隆并等待其收尾，不再接收新的后台克隆任务。
func (s *gitRepoSvc) Stop(ctx context.Context) {
	s.cloneMu.Lock()
	s.stopped = true
	s.cloneMu.Unlock()
	s.bgCancel()
	_ = s.WaitBackground(ctx)
}

// startFirstClone 在受追踪的后台协程中启动首次克隆（每个仓库同一时间最多运行一个）。
// 协程脱离调用方请求上下文，使用独立的 15 分钟克隆超时，并响应服务 Stop 信号。
func (s *gitRepoSvc) startFirstClone(ctx context.Context, repoID int64) bool {
	s.cloneMu.Lock()
	if s.stopped {
		s.cloneMu.Unlock()
		return false
	}
	if _, running := s.cloning[repoID]; running {
		s.cloneMu.Unlock()
		return false
	}
	s.cloning[repoID] = struct{}{}
	s.bgWg.Add(1)
	s.cloneMu.Unlock()

	go func() {
		defer s.bgWg.Done()
		defer func() {
			s.cloneMu.Lock()
			delete(s.cloning, repoID)
			s.cloneMu.Unlock()
		}()
		cloneCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cloneTimeout)
		stopCancel := context.AfterFunc(s.bgStopCtx, cancel)
		defer func() {
			stopCancel()
			cancel()
		}()
		s.runFirstClone(cloneCtx, repoID)
	}()
	return true
}

func (s *gitRepoSvc) runFirstClone(ctx context.Context, repoID int64) {
	unlock, err := s.LockPush(ctx, repoID)
	if err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: first clone lock failed",
			zap.Int64("repoId", repoID), zap.Error(err))
		return
	}
	defer unlock()

	row, err := s.reloadRepoUnderLock(ctx, repoID, true)
	if err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: first clone reload failed",
			zap.Int64("repoId", repoID), zap.Error(err))
		return
	}
	if row == nil {
		return
	}
	if err := s.syncLocked(ctx, row); err != nil {
		logger.Ctx(ctx).Warn("git_repo_svc: first clone failed",
			zap.Int64("userId", row.UserID),
			zap.Int64("repoId", row.ID),
			zap.String("errorCode", row.LastSyncErrorCode))
	}
}

func (s *gitRepoSvc) extraGitConfigs() []gitConfigPair {
	var out []gitConfigPair
	if s.sslCAInfo != "" {
		out = append(out, gitConfigPair{Key: "http.sslCAInfo", Value: s.sslCAInfo})
	}
	return out
}

func (s *gitRepoSvc) decryptUpstreamToken(row *git_repo_entity.GitRepo) (string, error) {
	if row.UpstreamTokenEnc == "" {
		return "", nil
	}
	cipher := s.upstreamCipher()
	if cipher == nil {
		return "", providerkey.ErrNotConfigured
	}
	return cipher.Open(providerkey.Ref{UserID: row.UserID, SyncID: row.ProjectSyncID}, row.UpstreamTokenEnc)
}

func (s *gitRepoSvc) SyncUpstream(ctx context.Context, userID int64, projectSyncID string) (*RepoView, error) {
	row, err := s.requireEnabledRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if row.UpstreamURL == "" {
		v := s.toView(row)
		return &v, nil
	}
	if row.DefaultBranch == "" {
		if row.UpstreamState != git_repo_entity.UpstreamStateCloning {
			now := s.now()
			if err := git_repo_repo.GitRepo().UpdateUpstreamConfig(ctx, row.ID, row.UpstreamURL, row.UpstreamTokenEnc, git_repo_entity.UpstreamStateCloning, now); err != nil {
				return nil, err
			}
			row.UpstreamState = git_repo_entity.UpstreamStateCloning
			row.Updatetime = now
		}
		s.startFirstClone(ctx, row.ID)
		v := s.toView(row)
		return &v, nil
	}

	unlock, err := s.LockPush(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	reloaded, err := s.reloadRepoUnderLock(ctx, row.ID, false)
	if err != nil {
		return nil, err
	}
	if reloaded == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if reloaded.UpstreamURL == "" {
		v := s.toView(reloaded)
		return &v, nil
	}
	if reloaded.DefaultBranch == "" {
		if reloaded.UpstreamState != git_repo_entity.UpstreamStateCloning {
			now := s.now()
			if err := git_repo_repo.GitRepo().UpdateUpstreamConfig(ctx, reloaded.ID, reloaded.UpstreamURL, reloaded.UpstreamTokenEnc, git_repo_entity.UpstreamStateCloning, now); err != nil {
				return nil, err
			}
			reloaded.UpstreamState = git_repo_entity.UpstreamStateCloning
			reloaded.Updatetime = now
		}
		s.startFirstClone(ctx, reloaded.ID)
		v := s.toView(reloaded)
		return &v, nil
	}

	_ = s.syncLocked(ctx, reloaded)
	v := s.toView(reloaded)
	return &v, nil
}

// SyncAllUpstreams 遍历全部已启用且配置了上游的托管仓库：
// 尚未完成首次克隆（默认分支为空）的仓库派发到后台协程独立执行（15 分钟超时），不阻塞本轮其余仓库；
// 已克隆过的仓库以有界并发与 5 分钟单仓超时逐一增量拉取基线分支。
func (s *gitRepoSvc) SyncAllUpstreams(ctx context.Context) error {
	var rows []*git_repo_entity.GitRepo
	var afterID int64
	for {
		page, err := git_repo_repo.GitRepo().ListEnabledWithUpstream(ctx, afterID, upstreamScanBatch)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		rows = append(rows, page...)
		afterID = page[len(page)-1].ID
		if len(page) < upstreamScanBatch {
			break
		}
	}
	if len(rows) == 0 {
		return nil
	}

	var incremental []*git_repo_entity.GitRepo
	for _, r := range rows {
		if r.DefaultBranch == "" {
			// 首次克隆耗时可能远超单轮定时任务窗口，转后台执行以免饿死其余仓库。
			s.startFirstClone(ctx, r.ID)
			continue
		}
		incremental = append(incremental, r)
	}
	if len(incremental) == 0 {
		return nil
	}

	workers := s.syncConcurrency
	if workers > len(incremental) {
		workers = len(incremental)
	}
	jobs := make(chan *git_repo_entity.GitRepo, len(incremental))
	for _, r := range incremental {
		jobs <- r
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for row := range jobs {
				if ctx.Err() != nil {
					return
				}
				s.syncOneScheduled(ctx, row)
			}
		}()
	}
	wg.Wait()
	return nil
}

func (s *gitRepoSvc) syncOneScheduled(ctx context.Context, row *git_repo_entity.GitRepo) {
	repoCtx, cancel := context.WithTimeout(ctx, s.syncTimeout)
	defer cancel()

	unlock, err := s.LockPush(repoCtx, row.ID)
	if err != nil {
		logger.Ctx(repoCtx).Warn("git_repo_svc: scheduled sync lock failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	defer unlock()

	reloaded, err := s.reloadRepoUnderLock(repoCtx, row.ID, true)
	if err != nil {
		logger.Ctx(repoCtx).Warn("git_repo_svc: scheduled sync reload failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	if reloaded == nil {
		return
	}
	if reloaded.DefaultBranch == "" {
		s.startFirstClone(ctx, reloaded.ID)
		return
	}

	if err := s.syncLocked(repoCtx, reloaded); err != nil {
		logger.Ctx(repoCtx).Warn("git_repo_svc: scheduled upstream sync failed",
			zap.Int64("userId", reloaded.UserID),
			zap.Int64("repoId", reloaded.ID),
			zap.String("errorCode", reloaded.LastSyncErrorCode))
	}
}

// syncLocked 在已持有仓库锁的前提下，只拉取基线分支并尝试快进。
// 绝不 force-update；若存在待推合并且托管基线领先上游，则不视为错误。
func (s *gitRepoSvc) syncLocked(ctx context.Context, row *git_repo_entity.GitRepo) error {
	syncCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		syncCtx, cancel = context.WithTimeout(ctx, s.timeoutForSync(row))
		defer cancel()
	}

	now := s.now()
	pinned, err := safefetch.Resolve(syncCtx, row.UpstreamURL, s.allowPrivateUpstream, s.lookupIP)
	if err != nil {
		errCode := UpstreamErrNetwork
		detail := "upstream address validation failed"
		if errors.Is(err, safefetch.ErrAddressBlocked) {
			errCode = UpstreamErrRejected
			detail = "private upstream address blocked"
		} else if errors.Is(err, safefetch.ErrInvalidURL) {
			errCode = UpstreamErrRejected
			detail = "invalid upstream url"
		}
		s.recordSyncFailure(ctx, row, now, errCode, detail)
		return err
	}

	token, err := s.decryptUpstreamToken(row)
	if err != nil {
		s.recordSyncFailure(ctx, row, now, UpstreamErrAuthFailed, "stored upstream token cannot be decrypted")
		return err
	}

	// 拉取前先检查配额（托管仓库 + 附件合计），超额时直接拒绝，不向磁盘继续写入。
	used, quota, qErr := s.QuotaUsage(syncCtx, row.UserID)
	if qErr != nil {
		return qErr
	}
	if quota > 0 && used >= quota {
		s.recordSyncFailure(ctx, row, now, UpstreamErrRejected, "git storage quota exceeded")
		return errors.New("git storage quota exceeded")
	}

	var cred *gitkit.Credential
	if token != "" {
		cred = &gitkit.Credential{Username: upstreamAuthUsername, Password: token}
	}
	pinnedEnv := pinnedGitEnv(pinned, s.extraGitConfigs())

	branch := row.DefaultBranch
	if branch == "" {
		discovered, dErr := discoverUpstreamDefaultBranch(syncCtx, pinned.URL, pinnedEnv, cred)
		if dErr != nil {
			errCode, detail := classifyUpstreamError(dErr, token)
			s.recordSyncFailure(ctx, row, now, errCode, detail)
			return dErr
		}
		if discovered == "" {
			// 上游本身为空仓库：同步视为成功，仓库保持空态。
			s.recordSyncSuccess(ctx, row, now, git_repo_entity.UpstreamStateOK, "")
			return nil
		}
		if !storableBranchName(discovered) {
			s.recordSyncFailure(ctx, row, now, UpstreamErrRejected, "upstream default branch name is too long")
			return errors.New("upstream default branch name is too long")
		}
		branch = discovered
	}

	repoDir := s.RepoDir(row.UserID, row.ID)
	tmpRef, err := newTempUpstreamRef()
	if err != nil {
		return err
	}
	defer deleteBareRef(repoDir, tmpRef)

	kit := s.bareKitRepo(row, pinnedEnv)
	fetchSpec := fmt.Sprintf("+refs/heads/%s:%s", branch, tmpRef)
	if err := kit.Fetch(syncCtx, pinned.URL, []string{fetchSpec}, cred); err != nil {
		errCode, detail := classifyUpstreamError(err, token)
		s.recordSyncFailure(ctx, row, now, errCode, detail)
		return err
	}

	// 配额同样覆盖从上游拉取下来的对象体积。
	newRepoSize, err := dirSizeBytes(repoDir)
	if err != nil {
		return err
	}
	if quota > 0 {
		// 与拉取前检查、推送、附件上传同一口径：托管仓库 + 附件合计。
		used, _, qErr := s.QuotaUsage(syncCtx, row.UserID)
		if qErr != nil {
			return qErr
		}
		otherUsage := used - row.SizeBytes
		if otherUsage < 0 {
			otherUsage = 0
		}
		if otherUsage+newRepoSize > quota {
			deleteBareRef(repoDir, tmpRef)
			pruneUnreachable(repoDir)
			s.recordSyncFailure(ctx, row, now, UpstreamErrRejected, "git storage quota exceeded")
			return errors.New("git storage quota exceeded")
		}
	}

	upstreamSHA, err := kit.Resolve(syncCtx, tmpRef)
	if err != nil {
		s.recordSyncFailure(ctx, row, now, UpstreamErrRejected, "upstream base branch not found")
		return err
	}

	// 若另一个非默认分支处于 pending_push，本次同步默认分支成功不能清掉它的待推状态。
	nextOKState, nextOKPending := git_repo_entity.UpstreamStateOK, ""
	if row.UpstreamState == git_repo_entity.UpstreamStatePendingPush &&
		row.PendingPushBranch != "" && row.PendingPushBranch != branch {
		nextOKState = git_repo_entity.UpstreamStatePendingPush
		nextOKPending = row.PendingPushBranch
	}

	baseRef := "refs/heads/" + branch
	localSHA, err := kit.Resolve(syncCtx, baseRef)
	switch {
	case errors.Is(err, gitkit.ErrRefNotFound):
		if err := updateBareRef(syncCtx, repoDir, baseRef, upstreamSHA, ""); err != nil {
			return err
		}
		setBareHead(syncCtx, repoDir, branch)
		s.updateSizeAndBranch(ctx, row, newRepoSize, branch, now)
		s.recordSyncSuccess(ctx, row, now, nextOKState, nextOKPending)
		return nil

	case err != nil:
		return err

	case localSHA == upstreamSHA:
		s.updateSizeAndBranch(ctx, row, newRepoSize, branch, now)
		s.recordSyncSuccess(ctx, row, now, nextOKState, nextOKPending)
		return nil

	case isBareAncestor(syncCtx, repoDir, localSHA, upstreamSHA):
		// 托管基线落后于上游：快进（CAS，绝不强制）。
		if err := updateBareRef(syncCtx, repoDir, baseRef, upstreamSHA, localSHA); err != nil {
			return err
		}
		setBareHead(syncCtx, repoDir, branch)
		s.updateSizeAndBranch(ctx, row, newRepoSize, branch, now)
		s.recordSyncSuccess(ctx, row, now, nextOKState, nextOKPending)
		return nil

	case isBareAncestor(syncCtx, repoDir, upstreamSHA, localSHA):
		// 托管基线领先于上游（存在尚未推回上游的合并）：若正是该分支在等待推回上游则不算错误。
		s.updateSizeAndBranch(ctx, row, newRepoSize, branch, now)
		if row.UpstreamState == git_repo_entity.UpstreamStatePendingPush &&
			(row.PendingPushBranch == "" || row.PendingPushBranch == branch) {
			s.recordSyncSuccess(ctx, row, now, git_repo_entity.UpstreamStatePendingPush, row.PendingPushBranch)
			return nil
		}
		s.recordSyncFailure(ctx, row, now, UpstreamErrDiverged, "hosted base branch has commits not present on upstream")
		return errors.New(UpstreamErrDiverged)

	default:
		// 双方各自有新提交，无法快进。
		s.updateSizeAndBranch(ctx, row, newRepoSize, branch, now)
		s.recordSyncFailure(ctx, row, now, UpstreamErrDiverged, "hosted base branch and upstream have diverged")
		return errors.New(UpstreamErrDiverged)
	}
}

func (s *gitRepoSvc) PushUpstream(ctx context.Context, userID int64, projectSyncID, base string) (*UpstreamPushStatus, error) {
	row, err := s.requireEnabledRepo(ctx, userID, projectSyncID)
	if err != nil {
		return nil, err
	}
	if row.UpstreamURL == "" {
		return &UpstreamPushStatus{State: UpstreamResultNone}, nil
	}
	unlock, err := s.LockPush(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	reloaded, err := s.reloadRepoUnderLock(ctx, row.ID, false)
	if err != nil {
		return nil, err
	}
	if reloaded == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	if reloaded.UpstreamURL == "" {
		return &UpstreamPushStatus{State: UpstreamResultNone}, nil
	}

	branch := strings.TrimSpace(base)
	if branch == "" {
		branch = reloaded.DefaultBranch
		if branch == "" {
			branch = s.detectDefaultBranch(ctx, s.RepoDir(reloaded.UserID, reloaded.ID), "")
		}
		if branch == "" {
			return &UpstreamPushStatus{
				State:  UpstreamResultFailed,
				Code:   UpstreamErrRejected,
				Detail: "repository is empty",
			}, nil
		}
	} else if strings.HasPrefix(branch, "refs/") || !isPlainBranchName(ctx, branch) {
		return nil, &gitkit.Error{Code: gitkit.ErrCodeRefNotFound, Detail: "invalid branch name"}
	}

	// 目标分支必须是托管仓库中实际存在的 refs/heads/<branch>。
	if _, err := s.bareKitRepo(reloaded, nil).Resolve(ctx, "refs/heads/"+branch); err != nil {
		var ge *gitkit.Error
		if errors.As(err, &ge) {
			return nil, ge
		}
		return nil, &gitkit.Error{Code: gitkit.ErrCodeRefNotFound, Detail: "branch not found"}
	}

	st := s.pushBaseLocked(ctx, reloaded, branch)
	return &st, nil
}

func (s *gitRepoSvc) pushBaseLocked(ctx context.Context, row *git_repo_entity.GitRepo, branch string) UpstreamPushStatus {
	pushCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		pushCtx, cancel = context.WithTimeout(ctx, s.syncTimeout)
		defer cancel()
	}

	now := s.now()
	pinned, err := safefetch.Resolve(pushCtx, row.UpstreamURL, s.allowPrivateUpstream, s.lookupIP)
	if err != nil {
		errCode := UpstreamErrNetwork
		detail := "upstream address validation failed"
		if errors.Is(err, safefetch.ErrAddressBlocked) {
			errCode = UpstreamErrRejected
			detail = "private upstream address blocked"
		} else if errors.Is(err, safefetch.ErrInvalidURL) {
			errCode = UpstreamErrRejected
			detail = "invalid upstream url"
		}
		s.recordPushFailure(ctx, row, now, errCode, detail, branch)
		return UpstreamPushStatus{State: UpstreamResultFailed, Code: errCode, Detail: detail}
	}

	token, err := s.decryptUpstreamToken(row)
	if err != nil {
		detail := "stored upstream token cannot be decrypted"
		s.recordPushFailure(ctx, row, now, UpstreamErrAuthFailed, detail, branch)
		return UpstreamPushStatus{State: UpstreamResultFailed, Code: UpstreamErrAuthFailed, Detail: detail}
	}

	var cred *gitkit.Credential
	if token != "" {
		cred = &gitkit.Credential{Username: upstreamAuthUsername, Password: token}
	}
	pinnedEnv := pinnedGitEnv(pinned, s.extraGitConfigs())
	kit := s.bareKitRepo(row, pinnedEnv)
	refspec := fmt.Sprintf("refs/heads/%s:refs/heads/%s", branch, branch)
	if err := kit.Push(pushCtx, pinned.URL, []string{refspec}, cred); err != nil {
		errCode, detail := classifyUpstreamError(err, token)
		s.recordPushFailure(ctx, row, now, errCode, detail, branch)
		return UpstreamPushStatus{State: UpstreamResultFailed, Code: errCode, Detail: detail}
	}

	// pending_push 属于失败的那个分支：推送其他分支成功不能清除它。
	if row.UpstreamState == git_repo_entity.UpstreamStatePendingPush &&
		row.PendingPushBranch != "" && row.PendingPushBranch != branch {
		return UpstreamPushStatus{State: UpstreamResultOK}
	}
	s.recordSyncSuccess(ctx, row, now, git_repo_entity.UpstreamStateOK, "")
	return UpstreamPushStatus{State: UpstreamResultOK}
}

// EnsureUpstreamTokens 在启动期检查全部已存的上游令牌密文并在配置了旧密钥时逐行重加密。
// 若存在缺失主密钥的密文，返回错误阻止服务启动。
func (s *gitRepoSvc) EnsureUpstreamTokens(ctx context.Context) error {
	cipher := s.upstreamCipher()
	usesOld := false
	if err := s.scanUpstreamTokens(ctx, cipher, func(row *git_repo_entity.GitRepo, found providerkey.Inspection) error {
		usesOld = usesOld || found.UsesOldKey
		if found.Damaged {
			logger.Ctx(ctx).Warn("git_repo_svc.EnsureUpstreamTokens: stored upstream token is damaged, left unchanged",
				zap.Int64("userId", row.UserID), zap.String("projectSyncId", row.ProjectSyncID))
		}
		return nil
	}); err != nil {
		return err
	}
	if !cipher.HasOldKeys() {
		return nil
	}
	if usesOld {
		resealed := 0
		if err := s.scanUpstreamTokens(ctx, cipher, func(row *git_repo_entity.GitRepo, found providerkey.Inspection) error {
			if !found.UsesOldKey {
				return nil
			}
			ref := providerkey.Ref{UserID: row.UserID, SyncID: row.ProjectSyncID}
			next, changed, err := providerkey.ResealValue(cipher, ref, row.UpstreamTokenEnc)
			if err != nil {
				return err
			}
			if !changed {
				return nil
			}
			if err := git_repo_repo.GitRepo().UpdateUpstreamToken(ctx, row.ID, next, s.now()); err != nil {
				return err
			}
			resealed++
			return nil
		}); err != nil {
			return err
		}
		stillOld := false
		if err := s.scanUpstreamTokens(ctx, cipher, func(_ *git_repo_entity.GitRepo, found providerkey.Inspection) error {
			stillOld = stillOld || found.UsesOldKey
			return nil
		}); err != nil {
			return err
		}
		usesOld = stillOld
		logger.Ctx(ctx).Info("git_repo_svc.EnsureUpstreamTokens: resealed git upstream tokens",
			zap.Int("resealed", resealed), zap.Bool("stillUsingOldKeys", usesOld))
	}
	if !usesOld {
		logger.Ctx(ctx).Info("git_repo_svc.EnsureUpstreamTokens: old encryption keys are no longer used by git upstream tokens")
	}
	return nil
}

// EnsureUpstreamTokens 调用默认服务的启动期上游令牌检查；默认服务未装配时为空操作。
func EnsureUpstreamTokens(ctx context.Context) error {
	if defaultSvc == nil {
		return nil
	}
	return defaultSvc.EnsureUpstreamTokens(ctx)
}

func (s *gitRepoSvc) scanUpstreamTokens(
	ctx context.Context,
	cipher *providerkey.Cipher,
	visit func(row *git_repo_entity.GitRepo, found providerkey.Inspection) error,
) error {
	var afterID int64
	for {
		rows, err := git_repo_repo.GitRepo().ListWithUpstreamToken(ctx, afterID, upstreamScanBatch)
		if err != nil {
			return fmt.Errorf("git_repo_svc.EnsureUpstreamTokens: list repos: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			ref := providerkey.Ref{UserID: row.UserID, SyncID: row.ProjectSyncID}
			found := providerkey.InspectValue(cipher, ref, row.UpstreamTokenEnc)
			if found.MissingKeyID != "" {
				return fmt.Errorf("git_repo_svc.EnsureUpstreamTokens: git repo %d (user %d) upstream token requires missing encryption key %s",
					row.ID, row.UserID, found.MissingKeyID)
			}
			if err := visit(row, found); err != nil {
				return err
			}
		}
		afterID = rows[len(rows)-1].ID
		if len(rows) < upstreamScanBatch {
			return nil
		}
	}
}

func (s *gitRepoSvc) updateSizeAndBranch(ctx context.Context, row *git_repo_entity.GitRepo, sizeBytes int64, branch string, now int64) {
	writeCtx, cancel := detachedWriteCtx(ctx)
	defer cancel()
	if err := git_repo_repo.GitRepo().UpdateSizeAndBranch(writeCtx, row.ID, sizeBytes, branch, now); err != nil {
		logger.Ctx(writeCtx).Warn("git_repo_svc: update size and branch failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	row.SizeBytes = sizeBytes
	row.DefaultBranch = branch
	row.Updatetime = now
}

func (s *gitRepoSvc) refreshRepoMetaBestEffort(ctx context.Context, row *git_repo_entity.GitRepo) {
	dir := s.RepoDir(row.UserID, row.ID)
	sizeBytes, err := dirSizeBytes(dir)
	if err != nil {
		return
	}
	branch := s.detectDefaultBranch(ctx, dir, row.DefaultBranch)
	s.updateSizeAndBranch(ctx, row, sizeBytes, branch, s.now())
}

func (s *gitRepoSvc) recordSyncSuccess(ctx context.Context, row *git_repo_entity.GitRepo, now int64, state, pendingBranch string) {
	writeCtx, cancel := detachedWriteCtx(ctx)
	defer cancel()
	if err := git_repo_repo.GitRepo().UpdateSyncStatus(writeCtx, row.ID, now, true, "", "", state, pendingBranch, now); err != nil {
		logger.Ctx(writeCtx).Warn("git_repo_svc: update sync status failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	row.LastSyncAt = now
	row.LastSyncOk = true
	row.LastSyncErrorCode = ""
	row.LastSyncErrorDetail = ""
	row.UpstreamState = state
	row.PendingPushBranch = pendingBranch
	row.Updatetime = now
}

func (s *gitRepoSvc) recordSyncFailure(ctx context.Context, row *git_repo_entity.GitRepo, now int64, errCode, detail string) {
	nextState := git_repo_entity.UpstreamStateFailed
	nextPending := ""
	if row.UpstreamState == git_repo_entity.UpstreamStatePendingPush {
		nextState = git_repo_entity.UpstreamStatePendingPush
		nextPending = row.PendingPushBranch
	}
	detail = scrubUpstreamDetail(detail, "")
	writeCtx, cancel := detachedWriteCtx(ctx)
	defer cancel()
	if err := git_repo_repo.GitRepo().UpdateSyncStatus(writeCtx, row.ID, now, false, errCode, detail, nextState, nextPending, now); err != nil {
		logger.Ctx(writeCtx).Warn("git_repo_svc: record sync failure failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	row.LastSyncAt = now
	row.LastSyncOk = false
	row.LastSyncErrorCode = errCode
	row.LastSyncErrorDetail = detail
	row.UpstreamState = nextState
	row.PendingPushBranch = nextPending
	row.Updatetime = now
}

func (s *gitRepoSvc) recordPushFailure(ctx context.Context, row *git_repo_entity.GitRepo, now int64, errCode, detail, branch string) {
	detail = scrubUpstreamDetail(detail, "")
	writeCtx, cancel := detachedWriteCtx(ctx)
	defer cancel()
	if err := git_repo_repo.GitRepo().UpdateSyncStatus(writeCtx, row.ID, now, false, errCode, detail, git_repo_entity.UpstreamStatePendingPush, branch, now); err != nil {
		logger.Ctx(writeCtx).Warn("git_repo_svc: record push failure failed",
			zap.Int64("repoId", row.ID), zap.Error(err))
		return
	}
	row.LastSyncAt = now
	row.LastSyncOk = false
	row.LastSyncErrorCode = errCode
	row.LastSyncErrorDetail = detail
	row.UpstreamState = git_repo_entity.UpstreamStatePendingPush
	row.PendingPushBranch = branch
	row.Updatetime = now
}

func classifyUpstreamError(err error, token string) (errCode, detail string) {
	var ge *gitkit.Error
	if errors.As(err, &ge) {
		detail = scrubUpstreamDetail(ge.Detail, token)
		switch ge.Code {
		case gitkit.ErrCodeAuthFailed:
			return UpstreamErrAuthFailed, detail
		case gitkit.ErrCodeNetwork:
			return UpstreamErrNetwork, detail
		case gitkit.ErrCodeNoRemoteBase:
			return UpstreamErrRejected, detail
		case gitkit.ErrCodePushRejected:
			lower := strings.ToLower(detail)
			if strings.Contains(lower, "non-fast-forward") ||
				strings.Contains(lower, "fetch first") ||
				strings.Contains(lower, "contains work that you do") ||
				strings.Contains(lower, "tip of your current branch is behind") ||
				strings.Contains(lower, "cannot lock ref") {
				return UpstreamErrDiverged, detail
			}
			return UpstreamErrRejected, detail
		}
	}
	detail = scrubUpstreamDetail(err.Error(), token)
	return UpstreamErrNetwork, detail
}

// discoverUpstreamDefaultBranch 用 `git ls-remote --symref` 探测上游默认分支名（不下载对象）。
// 凭据仅经由 GIT_CONFIG_COUNT/KEY/VALUE 传递，绝不进入 URL 或参数列表。
func discoverUpstreamDefaultBranch(ctx context.Context, upstreamURL string, baseEnv []string, cred *gitkit.Credential) (string, error) {
	env := append([]string(nil), baseEnv...)
	if cred != nil && (cred.Username != "" || cred.Password != "") {
		token := base64.StdEncoding.EncodeToString([]byte(cred.Username + ":" + cred.Password))
		count := 0
		for i := len(env) - 1; i >= 0; i-- {
			if rest, ok := strings.CutPrefix(env[i], "GIT_CONFIG_COUNT="); ok {
				_, _ = fmt.Sscanf(rest, "%d", &count)
				break
			}
		}
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_COUNT=%d", count+1),
			fmt.Sprintf("GIT_CONFIG_KEY_%d=http.extraHeader", count),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=Authorization: Basic %s", count, token),
		)
	}

	cmd := exec.CommandContext(ctx, "git",
		"-c", "credential.helper=",
		"-c", "core.sshCommand=false",
		"ls-remote", "--symref", "--", upstreamURL, "HEAD", "refs/heads/*",
	) //nolint:gosec // upstreamURL 已经过严格 HTTPS 与私网校验，且位于 `--` 之后
	cmd.Env = env
	// 取消只杀得掉 git 本身，它起的 git-remote-https 还握着输出管道：上游不放连接时没有这个
	// 上限就一直等下去，仓库的推送锁也跟着不放。
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		errMsg := scrubUpstreamDetail(stderr.String(), credPassword(cred))
		lower := strings.ToLower(errMsg)
		if strings.Contains(lower, "authentication failed") ||
			strings.Contains(lower, "returned error: 401") ||
			strings.Contains(lower, "returned error: 403") ||
			strings.Contains(lower, "could not read username") ||
			strings.Contains(lower, "terminal prompts disabled") {
			return "", &gitkit.Error{Code: gitkit.ErrCodeAuthFailed, Detail: errMsg}
		}
		return "", &gitkit.Error{Code: gitkit.ErrCodeNetwork, Detail: errMsg}
	}

	var headSHA string
	heads := map[string]string{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if branch, _, ok := strings.Cut(rest, "\t"); ok && branch != "" {
				return branch, nil
			}
		}
		sha, ref, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		if ref == "HEAD" {
			headSHA = sha
		} else if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			heads[branch] = sha
		}
	}
	if len(heads) == 0 {
		return "", nil
	}
	// 无 symref 时按匹配 HEAD 的分支名回落（优先 main / master，再按字典序）。
	names := make([]string, 0, len(heads))
	for name := range heads {
		names = append(names, name)
	}
	sort.Strings(names)
	if headSHA != "" {
		for _, pref := range []string{"main", "master"} {
			if heads[pref] == headSHA {
				return pref, nil
			}
		}
		for _, name := range names {
			if heads[name] == headSHA {
				return name, nil
			}
		}
	}
	for _, pref := range []string{"main", "master"} {
		if _, ok := heads[pref]; ok {
			return pref, nil
		}
	}
	return names[0], nil
}

func credPassword(c *gitkit.Credential) string {
	if c == nil {
		return ""
	}
	return c.Password
}

func newTempUpstreamRef() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "refs/agentre/upstream/" + hex.EncodeToString(b[:]), nil
}

func deleteBareRef(dir, ref string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir, "update-ref", "-d", ref) //nolint:gosec // 内部临时引用清理
	cmd.Env = cleanGitEnv()
	_ = cmd.Run()
}

func updateBareRef(ctx context.Context, dir, ref, newSHA, oldSHA string) error {
	args := []string{"-c", "safe.directory=*", "--git-dir", dir, "update-ref", ref, newSHA}
	if oldSHA != "" {
		args = append(args, oldSHA)
	}
	cmd := exec.CommandContext(ctx, "git", args...) //nolint:gosec // 仅更新已校验的 refs/heads/<branch>
	cmd.Env = cleanGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git update-ref %s: %w (%s)", ref, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func setBareHead(ctx context.Context, dir, branch string) {
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir,
		"symbolic-ref", "HEAD", "refs/heads/"+branch) //nolint:gosec // branch 来自受控分支名
	cmd.Env = cleanGitEnv()
	_ = cmd.Run()
}

func isBareAncestor(ctx context.Context, dir, ancestor, descendant string) bool {
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir,
		"merge-base", "--is-ancestor", ancestor, descendant) //nolint:gosec // 两个参数均为已解析的提交 SHA
	cmd.Env = cleanGitEnv()
	return cmd.Run() == nil
}

func pruneUnreachable(dir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "--git-dir", dir, "prune", "--expire=now") //nolint:gosec // 超额回滚清理不可达对象
	cmd.Env = cleanGitEnv()
	_ = cmd.Run()
}
