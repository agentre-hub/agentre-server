package migrations

import (
	"encoding/json"
	"fmt"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 迁移 202611280102 的转换规则（规格 2026-11-25「迁移」1、2、3、5、7）与桌面端
// migrations/202611280101、202611280103 同一套：分组、取 sync_id 的口径一致，账号下
// 各端因此得到同样的引擎配置 sync_id。规划是纯函数，这里直接对它下断言。

const fpA, fpB = "sha256:aaaa", "sha256:bbbb"

var objID int64

func nextObjID() int64 { objID++; return objID }

func backendObj(syncID, fp, payload string) convObject {
	return convObject{ID: nextObjID(), Kind: "agent_backend", SyncID: syncID, Fingerprint: fp, Payload: payload}
}

func deadBackendObj(syncID, fp, payload string) convObject {
	o := backendObj(syncID, fp, payload)
	o.DeletedAt = 1
	return o
}

func claude(name string) string {
	return fmt.Sprintf(`{"type":"claudecode","name":%q,"provider_key":"","model_key":"","env_json":"{}","reasoning_effort":"","config":{}}`, name)
}

func codex(name string) string {
	return fmt.Sprintf(`{"type":"codex","name":%q,"provider_key":"p1","model_key":"m1","env_json":"{}","reasoning_effort":"high","config":{"sandbox":"workspace-write"}}`, name)
}

func agentObj(syncID, payload string) convObject {
	return convObject{ID: nextObjID(), Kind: "agent", SyncID: syncID, Payload: payload}
}

func targetObj(syncID, agentSyncID, backendSyncID string, sortOrder int, skills string) convObject {
	return convObject{ID: nextObjID(), Kind: "agent_exec_target", SyncID: syncID, Payload: fmt.Sprintf(
		`{"agent_sync_id":%q,"backend_sync_id":%q,"sort_order":%d,"skills_json":%q}`,
		agentSyncID, backendSyncID, sortOrder, skills)}
}

func issueObj(syncID, backendSyncID string) convObject {
	return convObject{ID: nextObjID(), Kind: "issue", SyncID: syncID, Payload: fmt.Sprintf(
		`{"title":"t","agent_backend_sync_id":%q,"llm_provider_key":"","llm_model_key":""}`, backendSyncID)}
}

func cliObj(backendSyncID, fp, path string) convObject {
	return convObject{ID: nextObjID(), Kind: "agent_backend_cli", SyncID: "cli-" + backendSyncID + "-" + fp,
		ScopeSyncID: backendSyncID, Fingerprint: fp, Payload: fmt.Sprintf(`{"cli_path":%q}`, path)}
}

func plan(t *testing.T, objs ...convObject) []convWrite {
	t.Helper()
	n := 0
	writes, err := planEngineProfileConversion(objs, func() string { n++; return fmt.Sprintf("new-%d", n) })
	require.NoError(t, err)
	return writes
}

func writeFor(writes []convWrite, syncID string) *convWrite {
	for i := range writes {
		if writes[i].SyncID == syncID {
			return &writes[i]
		}
	}
	return nil
}

func jsonField(t *testing.T, payload, key string) any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(payload), &m))
	return m[key]
}

