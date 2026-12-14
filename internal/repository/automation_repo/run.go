// Package automation_repo 存自动化在 server 一侧的三类数据：运行记录（automation_runs，
// 见 run.go）、触发收件箱事件（automation_inbox_events，见 inbox.go）与 Webhook 地址
// （automation_webhooks，见 webhook.go）。
//
// 运行记录是追加型日志：由执行设备产生并上报，身份是 (账号, run_uid)，同一 uid 的重复
// 上报按 revision 只前进不后退。收件箱事件是排队：远程 / Webhook 触发由 server 生成、
// 执行设备认领后确认删除。Webhook 地址一条自动化一行，存 token 的摘要与密文。自动化的
// 定义本身住在 sync_objects 里，本包只碰这三张表。
package automation_repo

import (
	"context"
	"database/sql"
	"errors"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
)

//go:generate mockgen -source run.go -destination mock_automation_repo/mock_run.go

// RunRepo 是运行记录的仓储接口。
type RunRepo interface {
	// Save 按 (账号, run_uid) 落一条记录，且只在 revision 更大时覆盖已有行。重复上报同一
	// 版本、以及旧版本晚到，都落成「什么也没改」；两个副本并发首次上报同一条，也只会留下
	// 一份（见实现里的取值守卫与唯一键重试）。
	Save(ctx context.Context, run *automation_entity.Run) error
	// Reporter 交回这条 run_uid 当初是由哪台设备上报的（found=false 表示没有这条记录）。
	// 执行设备被改成另一台之后，旧设备在它已经开出的记录上仍要能继续上报。
	Reporter(ctx context.Context, userID int64, runUID string) (string, bool, error)
	// List 取一条自动化最近的 limit 条记录，新的在前（fired_at, id 倒序）。
	List(ctx context.Context, userID int64, automationSyncID string, limit int) ([]*automation_entity.Run, error)
	// LastPerAutomation 用一条语句交出账号下每条自动化最近的一条记录。
	LastPerAutomation(ctx context.Context, userID int64) ([]*automation_entity.Run, error)
	// Trim 只保留这条自动化最新的 keep 条记录；未收尾（排队中 / 运行中 / 等你处理）的记录
	// 一律不删——它们连着的会话可能还开着。
	Trim(ctx context.Context, userID int64, automationSyncID string, keep int) error
}

// uniqueKeyIdentity 是 automation_runs 上唯一的那个唯一键，与迁移里的列逐字相同。
// 这张表刻意只有一个唯一键：MySQL 的 ON DUPLICATE KEY 撞上哪一个不会告诉你。
const uniqueKeyIdentity = "uk_automation_runs_identity"

// saveAttempts 是「首次上报撞上并发插入」时回到版本守卫再判一次的次数。
const saveAttempts = 2

const (
	// reporterSQL 读一条记录的上报设备。逐字节比较的是 run_uid（utf8mb4_0900_bin）。
	reporterSQL = "SELECT device_fingerprint FROM `automation_runs` WHERE user_id=? AND run_uid=?"
	// revisionSQL 读库里那一版的修订号，用来区分「没有这一行」与「已有的更新」。
	revisionSQL = "SELECT revision FROM `automation_runs` WHERE user_id=? AND run_uid=?"
	// lastPerAutomationSQL 一条语句取每条自动化最新的一条（按 fired_at、id 定序）。
	// 窗口函数按 automation_sync_id 分区，走 idx_automation_runs_automation 的最左前缀。
	lastPerAutomationSQL = "SELECT automation_sync_id, run_status, fired_at FROM (" +
		"SELECT automation_sync_id, run_status, fired_at, " +
		"ROW_NUMBER() OVER (PARTITION BY automation_sync_id ORDER BY fired_at DESC, id DESC) AS rn " +
		"FROM `automation_runs` WHERE user_id=?) AS ranked WHERE ranked.rn=1"
	// trimSQL 删掉这条自动化在「最新 keep 条」之外、且已经收尾的记录。
	//
	// 保留窗口按所有记录算（含未收尾的），但删除只落在收尾的那些上：一次运行可能停在
	// 等你处理过夜，删掉它等于把用户手里的会话从列表里抹掉，而列表本来也只读 200 条，
	// 多留几条未收尾的记录不会让列表变长。
	//
	// 内层再套一层派生表是 MySQL 的要求：DELETE 的谓词里不能直接子查询自己这张表
	// （ERROR 1093），多包一层派生表就会先被物化成临时结果。
	trimSQL = "DELETE FROM `automation_runs` " +
		"WHERE user_id=? AND automation_sync_id=? AND run_status NOT IN (?,?,?) " +
		"AND id NOT IN (SELECT id FROM (" +
		"SELECT id FROM `automation_runs` WHERE user_id=? AND automation_sync_id=? " +
		"ORDER BY fired_at DESC, id DESC LIMIT ?" +
		") AS keep_runs)"
)

