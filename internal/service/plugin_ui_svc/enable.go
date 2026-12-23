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
		if payload.Enabled {
			result.Version = row.Version
			return nil
		}
		live, err := livePlugins(ctx, userID)
		if err != nil {
			return err
		}
		occupants := claimOccupants(live, row.SyncID, payload.Manifest.UI)
		if !consented(occupants, req.ReplaceSyncIDs) {
			result.Conflicts = conflictsOf(occupants)
			return nil
		}
		if err := disableOccupants(ctx, userID, occupants); err != nil {
			return err
		}
		if err := writeEnabled(ctx, userID, row, true); err != nil {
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
		zap.Int64("version", written), zap.Int("conflictCount", len(result.Conflicts)))
	return result, nil
}
