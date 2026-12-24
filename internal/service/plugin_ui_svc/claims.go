package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 登记：账号里一项内容（位置加名称）同时只由一个启用中的插件接管。
//
// 判断占用与随后的写入必须在同一个 orgwrite.WithTx 里：它一开头就锁住账号序列那一行，
// 两个副本上同时到的请求因此先后进行，后一个读到的是前一个已经提交的结果。

// occupant 是一个占着接管内容的启用中插件。
type occupant struct {
	row      *sync_entity.SyncObject
	conflict syncwire.PluginClaimConflict
}

func livePlugins(ctx context.Context, userID int64) ([]*sync_entity.SyncObject, error) {
	return sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPlugin})
}

// claimOccupants 找出 rows 里占着 ui 任何一项接管的启用中插件，selfSyncID 自己不算；
// 按同步标识排序。
func claimOccupants(rows []*sync_entity.SyncObject, selfSyncID string, ui *syncwire.PluginManifestUI) []occupant {
	wanted := supportedClaims(ui)
	if len(wanted) == 0 {
		return nil
	}
	var out []occupant
	for _, row := range rows {
		if row == nil || row.IsDeleted() || row.SyncID == selfSyncID {
			continue
		}
		var p syncwire.PluginPayload
		if json.Unmarshal([]byte(row.Payload), &p) != nil || !p.Enabled {
			continue
		}
		held := supportedClaims(p.Manifest.UI)
		var shared []syncwire.PluginUIClaim
		for _, claim := range wanted {
			if slices.Contains(held, claim) {
				shared = append(shared, claim)
			}
		}
		if len(shared) > 0 {
			out = append(out, occupant{row: row, conflict: syncwire.PluginClaimConflict{
				SyncID: row.SyncID, Name: p.Name, Claims: shared,
			}})
		}
	}
	slices.SortFunc(out, func(a, b occupant) int { return strings.Compare(a.row.SyncID, b.row.SyncID) })
	return out
}

// supportedClaims 是规范化后的接管内容。界面接口版本高于当前支持的插件不运行，一项都不占；
// 当前版本不认识的位置也不参与登记。
func supportedClaims(ui *syncwire.PluginManifestUI) []syncwire.PluginUIClaim {
	if ui == nil || !ui.APISupported() {
		return nil
	}
	out := make([]syncwire.PluginUIClaim, 0, len(ui.Claims))
	for _, claim := range ui.Claims {
		switch claim.Placement {
		case syncwire.PluginUIPlacementTag, syncwire.PluginUIPlacementFence:
			claim.Name = strings.ToLower(claim.Name)
			out = append(out, claim)
		}
	}
	return out
}

// consented 报告用户是否同意停用全部占用者。
func consented(occupants []occupant, replaceSyncIDs []string) bool {
	return !slices.ContainsFunc(occupants, func(o occupant) bool {
		return !slices.Contains(replaceSyncIDs, o.row.SyncID)
	})
}

func conflictsOf(occupants []occupant) []syncwire.PluginClaimConflict {
	var out []syncwire.PluginClaimConflict
	for _, o := range occupants {
		out = append(out, o.conflict)
	}
	return out
}

// disableOccupants 停用占用者，各取一个版本号。要排在新接管者落库之前：下行按版本升序
// 到达，接收端因此不会先看到两个插件同时接管一项内容。
func disableOccupants(ctx context.Context, userID int64, occupants []occupant) error {
	for _, o := range occupants {
		if err := writeEnabled(ctx, userID, o.row, false); err != nil {
			return err
		}
	}
	return nil
}

func writeEnabled(ctx context.Context, userID int64, row *sync_entity.SyncObject, enabled bool) error {
	payload, err := orgwrite.MergeFields(row.Payload, map[string]any{"enabled": enabled})
	if err != nil {
		return err
	}
	row.Payload = payload
	return orgwrite.WriteRow(ctx, userID, row)
}
