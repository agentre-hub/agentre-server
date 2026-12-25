// Package migrations 汇总并执行 agentre-server MySQL 全部迁移。
//
// 规范：
//   - 迁移使用时间戳文件名（YYYYMMDDNNNN），按时间升序追加执行。
//   - 每个迁移返回一个 *gormigrate.Migration，一次迁移只做一件事。
//   - DDL 用原生 SQL，不依赖 GORM AutoMigrate。
//   - 已随版本发布的迁移不再改动；修复请新增补丁迁移。
//
// 首发把按时间堆叠的十二份迁移按领域合并成四份基线（账号 202612010101、设备 202612010102、
// 同步 202612010103、会话 202612010104），空库跑完的结构与合并前那条完整迁移链一致。首个
// 发布版本部署之前，基线仍可直接修改：首发只有一个 schema，新表、新列就写进基线。从首次
// 部署的那个版本起，基线与其他迁移一样冻结，此后一律追加补丁迁移。
package migrations

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/go-gormigrate/gormigrate/v2"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// migrationLockName 是迁移串行化用的 MySQL named lock。锁名携应用名，
// 避免同一 MySQL 实例上的其他应用迁移相互阻塞。
const migrationLockName = "github.com/agentre-hub/agentre-server/migrations"

// migrationLockPollInterval / migrationLockWaitBudget 是轮询 GET_LOCK 的
// 间隔与总预算，声明成变量是为了让测试能换成极小值而不必真的等待。
var (
	migrationLockPollInterval = 500 * time.Millisecond
	migrationLockWaitBudget   = 120 * time.Second
)

// RunMigrations 执行所有迁移。
//
// 副本可能并发启动：先在一条专用连接上取 named lock 把迁移串行化，拿到锁的副本才跑
// gormigrate，其余副本轮询等待；等待超过 migrationLockWaitBudget 就放弃并报错，交给
// main.go 的 log.Fatalf 退出，由 k8s 重启后重试。
func RunMigrations(db *gorm.DB) error {
	return withMigrationLock(db, func() error {
		m := gormigrate.New(db, gormigrate.DefaultOptions, migrationList())
		return m.Migrate()
	})
}

// withMigrationLock 在持有迁移 named lock 期间执行 fn。
//
// named lock 是会话级的，而 gorm 的 *gorm.DB 从连接池里取连接：如果直接用
// db.Exec("GET_LOCK") 加锁，锁可能落在连接 A 上，随后 fn 里的迁移语句却从
// 连接 B 跑，锁在归还连接池的那一刻就形同虚设。因此这里用 sqlDB.Conn(ctx) 单独要一条
// 连接、全程只用它做加锁/解锁；fn 内部的迁移仍然照常走连接池，named lock 不绑定数据，
// 这样是安全的。副本崩溃时这条专用连接断开，MySQL 会自动释放锁，无需人工介入。
func withMigrationLock(db *gorm.DB, fn func() error) error {
	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("migrations: get *sql.DB: %w", err)
	}

	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrations: acquire dedicated connection for migration lock: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if err := acquireMigrationLock(ctx, conn); err != nil {
		return err
	}
	defer releaseMigrationLock(ctx, conn)

	return fn()
}

// acquireMigrationLock 轮询 GET_LOCK 直到拿到锁或等待预算耗尽。
//
// 超时参数写 0 而不是让 GET_LOCK 自己阻塞，是为了让等待有明确上界、可观测：拿不到锁
// 时立刻返回，不会让副本静默挂起到被存活探针杀掉。
//
// 返回值扫进 sql.NullInt64 而不是 int：GET_LOCK 有三种结果——1 拿到、0 没拿到、
// NULL 发生了错误（连接被杀、锁名超长）。只有 1 算拿到，另外两种都继续轮询、最终以
// 那条「等迁移锁超时」的错误收场。直接扫进 int 的话，NULL 会变成一个
// 「converting NULL to int is unsupported」的驱动错误——那条消息既不说明是等锁失败，
// 也会把排查引向「扫描类型」这个完全无关的方向。
func acquireMigrationLock(ctx context.Context, conn *sql.Conn) error {
	deadline := time.Now().Add(migrationLockWaitBudget)
	for {
		var locked sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", migrationLockName).Scan(&locked); err != nil {
			return fmt.Errorf("migrations: try named lock: %w", err)
		}
		if locked.Valid && locked.Int64 == 1 {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("migrations: timed out after %s waiting for the migration lock %q; another replica is likely still migrating",
				migrationLockWaitBudget, migrationLockName)
		}
		time.Sleep(migrationLockPollInterval)
	}
}

// releaseMigrationLock 解锁；专用连接紧接着就会被关闭，即便这里失败，MySQL 也会在
// 连接断开时释放这条会话级的锁，因此这里只记日志、不把错误抛给调用方。
//
// 同样扫进 sql.NullInt64：RELEASE_LOCK 在锁不存在时返回 NULL，扫进 int 会得到一条
// 与「解锁」毫无关系的类型转换告警。
func releaseMigrationLock(ctx context.Context, conn *sql.Conn) {
	var unlocked sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(?)", migrationLockName).Scan(&unlocked); err != nil {
		logger.Ctx(ctx).Warn("release migration lock", zap.Error(err))
	}
}

// baseline 是一份按领域合并的首发基线：编号、它建的表（回滚按反序回收）与按顺序执行的
// 建表语句。
type baseline struct {
	id     string
	tables []string
	sql    []string
}

// migration 把基线包成一条 gormigrate 迁移。语句逐条执行：MySQL 的 DDL 不是事务性的，
// 停在第一条失败语句上，后面的都不会跑。
func (b baseline) migration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: b.id,
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range b.sql {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for i := len(b.tables) - 1; i >= 0; i-- {
				if err := tx.Exec("DROP TABLE IF EXISTS " + b.tables[i]).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// baselines 按领域排：账号、设备、同步、会话。账号在最前是为了让整个链的第一条语句建
// users——现存库里一定已经有这张表，旧库因此停在第一步、什么也不改。
var baselines = []baseline{
	accountBaseline,
	deviceBaseline,
	syncBaseline,
	sessionBaseline,
}

// migrationList 按编号升序列出全部迁移。首发版本部署前四份基线仍可修改；此后新增迁移
// 取当天日期编号，追加在末尾（见本文件开头的规范）。
func migrationList() []*gormigrate.Migration {
	list := make([]*gormigrate.Migration, 0, len(baselines)+12)
	for _, b := range baselines {
		list = append(list, b.migration())
	}
	list = append(list,
		appSharesMigration(),
		migration202612140201GitRepos(),
		migration202612140301GitRepoUpstream(),
		migration202612140401ReviewAttachments(),
		sessionOriginMigration(),
		migration202612160101(),
		sessionBackgroundAgentsMigration(),
		migration202612230501(),
		migration202612230601(),
		migration202612230701(),
		migration202612240101PluginUIFiles(),
		migration202612240102PluginPreinstalls(),
		migration202612260101(),
	)
	return list
}
