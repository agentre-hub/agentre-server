package activity_repo

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 删除只限这台机器、day >= fromDay；插入不写生成列 dims_hash；账号与机器由参数钉死。
func TestTokenReplaceBucketsFrom_DeletesTheWindowThenInserts(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `agent_token_daily` WHERE (user_id=? AND peer_fingerprint=?) AND day>=?",
	)+"$").WithArgs(int64(7), "fp-1", "2026-09-08").WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `agent_token_daily` (`user_id`,`day`,`peer_fingerprint`,`agent_sync_id`,"+
			"`backend_type`,`provider_key`,`model_key`,`project_sync_id`,`subagent`,`input_tokens`,"+
			"`output_tokens`,`cache_read_tokens`,`cache_write_5m_tokens`,`cache_write_1h_tokens`,"+
			"`createtime`,`updatetime`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
	)+"$").WithArgs(int64(7), "2026-09-08", "fp-1", "a", "codex", "p", "m", "j", true,
		int64(1), int64(2), int64(3), int64(4), int64(5), int64(9), int64(9)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, NewTokenDaily().ReplaceBucketsFrom(ctx, 7, "fp-1", "2026-09-08",
		[]*activity_entity.TokenDailyBucket{{
			UserID: 99, PeerFingerprint: "intruder", Day: "2026-09-08", AgentSyncID: "a", BackendType: "codex",
			ProviderKey: "p", ModelKey: "m", ProjectSyncID: "j", Subagent: true,
			InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWrite5mTokens: 4, CacheWrite1hTokens: 5,
			Createtime: 9, Updatetime: 9,
		}}))
	require.NoError(t, mock.ExpectationsWereMet())
}

// 空 fromDay = 全部；空答复 = 只删不插。
func TestTokenReplaceBucketsFrom_EmptyFromDayAndNoBucketsOnlyDeletes(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"DELETE FROM `agent_token_daily` WHERE user_id=? AND peer_fingerprint=?",
	)+"$").WithArgs(int64(7), "fp-1").WillReturnResult(sqlmock.NewResult(0, 4))
	mock.ExpectCommit()

	require.NoError(t, NewTokenDaily().ReplaceBucketsFrom(ctx, 7, "fp-1", "", nil))
	require.NoError(t, mock.ExpectationsWereMet())
}

// 大答复分批插入：一条语句的占位符数有上限（65535）。
func TestTokenReplaceBucketsFrom_InsertsLargeAnswersInBatches(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	buckets := make([]*activity_entity.TokenDailyBucket, tokenInsertBatch+1)
	for i := range buckets {
		buckets[i] = &activity_entity.TokenDailyBucket{Day: "2026-09-08"}
	}

	mock.ExpectBegin()
	mock.ExpectExec("DELETE FROM `agent_token_daily`").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec("INSERT INTO `agent_token_daily`").WillReturnResult(sqlmock.NewResult(1, tokenInsertBatch))
	mock.ExpectExec("INSERT INTO `agent_token_daily`").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, NewTokenDaily().ReplaceBucketsFrom(ctx, 7, "fp-1", "", buckets))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTokenGetCursor_NoRowIsZero(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT * FROM `agent_token_cursors` WHERE user_id=? AND peer_fingerprint=? LIMIT ?",
	)).WithArgs(int64(7), "fp-1", 1).WillReturnRows(sqlmock.NewRows([]string{"id"}))

	got, err := NewTokenDaily().GetCursor(ctx, 7, "fp-1")

	require.NoError(t, err)
	assert.Equal(t, activity_entity.TokenCursor{}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

// upsert：命中已有行时只改游标、下界、时区与更新时间，保留首次落地时间。
func TestTokenSaveCursor_Upserts(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT INTO `agent_token_cursors` (`user_id`,`peer_fingerprint`,`record_cursor`,`since_day`,"+
			"`time_zone`,`createtime`,`updatetime`) VALUES (?,?,?,?,?,?,?) ON DUPLICATE KEY UPDATE "+
			"`record_cursor`=VALUES(`record_cursor`),`since_day`=VALUES(`since_day`),"+
			"`time_zone`=VALUES(`time_zone`),`updatetime`=VALUES(`updatetime`)",
	)+"$").WithArgs(int64(7), "fp-1", int64(42), "2026-09-01", "UTC", int64(9), int64(9)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	require.NoError(t, NewTokenDaily().SaveCursor(ctx, &activity_entity.TokenCursor{
		UserID: 7, PeerFingerprint: "fp-1", RecordCursor: 42, SinceDay: "2026-09-01", TimeZone: "UTC",
		Createtime: 9, Updatetime: 9,
	}))
	require.NoError(t, mock.ExpectationsWereMet())
}

// 按账号删除要连游标一起删：留着游标，重新开启后机器会答「没变」，历史再也补不回来。
func TestTokenDeleteByUser_DeletesRowsAndCursors(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `agent_token_daily` WHERE user_id=?") + "$").
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 3))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM `agent_token_cursors` WHERE user_id=?") + "$").
		WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, NewTokenDaily().DeleteByUser(ctx, 7))
	require.NoError(t, mock.ExpectationsWereMet())
}

