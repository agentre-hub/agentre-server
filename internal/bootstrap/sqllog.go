package bootstrap

import (
	"context"
	"fmt"

	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/pkg/sqllog"
)

// InstallSQLLogging 在数据库刚打开、任何语句（包括迁移）之前给默认库和 dbs 里的每个库
// 装上 SQL 日志保护。装不上就让启动失败，不带着未保护的库继续跑。
func InstallSQLLogging(ctx context.Context, cfg *configs.Config) error {
	if err := sqllog.Install(db.Default()); err != nil {
		return fmt.Errorf("install sql logging on the default database: %w", err)
	}
	ok, err := cfg.Has(ctx, "dbs")
	if err != nil {
		return fmt.Errorf("check dbs config: %w", err)
	}
	if !ok {
		return nil
	}
	var groups db.GroupConfig
	if err := cfg.Scan(ctx, "dbs", &groups); err != nil {
		return fmt.Errorf("scan dbs config: %w", err)
	}
	for name := range groups {
		if name == "default" {
			continue
		}
		if err := sqllog.Install(db.Use(name)); err != nil {
			return fmt.Errorf("install sql logging on database %q: %w", name, err)
		}
	}
	return nil
}
