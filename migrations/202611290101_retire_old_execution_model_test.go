package migrations

import (
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 迁移 202611290101：协议切换之后 IssuePayload 的引用键改名为 engine_profile_sync_id（桌面端
// 任务 17），server 上存着的任务载荷要跟着改名并取新版本，各端才按正常下行收到；执行目标、
// 按设备的后端与它们的 CLI 覆盖三个 kind 已从同步契约删掉，残行一并清掉。规划是纯函数。

func retireIssue(userID int64, syncID, payload string) retireRow {
	return retireRow{ID: nextObjID(), UserID: userID, Kind: "issue", SyncID: syncID, Payload: payload}
}

func retireProfile(userID int64, syncID string) retireRow {
	return retireRow{ID: nextObjID(), UserID: userID, Kind: "engine_profile", SyncID: syncID, Payload: `{"type":"codex"}`}
}

func TestPlanIssueEngineKeyRename(t *testing.T) {
	profile := retireProfile(7, "ep-1")
	mapped := retireIssue(7, "i-mapped", `{"title":"t","agent_backend_sync_id":"ep-1","llm_model_key":""}`)
	dangling := retireIssue(7, "i-dangling", `{"title":"t","agent_backend_sync_id":"b-gone"}`)
	alreadyNew := retireIssue(7, "i-new", `{"title":"t","agent_backend_sync_id":"ep-1","engine_profile_sync_id":"ep-2"}`)
	untouched := retireIssue(7, "i-plain", `{"title":"t","engine_profile_sync_id":"ep-1"}`)
	dead := retireIssue(7, "i-dead", `{"agent_backend_sync_id":"ep-1"}`)
	dead.DeletedAt = 1

	writes := planIssueEngineKeyRename([]retireRow{profile, mapped, dangling, alreadyNew, untouched, dead})

	byID := map[int64]string{}
	for _, w := range writes {
		byID[w.ID] = w.Payload
	}
	require.Len(t, writes, 3, "没有旧键的任务与墓碑不动")
	assert.JSONEq(t, `{"title":"t","engine_profile_sync_id":"ep-1","llm_model_key":""}`, byID[mapped.ID],
		"指向存活引擎配置的引用改名，其余键原样")
	assert.JSONEq(t, `{"title":"t"}`, byID[dangling.ID],
		"指不到引擎配置的旧引用直接去掉（留着会在每一端按 R2a 暂缓），任务跟随执行成员")
	assert.JSONEq(t, `{"title":"t","engine_profile_sync_id":"ep-2"}`, byID[alreadyNew.ID],
		"新版本桌面端已写过新键：以它为准，只去掉旧键")
}

// 执行一侧：每个账号一次取够版本号，任务载荷原地改写；三个退役 kind 的残行整批删掉。
func TestRetireOldExecutionModel_AllocatesVersionsPerAccountThenDeletesRetiredKinds(t *testing.T) {
	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id, user_id, kind, sync_id, payload, deleted_at FROM sync_objects WHERE kind IN (?,?) ORDER BY user_id, id")).
		WithArgs("issue", "engine_profile").
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "kind", "sync_id", "payload", "deleted_at"}).
			AddRow(int64(1), int64(7), "engine_profile", "ep-1", `{}`, int64(0)).
			AddRow(int64(2), int64(7), "issue", "i-1", `{"agent_backend_sync_id":"ep-1"}`, int64(0)).
			AddRow(int64(3), int64(9), "issue", "i-2", `{"title":"no old key"}`, int64(0)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_account_seqs SET version_seq = version_seq + ?")).
		WithArgs(int64(1), int64(1000), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ?")).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(50)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_objects SET payload = ?, version = ?, origin_fingerprint = '', updatetime = ? WHERE id = ?")).
		WithArgs(`{"engine_profile_sync_id":"ep-1"}`, int64(50), int64(1000), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("DELETE FROM sync_objects WHERE kind IN (?,?,?)")).
		WithArgs("agent_backend", "agent_exec_target", "agent_backend_cli").
		WillReturnResult(sqlmock.NewResult(0, 4))

	require.NoError(t, retireOldExecutionModel(gormDB, 1000))
	assert.NoError(t, mock.ExpectationsWereMet())
}
