package sync_repo

import (
	"context"

	"gorm.io/gorm"
)

// 账号同步数据占用的两条聚合语句（规格 2026-12-03「账号」「用量」）：
// 对象载荷字节 + 头像正文字节。LENGTH 返回字节数，正是「存储」要的那个单位。
const objectBytesByUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(payload)),0) AS bytes " +
	"FROM sync_objects WHERE user_id IN ? GROUP BY user_id"

const avatarBytesByUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(content)),0) AS bytes " +
	"FROM sync_avatars WHERE user_id IN ? GROUP BY user_id"

// 用量页的全站口径：同两条聚合语句去掉账号名单，按账号分组读出全部账号。
const objectBytesAllUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(payload)),0) AS bytes " +
	"FROM sync_objects GROUP BY user_id"

const avatarBytesAllUsersSQL = "SELECT user_id, COALESCE(SUM(LENGTH(content)),0) AS bytes " +
	"FROM sync_avatars GROUP BY user_id"

// StorageBytesByUsers 一条 GROUP BY 读一页账号的对象载荷，再一条读头像正文，按账号
// 相加。两条语句各自经脱敏会话取连接：载荷与头像正文不许进日志（见 session.go）。
//
// 会话的账号记 0：一次查询跨一页账号，没有单个 user_id 可记；语句里的占位符仍然让
// 载荷本身不出现在日志里。
func (r *objectRepo) StorageBytesByUsers(ctx context.Context, userIDs []int64) (map[int64]int64, error) {
	if len(userIDs) == 0 {
		return map[int64]int64{}, nil
	}
	objects, err := sumBytesByUser(objectSession(ctx, 0, "", "").Raw(objectBytesByUsersSQL, userIDs))
	if err != nil {
		return nil, err
	}
	avatars, err := sumBytesByUser(avatarSession(ctx, 0, "").Raw(avatarBytesByUsersSQL, userIDs))
	if err != nil {
		return nil, err
	}
	for userID, bytes := range avatars {
		objects[userID] += bytes
	}
	return objects, nil
}

// StorageBytesByAllUsers 与 StorageBytesByUsers 同口径，只是不传账号名单：用量页的
// 合计与排行都是全站读，一次 GROUP BY 比按账号逐条查省得多。
func (r *objectRepo) StorageBytesByAllUsers(ctx context.Context) (map[int64]int64, error) {
	objects, err := sumBytesByUser(objectSession(ctx, 0, "", "").Raw(objectBytesAllUsersSQL))
	if err != nil {
		return nil, err
	}
	avatars, err := sumBytesByUser(avatarSession(ctx, 0, "").Raw(avatarBytesAllUsersSQL))
	if err != nil {
		return nil, err
	}
	for userID, bytes := range avatars {
		objects[userID] += bytes
	}
	return objects, nil
}

// sumBytesByUser 把一条按账号聚合的查询收成 map；没有行的账号不出现在结果里
// （调用方按 0 处理）。
func sumBytesByUser(tx *gorm.DB) (map[int64]int64, error) {
	var rows []struct {
		UserID int64 `gorm:"column:user_id"`
		Bytes  int64 `gorm:"column:bytes"`
	}
	if err := tx.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int64]int64, len(rows))
	for _, row := range rows {
		out[row.UserID] = row.Bytes
	}
	return out, nil
}
