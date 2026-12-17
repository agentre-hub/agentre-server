package orgwrite

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

var reviewCascadeKinds = []string{
	sync_entity.KindReview,
	sync_entity.KindReviewActivity,
	sync_entity.KindReviewThread,
	sync_entity.KindReviewComment,
	sync_entity.KindReviewMark,
}

// TombstoneProjectReviews 把归属 projectSyncIDs 的全部审阅及其动态、对话串与评论一并落墓碑。
//
// 必须在主行的写入事务里调用（WithTx / WithBatch），且排在主行落墓碑之前，主行因此拿到
// 这次操作推进到的最高版本号，提交后一次广播即可。读查询固定为一次 ListByKinds。
func TombstoneProjectReviews(ctx context.Context, userID int64, projectSyncIDs map[string]bool) (int, error) {
	if len(projectSyncIDs) == 0 {
		return 0, nil
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, reviewCascadeKinds)
	if err != nil {
		return 0, err
	}

	reviewIDs := map[string]bool{}
	var reviewRows []*sync_entity.SyncObject
	for _, row := range rows {
		if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindReview {
			continue
		}
		var p syncwire.ReviewPayload
		if json.Unmarshal([]byte(row.Payload), &p) != nil || !projectSyncIDs[p.ProjectSyncID] {
			continue
		}
		reviewIDs[row.SyncID] = true
		reviewRows = append(reviewRows, row)
	}
	if len(reviewIDs) == 0 {
		return 0, nil
	}

	var childRows []*sync_entity.SyncObject
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindReviewActivity:
			var p syncwire.ReviewActivityPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil && reviewIDs[p.ReviewSyncID] {
				childRows = append(childRows, row)
			}
		case sync_entity.KindReviewThread:
			var p syncwire.ReviewThreadPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil && reviewIDs[p.ReviewSyncID] {
				childRows = append(childRows, row)
			}
		case sync_entity.KindReviewComment:
			var p syncwire.ReviewCommentPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil && reviewIDs[p.ReviewSyncID] {
				childRows = append(childRows, row)
			}
		case sync_entity.KindReviewMark:
			var p syncwire.ReviewMarkPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil && reviewIDs[p.ReviewSyncID] {
				childRows = append(childRows, row)
			}
		}
	}

	now := time.Now().UnixMilli()
	cascaded := 0
	for _, row := range append(childRows, reviewRows...) {
		version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
		if err != nil {
			return cascaded, err
		}
		n, err := sync_repo.SyncObject().Tombstone(ctx, row.ID, version, now)
		if err != nil {
			return cascaded, err
		}
		cascaded += int(n)
	}
	return cascaded, nil
}

// ClearIssueFromReviews 把关联到指定任务的审阅上的 issue_sync_id 清为空串，保留载荷里的其余键。
//
// 必须在删任务的同一个事务里调用（WithTx / WithBatch），且排在任务主行落墓碑之前。
// 读查询固定为一次 ListByKinds。
func ClearIssueFromReviews(ctx context.Context, userID int64, issueSyncID string) (int, error) {
	if issueSyncID == "" {
		return 0, nil
	}
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindReview})
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, row := range rows {
		if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindReview {
			continue
		}
		var p syncwire.ReviewPayload
		if json.Unmarshal([]byte(row.Payload), &p) != nil || p.IssueSyncID != issueSyncID {
			continue
		}
		payload, err := MergeFields(row.Payload, map[string]any{"issue_sync_id": ""})
		if err != nil {
			return updated, err
		}
		row.Payload = payload
		if err := WriteRow(ctx, userID, row); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}
