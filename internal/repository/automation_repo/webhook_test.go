package automation_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

const (
	webhookUserID = int64(7)
	webhookSyncID = "01JAUTOMATION000000000002"
	webhookDigest = "a3b1c9d0e5f60718293a4b5c6d7e8f90112233445566778899aabbccddeeff00"
	webhookNowMs  = int64(1700000009000)
)

func webhookRow(t *testing.T) *automation_entity.Webhook {
	t.Helper()
	token, err := automation_entity.NewWebhookToken()
	require.NoError(t, err)
	row, err := automation_entity.NewWebhook(webhookUserID, webhookSyncID, token, "enc:v1:tok", webhookNowMs)
	require.NoError(t, err)
	return row
}

func webhookColumns() []string {
	return []string{
		"id", "user_id", "automation_sync_id", "token_digest", "token_sealed", "secret_sealed",
		"createtime", "updatetime",
	}
}

// Given 一条自动化 When Find Then 按 (账号, 自动化) 取那一行；没有这一行时是 (nil, nil)
// 而不是错误（调用方据此走「首次开启」那条路）。
func TestWebhookFind_GivenAnAutomation_ThenScopedByAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `automation_webhooks` WHERE user_id=? AND automation_sync_id=? ORDER BY `automation_webhooks`.`id` LIMIT ?")).
		WithArgs(webhookUserID, webhookSyncID, 1).
		WillReturnRows(sqlmock.NewRows(webhookColumns()).
			AddRow(3, webhookUserID, webhookSyncID, webhookDigest, "enc:v1:tok", "", webhookNowMs, webhookNowMs))

	row, err := NewWebhook().Find(ctx, webhookUserID, webhookSyncID)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, webhookDigest, row.TokenDigest)
	assert.Equal(t, "enc:v1:tok", row.TokenSealed)
	assert.False(t, row.HasSecret())
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectQuery(regexp.QuoteMeta("SELECT * FROM `automation_webhooks` WHERE user_id=?")).
		WithArgs(webhookUserID, webhookSyncID, 1).
		WillReturnRows(sqlmock.NewRows(webhookColumns()))
	missing, err := NewWebhook().Find(ctx, webhookUserID, webhookSyncID)
	require.NoError(t, err)
	assert.Nil(t, missing)
}

