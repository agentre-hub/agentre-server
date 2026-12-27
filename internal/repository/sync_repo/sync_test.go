package sync_repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 账号已经分配过版本（稳态的每一次取号）：推进走一条只按 user_id 定位的普通 UPDATE，
// 不发 INSERT … ON DUPLICATE KEY UPDATE。
//
// 两者在「推进是一条语句、由数据库原子完成」上等价，差别在锁的范围。MySQL 9.7 实测
// （.dev-kit/artifacts/db-perf-fixes/nextversion-lock/）：upsert 命中已有行时还会在
// 主键的 supremum 伪记录上持一把 X 锁到提交，别的账号的取号于是排在它后面等到超时——
// 一个账号的长 Push 事务串行化了全站。普通 UPDATE 只锁这一行，同账号仍然串行，
// 他账号不受影响。
//
// 取回分配到的值走的是同一事务里的一条 SELECT，而**不是** LAST_INSERT_ID()：
// sync_account_seqs 有 AUTO_INCREMENT 的 id，一次真的插入了行的 INSERT 会把自增值写进
// 同一个连接级变量，把 LAST_INSERT_ID(expr) 存进去的版本号顶掉（MySQL 9.7 实测：期望 5、
// 实得 1）。
func TestNextVersion_GivenExistingSeqRow_ThenPlainUpdateWithoutUpsert(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		`UPDATE sync_account_seqs SET version_seq = version_seq + ?, updatetime = ? WHERE user_id = ?`)).
		WithArgs(int64(3), sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT version_seq FROM sync_account_seqs WHERE user_id = ?`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(45)))
	mock.ExpectCommit()

	v, err := r.NextVersion(ctx, 7, 3)
	assert.NoError(t, err)
	assert.Equal(t, int64(45), v)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号还没有序列行（没经过建号预建）时 UPDATE 命中 0 行：这时才落回
// INSERT … ON DUPLICATE KEY UPDATE。不能是普通 INSERT——同一账号的两次首次取号并发时，
// 两边的 UPDATE 都命中 0 行，后到的那条 INSERT 必须由 ON DUPLICATE 分支接住、在对方
// 提交之后推进同一行，而不是撞唯一键失败。
func TestNextVersion_GivenFirstAllocation_ThenFallsBackToUpsertAndReadsTheColumnBack(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE sync_account_seqs SET`)).
		WithArgs(int64(3), sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO sync_account_seqs (user_id, version_seq, updatetime)`)+
		`.*`+regexp.QuoteMeta(`ON DUPLICATE KEY UPDATE version_seq = version_seq + ?, updatetime = ?`)).
		WithArgs(int64(7), int64(3), sqlmock.AnyArg(), int64(3), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT version_seq FROM sync_account_seqs WHERE user_id = ?`)).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(3)))
	mock.ExpectCommit()

	v, err := r.NextVersion(ctx, 7, 3)
	assert.NoError(t, err)
	assert.Equal(t, int64(3), v, "首次分配交回的是 version_seq 本身，不是自增 id")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 推进本身失败要如实上抛，不能当成「命中 0 行」掉进 INSERT 分支——那会把一次数据库
// 错误变成一次多余的写入尝试。
func TestNextVersion_GivenUpdateFails_ThenRollsBackWithoutInsert(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE sync_account_seqs SET`)).WillReturnError(assert.AnError)
	mock.ExpectRollback()

	_, err := r.NextVersion(ctx, 7, 1)
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 建号时预建账号的 seq 行（决策 20）：version_seq 从 0 起，一条语句、不自开事务——它跟着
// 调用方 ctx 里的建号事务走，建号回滚它也回滚。重复键分支是一句空赋值：那一行若已存在，
// version_seq 与 updatetime 一个字都不动，已分配出去的版本号不会被拨回 0。
func TestEnsureSeq_GivenNewAccount_ThenInsertsZeroSeqRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectExec(regexp.QuoteMeta(
		`INSERT INTO sync_account_seqs (user_id, version_seq, updatetime) VALUES (?, 0, ?) ON DUPLICATE KEY UPDATE user_id = user_id`)).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	assert.NoError(t, r.EnsureSeq(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 行已存在时空赋值不改任何列，MySQL 报受影响 0 行：那是「已经有了」，不是失败。
func TestEnsureSeq_GivenRowAlreadyExists_ThenNoError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO sync_account_seqs`)).
		WithArgs(int64(7), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))

	assert.NoError(t, r.EnsureSeq(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 写入失败如实上抛：建号事务要靠这个错误回滚，吞掉它就会建出一个没有 seq 行的账号。
func TestEnsureSeq_GivenInsertFails_ThenReturnsError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO sync_account_seqs`)).WillReturnError(assert.AnError)

	assert.ErrorIs(t, r.EnsureSeq(ctx, 7), assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 只读序列的头，一个字都不推进：它回答的是「这个账号的历史到哪为止」，
// 设备送来的游标大于它就说明那段历史不是本账号发出的。
func TestCurrentVersion_GivenExistingSeq_ThenReadsHeadWithoutAdvancingIt(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ?")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(3)))

	v, err := r.CurrentVersion(ctx, 7)
	assert.NoError(t, err)
	assert.Equal(t, int64(3), v)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号一个版本都没分配过（新账号，或库刚被重建）：那是「历史为空」，不是查不到，
// 返回 0 而不是错误——否则整条下行会因为一张空表而失败。
func TestCurrentVersion_GivenNoSeqRow_ThenZero(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ?")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}))

	v, err := r.CurrentVersion(ctx, 7)
	assert.NoError(t, err)
	assert.Zero(t, v)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 没有 last_sync_at 记录 = 首次登录，仓储层返回 (nil, nil) 而不是错误，
// R6a 的「不算超窗口」才判得出来。
func TestFindDeviceState_GivenNoRow_ThenNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_device_states`")).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "device_id", "last_sync_at"}))

	st, err := r.FindDeviceState(ctx, 7, 2)
	assert.NoError(t, err)
	assert.Nil(t, st)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// last_sync_at 也是一条语句的 upsert：同一台设备的上行与下行会并发落到不同副本，
// 先查后写会漏掉其中一次。
func TestTouchDeviceState_GivenNoRow_ThenUpsertsInOneStatement(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`ON DUPLICATE KEY UPDATE`)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	assert.NoError(t, r.TouchDeviceState(ctx, 7, 2, 1700))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 落库的第一步是一条带版本条件的 UPDATE：版本更大才覆盖，两个副本并发写同一行时
// 由行锁裁决，落后的那次条件不成立、改不动任何东西。
//
// 绑定值一并钉死：SET 里恰好 9 列、没有 createtime（命中已有行要保留它首次落地的
// 时间），WHERE 里 version 作为条件再绑一次——少了它就退化成「后到的一定赢」。
func TestSaveObject_GivenGreaterVersion_ThenConditionalUpdateWins(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `sync_objects` SET `agentred_fingerprint`=?,`deleted_at`=?,`kind`=?,"+
			"`origin_fingerprint`=?,`payload`=?,`scope_sync_id`=?,`updated_at`=?,`updatetime`=?,`version`=? "+
			"WHERE user_id=? AND sync_id=? AND version<?")).
		WithArgs("", int64(0), sync_entity.KindProject, "", `{"name":"a"}`, "", int64(0), int64(0), int64(9),
			int64(7), "p1", int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := r.Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: `{"name":"a"}`, Version: 9,
	})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// UPDATE 没命中（行还不存在）才走 INSERT。这条 INSERT **不能**带