func TestPlanEngineProfileConversion_Rule1Grouping(t *testing.T) {
	convey.Convey("规则 1：除设备与 CLI 路径外配置相同的后端合成一份引擎配置", t, func() {
		writes := plan(t,
			backendObj("b2", fpA, claude("Claude on A")),
			backendObj("b1", fpB, claude("Claude on B")),
			backendObj("b3", fpA, codex("Codex")),
		)

		convey.Convey("组里 sync_id 最小那条原地改成 engine_profile，沿用它的名称，去掉设备", func() {
			w := writeFor(writes, "b1")
			require.NotNil(t, w)
			assert.Equal(t, "engine_profile", w.Kind)
			assert.Empty(t, w.Fingerprint)
			assert.Equal(t, "Claude on B", jsonField(t, w.Payload, "name"))
			assert.NotZero(t, w.ID, "原地改写，不是新建")
		})
		convey.Convey("组里其余后端原样保留（旧 kind 在协议切换前仍可读）", func() {
			assert.Nil(t, writeFor(writes, "b2"))
		})
		convey.Convey("配置不同的另成一组", func() {
			w := writeFor(writes, "b3")
			require.NotNil(t, w)
			assert.Equal(t, "engine_profile", w.Kind)
			assert.Equal(t, map[string]any{"sandbox": "workspace-write"}, jsonField(t, w.Payload, "config"))
		})
	})

	convey.Convey("JSON 列按语义比较：键序与空值键不算不同", t, func() {
		writes := plan(t,
			backendObj("b1", fpA, `{"type":"codex","name":"x","provider_key":"p","model_key":"m","env_json":"{\"A\":\"1\",\"B\":\"\"}","reasoning_effort":"","config":{"sandbox":"s","approval":""}}`),
			backendObj("b2", fpB, `{"type":"codex","name":"y","provider_key":"p","model_key":"m","env_json":"{\"A\":\"1\"}","reasoning_effort":"","config":{"sandbox":"s"}}`),
		)
		assert.NotNil(t, writeFor(writes, "b1"))
		assert.Nil(t, writeFor(writes, "b2"), "两条同组，只有 b1 成为配置")
	})
}

func TestPlanEngineProfileConversion_Tombstones(t *testing.T) {
	convey.Convey("墓碑不参与取身份", t, func() {
		writes := plan(t,
			// 与活组配置相同、sync_id 更小的墓碑：不能抢走活组的身份。
			deadBackendObj("a0", fpA, claude("dead twin")),
			backendObj("b1", fpA, claude("live")),
			// 配置独一份的墓碑：落成已删除的引擎配置。
			deadBackendObj("a1", fpB, codex("dead codex")),
			deadBackendObj("a2", fpB, codex("dead codex 2")),
			// 桌面端推上来的墓碑不带正文：无从归组，各自落成已删除的配置。
			deadBackendObj("a3", fpB, `{}`),
			issueObj("i-twin", "a0"),
			issueObj("i-dead", "a2"),
		)

		live := writeFor(writes, "b1")
		require.NotNil(t, live)
		assert.Equal(t, "engine_profile", live.Kind)
		assert.Nil(t, writeFor(writes, "a0"), "与活组相同的墓碑只映射到活配置")

		dead := writeFor(writes, "a1")
		require.NotNil(t, dead)
		assert.Equal(t, "engine_profile", dead.Kind)
		assert.Nil(t, writeFor(writes, "a2"), "墓碑之间同样按配置归组")
		bare := writeFor(writes, "a3")
		require.NotNil(t, bare)
		assert.Equal(t, "engine_profile", bare.Kind)

		convey.Convey("规则 7：任务引用换成所在组的配置", func() {
			assert.Equal(t, "b1", jsonField(t, writeFor(writes, "i-twin").Payload, "agent_backend_sync_id"))
			assert.Equal(t, "a1", jsonField(t, writeFor(writes, "i-dead").Payload, "agent_backend_sync_id"))
		})
		convey.Convey("账号默认只落在活配置上", func() {
			assert.Equal(t, true, jsonField(t, live.Payload, "account_default"))
			assert.Nil(t, jsonField(t, dead.Payload, "account_default"))
		})
	})
}

