package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

const reclaimBatchSize = 500

// ReclaimStats 记录一次未引用插件界面文件清理的统计结果。
type ReclaimStats struct {
	RefreshedAccounts int
	RefreshedHashes   int
	DeletedRows       int
	RemovedFiles      int
	MissingFiles      int
}

// ReclaimUnreferenced 分两步回收未被任何已安装版本引用的插件界面文件：
//  1. 扫描所有存活（未删除，含已停用）的插件定义，刷新它们引用的界面文件 last_referenced_at；
//  2. 分批删除超过 24 小时未被引用（last_referenced_at 与 createtime 均早于截止时刻）的
//     元数据行及对应磁盘文件；逐条在账号独占锁下执行条件删除，避免误删回收期间并发安装
//     刚引用到的同一哈希。
func (s *pluginUISvc) ReclaimUnreferenced(ctx context.Context) (*ReclaimStats, error) {
	started := time.Now()
	stats := &ReclaimStats{}
	nowMs := s.now()
	fileRepo := plugin_ui_repo.File()

	// Phase 1: 刷新全部已安装（未删除）插件引用的界面文件时间戳。
	seenAccounts := make(map[int64]struct{})
	var afterObjID int64
	for {
		objs, err := sync_repo.SyncObject().ListAllByKindAfter(ctx, sync_entity.KindPlugin, afterObjID, reclaimBatchSize)
		if err != nil {
			return stats, err
		}
		if len(objs) == 0 {
			break
		}

		byUser := make(map[int64]map[string]struct{})
		for _, obj := range objs {
			afterObjID = obj.ID
			if obj.IsDeleted() || obj.Payload == "" {
				continue
			}
			var payload syncwire.PluginPayload
			if err := json.Unmarshal([]byte(obj.Payload), &payload); err != nil {
				continue
			}
			for _, f := range payload.Manifest.UI.Files() {
				if !plugin_ui_entity.IsValidSHA256(f.SHA256) {
					continue
				}
				set := byUser[obj.UserID]
				if set == nil {
					set = make(map[string]struct{})
					byUser[obj.UserID] = set
				}
				set[f.SHA256] = struct{}{}
			}
		}

		userIDs := make([]int64, 0, len(byUser))
		for uid := range byUser {
			userIDs = append(userIDs, uid)
		}
		slices.Sort(userIDs)
		for _, uid := range userIDs {
			hashes := make([]string, 0, len(byUser[uid]))
			for h := range byUser[uid] {
				hashes = append(hashes, h)
			}
			sort.Strings(hashes)
			if err := fileRepo.TouchReferencedBatch(ctx, uid, hashes, nowMs); err != nil {
				return stats, err
			}
			seenAccounts[uid] = struct{}{}
			stats.RefreshedHashes += len(hashes)
		}

		if len(objs) < reclaimBatchSize {
			break
		}
	}
	stats.RefreshedAccounts = len(seenAccounts)

	// Phase 2: 分批清理超期未引用的文件行与磁盘文件。
	cutoffMs := nowMs - s.retention.Milliseconds()
	var afterFileID int64
	for {
		stale, err := fileRepo.ListStaleAfter(ctx, cutoffMs, afterFileID, reclaimBatchSize)
		if err != nil {
			return stats, err
		}
		if len(stale) == 0 {
			break
		}

		for _, row := range stale {
			afterFileID = row.ID
			if !plugin_ui_entity.IsValidSHA256(row.SHA256) {
				continue
			}
			unlock, err := lockAccount(ctx, row.UserID, s.limits.timeout)
			if err != nil {
				return stats, err
			}
			deleted, delErr := fileRepo.DeleteIfStale(ctx, row.ID, cutoffMs)
			if delErr == nil && deleted > 0 {
				stats.DeletedRows++
				rmErr := os.Remove(s.filePath(row.UserID, row.SHA256))
				switch {
				case rmErr == nil:
					stats.RemovedFiles++
				case errors.Is(rmErr, os.ErrNotExist):
					stats.MissingFiles++
				default:
					logger.Ctx(ctx).Warn("plugin_ui_svc: remove reclaimed file failed",
						zap.Int64("userId", row.UserID),
						zap.Int64("fileId", row.ID),
						zap.String("sha256", row.SHA256),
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

	s.removeAbandonedTemp(ctx, nowMs)

	logger.Ctx(ctx).Info("plugin_ui_svc: reclaim unreferenced files finished",
		zap.Int("refreshedAccounts", stats.RefreshedAccounts),
		zap.Int("refreshedHashes", stats.RefreshedHashes),
		zap.Int("deletedRows", stats.DeletedRows),
		zap.Int("removedFiles", stats.RemovedFiles),
		zap.Int("missingFiles", stats.MissingFiles),
		zap.Int64("durationMs", time.Since(started).Milliseconds()),
		zap.String("outcome", "ok"),
	)
	return stats, nil
}

// removeAbandonedTemp 清理进程异常退出遗留的临时文件。
func (s *pluginUISvc) removeAbandonedTemp(ctx context.Context, nowMs int64) {
	entries, err := os.ReadDir(s.tempDir())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Ctx(ctx).Warn("plugin_ui_svc: list temp files failed", zap.Error(err))
		}
		return
	}
	cutoff := time.UnixMilli(nowMs).Add(-s.retention)
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil || info.IsDir() || !info.ModTime().Before(cutoff) {
			continue
		}
		if err := os.Remove(filepath.Join(s.tempDir(), entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			logger.Ctx(ctx).Warn("plugin_ui_svc: remove temp file failed", zap.Error(err))
		}
	}
}