// ON DUPLICATE KEY UPDATE：MySQL 的 ON DUPLICATE KEY 命中的是任意唯一键，而
// sync_objects 上还有 uk_sync_objects_natural，带上它就等于把自然键冲突也一起吞掉。
func TestSaveObject_GivenNoRow_ThenPlainInsertWithoutOnDuplicateKey(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).
		WillReturnResult(sqlmock.NewResult(42, 1))
	mock.ExpectCommit()

	assert.NoError(t, r.Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: `{}`, Version: 9,
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// UPDATE 没命中、INSERT 又撞上身份键 = 库里那一行的版本不比本次小。这**不是**一条
// 正常路径，不能吞。
//
// 曾经的读法是「本次上行是 R4 的竞败方，并发的另一次上行抢先落了更新的一版」，据此
// 返回 nil。取号收回写入事务之后（sync_svc.Push）这个局面在同一个账号里出现不了：
// sync_account_seqs 那一行的排他锁持到提交，先取到号的一定先提交，落后的那次拿到的
// 版本号更大、UPDATE 必然命中。因此走到这里只说明有个不变量真的坏了。
//
// 而吞掉它的代价是最坏的一种：这一行从来没落库，Save 却返回成功，Push 于是回给设备
// 一句 Accepted 加一个库里根本不存在的版本号——上行内容就此消失，两端都以为写成功了。
// 一个数据库错误不该被翻译成一次成功。
func TestSaveObject_GivenIdentityConflict_ThenErrorIsLoud(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	identityConflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-p1' for key 'sync_objects.uk_sync_objects_identity'",
	}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(identityConflict)
	mock.ExpectRollback()

	err := r.Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: `{}`, Version: 9,
	})
	assert.ErrorIs(t, err, identityConflict)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 撞上自然键是另一回事，必须响：自然键上另一个 sync_id 还活着，这是 R4b 的兜底。
// 吞掉它意味着本次上行的对象从来没落库、调用方却拿到成功——客户端会永远重推同一个
// sync_id，而库里那一行始终是别人的身份。这条断言就是为了挡住那种「静默成功」。
func TestSaveObject_GivenLocationConflict_ThenErrorIsLoud(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	locationConflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-proj-1-fp-a-project_location' for key 'sync_objects.uk_sync_objects_natural'",
	}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(locationConflict)
	mock.ExpectRollback()

	err := r.Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindProjectLocation, SyncID: "loc-B",
		ScopeSyncID: "proj-1", AgentredFingerprint: "fp-a", Payload: `{}`, Version: 9,
	})
	assert.ErrorIs(t, err, locationConflict)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 条件 UPDATE 自身的失败要如实上抛，不能被当成「没命中」而掉进 INSERT 分支——
