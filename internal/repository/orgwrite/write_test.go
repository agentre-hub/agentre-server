package orgwrite

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 服务端直写这条通道（控制台、agrctl）落的是同一张 sync_objects，载荷是密文。它经
// sync_repo.Save 落库，脱敏在那一层；这条用例钉住「整条通道的日志里同样没有载荷」——
// 事务、取号、行锁都在，与生产同形。账号与同步标识必须还在，那是排查要看的另一半。
func TestWriteRow_GivenTheWriteFails_ThenTheLogDropsThePayloadButKeepsTheRow(t *testing.T) {
	const marker = "ORGWRITE-PAYLOAD-MARKER-6b21"

	ctx, gormDB, mock := hubtest.Database(t)
	core, logs := observer.New(zapcore.DebugLevel)
	ctx = logger.WithContextLogger(ctx, zap.New(core))
	ctx = db.WithContextDB(ctx, gormDB.Session(&gorm.Session{Logger: db.NewLogger(db.MySQL, gormlogger.Config{
		SlowThreshold:             200 * time.Millisecond,
		IgnoreRecordNotFoundError: true,
		LogLevel:                  gormlogger.Warn,
	})}))
	// 真实的仓储实现：这条用例要的是 WriteRow → sync_repo.Save 的真实语句。
	sync_repo.RegisterSyncState(sync_repo.NewSyncState())
	sync_repo.RegisterSyncObject(sync_repo.NewSyncObject())
	t.Cleanup(func() {
		sync_repo.RegisterSyncState(nil)
		sync_repo.RegisterSyncObject(nil)
	})
	// 写入失败时不会广播；装上只是让这条路径与生产一致（没装会多一条 error 日志）。
	SetBroadcaster(func(context.Context, int64, int64) {})
	t.Cleanup(func() { SetBroadcaster(nil) })

	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ? FOR UPDATE")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(42)))
	mock.ExpectExec(`^SAVEPOINT sp\d+`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta(
		"UPDATE sync_account_seqs SET version_seq = version_seq + ?, updatetime = ? WHERE user_id = ?")).
		WithArgs(int64(1), sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ?")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(43)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE `sync_objects` SET")).
		WillReturnError(errors.New("lock wait timeout exceeded"))
	mock.ExpectRollback()

	row := &sync_entity.SyncObject{
		UserID:  7,
		Kind:    sync_entity.KindAgent,
		SyncID:  "agent-1",
		Payload: `{"prompt":"` + marker + `","env":{"API_KEY":"` + marker + `"}}`,
	}
	err := WithTx(ctx, 7, func(ctx context.Context) error {
		return WriteRow(ctx, 7, row)
	})
	require.Error(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	require.NotEmpty(t, logs.All(), "失败必须留下日志")
	var statement []observer.LoggedEntry
	for _, entry := range logs.All() {
		assert.NotContains(t, entry.Message, marker)
		for key, value := range entry.ContextMap() {
			assert.NotContains(t, fmt.Sprint(value), marker, "字段 %s 里不许有载荷", key)
		}
		if entry.ContextMap()["userId"] != nil {
			statement = append(statement, entry)
		}
	}
	require.Len(t, statement, 1, "sync_objects 那一行写入的日志带账号字段")
	assert.Contains(t, statement[0].Message, "lock wait timeout exceeded")
	assert.Contains(t, statement[0].Message, "sync_objects")
	assert.Contains(t, statement[0].Message, "?")
	assert.Equal(t, int64(7), statement[0].ContextMap()["userId"])
	assert.Equal(t, "agent-1", statement[0].ContextMap()["syncId"])

	// 错误值原样上抛：调用方据此回滚并回一句可读的失败。
	assert.ErrorContains(t, err, "lock wait timeout exceeded")
}

// 成员的执行设置按子键合并：请求没提到的子键原样留下，**显式 null 是清除那个子键**。
// 后者是成员覆盖「改回跟随引擎配置」在载荷上的写法——契约里键缺省才表示没有覆盖，
// 留一个 `"model_override": null` 会让两端读到的形状与「从来没设过」不一样。
func TestMergeFields_GivenEngineSubKeys_ThenOnlyTheSentOnesChangeAndNullClears(t *testing.T) {
	const payload = `{"name":"Eva","engine":{"engine_profile_sync_id":"ep-1",` +
		`"skill_grants_json":"[\"s1\"]","model_override":{"source":"provider","provider_key":"p1"},` +
		`"reasoning_effort_override":"high"}}`

	// 设力度：别的子键一个都不动。
	next, err := MergeFields(payload, map[string]any{
		"engine": map[string]any{"reasoning_effort_override": "low"},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Eva","engine":{"engine_profile_sync_id":"ep-1",`+
		`"skill_grants_json":"[\"s1\"]","model_override":{"source":"provider","provider_key":"p1"},`+
		`"reasoning_effort_override":"low"}}`, next)

	// 清模型覆盖：那个键从 engine 里消失，力度覆盖照旧。
	next, err = MergeFields(payload, map[string]any{
		"engine": map[string]any{"model_override": nil},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Eva","engine":{"engine_profile_sync_id":"ep-1",`+
		`"skill_grants_json":"[\"s1\"]","reasoning_effort_override":"high"}}`, next)
}

// 服务端新建（控制台 / agrctl）的自动化也必须是一份契约完整的载荷：开关、时区与两个设备
// 指纹在契约里是必填键，缺了拉取端不会落库。请求没提到的键由此处写出明确的取值。
func TestNewPayload_GivenAutomation_ThenTheServerCreatedRowSatisfiesTheRequiredFields(t *testing.T) {
	payload, err := NewPayload(syncwire.KindAutomation, map[string]any{
		"name":   "每日审查",
		"prompt": "看看待审的 PR",
	})
	require.NoError(t, err)
	require.NoError(t, syncwire.RequirePayloadFields(syncwire.KindAutomation, []byte(payload)))
	assert.JSONEq(t, `{"name":"每日审查","prompt":"看看待审的 PR",`+
		`"enabled":false,"schedule_enabled":false,"schedule_timezone":"Asia/Shanghai",`+
		`"webhook_enabled":false,"source_enabled":false,`+
		`"execution_device_fingerprint":"","session_device_fingerprint":""}`, payload)
}

// 服务端新建 Agent 缺省带 ui_enabled=true，显式传 false 时以入参为准。
func TestNewPayload_GivenAgent_ThenDefaultsUIEnabledTrueAndHonorsExplicitFalse(t *testing.T) {
	got, err := NewPayload(syncwire.KindAgent, map[string]any{"name": "Eva"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Eva","memory_enabled":true,"ui_enabled":true,"engine":{"exec_constraint":{"mode":"any"}}}`, got)

	disabled, err := NewPayload(syncwire.KindAgent, map[string]any{"name": "Eva", "ui_enabled": false})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Eva","memory_enabled":true,"ui_enabled":false,"engine":{"exec_constraint":{"mode":"any"}}}`, disabled)
}
