package admin_repo

import (
	"context"
	"database/sql/driver"
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const purgeUserID = int64(7)

// 分批删除的每条语句都带 LIMIT：参数顺序是「条件值、批大小」。
var (
	purgeUserArgs  = []driver.Value{purgeUserID}
	purgeBatchArgs = []driver.Value{purgeUserID, int64(dbutil.CleanupBatchSize)}
)

// wantPurgeExecs 是规格里「删除账号及其全部数据」的那份表清单，逐条写死。
//
// 它刻意不从实现里读：清单、条件与顺序都要在测试里独立成立，否则实现在某张表上
// 写错条件、或者把 users 挪到前面，测试会跟着一起去错。
//
// 顺序的硬要求只有两条：device_tokens 必须在 devices 之前（它按设备的 id 删），
// users 必须最后（它是这一切的所有者）。其余子表之间的先后无所谓，按领域归在一起。
var wantPurgeExecs = []struct {
	sql  string
	args []driver.Value
}{
	// 会话与保存的对话
	{"DELETE FROM `agent_session_durable_frames` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `agent_session_delete_todos` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `agent_session_saves` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `agent_sessions` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 同步数据、头像与本机路径：由 sync_repo 删（它的语句只能写在那里）。
	{"DELETE FROM `sync_objects` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `sync_avatars` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `sync_device_states` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// sync_account_seqs 没有仓储实体（只有 NextVersion 读它），单行表，直删。
	{"DELETE FROM sync_account_seqs WHERE user_id = ?", purgeUserArgs},
	{"DELETE FROM `device_local_paths` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 托管 git 仓库元数据
	{"DELETE FROM `git_repos` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 审阅附件元数据
	{"DELETE FROM `review_attachments` WHERE account_id=? LIMIT ?", purgeBatchArgs},
	// 插件界面文件元数据
	{"DELETE FROM `plugin_ui_files` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 附带插件的预装记录
	{"DELETE FROM `plugin_preinstalls` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 设备：令牌没有 user_id 列，按它所属设备的 id 删；设备本身在令牌之后删。
	{"DELETE FROM `device_tokens` WHERE device_id IN (SELECT `id` FROM `devices` WHERE user_id=?) LIMIT ?",
		purgeBatchArgs},
	{"DELETE FROM `device_facts` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `port_forward_links` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `app_share_contents` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `app_shares` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// device_flow_codes 按已授权的账号删：它的主键是 device_code，只有这一列记得账号。
	{"DELETE FROM `device_flow_codes` WHERE authorized_user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `devices` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// 令牌、通行密钥、登录身份、管理员身份、用户设置、活动统计
	{"DELETE FROM `personal_tokens` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `webauthn_credentials` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `user_identities` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `user_admins` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `user_settings` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `agent_activity_daily` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// token 用量与游标：排在 user_settings 之后，与在途拉取的行锁复核对得上。
	{"DELETE FROM `agent_token_daily` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	{"DELETE FROM `agent_token_cursors` WHERE user_id=? LIMIT ?", purgeBatchArgs},
	// users 最后：删掉它之后就没有任何东西能定位这个账号了。
	{"DELETE FROM `users` WHERE id=? LIMIT ?", purgeBatchArgs},
}

// purgeDatabase 给 sqlmock 装上真的同步仓储：同步那几张表的语句也落在同一个 mock 上，
// 整份清单的顺序才在一处钉得住。
func purgeDatabase(t *testing.T) (context.Context, sqlmock.Sqlmock) {
	t.Helper()
	ctx, _, mock := hubtest.Database(t)
	sync_repo.RegisterSyncState(sync_repo.NewSyncState())
	t.Cleanup(func() { sync_repo.RegisterSyncState(nil) })
	return ctx, mock
}

// 一表一条 DELETE，顺序是清单的顺序，跑在调用方给的那条事务里。
func TestPurgeAccount_DeletesEveryTableInOrderInsideTheCallersTransaction(t *testing.T) {
	ctx, mock := purgeDatabase(t)

	mock.ExpectBegin()
	for _, want := range wantPurgeExecs {
		mock.ExpectExec(regexp.QuoteMeta(want.sql)).
			WithArgs(want.args...).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectCommit()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewAccount().PurgeAccount(db.WithContextDB(ctx, tx), purgeUserID)
	})

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet(), "表、条件或顺序与规格清单不一致")
}

// 审计日志、admin_bootstrap、server_settings、server_key_checks 都不在这个账号名下：
// 前者的记录要活过账号（规格「审计日志保留当时的邮箱作为对象名」），后三者是部署级的。
func TestPurgeAccount_LeavesTablesThatOutliveTheAccount(t *testing.T) {
	for _, kept := range []string{"admin_audit_logs", "admin_bootstrap", "server_settings", "server_key_checks"} {
		for _, want := range wantPurgeExecs {
			assert.NotContains(t, want.sql, "`"+kept+"`", "这张表不能被删")
		}
	}
}

// 中途一条失败就带着错误回去：调用方的事务整体回滚，后面的表（尤其是 users）不会被删。
func TestPurgeAccount_GivenADeleteFails_ThenItStopsAndReturnsTheError(t *testing.T) {
	ctx, mock := purgeDatabase(t)
	boom := errors.New("connection reset")

	mock.ExpectBegin()
	for _, want := range wantPurgeExecs[:3] {
		mock.ExpectExec(regexp.QuoteMeta(want.sql)).
			WithArgs(want.args...).
			WillReturnResult(sqlmock.NewResult(0, 2))
	}
	mock.ExpectExec(regexp.QuoteMeta(wantPurgeExecs[3].sql)).
		WithArgs(wantPurgeExecs[3].args...).
		WillReturnError(boom)
	mock.ExpectRollback()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewAccount().PurgeAccount(db.WithContextDB(ctx, tx), purgeUserID)
	})

	assert.ErrorIs(t, err, boom)
	assert.NoError(t, mock.ExpectationsWereMet(), "失败之后不该继续删后面的表")
}

// 删满一批说明后面还有：分批的语义由 dbutil 保证，这里只钉住本仓储确实用了它
// （删满 1000 行之后还会再来一轮），不是一条不分批的 DELETE。
func TestPurgeAccount_GivenAFullBatch_ThenItDeletesTheNextBatchToo(t *testing.T) {
	ctx, mock := purgeDatabase(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(wantPurgeExecs[0].sql)).
		WithArgs(purgeBatchArgs...).
		WillReturnResult(sqlmock.NewResult(0, dbutil.CleanupBatchSize))
	mock.ExpectExec(regexp.QuoteMeta(wantPurgeExecs[0].sql)).
		WithArgs(purgeBatchArgs...).
		WillReturnResult(sqlmock.NewResult(0, 1))
	for _, want := range wantPurgeExecs[1:] {
		mock.ExpectExec(regexp.QuoteMeta(want.sql)).
			WithArgs(want.args...).
			WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectCommit()

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		return NewAccount().PurgeAccount(db.WithContextDB(ctx, tx), purgeUserID)
	})

	require.NoError(t, err)
	assert.NoError(t, mock.ExpectationsWereMet())
}