// 那会把一个数据库错误变成一次多余的写入尝试。
func TestSaveObject_GivenUpdateFails_ThenErrorPropagatesWithoutInsert(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := r.Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: `{}`, Version: 9,
	})
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 自然键查重只看存活的那一行：墓碑不占（账号, 项目, 指纹），否则删掉再建就建不回来。
func TestFindLocationByNaturalKey_GivenTombstones_ThenOnlyLiveRowMatches(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta(`deleted_at=0`)).
		WithArgs(int64(7), sync_entity.KindProjectLocation, "proj-1", "fp-a", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id", "version"}).AddRow(int64(55), "loc-A", int64(4)))

	got, err := r.FindLocationByNaturalKey(ctx, 7, "proj-1", "fp-a")
	assert.NoError(t, err)
	assert.Equal(t, "loc-A", got.SyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 打墓碑是条件更新，返回受影响行数：已经是墓碑时为 0，由 service 决定这意味着什么。
func TestTombstone_GivenAlreadyTombstoned_ThenZeroRowsAffected(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	n, err := r.Tombstone(ctx, 55, 9, 1700)
	assert.NoError(t, err)
	assert.Equal(t, int64(0), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 下行游标：版本升序、严格大于游标、按 limit 截断。
func TestListSince_GivenCursor_ThenOrderedByVersionAscending(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta(`ORDER BY version ASC`)).
		WithArgs(int64(7), int64(12), 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id", "version"}).
			AddRow(int64(1), "p1", int64(13)).
			AddRow(int64(2), "p2", int64(14)))

	got, err := r.ListSince(ctx, 7, 12, 50)
	assert.NoError(t, err)
	assert.Len(t, got, 2)
	assert.Equal(t, int64(13), got[0].Version)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// web 控制台读账号级快照：按 kind 取全部存活行，不分页、不看游标——
// 这条路径服务的是「总览页列 Agent」「设备展开列项目」，需要的是当前状态的
// 完整集合，不是增量。墓碑必须被过滤掉，否则已删除的 Agent 会在总览重新出现。
func TestListByKinds_GivenKinds_ThenOnlyLiveRowsOfThoseKinds(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta(`AND kind IN (`)+`.*`+regexp.QuoteMeta(`) AND deleted_at=0`)).
		WithArgs(int64(7), sync_entity.KindAgent, syncwire.KindEngineProfile).
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "sync_id"}).
			AddRow(int64(1), sync_entity.KindAgent, "a1").
			AddRow(int64(2), syncwire.KindEngineProfile, "b1"))

	got, err := r.ListByKinds(ctx, 7, []string{sync_entity.KindAgent, syncwire.KindEngineProfile})
	assert.NoError(t, err)
	assert.Len(t, got, 2)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 一台设备离开账号时要落墓碑的那些行，靠 agentred_fingerprint 这一列圈出来
// （它单独成列正是为了让 CLI 覆盖与路径记录 join 得到 devices）。三个条件缺一不可：
// kind 限定住只碰这两类、指纹限定住只碰这台机器、deleted_at=0 把已经生效的墓碑
// 排除在外（再落一次只会白白多占一个版本号）。
func TestListLiveByFingerprint_GivenFingerprint_ThenOnlyLiveRowsOfThoseKinds(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(
		regexp.QuoteMeta(`AND kind IN (`)+`.*`+
			regexp.QuoteMeta(`) AND agentred_fingerprint=? AND deleted_at=0`),
	).
		WithArgs(int64(7), syncwire.KindEngineProfile, sync_entity.KindProjectLocation, "sha256:aaa").
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "sync_id", "agentred_fingerprint"}).
			AddRow(int64(3), syncwire.KindEngineProfile, "b1", "sha256:aaa").
			AddRow(int64(4), sync_entity.KindProjectLocation, "l1", "sha256:aaa"))

	got, err := r.ListLiveByFingerprint(ctx, 7, "sha256:aaa",
		[]string{syncwire.KindEngineProfile, sync_entity.KindProjectLocation})
	assert.NoError(t, err)
	assert.Len(t, got, 2)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 派发记录按会话取：两端任一端是它就算，账号、类型与存活三个条件都在语句里。
func TestListSessionDispatches_GivenAConversation_ThenEitherEndMatchesWithinTheAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta("WHERE user_id=? AND kind=? AND deleted_at=0 AND "+
		"(payload->>'$.dispatcher_conversation_id'=? OR payload->>'$.dispatched_conversation_id'=?) ORDER BY id ASC")).
		WithArgs(int64(7), syncwire.KindSessionDispatch, "conv-1", "conv-1").
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(3), "d-1"))

	got, err := NewSyncObject().ListSessionDispatches(ctx, 7, "conv-1")
	assert.NoError(t, err)
	assert.Len(t, got, 1)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 上报组整份替换：先清掉这台设备的旧清单，再写新的。两步跟着**调用方**的那个事务走
// ——中途失败会让服务端的清单空掉，而调用方还要在同一段事务里清默认设备。自己再开一个
// 事务（gorm 会套成 SAVEPOINT）既不是另一个事务边界，也让「删了却写不进去」的那一半
// 有可能留下。
func TestReplaceSnapshot_GivenItems_ThenDeletesThenInsertsOnTheCallersTransaction(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncLocalPath()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_local_paths`")).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `device_local_paths`")).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return r.ReplaceSnapshot(db.WithContextDB(ctx, tx), 7, 2, []*sync_entity.DeviceLocalPath{
			{UserID: 7, DeviceID: 2, ProjectSyncID: "p1", Path: "/srv/p1"},
		})
	})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestReplaceSnapshot_GivenEmptySnapshot_ThenOnlyDeletesOnTheCallersTransaction(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncLocalPath()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_local_paths`")).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return r.ReplaceSnapshot(db.WithContextDB(ctx, tx), 7, 2, nil)
	})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 写新清单失败时错误原样上抛，由调用方回滚——已经删掉的那份旧清单随事务一起回来，
