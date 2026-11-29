package migrations

import (
	"encoding/json"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/go-gormigrate/gormigrate/v2"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// migration202611290101 是协议切换（wire 0.10.0，规格 2026-11-25「组织成员与执行位置解耦」）
// 之后 sync_objects 的收尾，与桌面端 migrations/202611290202 同一时刻：
//
//  1. 看板任务（issue）载荷的引用键从 agent_backend_sync_id 改名为 engine_profile_sync_id
//     （syncwire.IssuePayload 已随桌面端任务 17 改名；202611280102 转换时契约还用旧键名）。
//     只有指到存活或已删引擎配置的引用才改名；指不到的直接去掉，任务跟随执行成员生效的
//     那份——留着一个永远解析不到的引用，每一端都会按 R2a 一直暂缓那张卡。载荷里已经有
//     新键（新版本桌面端先推上来的）时以它为准，只去掉旧键。改写的任务从账号序列取新版本，
//     各端按正常下行收到。
//  2. 三个退役 kind（agent_backend、agent_exec_target、agent_backend_cli）的残行物理删除：
//     它们已不在同步契约里，没有任何一端还会读或推（server 按未知 kind 拒收），也就不需要
//     墓碑传播删除。
//
// 全部账号在一个事务里：中途失败整体回滚。重跑是幂等的——改写过的任务已没有旧键，退役 kind
// 的行已删掉。
func migration202611290101() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611290101",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(tx *gorm.DB) error {
				return retireOldExecutionModel(tx, time.Now().UnixMilli())
			})
		},
	}
}

// retiredKinds 是协议切换时从同步契约删掉的三个 kind（值按迁移那一刻冻结）。
var retiredKinds = []any{"agent_backend", "agent_exec_target", "agent_backend_cli"}

// retireRow 是这条迁移读到的一行 sync_objects。只取要用的列，不依赖实体。
type retireRow struct {
	ID        int64  `gorm:"column:id"`
	UserID    int64  `gorm:"column:user_id"`
	Kind      string `gorm:"column:kind"`
	SyncID    string `gorm:"column:sync_id"`
	Payload   string `gorm:"column:payload"`
	DeletedAt int64  `gorm:"column:deleted_at"`
}

// retireWrite 是规划出的一次任务载荷改写。
type retireWrite struct {
	ID      int64
	UserID  int64
	Payload string
}

func retireOldExecutionModel(tx *gorm.DB, now int64) error {
	var rows []retireRow
	if err := tx.Raw(`SELECT id, user_id, kind, sync_id, payload, deleted_at FROM sync_objects WHERE kind IN (?,?) ORDER BY user_id, id`,
		"issue", "engine_profile").Scan(&rows).Error; err != nil {
		return err
	}
	writes := planIssueEngineKeyRename(rows)
	for start := 0; start < len(writes); {
		end := start
		for end < len(writes) && writes[end].UserID == writes[start].UserID {
			end++
		}
		if err := applyIssueEngineKeyRename(tx, writes[start].UserID, writes[start:end], now); err != nil {
			return err
		}
		start = end
	}
	deleted := tx.Exec(`DELETE FROM sync_objects WHERE kind IN (?,?,?)`, retiredKinds...)
	if deleted.Error != nil {
		return deleted.Error
	}
	logger.Default().Info("migrations.retireOldExecutionModel: issues rewritten and retired kinds deleted",
		zap.Int("issueCount", len(writes)), zap.Int64("deletedCount", deleted.RowsAffected))
	return nil
}

// planIssueEngineKeyRename 按账号规划任务载荷的改名（行已按 user_id 排好序）。引用能不能留下
// 只看同一账号里有没有这个同步标识的引擎配置（存活或墓碑都算：墓碑配置由各端按「已删」处理，
// 不会让任务暂缓）。
func planIssueEngineKeyRename(rows []retireRow) []retireWrite {
	profiles := map[int64]map[string]bool{}
	for _, r := range rows {
		if r.Kind == "engine_profile" {
			if profiles[r.UserID] == nil {
				profiles[r.UserID] = map[string]bool{}
			}
			profiles[r.UserID][r.SyncID] = true
		}
	}
	var writes []retireWrite
	for _, r := range rows {
		if r.Kind != "issue" || r.DeletedAt != 0 {
			continue
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(r.Payload), &body); err != nil || body == nil {
			continue
		}
		raw, ok := body["agent_backend_sync_id"]
		if !ok {
			continue
		}
		delete(body, "agent_backend_sync_id")
		var ref string
		_ = json.Unmarshal(raw, &ref)
		if _, has := body["engine_profile_sync_id"]; !has && ref != "" && profiles[r.UserID][ref] {
			body["engine_profile_sync_id"] = raw
		}
		payload, err := json.Marshal(body)
		if err != nil {
			continue
		}
		writes = append(writes, retireWrite{ID: r.ID, UserID: r.UserID, Payload: string(payload)})
	}
	return writes
}

// applyIssueEngineKeyRename 为一个账号一次取够版本号（与 sync_repo.NextVersion 同一套 SQL，
// 同 202611280102 的 applyEngineProfileConversion），按规划顺序发放：[last-n+1, last]。改写算
// 服务端直写（origin_fingerprint 为空串）。
func applyIssueEngineKeyRename(tx *gorm.DB, userID int64, writes []retireWrite, now int64) error {
	n := int64(len(writes))
	updated := tx.Exec(`UPDATE sync_account_seqs SET version_seq = version_seq + ?, updatetime = ? WHERE user_id = ?`,
		n, now, userID)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 0 {
		if err := tx.Exec(`INSERT INTO sync_account_seqs (user_id, version_seq, updatetime) VALUES (?, ?, ?)`,
			userID, n, now).Error; err != nil {
			return err
		}
	}
	var last int64
	if err := tx.Raw(`SELECT version_seq FROM sync_account_seqs WHERE user_id = ?`, userID).Scan(&last).Error; err != nil {
		return err
	}
	version := last - n + 1
	for _, w := range writes {
		if err := tx.Exec(`UPDATE sync_objects SET payload = ?, version = ?, origin_fingerprint = '', updatetime = ? WHERE id = ?`,
			w.Payload, version, now, w.ID).Error; err != nil {
			return err
		}
		version++
	}
	return nil
}