func TestPlanEngineProfileConversion_Rule2Members(t *testing.T) {
	convey.Convey("规则 2：成员引用第一档所在组的配置", t, func() {
		writes := plan(t,
			backendObj("b2", fpA, claude("A")),
			backendObj("b1", fpB, claude("B")),
			backendObj("b3", fpA, codex("C")),
			agentObj("ag-all", `{"name":"all"}`),
			targetObj("t1", "ag-all", "b2", 0, `["s1"]`),
			targetObj("t2", "ag-all", "b1", 1, `["s2"]`),
			targetObj("t3", "ag-all", "b3", 2, `[]`),
			agentObj("ag-part", `{"name":"part"}`),
			targetObj("t4", "ag-part", "b2", 0, ``),
			agentObj("ag-none", `{"name":"none"}`),
			agentObj("ag-pushed", `{"name":"pushed","engine":{"engine_profile_sync_id":"b3","exec_constraint":{"mode":"any"}}}`),
			targetObj("t5", "ag-pushed", "b1", 0, `[]`),
		)

		convey.Convey("覆盖了该组全部设备：任意设备；技能取第一档", func() {
			w := writeFor(writes, "ag-all")
			require.NotNil(t, w)
			assert.JSONEq(t, `{"engine_profile_sync_id":"b1","exec_constraint":{"mode":"any"},"skill_grants_runtime":"claudecode","skill_grants_json":"[\"s1\"]"}`,
				mustJSON(t, jsonField(t, w.Payload, "engine")))
			assert.Equal(t, "all", jsonField(t, w.Payload, "name"), "其余键原样")
		})
		convey.Convey("只覆盖一部分：指定设备", func() {
			w := writeFor(writes, "ag-part")
			require.NotNil(t, w)
			assert.JSONEq(t, `{"engine_profile_sync_id":"b1","exec_constraint":{"mode":"devices","devices":["`+fpA+`"]},"skill_grants_runtime":"claudecode","skill_grants_json":"[]"}`,
				mustJSON(t, jsonField(t, w.Payload, "engine")))
		})
		convey.Convey("没有执行目标的成员跟随部门：不写", func() {
			assert.Nil(t, writeFor(writes, "ag-none"))
		})
		convey.Convey("已由新版桌面端推上来执行设置的成员：不覆盖", func() {
			assert.Nil(t, writeFor(writes, "ag-pushed"))
		})
	})

	convey.Convey("第一档按 sort_order；指向墓碑后端的档不算", t, func() {
		writes := plan(t,
			backendObj("b1", fpA, claude("A")),
			deadBackendObj("b0", fpA, codex("gone")),
			backendObj("b3", fpA, codex("C")),
			agentObj("ag", `{"name":"x"}`),
			targetObj("t9", "ag", "b1", 5, `[]`),
			targetObj("t8", "ag", "b0", 0, `[]`),
			targetObj("t7", "ag", "b3", 1, `[]`),
		)
		engine := jsonField(t, writeFor(writes, "ag").Payload, "engine").(map[string]any)
		assert.Equal(t, "b3", engine["engine_profile_sync_id"])
	})

	convey.Convey("没写设备的后端不算一台具体设备", t, func() {
		writes := plan(t,
			backendObj("b1", "", claude("local")),
			backendObj("b2", fpA, claude("A")),
			agentObj("ag-a", `{"name":"a"}`),
			targetObj("t1", "ag-a", "b2", 0, `[]`),
			agentObj("ag-local", `{"name":"l"}`),
			targetObj("t2", "ag-local", "b1", 0, `[]`),
		)
		a := jsonField(t, writeFor(writes, "ag-a").Payload, "engine").(map[string]any)
		assert.Equal(t, map[string]any{"mode": "devices", "devices": []any{fpA}}, a["exec_constraint"])
		l := jsonField(t, writeFor(writes, "ag-local").Payload, "engine").(map[string]any)
		assert.Equal(t, map[string]any{"mode": "any"}, l["exec_constraint"], "没有可指名的设备时放宽成任意")
	})
}