// 不会留下「清单被清空、新的一行没写进去」的中间态。
func TestReplaceSnapshot_GivenTheInsertFails_ThenTheErrorReachesTheCallerAndRollsBack(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncLocalPath()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_local_paths`")).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `device_local_paths`")).
		WillReturnError(assert.AnError)
	mock.ExpectRollback()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return r.ReplaceSnapshot(db.WithContextDB(ctx, tx), 7, 2, []*sync_entity.DeviceLocalPath{
			{UserID: 7, DeviceID: 2, ProjectSyncID: "p1", Path: "/srv/p1"},
		})
	})
	assert.ErrorIs(t, err, assert.AnError)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// R18：设备记录被删除时，它上报的本机路径清单一并消失。device_id 全局唯一，
// 不需要再传 user_id 校验归属，也不是一个事务（单条 DELETE，没有后续要写的东西）。
func TestDeleteByDevice_GivenDeviceID_ThenDeletesAllRowsForThatDevice(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncLocalPath()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `device_local_paths` WHERE device_id=")).
		WithArgs(int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	assert.NoError(t, r.DeleteByDevice(ctx, 2))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 设备展开页要知道「这台设备上配了路径的项目有哪些」——只看这台设备名下的
// 上报行，不看它的正文（web 端不展示路径，R19），这里只验证按设备取全部行。
func TestListByDevice_GivenDeviceID_ThenReturnsItsReportedRows(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncLocalPath()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `device_local_paths` WHERE user_id=")).
		WithArgs(int64(7), int64(2)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "device_id", "project_sync_id", "path"}).
			AddRow(int64(7), int64(2), "p1", "/srv/p1"))

	got, err := r.ListByDevice(ctx, 7, 2)
	assert.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, "p1", got[0].ProjectSyncID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 同一份头像重复上传不该产生第二行，也不该覆盖已有正文。
func TestSaveAvatar_GivenSameContentTwice_ThenOnConflictDoNothing(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncAvatar()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(`ON DUPLICATE KEY UPDATE`)).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	assert.NoError(t, r.Save(ctx, &sync_entity.SyncAvatar{
		UserID: 7, ContentHash: "h1", Content: "data:image/png;base64,AAAA",
	}))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 决策 9：墓碑保留 30 天，超期由服务端回收。回收语句必须同时带上下界——
// 没有 deleted_at>0 就把存活的行一起删了；没有 deleted_at<cutoff 就把窗口内的
// 墓碑也删了，而那正是还没拉取过的设备赖以知道「这行被删了」的唯一凭据（R6）。
func TestDeleteTombstonesBefore_GivenCutoff_ThenOnlyExpiredTombstonesAreDeleted(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `sync_objects` WHERE deleted_at>0 AND deleted_at<")).
		WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
		WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectCommit()

	n, err := r.DeleteTombstonesBefore(ctx, 1700)
	assert.NoError(t, err)
	assert.Equal(t, int64(3), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 回收必须分批。不分批的一条 DELETE 在 InnoDB 上会把 next-key 锁铺满它扫过的范围
// ——sync_objects 稳态几十万行,一次回收可能删掉其中一大片,期间该账号的上行全被挡
// 在那把锁后面。分批把锁的持有时间切成一小段一小段,每批各自提交。
//
// 循环的收敛条件是「这一批没删满」:删满说明后面大概率还有,必须继续。
func TestDeleteTombstonesBefore_GivenMoreThanOneBatch_ThenDeletesInBoundedChunks(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	for _, affected := range []int64{dbutil.CleanupBatchSize, 7} {
		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `sync_objects` WHERE deleted_at>0 AND deleted_at<")).
			WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
			WillReturnResult(sqlmock.NewResult(0, affected))
		mock.ExpectCommit()
	}

	n, err := r.DeleteTombstonesBefore(ctx, 1700)
	assert.NoError(t, err)
	assert.Equal(t, dbutil.CleanupBatchSize+int64(7), n, "分批之后总数必须仍然是删掉的行数之和")
	assert.NoError(t, mock.ExpectationsWereMet(), "删满一批之后没有继续删下一批")
}

// R16a：头像按哈希存一份，被任何 Agent 引用即保留，无人引用即可回收。
//
// 三个条件缺一不可：引用检查必须按账号相关联（sync_avatars 的主键是「账号 + 哈希」，
// 同一张图完全可能同时存在于两个账号下，拿别人账号的引用决定这一行的生死既会误留
// 也会误删）；只有 kind=agent 的行才算引用；且只有存活的行算数（墓碑不是引用）。
func TestDeleteUnreferencedAvatarsBefore_GivenAccounts_ThenReferenceCheckIsPerAccountAndLiveOnly(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncAvatar()

	mock.ExpectExec(`(?s)DELETE FROM sync_avatars.*NOT EXISTS.*o\.user_id = a\.user_id.*o\.kind = 'agent'.*o\.deleted_at = 0`).
		WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
		WillReturnResult(sqlmock.NewResult(0, 2))

	n, err := r.DeleteUnreferencedBefore(ctx, 1700)
	assert.NoError(t, err)
	assert.Equal(t, int64(2), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 引用检查必须比**列**，不能在语句里现算 JSON。
//
// `JSON_UNQUOTE(JSON_EXTRACT(o.payload,'$.avatar_hash')) = a.content_hash` 是一个
// 函数谓词：优化器无法用它定位任何索引，于是每一个候选头像行都要把该账号的全部
// sync_objects 读上来、逐行解一次 JSON。哈希提成生成列 avatar_hash 之后，这一半才
// 落得到 idx_sync_objects_avatar 上——而只要语句还写着 JSON_EXTRACT，那条索引就是
// 白建的。所以这里正面钉住「比的是列」。
func TestDeleteUnreferencedAvatarsBefore_ComparesTheIndexedColumnNotAJSONExpression(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncAvatar()

	mock.ExpectExec(`(?s)DELETE FROM sync_avatars.*o\.avatar_hash = a\.content_hash`).
		WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	_, err := r.DeleteUnreferencedBefore(ctx, 1700)
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
	assert.NotContains(t, deleteUnreferencedAvatarsSQL, "JSON_EXTRACT",
		"语句里现算 JSON 就等于宣告 idx_sync_objects_avatar 用不上")
}

// 头像行每行带一份 mediumtext,一条不分批的 DELETE 既锁得久、又要把删掉的正文全部
// 写进 undo/binlog。这里同样按批收敛。
func TestDeleteUnreferencedAvatarsBefore_GivenMoreThanOneBatch_ThenDeletesInBoundedChunks(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncAvatar()

	for _, affected := range []int64{dbutil.CleanupBatchSize, 4} {
		mock.ExpectExec(`(?s)DELETE FROM sync_avatars.*LIMIT`).
			WithArgs(int64(1700), int64(dbutil.CleanupBatchSize)).
			WillReturnResult(sqlmock.NewResult(0, affected))
	}

	n, err := r.DeleteUnreferencedBefore(ctx, 1700)
	assert.NoError(t, err)
	assert.Equal(t, dbutil.CleanupBatchSize+int64(4), n)
	assert.NoError(t, mock.ExpectationsWereMet(), "删满一批之后没有继续删下一批")
}

func TestFindAvatar_GivenNoRow_ThenNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncAvatar()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_avatars`")).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "content_hash"}))

	got, err := r.Find(ctx, 7, "h1")
	assert.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Push 在持锁事务里读已有行：整批一条 `sync_id IN`，不是每条 item 一条 SELECT。
// 结果按同步标识归档——sync_id 是 utf8mb4_0900_bin，库里的相等就是 Go 里的字符串相等。
func TestFindMany_GivenSyncIDs_ThenOneInQueryKeyedBySyncID(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_objects` WHERE user_id=? AND sync_id IN (?,?)")).
		WithArgs(int64(7), "p1", "p2").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "sync_id", "version"}).
			AddRow(int64(11), int64(7), "p2", int64(4)))

	got, err := r.FindMany(ctx, 7, []string{"p1", "p2"})
	assert.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, int64(11), got["p2"].ID)
	assert.Nil(t, got["p1"], "库里没有的同步标识不在结果里")
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 占位符数量要有上限：一条 IN 超过一块就分块查，结果合并。
func TestFindMany_GivenMoreThanOneBatch_ThenQueriesInBoundedChunks(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	ids := make([]string, syncObjectBatchSize+1)
	for i := range ids {
		ids[i] = fmt.Sprintf("s%d", i)
	}
	mock.ExpectQuery(fmt.Sprintf(`sync_id IN \((\?,){%d}\?\)$`, syncObjectBatchSize-1)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(1), "s0"))
	mock.ExpectQuery(`sync_id IN \(\?\)$`).
		WithArgs(int64(7), ids[syncObjectBatchSize]).
		WillReturnRows(sqlmock.NewRows([]string{"id", "sync_id"}).AddRow(int64(2), ids[syncObjectBatchSize]))

	got, err := r.FindMany(ctx, 7, ids)
	assert.NoError(t, err)
	assert.Len(t, got, 2)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindMany_GivenNoSyncIDs_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	got, err := r.FindMany(ctx, 7, nil)
	assert.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindMany_GivenQueryFails_ThenErrorPropagates(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_objects`")).WillReturnError(assert.AnError)

	got, err := r.FindMany(ctx, 7, []string{"p1"})
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 自然键批量查重只看存活行。谓词直接写在 uk_sync_objects_natural 的列上：
// live_natural_key 是生成列，存活且属于带自然键的 kind 时等于 kind，否则为 NULL——
// 与 FindLocationByNaturalKey 的「kind=? AND deleted_at=0」同义，而行构造器 IN 整个
// 落在那条唯一键上。
func TestFindLiveByNaturalKeys_GivenKeys_ThenOneRowConstructorQueryKeyedByNaturalKey(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_objects` WHERE user_id=? AND "+
		"(scope_sync_id, agentred_fingerprint, live_natural_key) IN ((?,?,?),(?,?,?))")).
		WithArgs(int64(7), "proj-1", "fp-a", sync_entity.KindProjectLocation,
			"claudecode", "fp-a", syncwire.KindDeviceCLIPath).
		WillReturnRows(sqlmock.NewRows([]string{"id", "kind", "sync_id", "scope_sync_id", "agentred_fingerprint"}).
			AddRow(int64(55), syncwire.KindDeviceCLIPath, "cli-1", "claudecode", "fp-a"))

	got, err := r.FindLiveByNaturalKeys(ctx, 7, []NaturalKey{
		{Kind: sync_entity.KindProjectLocation, ScopeSyncID: "proj-1", AgentredFingerprint: "fp-a"},
		{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "claudecode", AgentredFingerprint: "fp-a"},
	})
	assert.NoError(t, err)
	assert.Len(t, got, 1)
	assert.Equal(t, int64(55), got[NaturalKey{
		Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: "claudecode", AgentredFingerprint: "fp-a",
	}].ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindLiveByNaturalKeys_GivenMoreThanOneBatch_ThenQueriesInBoundedChunks(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	keys := make([]NaturalKey, syncObjectBatchSize+1)
	for i := range keys {
		keys[i] = NaturalKey{Kind: sync_entity.KindProjectLocation, ScopeSyncID: fmt.Sprintf("p%d", i), AgentredFingerprint: "fp-a"}
	}
	mock.ExpectQuery(fmt.Sprintf(`IN \((\(\?,\?,\?\),){%d}\(\?,\?,\?\)\)$`, syncObjectBatchSize-1)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`IN \(\(\?,\?,\?\)\)$`).
		WithArgs(int64(7), keys[syncObjectBatchSize].ScopeSyncID, "fp-a", sync_entity.KindProjectLocation).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.FindLiveByNaturalKeys(ctx, 7, keys)
	assert.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindLiveByNaturalKeys_GivenNoKeys_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	got, err := r.FindLiveByNaturalKeys(ctx, 7, nil)
	assert.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindLiveByNaturalKeys_GivenQueryFails_ThenErrorPropagates(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `sync_objects`")).WillReturnError(assert.AnError)

	got, err := r.FindLiveByNaturalKeys(ctx, 7, []NaturalKey{{Kind: sync_entity.KindProjectLocation}})
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 新对象一块一条多行 INSERT，而且是**普通** INSERT：sync_objects 有两条唯一键，
// ON DUPLICATE KEY UPDATE 会把撞上的那条悄悄改成别人的行（见 Save 的注释）。
// 正则锚到语句末尾——VALUES 之后多出任何子句都不匹配。
func TestCreateBatch_GivenObjects_ThenOnePlainMultiRowInsert(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectBegin()
	mock.ExpectExec(`^INSERT INTO ` + "`sync_objects`" + ` \([^)]*\) VALUES \([^)]*\),\([^)]*\)$`).
		WillReturnResult(sqlmock.NewResult(41, 2))
	mock.ExpectCommit()

	err := r.CreateBatch(ctx, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: `{}`, Version: 8},
		{UserID: 7, Kind: sync_entity.KindProject, SyncID: "p2", Payload: `{}`, Version: 9},
	})
	assert.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateBatch_GivenMoreThanOneBatch_ThenInsertsInBoundedChunks(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	objs := make([]*sync_entity.SyncObject, syncObjectBatchSize+1)
	for i := range objs {
		objs[i] = &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindProject, SyncID: fmt.Sprintf("s%d", i), Payload: `{}`, Version: int64(i + 1)}
	}
	mock.ExpectBegin()
	mock.ExpectExec(fmt.Sprintf(`VALUES (\([^)]*\),){%d}\([^)]*\)$`, syncObjectBatchSize-1)).
		WillReturnResult(sqlmock.NewResult(1, syncObjectBatchSize))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(`VALUES \([^)]*\)$`).
		WillReturnResult(sqlmock.NewResult(syncObjectBatchSize+1, 1))
	mock.ExpectCommit()

	assert.NoError(t, r.CreateBatch(ctx, objs))
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCreateBatch_GivenNoObjects_ThenNoStatement(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	assert.NoError(t, r.CreateBatch(ctx, nil))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 撞唯一键原样上抛，后面的块不再发——调用方（Push）据此整批回滚。
func TestCreateBatch_GivenUniqueKeyConflict_ThenErrorIsLoudAndLaterChunksAreNotSent(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	identityConflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-s0' for key 'sync_objects.uk_sync_objects_identity'",
	}
	objs := make([]*sync_entity.SyncObject, syncObjectBatchSize+1)
	for i := range objs {
		objs[i] = &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindProject, SyncID: fmt.Sprintf("s%d", i), Payload: `{}`, Version: int64(i + 1)}
	}
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(identityConflict)
	mock.ExpectRollback()

	err := r.CreateBatch(ctx, objs)
	assert.ErrorIs(t, err, identityConflict)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// web 写入「读 → 合并 → 写」要与设备上行串行：读必须带行锁、落在写入的那个事务里。
// 不带锁的读只是把「设备上行落在读与写之间」的窗口缩小，那次上行照样被整行覆盖掉。
// 墓碑同样取回（与 Find 同口径），由 service 判「删除不复活」。
func TestFindForUpdate_GivenRow_ThenLockingReadByAccountAndSyncID(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `sync_objects` WHERE user_id=? AND sync_id=? ORDER BY `sync_objects`.`id` LIMIT ? FOR UPDATE")).
		WithArgs(int64(7), "dept-1", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "sync_id", "payload", "deleted_at"}).
			AddRow(int64(3), int64(7), "dept-1", `{"name":"工程"}`, int64(1700)))

	got, err := r.FindForUpdate(ctx, 7, "dept-1")
	assert.NoError(t, err)
	if assert.NotNil(t, got) {
		assert.Equal(t, `{"name":"工程"}`, got.Payload)
		assert.Equal(t, int64(1700), got.DeletedAt, "墓碑也取回，由 service 判")
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestFindForUpdate_GivenNoRow_ThenNilNil(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery(regexp.QuoteMeta("FOR UPDATE")).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := r.FindForUpdate(ctx, 7, "gone")
	assert.NoError(t, err)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// LockAccountSeq 只为拿锁，不推进序列：加锁的次序是一条全局约束（见
// orgwrite.WithTx），服务端直写要先排到账号序列那一行上，再去锁
// sync_objects 的行——与设备上行（先取整批版本号、再写行）同序。
func TestLockAccountSeq_ThenLockingSelectOnTheAccountSeqRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT version_seq FROM sync_account_seqs WHERE user_id = ? FOR UPDATE")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(42)))

	assert.NoError(t, r.LockAccountSeq(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号还没有序列行（绕过建号直接写 users 的历史账号）不是错误：那一行由
// NextVersion 的回落分支建出来，这里只是没有可锁的东西。
func TestLockAccountSeq_GivenNoSeqRow_ThenNoError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncState()

	mock.ExpectQuery(regexp.QuoteMeta("FOR UPDATE")).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}))

	assert.NoError(t, r.LockAccountSeq(ctx, 7))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 启动时的密钥检查要看到每一个账号、每一行（墓碑也带着密文）：谓词里只有 kind 与主键
// 游标，按主键升序、有上限地取。
func TestListAllByKindAfter_ThenOneBoundedPageAcrossAccountsIncludingTombstones(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	r := NewSyncObject()

	mock.ExpectQuery("^"+regexp.QuoteMeta(
		"SELECT * FROM `sync_objects` WHERE kind=? AND id>? ORDER BY id ASC LIMIT ?")+"$").
		WithArgs("llm_provider", int64(40), 2).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "sync_id", "payload", "deleted_at"}).
			AddRow(int64(41), int64(7), "prov-1", `{"a":1}`, int64(0)).
			AddRow(int64(43), int64(8), "prov-2", `{"a":2}`, int64(1700)))

	got, err := r.ListAllByKindAfter(ctx, "llm_provider", 40, 2)
	assert.NoError(t, err)
	if assert.Len(t, got, 2) {
		assert.Equal(t, int64(7), got[0].UserID)
		assert.Equal(t, int64(8), got[1].UserID)
		assert.True(t, got[1].IsDeleted(), "墓碑也取回")
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestListAllByKindAfter_GivenQueryFails_ThenErrorPropagates(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	boom := errors.New("connection refused")
	mock.ExpectQuery(regexp.QuoteMeta("FROM `sync_objects`")).WillReturnError(boom)

	_, err := NewSyncObject().ListAllByKindAfter(ctx, "llm_provider", 0, 2)
	assert.ErrorIs(t, err, boom)
}

// 重新加密只换载荷的加密方式，不是一次同步写入：SET 里只能有 payload。version、
// updated_at、updatetime 一个都不许跟着动，否则设备会把它当成一次新的修改。
func TestReplacePayload_ThenSetsOnlyThePayloadOfThatRow(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectExec("^"+regexp.QuoteMeta("UPDATE sync_objects SET payload=? WHERE id=?")+"$").
		WithArgs(`{"api_key":"x"}`, int64(41)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	assert.NoError(t, NewSyncObject().ReplacePayload(ctx, 41, `{"api_key":"x"}`))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 它要落在调用方那个事务里：锁住那一行的正是这个事务。
func TestReplacePayload_GivenTransactionInContext_ThenRunsInsideIt(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	boom := errors.New("roll back")
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_objects")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectRollback()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		require.IsType(t, &sql.Tx{}, tx.Statement.ConnPool)
		if err := NewSyncObject().ReplacePayload(db.WithContextDB(ctx, tx), 41, `{}`); err != nil {
			return err
		}
		return boom
	})

	assert.ErrorIs(t, err, boom)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 载荷里是密文。cago 的 gorm 日志在语句失败或变慢时会把参数一起拼进 SQL 打出来，这条
// 语句失败时，日志与错误里都不许有载荷。
func TestReplacePayload_GivenUpdateFails_ThenReturnsTheErrorWithoutLoggingThePayload(t *testing.T) {
	ctx, gormDB, mock := hubtest.Database(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx = logger.WithContextLogger(ctx, zap.New(core))
	ctx = db.WithContextDB(ctx, gormDB.Session(&gorm.Session{
		Logger: db.NewLogger(db.MySQL, gormlogger.Config{LogLevel: gormlogger.Info}),
	}))
	boom := errors.New("lock wait timeout")
	mock.ExpectExec(regexp.QuoteMeta("UPDATE ")).WillReturnError(boom)

	err := NewSyncObject().ReplacePayload(ctx, 41, `{"api_key":"enc:v1:ciphertext"}`)

	require.ErrorIs(t, err, boom)
	assert.NotContains(t, err.Error(), "ciphertext")
	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, "ciphertext")
	}
}

// ── 载荷与头像正文不进日志、不进 trace ──────────────────────────────────────────
//
// cago 的 gorm logger 在语句失败或超过慢查询阈值时把参数拼进 SQL 打出来。sync_objects 的
// 载荷里有加密的 key、明文的 prompt 与环境变量，sync_avatars 里是头像正文：这些值一旦出现在日志里就被
// 收走了，而失败原因、表名、账号与同步标识恰恰是排查要看的。下面每个用例都在载荷里放一段
// 标记串，断言它既不在消息里、也不在任何字段里，同时那几项排查信息还在。

// payloadMarker 只可能来自载荷或头像正文：它出现在日志里，就说明内容被记下来了。
const payloadMarker = "PAYLOAD-MARKER-4c1f"

// captureSQL 把 cago 真实的 gorm logger 接到一个可断言的 zap core 上：级别、慢查询阈值、
// IgnoreRecordNotFound 都与生产同一套实现，测试断言的就是线上会打出来的那一条。
func captureSQL(t *testing.T, level gormlogger.LogLevel, slow time.Duration) (context.Context, sqlmock.Sqlmock, *observer.ObservedLogs) {
	t.Helper()
	ctx, gormDB, mock := hubtest.Database(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx = logger.WithContextLogger(ctx, zap.New(core))
	ctx = db.WithContextDB(ctx, gormDB.Session(&gorm.Session{Logger: db.NewLogger(db.MySQL, gormlogger.Config{
		SlowThreshold:             slow,
		IgnoreRecordNotFoundError: true,
		LogLevel:                  level,
	})}))
	return ctx, mock, logs
}

// assertNoPayload 断言标记串不在任何一条日志的正文或字段值里。
func assertNoPayload(t *testing.T, logs *observer.ObservedLogs) {
	t.Helper()
	require.NotEmpty(t, logs.All(), "失败或变慢的语句必须留下日志")
	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, payloadMarker)
		for key, value := range entry.ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), payloadMarker, "字段 %s 里不许有载荷", key)
		}
	}
}

// rowLog 取带账号字段的那一条：语句的日志必须能回答「是哪个账号、哪个对象」。
func rowLog(t *testing.T, logs *observer.ObservedLogs) observer.LoggedEntry {
	t.Helper()
	for _, entry := range logs.All() {
		if _, ok := entry.ContextMap()["userId"]; ok {
			return entry
		}
	}
	t.Fatalf("没有带账号字段的日志：%v", logs.All())
	return observer.LoggedEntry{}
}

// assertStatementLog 断言一条语句日志仍然带着调用方、耗时、表名与去掉参数的语句。
// 失败原因由各用例自己断言（Info 级别那一档没有原因）。
func assertStatementLog(t *testing.T, entry observer.LoggedEntry, table string) {
	t.Helper()
	assert.Regexp(t, `\.go:\d+`, entry.Message, "调用方还在")
	assert.Regexp(t, `\[\d+\.\d+ms\]`, entry.Message, "耗时还在")
	assert.Contains(t, entry.Message, table, "表名还在")
	assert.Contains(t, entry.Message, "?", "语句里只留占位符")
	assert.NotContains(t, entry.Message, "PAYLOAD-MARKER")
	assert.Equal(t, table, entry.ContextMap()["table"])
}

func payload() string {
	return `{"prompt":"` + payloadMarker + `","env":{"API_KEY":"` + payloadMarker + `"}}`
}

// 失败的条件 UPDATE：UPDATE 走的是事务，失败即回滚，日志里必须只剩占位符。
func TestSaveObject_GivenUpdateFails_ThenTheLogNamesTheRowWithoutThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnError(errors.New("lock wait timeout exceeded"))
	mock.ExpectRollback()

	err := NewSyncObject().Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
	})
	require.Error(t, err)

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Equal(t, zapcore.ErrorLevel, entry.Level)
	assert.Contains(t, entry.Message, "lock wait timeout exceeded", "失败原因还在")
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.Contains(t, entry.Message, "payload`=?", "语句里只留占位符")
	assert.NotContains(t, entry.Message, `{"prompt"`)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// UPDATE 没命中、INSERT 撞唯一键：第二条语句的日志同样不许带载荷。
