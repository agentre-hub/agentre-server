package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

func (s *pluginUISvc) Enable(
	ctx context.Context, userID int64, req syncwire.PluginEnableRequest,
) (*syncwire.PluginEnableResult, error) {
	result := &syncwire.PluginEnableResult{}
	var written int64
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, req.SyncID)
		if err != nil {
			return err
		}
		if row == nil || row.Kind != sync_entity.KindPlugin {
			return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
		}
		if row.IsDeleted() {
			return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
		}
		var payload syncwire.PluginPayload
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			return err
		}
		if payload.Manifest.UI == nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		live, err := livePlugins(ctx, userID)
		if err != nil {
			return err
		}
		plugins := enabledUIs(live)
		holders := holdersOf(plugins)
		if payload.Enabled {
			owners := syncwire.ResolvePluginUIOwners(holders)
			if len(owners.ShownByOthers(row.SyncID, payload.Manifest.UI.Claims, nameIn(plugins))) == 0 {
				result.Version = row.Version
				return nil
			}
		}
		// 停用着的不在 holders 里，它自己上一次的时间也要算进去：claimed_at 只增不减。
		self := syncwire.PluginUIHolder{SyncID: row.SyncID, ClaimedAt: payload.ClaimedAt}
		if err := writeChoice(ctx, userID, row, syncwire.NextPluginClaimedAt(s.now(), append(holders, self))); err != nil {
			return err
		}
		result.Version, written = row.Version, row.Version
		return nil
	}); err != nil {
		return nil, err
	}
	orgwrite.Broadcast(ctx, userID, written)
	logger.Ctx(ctx).Info("plugin_ui_svc: plugin enable requested",
		zap.Int64("userId", userID), zap.String("syncId", req.SyncID),
		zap.Int64("version", written))
	return result, nil
}

// writeChoice 启用 row，并记下用户选择它的时间。
func writeChoice(ctx context.Context, userID int64, row *sync_entity.SyncObject, claimedAt int64) error {
	payload, err := orgwrite.MergeFields(row.Payload, map[string]any{"enabled": true, "claimed_at": claimedAt})
	if err != nil {
		return err
	}
	row.Payload = payload
	return orgwrite.WriteRow(ctx, userID, row)
}
