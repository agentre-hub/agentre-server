package agent_session_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
)

// 保存的对话占用的帧载荷字节（规格 2026-12-03「账号」「用量」）。JOIN 保存名单是
// 口径的一半：帧表里可能有没进名单的对话，它们不算「保存的对话」。
const savedSessionBytesByUsersSQL = "SELECT f.user_id AS user_id, COALESCE(SUM(LENGTH(f.payload)),0) AS bytes " +
	"FROM agent_session_durable_frames AS f " +
	"JOIN agent_session_saves AS s ON s.user_id = f.user_id AND s.conversation_id = f.conversation_id " +
	"WHERE f.user_id IN ? GROUP BY f.user_id"

func (r *durableFrameRepo) SavedSessionBytesByUsers(
	ctx context.Context, userIDs []int64,
) (map[int64]int64, error) {
	if len(userIDs) == 0 {
		return map[int64]int64{}, nil
	}
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		Bytes  int64 `gorm:"column:bytes"`
	}
	if err := db.Ctx(ctx).Raw(savedSessionBytesByUsersSQL, userIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.Bytes
	}
	return out, nil
}
