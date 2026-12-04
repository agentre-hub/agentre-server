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

// 用量页的全站口径：保存名单 JOIN 帧之后按账号分组，不再传账号名单；
// 条数是一条 COUNT，不把名单读回来。
const savedSessionBytesAllUsersSQL = "SELECT f.user_id AS user_id, COALESCE(SUM(LENGTH(f.payload)),0) AS bytes " +
	"FROM agent_session_durable_frames AS f " +
	"JOIN agent_session_saves AS s ON s.user_id = f.user_id AND s.conversation_id = f.conversation_id " +
	"GROUP BY f.user_id"

const savedSessionCountAllSQL = "SELECT COUNT(*) FROM agent_session_saves"

// 「占用最多的账号」每一行的条数：只数排行里那几个账号的保存名单。
const savedSessionCountsByUsersSQL = "SELECT user_id, COUNT(*) AS n FROM agent_session_saves " +
	"WHERE user_id IN ? GROUP BY user_id"

// UsageRepo 是后台用量页要的跨账号聚合读取。不并进 DurableFrameRepo：镜像器的手写
// 替身显式实现了那个接口，加一个方法就得跟着改一遍；用量页只需要这一份窄能力。
type UsageRepo interface {
	// SavedSessionBytesByAllUsers 给出全站每个账号「保存的对话」占用的字节数。
	SavedSessionBytesByAllUsers(ctx context.Context) (map[int64]int64, error)
	// SavedSessionCountAll 数出全站保存名单的条数。
	SavedSessionCountAll(ctx context.Context) (int64, error)
	// SavedSessionCountsByUsers 给出这几个账号各自保存名单的条数；没有保存的账号不在
	// 结果里。
	SavedSessionCountsByUsers(ctx context.Context, userIDs []int64) (map[int64]int64, error)
}

func (r *durableFrameRepo) SavedSessionBytesByAllUsers(
	ctx context.Context,
) (map[int64]int64, error) {
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		Bytes  int64 `gorm:"column:bytes"`
	}
	if err := db.Ctx(ctx).Raw(savedSessionBytesAllUsersSQL).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.Bytes
	}
	return out, nil
}

func (r *durableFrameRepo) SavedSessionCountAll(ctx context.Context) (int64, error) {
	var n int64
	if err := db.Ctx(ctx).Raw(savedSessionCountAllSQL).Scan(&n).Error; err != nil {
		return 0, err
	}
	return n, nil
}

func (r *durableFrameRepo) SavedSessionCountsByUsers(
	ctx context.Context, userIDs []int64,
) (map[int64]int64, error) {
	if len(userIDs) == 0 {
		return map[int64]int64{}, nil
	}
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		N      int64 `gorm:"column:n"`
	}
	if err := db.Ctx(ctx).Raw(savedSessionCountsByUsersSQL, userIDs).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.N
	}
	return out, nil
}
