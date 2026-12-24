package plugin_ui_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 登记：一项内容（位置加名称）由谁显示，只取决于各插件落库的启停与 claimed_at，规则是
// syncwire.ResolvePluginUIOwners。换由别的插件显示时，原来那个的定义不改。
//
// 取 claimed_at 与随后的写入必须在同一个 orgwrite.WithTx 里：它一开头就锁住账号序列那一行，
// 两个副本上同时到的请求因此先后进行，后一个一定取到更晚的时间。

func livePlugins(ctx context.Context, userID int64) ([]*sync_entity.SyncObject, error) {
	return sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPlugin})
}

// enabledUI 是账号里一个启用中的界面插件。
type enabledUI struct {
	syncID  string
	payload syncwire.PluginPayload
}

func enabledUIs(rows []*sync_entity.SyncObject) []enabledUI {
	var out []enabledUI
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var p syncwire.PluginPayload
		if json.Unmarshal([]byte(row.Payload), &p) != nil || !p.Enabled || p.Manifest.UI == nil {
			continue
		}
		out = append(out, enabledUI{syncID: row.SyncID, payload: p})
	}
	return out
}

func (e enabledUI) holder() syncwire.PluginUIHolder {
	return syncwire.PluginUIHolder{SyncID: e.syncID, UI: e.payload.Manifest.UI, ClaimedAt: e.payload.ClaimedAt}
}

func holdersOf(plugins []enabledUI) []syncwire.PluginUIHolder {
	out := make([]syncwire.PluginUIHolder, 0, len(plugins))
	for _, p := range plugins {
		out = append(out, p.holder())
	}
	return out
}

func nameIn(plugins []enabledUI) func(syncID string) string {
	names := make(map[string]string, len(plugins))
	for _, p := range plugins {
		names[p.syncID] = p.payload.Name
	}
	return func(syncID string) string { return names[syncID] }
}