var defaultRun RunRepo

// Run 取运行记录仓储。
func Run() RunRepo { return defaultRun }

// RegisterRun 让测试注入替身。
func RegisterRun(i RunRepo) { defaultRun = i }

// NewRun 造一份真实实现。
func NewRun() RunRepo { return &runRepo{} }

type runRepo struct{}

// Save 先走版本守卫的 UPDATE（条件在 SQL 里，两个副本同时写也只有一份会命中），
// 没命中再区分「没有这一行」与「已有的更新」，最后才普通 INSERT。
//
// 不写 ON DUPLICATE KEY UPDATE：那张写法要么给每一列都套一层 IF，要么用 MySQL 8.0.20
// 起已弃用的 VALUES()，而这里只要一份可读的「较新者胜」。
func (r *runRepo) Save(ctx context.Context, run *automation_entity.Run) error {
	for attempt := 0; attempt < saveAttempts; attempt++ {
		changed, err := r.updateIfNewer(ctx, run)
		if err != nil {
			return err
		}
		if changed {
			return nil
		}
		// 没有行被改写：要么库里这一条更新（或同一版），要么根本还没有这一行。
		exists, err := r.exists(ctx, run.UserID, run.RunUID)
		if err != nil {
			return err
		}
		if exists {
			return nil
		}
		err = db.Ctx(ctx).Create(run).Error
		if err == nil {
			return nil
		}
		if !dberr.IsDuplicateKey(err, uniqueKeyIdentity) {
			return err
		}
		// 另一份并发请求刚刚插进去：回到版本守卫再判一次，谁新留下谁。
	}
	return nil
}

// updateIfNewer 只在库里那一版更旧时覆盖它，交回「这次是否真的改了一行」。
func (r *runRepo) updateIfNewer(ctx context.Context, run *automation_entity.Run) (bool, error) {
	res := db.Ctx(ctx).Model(&automation_entity.Run{}).
		Where("user_id=? AND run_uid=? AND revision<?", run.UserID, run.RunUID, run.Revision).
		Updates(map[string]any{
			"revision":                   run.Revision,
			"run_status":                 run.RunStatus,
			"trigger_source":             run.TriggerSource,
			"device_fingerprint":         run.DeviceFingerprint,
			"fired_at":                   run.FiredAt,
			"started_at":                 run.StartedAt,
			"finished_at":                run.FinishedAt,
			"duration_ms":                run.DurationMs,
			"item_count":                 run.ItemCount,
			"items":                      run.ItemsJSON,
			"prompt":                     run.Prompt,
			"reason":                     run.Reason,
			"conversation_id":            run.ConversationID,
			"session_title":              run.SessionTitle,
			"session_device_fingerprint": run.SessionDeviceFingerprint,
			"session_device_name":        run.SessionDeviceName,
			"updatetime":                 run.Updatetime,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// exists 报这条 (账号, run_uid) 是否已经在库里。
func (r *runRepo) exists(ctx context.Context, userID int64, runUID string) (bool, error) {
	var revision int64
	err := db.Ctx(ctx).Raw(revisionSQL, userID, runUID).Row().Scan(&revision)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, err
	default:
		return true, nil
	}
}

func (r *runRepo) Reporter(ctx context.Context, userID int64, runUID string) (string, bool, error) {
	var fingerprint string
	err := db.Ctx(ctx).Raw(reporterSQL, userID, runUID).Row().Scan(&fingerprint)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, err
	default:
		return fingerprint, true, nil
	}
}

func (r *runRepo) List(ctx context.Context, userID int64, automationSyncID string, limit int) ([]*automation_entity.Run, error) {
	var runs []*automation_entity.Run
	if err := db.Ctx(ctx).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID).
		Order("fired_at DESC, id DESC").
		Limit(limit).
		Find(&runs).Error; err != nil {
		return nil, err
	}
	return runs, nil
}

func (r *runRepo) LastPerAutomation(ctx context.Context, userID int64) ([]*automation_entity.Run, error) {
	var runs []*automation_entity.Run
	if err := db.Ctx(ctx).Raw(lastPerAutomationSQL, userID).Scan(&runs).Error; err != nil {
		return nil, err
	}
	return runs, nil
}

func (r *runRepo) Trim(ctx context.Context, userID int64, automationSyncID string, keep int) error {
	if keep <= 0 {
		return nil
	}
	return db.Ctx(ctx).Exec(trimSQL,
		userID, automationSyncID,
		automation_entity.RunStatusQueued, automation_entity.RunStatusRunning, automation_entity.RunStatusWaiting,
		userID, automationSyncID, keep,
	).Error
}