func TestSaveObject_GivenInsertFails_ThenTheLogNamesTheRowWithoutThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)
	conflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-agent-1' for key 'sync_objects.uk_sync_objects_identity'",
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(conflict)
	mock.ExpectRollback()

	err := NewSyncObject().Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
	})
	require.Error(t, err)

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Contains(t, entry.Message, "Duplicate entry '<redacted>' for key 'sync_objects.uk_sync_objects_identity'", "键名还在，重复值已清掉")
	assert.NotContains(t, entry.Message, "7-agent-1")
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 批量新建一条多行 INSERT：一整批的载荷都在参数里。
func TestCreateBatch_GivenInsertFails_ThenTheLogNamesTheKindWithoutThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)
	conflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-p1' for key 'sync_objects.uk_sync_objects_identity'",
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(conflict)
	mock.ExpectRollback()

	err := NewSyncObject().CreateBatch(ctx, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindProject, SyncID: "p1", Payload: payload(), Version: 8},
		{UserID: 7, Kind: sync_entity.KindProject, SyncID: "p2", Payload: payload(), Version: 9},
	})
	require.Error(t, err)

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Contains(t, entry.Message, "Duplicate entry '<redacted>' for key 'sync_objects.uk_sync_objects_identity'", "键名还在，重复值已清掉")
	assert.NotContains(t, entry.Message, "7-p1")
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
	assert.Equal(t, sync_entity.KindProject, entry.ContextMap()["kind"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 慢写入（超过阈值而不是把阈值调低）：成功也要留一条 warn，且不带载荷。
func TestSaveObject_GivenSlowUpdate_ThenTheSlowLogNamesTheRowWithoutThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillDelayFor(250 * time.Millisecond).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewSyncObject().Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
	}))

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Equal(t, zapcore.WarnLevel, entry.Level)
	assert.Contains(t, entry.Message, "SLOW SQL")
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 头像正文同上：sync_avatars 里那一列就是图片本身。
func TestSaveAvatar_GivenInsertFails_ThenTheLogDropsTheContent(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_avatars`")).WillReturnError(errors.New("data too long for column 'content'"))
	mock.ExpectRollback()

	err := NewSyncAvatar().Save(ctx, &sync_entity.SyncAvatar{
		UserID: 7, ContentHash: "h1", ContentType: "image/png", Content: "data:image/png;base64," + payloadMarker,
	})
	require.Error(t, err)

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Contains(t, entry.Message, "data too long", "失败原因还在")
	assertStatementLog(t, entry, "sync_avatars")
	assert.Equal(t, int64(7), entry.ContextMap()["userId"])
	assert.Equal(t, "h1", entry.ContextMap()["contentHash"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// debug 模式（LogLevel=Info）会把每一条语句都打出来，成功的那条也不例外。
func TestSaveObject_GivenDebugMode_ThenEveryStatementIsLoggedWithoutThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Info, 200*time.Millisecond)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewSyncObject().Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
	}))

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 事务里（orgwrite.WithTx 与设备上行都是这条路径）：日志照样脱敏，事务语义不动。
func TestSaveObject_GivenCallersTransaction_ThenTheLogDropsThePayload(t *testing.T) {
	ctx, mock, logs := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnError(errors.New("deadlock found"))
	mock.ExpectRollback()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewSyncObject().Save(db.WithContextDB(ctx, tx), &sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
		})
	})
	require.Error(t, err)

	assertNoPayload(t, logs)
	entry := rowLog(t, logs)
	assert.Contains(t, entry.Message, "deadlock found", "失败原因还在")
	assertStatementLog(t, entry, "sync_objects")
	assert.Equal(t, "agent-1", entry.ContextMap()["syncId"])
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 错误值原样上抛：调用方还要靠 errors.Is / *mysql.MySQLError 判它是撞了唯一键还是别的事。
func TestSaveObject_GivenMySQLDuplicate_ThenTheErrorValueIsUnchanged(t *testing.T) {
	ctx, mock, _ := captureSQL(t, gormlogger.Warn, 200*time.Millisecond)
	conflict := &mysqldriver.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-agent-1' for key 'sync_objects.uk_sync_objects_identity'",
	}

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `sync_objects`")).WillReturnError(conflict)
	mock.ExpectRollback()

	err := NewSyncObject().Save(ctx, &sync_entity.SyncObject{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: payload(), Version: 9,
	})
	assert.ErrorIs(t, err, conflict)
	var mysqlErr *mysqldriver.MySQLError
	require.ErrorAs(t, err, &mysqlErr)
	assert.Equal(t, uint16(1062), mysqlErr.Number)
	assert.Equal(t, conflict.Message, mysqlErr.Message)
	assert.NoError(t, mock.ExpectationsWereMet())
}
