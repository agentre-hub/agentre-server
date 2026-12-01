package healthz_ctr

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"

	api "github.com/agentre-hub/agentre-server/internal/api/healthz"
)

type Healthz struct{}

func NewHealthz() *Healthz { return &Healthz{} }

func (h *Healthz) Healthz(ctx context.Context, _ *api.HealthzRequest) (*api.HealthzResponse, error) {
	// 同步契约版本不依赖任何外部依赖：库或 Redis 挂着也要报出来。
	resp := &api.HealthzResponse{Status: "ok", SyncVersion: syncwire.ContractVersion}
	if sqlDB, err := db.Default().DB(); err == nil {
		resp.DBPing = sqlDB.PingContext(ctx) == nil
	}
	resp.Redis = redis.Default().Ping(ctx).Err() == nil
	return resp, nil
}