// 五格各自求和，只按要的维度分组；没要的维度留空。
func TestTokenSumByDims_GroupsByTheAskedDimensionsWithinBothDayEnds(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("^"+regexp.QuoteMeta(
		"SELECT day, subagent, SUM(input_tokens) AS input_tokens, SUM(output_tokens) AS output_tokens, "+
			"SUM(cache_read_tokens) AS cache_read_tokens, SUM(cache_write_5m_tokens) AS cache_write_5m_tokens, "+
			"SUM(cache_write_1h_tokens) AS cache_write_1h_tokens FROM `agent_token_daily` "+
			"WHERE user_id=? AND day>=? AND day<=? GROUP BY `day`,`subagent`",
	)+"$").WithArgs(int64(7), "2026-09-01", "2026-09-30").
		WillReturnRows(sqlmock.NewRows([]string{
			"day", "subagent", "input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
		}).AddRow("2026-09-08", true, []byte("5"), []byte("4"), []byte("3"), []byte("2"), []byte("1"))) // SUM 是 DECIMAL，驱动交回文本

	got, err := NewTokenDaily().SumByDims(ctx, DailyQuery{UserID: 7, FromDay: "2026-09-01", ToDay: "2026-09-30"}, DimDay, DimSubagent)

	require.NoError(t, err)
	assert.Equal(t, []*activity_entity.TokenDailyBucket{{
		Day: "2026-09-08", Subagent: true, InputTokens: 5, OutputTokens: 4, CacheReadTokens: 3, CacheWrite5mTokens: 2, CacheWrite1hTokens: 1,
	}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTokenSumByDims_OpenEndsAreNotInTheWhere(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("SELECT agent_sync_id, project_sync_id, model_key, provider_key, peer_fingerprint, .*" +
		regexp.QuoteMeta("WHERE user_id=? GROUP BY `agent_sync_id`,`project_sync_id`,`model_key`,`provider_key`,`peer_fingerprint`") + "$").
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"agent_sync_id"}))

	_, err := NewTokenDaily().SumByDims(ctx, DailyQuery{UserID: 7}, DimAgent, DimProject, DimModel, DimProvider, DimMachine)

	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

// 合计超出 int64 时报错，不能交出一个截断的数。
func TestTokenSumByDims_ASumBeyondInt64IsAnError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("SELECT day, SUM").WillReturnRows(sqlmock.NewRows([]string{"day", "input_tokens"}).
		AddRow("2026-09-08", []byte("9223372036854775808")))

	_, err := NewTokenDaily().SumByDims(ctx, DailyQuery{UserID: 7}, DimDay)

	require.Error(t, err)
}

func TestTokenSumByDims_UnknownOrNoDimensionSendsNothing(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	for _, dims := range [][]Dim{nil, {DimDay, 0}} {
		_, err := NewTokenDaily().SumByDims(ctx, DailyQuery{UserID: 7}, dims...)
		require.Error(t, err)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTokenFirstDay_IsTheEarliestDayInRangeOrEmpty(t *testing.T) {
	for want, rows := range map[string]*sqlmock.Rows{
		"2025-10-05": sqlmock.NewRows([]string{"first_day"}).AddRow("2025-10-05"),
		"":           sqlmock.NewRows([]string{"first_day"}),
	} {
		ctx, _, mock := hubtest.Database(t)
		mock.ExpectQuery(regexp.QuoteMeta(
			"SELECT day AS first_day FROM `agent_token_daily` WHERE user_id=? AND day<=? ORDER BY day LIMIT ?",
		)+"$").WithArgs(int64(7), "2026-12-22", 1).WillReturnRows(rows)

		got, err := NewTokenDaily().FirstDay(ctx, DailyQuery{UserID: 7, ToDay: "2026-12-22"})

		require.NoError(t, err)
		assert.Equal(t, want, got)
		require.NoError(t, mock.ExpectationsWereMet())
	}
}

// 存着的最后一天的全部行；从没存过的机器是空的。
func TestTokenListLastDay_ReadsTheLatestDayOfOneMachine(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	query := "^" + regexp.QuoteMeta(
		"SELECT * FROM `agent_token_daily` WHERE user_id=? AND peer_fingerprint=? AND day=("+
			"SELECT MAX(day) FROM `agent_token_daily` WHERE user_id=? AND peer_fingerprint=?)") + "$"
	mock.ExpectQuery(query).WithArgs(int64(7), "fp-1", int64(7), "fp-1").
		WillReturnRows(sqlmock.NewRows([]string{"day", "project_sync_id", "input_tokens"}).AddRow("2026-09-08", "j", 3))
	mock.ExpectQuery(query).WithArgs(int64(7), "fp-2", int64(7), "fp-2").WillReturnRows(sqlmock.NewRows([]string{"day"}))

	got, err := NewTokenDaily().ListLastDay(ctx, 7, "fp-1")
	require.NoError(t, err)
	assert.Equal(t, []*activity_entity.TokenDailyBucket{{Day: "2026-09-08", ProjectSyncID: "j", InputTokens: 3}}, got)
	none, err := NewTokenDaily().ListLastDay(ctx, 7, "fp-2")
	require.NoError(t, err)
	assert.Empty(t, none)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTokenListUsedModels_AsksForDistinctPairsOnly(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("^" + regexp.QuoteMeta(
		"SELECT DISTINCT `provider_key`,`model_key` FROM `agent_token_daily` WHERE user_id=?",
	) + "$").WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"provider_key", "model_key"}).AddRow("relay", "gpt-6").AddRow("", ""))

	got, err := NewTokenDaily().ListUsedModels(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, []UsedModel{{ProviderKey: "relay", ModelKey: "gpt-6"}, {}}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestTokenListCursors_ReadsEveryMachineOfTheAccount(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	mock.ExpectQuery("^" + regexp.QuoteMeta("SELECT * FROM `agent_token_cursors` WHERE user_id=?") + "$").
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"peer_fingerprint", "updatetime"}).AddRow("fp-1", 5).AddRow("fp-2", 6))

	got, err := NewTokenDaily().ListCursors(ctx, 7)

	require.NoError(t, err)
	assert.Equal(t, []*activity_entity.TokenCursor{
		{PeerFingerprint: "fp-1", Updatetime: 5}, {PeerFingerprint: "fp-2", Updatetime: 6},
	}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}