// Given 一串 token 的摘要 When FindByDigest Then 全局按它定位一行——入口手里只有 token，
// 没有账号可以限定范围；摘要唯一键是这条查询的落点。
func TestWebhookFindByDigest_GivenADigest_ThenGlobalLookup(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `automation_webhooks` WHERE token_digest=? ORDER BY `automation_webhooks`.`id` LIMIT ?")).
		WithArgs(webhookDigest, 1).
		WillReturnRows(sqlmock.NewRows(webhookColumns()).
			AddRow(3, webhookUserID, webhookSyncID, webhookDigest, "enc:v1:tok", "enc:v1:secret", webhookNowMs, webhookNowMs))

	row, err := NewWebhook().FindByDigest(ctx, webhookDigest)
	require.NoError(t, err)
	require.NotNil(t, row)
	assert.Equal(t, webhookUserID, row.UserID, "账号来自这一行，不来自请求")
	assert.Equal(t, webhookSyncID, row.AutomationSyncID)
	assert.True(t, row.HasSecret())
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 首次开启 When Create Then 普通 INSERT；摘要撞在唯一键上时错误原样交回，由服务层
// 区分「另一份并发请求刚刚建好」与「摘要碰撞」。
func TestWebhookCreate_GivenARow_ThenInserted(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	row := webhookRow(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO `automation_webhooks`")).
		WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectCommit()

	require.NoError(t, NewWebhook().Create(ctx, row))
	assert.Equal(t, int64(3), row.ID)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 一条已有的地址 When Rotate Then 同一行换掉摘要与密文、刷更新时间，交回「是否真的
// 改到了一行」：没有这一行（自动化刚被删）时服务层据此回 404，而不是假装成功。
func TestWebhookRotate_GivenAnAutomation_ThenDigestAndSealedReplaced(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `token_digest`=?,`token_sealed`=?,`updatetime`=? "+
			"WHERE user_id=? AND automation_sync_id=?")).
		WithArgs("new-digest", "enc:v1:new", webhookNowMs, webhookUserID, webhookSyncID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	changed, err := NewWebhook().Rotate(ctx, webhookUserID, webhookSyncID, "new-digest", "enc:v1:new", webhookNowMs)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `automation_webhooks` SET")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	changed, err = NewWebhook().Rotate(ctx, webhookUserID, webhookSyncID, "new-digest", "enc:v1:new", webhookNowMs)
	require.NoError(t, err)
	assert.False(t, changed)
}

// Given 一条已有的地址 When SetSecret Then 只写签名密钥那一格（空串 = 清除）。
func TestWebhookSetSecret_GivenAnAutomation_ThenOnlyThatColumnChanges(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `secret_sealed`=?,`updatetime`=? "+
			"WHERE user_id=? AND automation_sync_id=?")).
		WithArgs("enc:v1:secret", webhookNowMs, webhookUserID, webhookSyncID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	changed, err := NewWebhook().SetSecret(ctx, webhookUserID, webhookSyncID, "enc:v1:secret", webhookNowMs)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 多账号的 Webhook 行 When ListAllAfter Then 跨账号按主键升序分页取回，
// 供启动期密钥检查与轮换逐页扫表；limit<=0 不发查询。
func TestWebhookListAllAfter_ThenPaginatesByPrimaryKeyAcrossAccounts(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `automation_webhooks` WHERE id>? ORDER BY id ASC LIMIT ?")).
		WithArgs(int64(10), 100).
		WillReturnRows(sqlmock.NewRows(webhookColumns()).
			AddRow(11, int64(7), webhookSyncID, webhookDigest, "enc:v1:tok-1", "", webhookNowMs, webhookNowMs).
			AddRow(15, int64(8), "01JAUTOMATION000000000003", "b"+webhookDigest[1:], "enc:v1:tok-2", "enc:v1:sec-2", webhookNowMs, webhookNowMs))

	rows, err := NewWebhook().ListAllAfter(ctx, 10, 100)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, int64(11), rows[0].ID)
	assert.Equal(t, int64(7), rows[0].UserID)
	assert.Equal(t, int64(15), rows[1].ID)
	assert.Equal(t, int64(8), rows[1].UserID)
	assert.Equal(t, "enc:v1:sec-2", rows[1].SecretSealed)
	assert.NoError(t, mock.ExpectationsWereMet())

	empty, err := NewWebhook().ListAllAfter(ctx, 0, 0)
	require.NoError(t, err)
	assert.Nil(t, empty)
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 换密钥重封 token When ResealToken Then 仅按旧密文 CAS 更新 token_sealed 一列，
// 不动 token_digest 与 updatetime；0 行受影响（并发 Rotate/重封/删除）交回 false 而非错误。
func TestWebhookResealToken_ThenCompareAndSetsOnlyTokenSealed(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `token_sealed`=? WHERE id=? AND token_sealed=?")).
		WithArgs("enc:v1:new-tok", int64(11), "enc:v1:old-tok").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	changed, err := NewWebhook().ResealToken(ctx, 11, "enc:v1:old-tok", "enc:v1:new-tok")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `token_sealed`=? WHERE id=? AND token_sealed=?")).
		WithArgs("enc:v1:new-tok", int64(11), "enc:v1:old-tok").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	changed, err = NewWebhook().ResealToken(ctx, 11, "enc:v1:old-tok", "enc:v1:new-tok")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())

	// 空值或新旧相同不发无效 UPDATE（MySQL RowsAffected 只计值变化的行）。
	for _, tc := range [][2]string{{"", "enc:v1:new"}, {"enc:v1:old", ""}, {"enc:v1:same", "enc:v1:same"}} {
		changed, err = NewWebhook().ResealToken(ctx, 11, tc[0], tc[1])
		require.NoError(t, err)
		assert.False(t, changed)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}

// Given 换密钥重封签名密钥 When ResealSecret Then 仅按旧密文 CAS 更新 secret_sealed 一列，
// 不动 token_digest、token_sealed 与 updatetime；0 行受影响交回 false 而非错误。
func TestWebhookResealSecret_ThenCompareAndSetsOnlySecretSealed(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `secret_sealed`=? WHERE id=? AND secret_sealed=?")).
		WithArgs("enc:v1:new-sec", int64(11), "enc:v1:old-sec").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	changed, err := NewWebhook().ResealSecret(ctx, 11, "enc:v1:old-sec", "enc:v1:new-sec")
	require.NoError(t, err)
	assert.True(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE `automation_webhooks` SET `secret_sealed`=? WHERE id=? AND secret_sealed=?")).
		WithArgs("enc:v1:new-sec", int64(11), "enc:v1:old-sec").
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	changed, err = NewWebhook().ResealSecret(ctx, 11, "enc:v1:old-sec", "enc:v1:new-sec")
	require.NoError(t, err)
	assert.False(t, changed)
	assert.NoError(t, mock.ExpectationsWereMet())

	for _, tc := range [][2]string{{"", "enc:v1:new"}, {"enc:v1:old", ""}, {"enc:v1:same", "enc:v1:same"}} {
		changed, err = NewWebhook().ResealSecret(ctx, 11, tc[0], tc[1])
		require.NoError(t, err)
		assert.False(t, changed)
	}
	assert.NoError(t, mock.ExpectationsWereMet())
}
