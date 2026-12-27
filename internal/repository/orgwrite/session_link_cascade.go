package orgwrite

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// TombstoneLinksOfSession 把这条会话的全部任务关联落墓碑，交回用掉的最高版本号（一条都没有
// 时为 0）。
//
// **只能在写入事务里调用**（WithTx / WithBatch），与会话移出账号同一个事务：分开提交时，中途
// 失败会留下没有人看得见、却照常同步到每台机器的关联。
func TombstoneLinksOfSession(ctx context.Context, userID int64, conversationID string) (int64, error) {
	if conversationID == "" {
		return 0, nil
	}
	return tombstoneSessionLinks(ctx, userID, func(p syncwire.SessionIssueLinkPayload) bool {
		return p.ConversationID == conversationID
	})
}

// TombstoneLinksOfIssues 把这些任务的全部会话关联落墓碑，其余同 TombstoneLinksOfSession。
func TombstoneLinksOfIssues(ctx context.Context, userID int64, issueSyncIDs map[string]bool) (int64, error) {
	if len(issueSyncIDs) == 0 {
		return 0, nil
	}
	return tombstoneSessionLinks(ctx, userID, func(p syncwire.SessionIssueLinkPayload) bool {
		return issueSyncIDs[p.IssueSyncID]
	})
}

func tombstoneSessionLinks(
	ctx context.Context, userID int64, pick func(syncwire.SessionIssueLinkPayload) bool,
) (int64, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{syncwire.KindSessionIssueLink})
	if err != nil {
		return 0, err
	}
	var picked []*sync_entity.SyncObject
	for _, row := range rows {
		var p syncwire.SessionIssueLinkPayload
		if json.Unmarshal([]byte(row.Payload), &p) == nil && pick(p) {
			picked = append(picked, row)
		}
	}
	return tombstoneRows(ctx, userID, picked)
}

// TombstoneDispatchesOfSession 把任一端是这条会话的派发记录全部落墓碑，其余同
// TombstoneLinksOfSession。另一端还保存着也一样删：记录说的是两条会话之间的事。
func TombstoneDispatchesOfSession(ctx context.Context, userID int64, conversationID string) (int64, error) {
	if conversationID == "" {
		return 0, nil
	}
	rows, err := sync_repo.SyncObject().ListSessionDispatches(ctx, userID, conversationID)
	if err != nil {
		return 0, err
	}
	return tombstoneRows(ctx, userID, rows)
}

func tombstoneRows(ctx context.Context, userID int64, rows []*sync_entity.SyncObject) (int64, error) {
	now := time.Now().UnixMilli()
	var last int64
	for _, row := range rows {
		version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
		if err != nil {
			return last, err
		}
		if _, err := sync_repo.SyncObject().Tombstone(ctx, row.ID, version, now); err != nil {
			return last, err
		}
		last = version
	}
	return last, nil
}
