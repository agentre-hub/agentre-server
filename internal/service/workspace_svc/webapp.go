package workspace_svc

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
)

// WebAppRowView 是控制台应用页读取的一条已同步网页应用定义。
type WebAppRowView struct {
	SyncID    string
	Version   int64
	UpdatedAt int64
	Payload   syncwire.WebAppPayload
}

func (s *workspaceSvc) ListWebApps(ctx context.Context, userID int64) ([]WebAppRowView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindWebApp})
	if err != nil {
		return nil, err
	}
	out := make([]WebAppRowView, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var payload syncwire.WebAppPayload
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			continue
		}
		out = append(out, WebAppRowView{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.SyncUpdatedAt,
			Payload:   payload,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ni := strings.ToLower(out[i].Payload.Name)
		nj := strings.ToLower(out[j].Payload.Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].SyncID < out[j].SyncID
	})
	return out, nil
}

func (s *workspaceSvc) DeleteWebApp(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error) {
	res, err := deleteSimpleSyncObject(ctx, userID, sync_entity.KindWebApp, syncID, "workspace_svc.DeleteWebApp")
	if err != nil {
		return nil, err
	}
	// 删除网页应用后同时尽力撤销它的分享记录，保证原分享链接立即失效。
	if shares := app_share_svc.Default(); shares != nil {
		if sh, gerr := shares.GetByRef(ctx, userID, app_share_entity.KindWeb, syncID, ""); gerr == nil && sh != nil && sh.ID > 0 {
			_ = shares.Delete(ctx, userID, sh.ID)
		}
	}
	return res, nil
}
