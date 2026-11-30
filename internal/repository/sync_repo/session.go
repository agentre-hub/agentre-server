package sync_repo

import (
	"context"

	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/sqllog"
)

// 本包发往 sync_objects / sync_avatars 的每一条语句都经这里取 gorm 会话：
// sqllog 让日志与 trace 里只剩占位符，并把账号与对象作为字段带进日志。
//
// 载荷里有加密的供应商 key、明文的 prompt 与环境变量，头像表里是正文，两者都不许出现在日志或
// span 里；而失败原因、表名、账号与同步标识必须看得见。逐条语句去绕 gorm 会漏，所以
// 换成「一个入口」——新的语句只要经这几个函数取会话就自动被盖住，守卫用例
// （guard_test.go）盯着有没有人绕过。
func objectSession(ctx context.Context, userID int64, syncID, kind string) *gorm.DB {
	return sqllog.Session(ctx, sqllog.Row{
		Table:  sqllog.TableSyncObjects,
		UserID: userID,
		SyncID: syncID,
		Kind:   kind,
	})
}

// objectRowSession 是只认主键的那一类写入（墓碑）：同步标识不在手上，日志用 rowId 定位。
func objectRowSession(ctx context.Context, id int64) *gorm.DB {
	return sqllog.Session(ctx, sqllog.Row{Table: sqllog.TableSyncObjects, RowID: id})
}

// batchObjectSession 是「一批行」的会话：账号取自第一行（一次 Push 的一批属于一个账号），
// 类型只在整批相同时才记——混着几种类型时写一个型号反而是误导。
func batchObjectSession(ctx context.Context, objs []*sync_entity.SyncObject) *gorm.DB {
	row := sqllog.Row{Table: sqllog.TableSyncObjects}
	if len(objs) > 0 {
		row.UserID = objs[0].UserID
		row.Kind = objs[0].Kind
		for _, obj := range objs {
			if obj.Kind != row.Kind {
				row.Kind = ""
				break
			}
		}
	}
	return sqllog.Session(ctx, row)
}

// avatarSession 的 contentHash 是那一行的主键（内容哈希，不是正文），没有单行时留空。
func avatarSession(ctx context.Context, userID int64, contentHash string) *gorm.DB {
	return sqllog.Session(ctx, sqllog.Row{
		Table:  sqllog.TableSyncAvatars,
		UserID: userID,
		Hash:   contentHash,
	})
}