func TestPlanEngineProfileConversion_Rule3AccountDefault(t *testing.T) {
	isDefault := func(t *testing.T, writes []convWrite, syncID string) bool {
		w := writeFor(writes, syncID)
		require.NotNil(t, w, syncID)
		return jsonField(t, w.Payload, "account_default") == true
	}
	convey.Convey("CEO 引用的那份是账号默认", t, func() {
		writes := plan(t,
			backendObj("b1", fpA, claude("A")),
			backendObj("b3", fpA, codex("C")),
			agentObj("ceo", `{"name":"ceo","system_badge":"DEFAULT"}`),
			targetObj("t1", "ceo", "b3", 0, `[]`),
			agentObj("x", `{"name":"x"}`), targetObj("t2", "x", "b1", 0, `[]`),
			agentObj("y", `{"name":"y"}`), targetObj("t3", "y", "b1", 0, `[]`),
		)
		assert.True(t, isDefault(t, writes, "b3"))
		assert.False(t, isDefault(t, writes, "b1"))
	})
	convey.Convey("CEO 没有执行目标：引用最多的一份，并列取 sync_id 小的", t, func() {
		writes := plan(t,
			backendObj("b1", fpA, claude("A")),
			backendObj("b3", fpA, codex("C")),
			agentObj("ceo", `{"name":"ceo","system_badge":"DEFAULT"}`),
			agentObj("x", `{"name":"x"}`), targetObj("t2", "x", "b3", 0, `[]`),
			agentObj("y", `{"name":"y"}`), targetObj("t3", "y", "b1", 0, `[]`),
		)
		assert.True(t, isDefault(t, writes, "b1"))
		assert.False(t, isDefault(t, writes, "b3"))
	})
	convey.Convey("一份都没被引用：sync_id 最小的活配置", t, func() {
		writes := plan(t, backendObj("b3", fpA, codex("C")), backendObj("b1", fpA, claude("A")))
		assert.True(t, isDefault(t, writes, "b1"))
		assert.False(t, isDefault(t, writes, "b3"))
	})
}

func TestPlanEngineProfileConversion_Rule5CLIPaths(t *testing.T) {
	convey.Convey("规则 5：按（运行时类型, 设备）取第一条非空覆盖", t, func() {
		writes := plan(t,
			backendObj("b2", fpA, claude("A")),
			backendObj("b1", fpB, claude("B")),
			deadBackendObj("b0", fpA, claude("gone")),
			cliObj("b2", fpA, "/from/b2"),
			cliObj("b1", fpA, "/from/b1"),
			cliObj("b0", fpA, "/from/dead"),
			cliObj("b1", fpB, "  "),
			cliObj("b0", fpB, "/dead/only"),
		)
		var got []convWrite
		for _, w := range writes {
			if w.Kind == "device_cli_path" {
				got = append(got, w)
			}
		}
		require.Len(t, got, 2)
		// 活后端在前、按后端 sync_id：fpA 上取 b1 的；fpB 上只有已删后端那条非空。
		assert.Equal(t, convWrite{Kind: "device_cli_path", SyncID: "new-1", ScopeSyncID: "claudecode",
			Fingerprint: fpA, Payload: `{"cli_path":"/from/b1"}`}, got[0])
		assert.Equal(t, convWrite{Kind: "device_cli_path", SyncID: "new-2", ScopeSyncID: "claudecode",
			Fingerprint: fpB, Payload: `{"cli_path":"/dead/only"}`}, got[1])
	})
	convey.Convey("自然键上已有存活的 device_cli_path：不再新建", t, func() {
		existing := convObject{ID: nextObjID(), Kind: "device_cli_path", SyncID: "dc-1", ScopeSyncID: "claudecode",
			Fingerprint: fpA, Payload: `{"cli_path":"/mine"}`}
		writes := plan(t, backendObj("b1", fpA, claude("A")), cliObj("b1", fpA, "/old"), existing)
		for _, w := range writes {
			assert.NotEqual(t, "device_cli_path", w.Kind)
		}
	})
}

