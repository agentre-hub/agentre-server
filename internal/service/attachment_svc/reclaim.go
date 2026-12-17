package attachment_svc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/attachment_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

const reclaimBatchSize = 500

// ReclaimStats 记录一次每日未引用附件清理的统计数据。
type ReclaimStats struct {
	RefreshedAccounts int
	RefreshedHashes   int
	DeletedRows       int
	RemovedFiles      int
	MissingFiles      int
}

type attachmentPayload struct {
	Attachments []struct {
		SHA256 string `json:"sha256"`
	} `json:"attachments"`
}

// tempRetention 远长于任何一次上传，正在写的临时文件不会被收走。
const tempRetention = 24 * time.Hour

// removeAbandonedTemp 删除进程中途被杀留下的临时文件：它们没有数据库行，也不计配额。
func (s *attachmentSvc) removeAbandonedTemp(ctx context.Context) {
	entries, err := os.ReadDir(s.tempDir())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Ctx(ctx).Warn("attachment_svc: list temp files failed", zap.Error(err))
		}
		return
	}
	cutoff := time.UnixMilli(s.now()).Add(-tempRetention)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.IsDir() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(s.tempDir(), entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Ctx(ctx).Warn("attachment_svc: remove temp file failed", zap.Error(err))
		}
	}
}

// ReclaimUnreferenced 分两步执行未引用附件回收：
//  1. 分批扫描存活（未删除）的 review_activity 与 review_comment（含草稿），刷新引用到的
//     (account_id, sha256) 的 last_referenced_at；
//  2. 分批删除 30 天未被引用的行（按 last_referenced_at，零值回落到 createtime，绝不删不满
//     30 天的行）；逐条在账号写锁下执行条件删除，避免误删回收期间被新引用或重传的附件。
func (s *attachmentSvc) ReclaimUnreferenced(ctx context.Context) (*ReclaimStats, error) {
	stats := &ReclaimStats{}
	nowMs := s.now()
	attRepo := attachment_repo.Attachment()

	// Phase 1: 刷新存活同步对象引用到的附件时间戳。
	refKinds := []string{syncwire.KindReviewActivity, syncwire.KindReviewComment}
	seenAccounts := make(map[int64]struct{})
	for _, kind := range refKinds {
		var afterID int64
		for {
			objs, err := sync_repo.SyncObject().ListAllByKindAfter(ctx, kind, afterID, reclaimBatchSize)
			if err != nil {
				return stats, err
			}
			if len(objs) == 0 {
				break
			}

			byAccount := make(map[int64]map[string]struct{})
			for _, obj := range objs {
				afterID = obj.ID
				if obj.DeletedAt != 0 || obj.Payload == "" {
					continue
				}
				var p attachmentPayload
				if err := json.Unmarshal([]byte(obj.Payload), &p); err != nil {
					continue
				}
				for _, att := range p.Attachments {
					if !attachment_entity.IsValidSHA256(att.SHA256) {
						continue
					}
					set := byAccount[obj.UserID]
					if set == nil {
						set = make(map[string]struct{})
						byAccount[obj.UserID] = set
					}
					set[att.SHA256] = struct{}{}
				}
			}

			for accountID, set := range byAccount {
				hashes := make([]string, 0, len(set))
				for h := range set {
					hashes = append(hashes, h)
				}
				sort.Strings(hashes)
				if err := attRepo.TouchReferencedBatch(ctx, accountID, hashes, nowMs); err != nil {
					return stats, err
				}
				seenAccounts[accountID] = struct{}{}
				stats.RefreshedHashes += len(hashes)
			}

			if len(objs) < reclaimBatchSize {
				break
			}
		}
	}
	stats.RefreshedAccounts = len(seenAccounts)

	// Phase 2: 分批清理超期未引用附件行及对应磁盘文件。
	cutoffMs := nowMs - RetentionWindow.Milliseconds()
	var afterID int64
	for {
		stale, err := attRepo.ListStaleAfter(ctx, cutoffMs, afterID, reclaimBatchSize)
		if err != nil {
			return stats, err
		}
		if len(stale) == 0 {
			break
		}

		for _, row := range stale {
			afterID = row.ID
			if !attachment_entity.IsValidSHA256(row.SHA256) {
				continue
			}
			unlock, err := s.lockAccount(ctx, row.AccountID)
			if err != nil {
				return stats, err
			}
			deleted, delErr := attRepo.DeleteIfStale(ctx, row.ID, cutoffMs)
			if delErr == nil && deleted > 0 {
				stats.DeletedRows++
				rmErr := os.Remove(s.filePath(row.AccountID, row.SHA256))
				switch {
				case rmErr == nil:
					stats.RemovedFiles++
				case errors.Is(rmErr, os.ErrNotExist):
					stats.MissingFiles++
				default:
					logger.Ctx(ctx).Warn("attachment_svc: remove reclaimed file failed",
						zap.Int64("accountId", row.AccountID),
						zap.Int64("attachmentId", row.ID),
						zap.Error(rmErr),
					)
				}
			}
			unlock()
			if delErr != nil {
				return stats, delErr
			}
		}

		if len(stale) < reclaimBatchSize {
			break
		}
	}

	s.removeAbandonedTemp(ctx)

	if attachmentReclaimCount != nil && stats.DeletedRows > 0 {
		attachmentReclaimCount.Add(ctx, int64(stats.DeletedRows))
	}
	logger.Ctx(ctx).Info("reclaim unreferenced attachments finished",
		zap.Int("refreshedAccounts", stats.RefreshedAccounts),
		zap.Int("refreshedHashes", stats.RefreshedHashes),
		zap.Int("deletedRows", stats.DeletedRows),
		zap.Int("removedFiles", stats.RemovedFiles),
		zap.Int("missingFiles", stats.MissingFiles),
	)
	return stats, nil
}