func TestPlanEngineProfileConversion_WriteOrder(t *testing.T) {
	convey.Convey("被引用者先拿版本号：引擎配置 → CLI 覆盖 → 成员 → 任务", t, func() {
		writes := plan(t,
			issueObj("i1", "b2"),
			agentObj("ag", `{"name":"x"}`), targetObj("t1", "ag", "b2", 0, `[]`),
			cliObj("b2", fpA, "/x"),
			backendObj("b2", fpA, claude("A")),
			backendObj("b1", fpB, claude("B")),
		)
		var kinds []string
		for _, w := range writes {
			kinds = append(kinds, w.Kind)
		}
		assert.Equal(t, []string{"engine_profile", "device_cli_path", "agent", "issue"}, kinds)
	})
	convey.Convey("没有后端的账号：什么都不写", t, func() {
		assert.Empty(t, plan(t, agentObj("ag", `{"name":"x"}`), issueObj("i1", "")))
	})
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return string(out)
}

// 执行一侧：每个账号一次取够版本号，按规划顺序发放；改写原地 UPDATE，新建 INSERT，
// 全部在一个事务里。
func TestApplyEngineProfileConversion_AllocatesOneBlockPerAccountInPlanOrder(t *testing.T) {
	_, gormDB, mock := hubtest.Database(t)
	writes := []convWrite{
		{ID: 11, Kind: "engine_profile", SyncID: "b1", Payload: `{"type":"claudecode"}`},
		{Kind: "device_cli_path", SyncID: "new-1", ScopeSyncID: "claudecode", Fingerprint: fpA, Payload: `{"cli_path":"/x"}`},
	}
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_account_seqs SET version_seq = version_seq + ?")).
		WithArgs(int64(2), int64(1000), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq FROM sync_account_seqs WHERE user_id = ?")).
		WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(42)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_objects SET kind = ?, scope_sync_id = ?, agentred_fingerprint = ?, payload = ?, version = ?, origin_fingerprint = '', updatetime = ? WHERE id = ?")).
		WithArgs("engine_profile", "", "", `{"type":"claudecode"}`, int64(41), int64(1000), int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO sync_objects")).
		WithArgs(int64(7), "device_cli_path", "new-1", "claudecode", fpA, `{"cli_path":"/x"}`, int64(42),
			int64(1000), int64(1000), int64(1000)).
		WillReturnResult(sqlmock.NewResult(99, 1))

	require.NoError(t, applyEngineProfileConversion(gormDB, 7, writes, 1000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// 账号还没有序列行（理论上不会：有同步对象就取过号）时先建一行，再取号。
func TestApplyEngineProfileConversion_GivenNoSequenceRow_ThenCreatesIt(t *testing.T) {
	_, gormDB, mock := hubtest.Database(t)
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_account_seqs")).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO sync_account_seqs")).
		WithArgs(int64(7), int64(1), int64(1000)).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT version_seq")).
		WillReturnRows(sqlmock.NewRows([]string{"version_seq"}).AddRow(int64(1)))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE sync_objects SET")).WillReturnResult(sqlmock.NewResult(0, 1))

	require.NoError(t, applyEngineProfileConversion(gormDB, 7,
		[]convWrite{{ID: 11, Kind: "engine_profile", SyncID: "b1", Payload: `{}`}}, 1000))
	assert.NoError(t, mock.ExpectationsWereMet())
}

// live_natural_key 的 kind 名单要与 sync_svc.hasNaturalKey 逐字一致：新的两种设备级
// kind 进了名单，唯一键才拦得住同一自然键上的第二行存活。
func TestDeviceNaturalKeyDDL_CoversDeviceScopedKinds(t *testing.T) {
	ddl := deviceNaturalKeyDDL
	for _, kind := range []string{"project_location", "agent_backend_cli", "device_pref", "device_cli_path"} {
		assert.Contains(t, ddl, "'"+kind+"'")
	}
	assert.Contains(t, ddl, "MODIFY COLUMN live_natural_key")
	assert.Contains(t, ddl, "STORED")
}
