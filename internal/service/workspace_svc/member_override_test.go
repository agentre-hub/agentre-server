package workspace_svc

import (
	"context"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// ── 成员的模型与思考力度覆盖（规格 2026-12-10）──────────────────────────────
//
// 控制台写成员时只合并它发来的那几个子键；覆盖能不能落在成员**生效**的引擎配置上由共享
// 规则 dispatch.ApplyMemberOverride 判——这一侧不重写那份规则，只把拒绝翻成这条通道的
// 错误码，把判定结果与生效值带进读接口。

// overrideAccount 是一个账号里判覆盖要用的材料：两家供应商（一家带一个启用的模型与一个
// 停用的模型）、三份引擎配置（绑供应商 / 走 CLI 自身登录 / 不支持覆盖的 openclaw）。
//
// 成员与部门由各个用例自己摆：判的是「这条成员写完之后生效的那份配置」。
func overrideAccount(t *testing.T) []*sync_entity.SyncObject {
	return []*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindLLMProvider, "prov-1", map[string]any{
			"name": "openrouter", "type": "openai", "enabled": true, "default_model_key": "mk-1",
			"models": []any{
				map[string]any{"model_key": "mk-1", "model_id": "openai/gpt-5.1", "name": "GPT", "enabled": true},
				map[string]any{"model_key": "mk-off", "model_id": "openai/gpt-4", "name": "旧模型", "enabled": false},
			},
			"reach": map[string]any{"mode": "any"},
		}),
		orgRow(t, sync_entity.KindLLMProvider, "prov-2", map[string]any{
			"name": "另一家", "type": "openai", "enabled": true,
			"models": []any{map[string]any{"model_key": "mk-2", "model_id": "other/only", "name": "Only", "enabled": true}},
			"reach":  map[string]any{"mode": "any"},
		}),
		orgRow(t, syncwire.KindEngineProfile, "ep-provider", map[string]any{
			"type": "claudecode", "name": "公司的 Claude", "provider_key": "prov-1", "model_key": "mk-1"}),
		orgRow(t, syncwire.KindEngineProfile, "ep-cli", map[string]any{
			"type": "claudecode", "name": "本机 Claude"}),
		orgRow(t, syncwire.KindEngineProfile, "ep-openclaw", map[string]any{
			"type": "openclaw", "name": "OpenClaw"}),
	}
}

// overrideMember 造一名引用了 engine 的成员，载荷里带着它原来的执行设置（用来核对别的
// 子键没被写没）。
func overrideMember(t *testing.T, engine string) *sync_entity.SyncObject {
	t.Helper()
	return liveOrgRow(2, sync_entity.KindAgent, "agent-1", mustJSON(t, map[string]any{
		"name": "Eva",
		"engine": map[string]any{
			"engine_profile_sync_id": engine,
			"exec_constraint":        map[string]any{"mode": "any"},
			"skill_grants_json":      `["s1"]`,
		},
	}))
}

// Given 成员生效的是一份绑了 prov-1 的引擎配置 When 控制台写「prov-1 的某个启用模型」与力度
// Then 两项都合进原来的 engine 对象，没提到的子键（引擎引用、约束、技能授权）原样留下。
func TestUpdateOrgObject_GivenMemberOverridesInTheEnginesModelSource_ThenMergedIntoTheSameEngineObject(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, "ep-provider"), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(overrideAccount(t), nil)
	mObj.EXPECT().Find(gomock.Any(), int64(7), "prov-1").Return(orgRow(t, sync_entity.KindLLMProvider, "prov-1",
		map[string]any{"name": "openrouter", "models": []any{
			map[string]any{"model_key": "mk-1", "enabled": true},
		}}), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(301), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"engine": map[string]any{
			"model_override": map[string]any{
				"source": "provider", "provider_key": "prov-1", "model_key": "mk-1",
			},
			"reasoning_effort_override": "high",
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, saved)

	engine, ok := payloadKey(t, saved.Payload, "engine").(map[string]any)
	require.True(t, ok, "engine 仍然是一个嵌套对象")
	assert.Equal(t, "ep-provider", engine["engine_profile_sync_id"], "没提到的引擎引用原样留下")
	assert.Equal(t, `["s1"]`, engine["skill_grants_json"], "没提到的技能授权原样留下")
	assert.Equal(t, map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-1"},
		engine["model_override"])
	assert.Equal(t, "high", engine["reasoning_effort_override"])
}

// Given 覆盖的模型来源与生效引擎配置对不上 When 写入 Then 拒绝（InvalidParameter），一行都不落：
// 存着一个永远不适用的覆盖只会让成员在自己的详情里显示成「不适用」。
func TestUpdateOrgObject_GivenOverrideFromAnotherModelSource_ThenRejectedBeforeWriting(t *testing.T) {
	cases := map[string]struct {
		engine string
		sent   map[string]any
	}{
		"跨供应商": {
			engine: "ep-provider",
			sent:   map[string]any{"source": "provider", "provider_key": "prov-2", "model_key": "mk-2"},
		},
		"供应商来源写进 CLI 登录的引擎": {
			engine: "ep-cli",
			sent:   map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-1"},
		},
		"CLI 来源写进绑了供应商的引擎": {
			engine: "ep-provider",
			sent:   map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "opus"},
		},
		"CLI 运行时对不上": {
			engine: "ep-cli",
			sent:   map[string]any{"source": "cli", "runtime": "codex", "cli_model": "gpt-5-codex"},
		},
		"运行时不支持成员覆盖": {
			engine: "ep-openclaw",
			sent:   map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-1"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)

			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, tc.engine), nil)
			mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(overrideAccount(t), nil)

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
				Fields: map[string]any{"engine": map[string]any{"model_override": tc.sent}},
			})
			assertWriteCode(t, err, code.InvalidParameter)
		})
	}
}

// Given 固定的模型不在该供应商下、或已被停用 When 写入 Then 拒绝：与桌面端成员详情同一条
// 判断（会话的模型选择也是这么处理失效目标的）。
func TestUpdateOrgObject_GivenFixedModelNotUsable_ThenRejectedBeforeWriting(t *testing.T) {
	cases := map[string]struct {
		providerKey string
		modelKey    string
	}{
		"模型不在该供应商下": {"prov-1", "mk-2"},
		"模型已停用":     {"prov-1", "mk-off"},
		"供应商不在账号下":  {"prov-9", "mk-1"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			// 引擎配置改成绑 tc.providerKey：这样「同源」这一关先过，落到模型校验上。
			account := overrideAccount(t)
			for _, row := range account {
				if row.SyncID == "ep-provider" {
					row.Payload = mustJSON(t, map[string]any{
						"type": "claudecode", "name": "公司的 Claude", "provider_key": tc.providerKey, "model_key": "mk-1"})
				}
			}

			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, "ep-provider"), nil)
			mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(account, nil)
			mObj.EXPECT().Find(gomock.Any(), int64(7), tc.providerKey).DoAndReturn(
				func(_ context.Context, _ int64, key string) (*sync_entity.SyncObject, error) {
					if key != "prov-1" {
						return nil, nil // 不在账号下的供应商
					}
					return orgRow(t, sync_entity.KindLLMProvider, key, map[string]any{"name": "openrouter", "models": []any{
						map[string]any{"model_key": "mk-1", "enabled": true},
						map[string]any{"model_key": "mk-off", "enabled": false},
					}}), nil
				}).AnyTimes()

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
				Fields: map[string]any{"engine": map[string]any{"model_override": map[string]any{
					"source": "provider", "provider_key": tc.providerKey, "model_key": tc.modelKey,
				}}},
			})
			assertWriteCode(t, err, code.InvalidParameter)
		})
	}
}

// Given 引擎配置走 CLI 自身登录 When 写 CLI 模型与力度 Then 两项都落成载荷里的键，模型那一项
// 只带运行时与 CLI 模型。
func TestUpdateOrgObject_GivenCLILoginEngine_ThenCLIModelAndEffortAreKept(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, "ep-cli"), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(overrideAccount(t), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(302), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"engine": map[string]any{
			"model_override":            map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "claude-opus-4-7"},
			"reasoning_effort_override": "max",
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, saved)

	engine := payloadKey(t, saved.Payload, "engine").(map[string]any)
	assert.Equal(t, map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "claude-opus-4-7"},
		engine["model_override"])
	assert.Equal(t, "max", engine["reasoning_effort_override"])
}

// Given 一次请求同时换了引擎配置与设了覆盖 When 写入 Then 按**写完之后**生效的那份判：
// 用户在表单上就是一起改的，判旧的那份会让他刚选的组合被拒。
func TestUpdateOrgObject_GivenEngineChangeAndOverrideTogether_ThenCheckedAgainstTheNewEngine(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, "ep-openclaw"), nil)
	mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(overrideAccount(t), nil)
	// 同一次请求里换引擎：那条引用本身也要是存活的一份配置。
	mObj.EXPECT().Find(gomock.Any(), int64(7), "ep-cli").Return(
		orgRow(t, syncwire.KindEngineProfile, "ep-cli", map[string]any{"type": "claudecode", "name": "本机 Claude"}), nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(303), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"engine": map[string]any{
			"engine_profile_sync_id":    "ep-cli",
			"model_override":            map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "opus"},
			"reasoning_effort_override": "low",
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, saved)
	engine := payloadKey(t, saved.Payload, "engine").(map[string]any)
	assert.Equal(t, "ep-cli", engine["engine_profile_sync_id"])
	assert.Equal(t, map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "opus"}, engine["model_override"])
}

// Given 成员存着一个供应商来源的模型覆盖与力度覆盖 When 控制台只换了引擎配置（没提覆盖）
// Then 模型覆盖随新引擎的模型来源走（与桌面端 SetMemberEngine 同一条，规格决策 7）：新生效的
// 那份对不上就清掉，对得上就留下；力度覆盖与来源无关，一律留下。
func TestUpdateOrgObject_GivenEngineChangeOnly_ThenModelOverrideFollowsTheNewEnginesModelSource(t *testing.T) {
	cases := map[string]struct {
		engine    string
		wantModel any
	}{
		"换到走 CLI 自身登录的配置：清掉": {engine: "ep-cli", wantModel: nil},
		"换到同一家供应商的另一份配置：留下": {
			engine:    "ep-provider-2",
			wantModel: map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-1"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mState := registerSyncStateMock(t)

			member := liveOrgRow(2, sync_entity.KindAgent, "agent-1", `{"name":"Eva","engine":{`+
				`"engine_profile_sync_id":"ep-provider",`+
				`"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-1"},`+
				`"reasoning_effort_override":"high"}}`)
			account := append(overrideAccount(t), orgRow(t, syncwire.KindEngineProfile, "ep-provider-2", map[string]any{
				"type": "codex", "name": "公司的 Codex", "provider_key": "prov-1"}))
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(member, nil)
			mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(account, nil)
			for _, row := range account {
				if row.SyncID == tc.engine {
					mObj.EXPECT().Find(gomock.Any(), int64(7), tc.engine).Return(row, nil)
				}
			}
			mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(305), nil)
			var saved *sync_entity.SyncObject
			mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
				Fields: map[string]any{"engine": map[string]any{"engine_profile_sync_id": tc.engine}},
			})
			require.NoError(t, err)
			require.NotNil(t, saved)
			engine := payloadKey(t, saved.Payload, "engine").(map[string]any)
			assert.Equal(t, tc.engine, engine["engine_profile_sync_id"])
			assert.Equal(t, tc.wantModel, engine["model_override"])
			assert.Equal(t, "high", engine["reasoning_effort_override"], "力度覆盖与来源无关")
		})
	}
}

// Given 成员上已经存着覆盖 When 显式传 null / 空串 Then 那个键从载荷里消失（回到跟随引擎
// 配置），不判任何条件——清除不改数据来源。
func TestUpdateOrgObject_GivenNullOrEmptyOverrides_ThenThoseKeysAreRemoved(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	mState := registerSyncStateMock(t)

	member := liveOrgRow(2, sync_entity.KindAgent, "agent-1", `{"name":"Eva","engine":{`+
		`"engine_profile_sync_id":"ep-provider","model_override":{"source":"provider","provider_key":"prov-1"},`+
		`"reasoning_effort_override":"high"}}`)
	mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(member, nil)
	mState.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(304), nil)
	var saved *sync_entity.SyncObject
	mObj.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, o *sync_entity.SyncObject) error { saved = o; return nil })

	_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
		UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		Fields: map[string]any{"engine": map[string]any{
			"model_override":            nil,
			"reasoning_effort_override": "",
		}},
	})
	require.NoError(t, err)
	require.NotNil(t, saved)

	engine := payloadKey(t, saved.Payload, "engine").(map[string]any)
	_, hasModel := engine["model_override"]
	assert.False(t, hasModel, "载荷里键缺省才表示没有覆盖")
	assert.Equal(t, "ep-provider", engine["engine_profile_sync_id"], "清除覆盖不动引擎引用")
}

// Given 一个不是合法档位的力度 When 写入 Then 拒绝；运行时不支持力度（openclaw / antigravity）
// 同样拒绝。
func TestUpdateOrgObject_GivenEffortTheRuntimeCannotTake_ThenRejectedBeforeWriting(t *testing.T) {
	cases := map[string]struct {
		engine string
		effort string
	}{
		"运行时不支持力度": {"ep-openclaw", "high"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, tc.engine), nil)
			mObj.EXPECT().ListByKinds(gomock.Any(), int64(7), memberOverrideKinds).Return(overrideAccount(t), nil)

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
				Fields: map[string]any{"engine": map[string]any{"reasoning_effort_override": tc.effort}},
			})
			assertWriteCode(t, err, code.InvalidParameter)
		})
	}
}

// Given 引擎支持力度、但值不是 low / medium / high / xhigh / max When 控制台 / 账号模式写入
// Then 30001 且什么都不写（不会同步到桌面、更不会变成 --effort banana）；合法档位照旧存下，
// 空串清除。
func TestUpdateOrgObject_GivenUnknownEffortLevel_ThenInvalidParameterAndNothingWritten(t *testing.T) {
	for _, bad := range []string{"banana", "High", "extreme"} {
		t.Run(bad, func(t *testing.T) {
			ctx, mObj, _, _, svc := setupWorkspaceTest(t)
			mObj.EXPECT().FindForUpdate(gomock.Any(), int64(7), "agent-1").Return(overrideMember(t, "ep-provider"), nil)

			_, err := svc.UpdateOrgObject(ctx, OrgWriteInput{
				UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
				Fields: map[string]any{"engine": map[string]any{"reasoning_effort_override": bad}},
			})
			assertWriteCode(t, err, code.InvalidParameter)
		})
	}
}

// ── 读：存着的覆盖、适不适用与生效值 ──────────────────────────────────────

// Given 成员带着覆盖、生效的引擎配置各有不同 When 读组织面 Then 每一项都带着存着的覆盖、
// 它对生效配置适不适用，以及成员这一层之后实际跑的值——不适用时就是引擎配置的值。
func TestOrgChart_GivenMemberOverrides_ThenCarriesStoredApplicableAndEffectiveValues(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	rows := []*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindLLMProvider, "prov-1", map[string]any{
			"name": "openrouter", "type": "openai", "enabled": true, "default_model_key": "mk-1",
			"models": []any{
				map[string]any{"model_key": "mk-1", "model_id": "openai/gpt-5.1", "name": "GPT", "enabled": true},
				map[string]any{"model_key": "mk-2", "model_id": "openai/gpt-5.1-mini", "name": "GPT mini", "enabled": true},
			},
		}),
		orgRow(t, syncwire.KindEngineProfile, "ep-provider", map[string]any{
			"type": "claudecode", "name": "公司的 Claude", "provider_key": "prov-1", "model_key": "mk-1",
			"reasoning_effort": "medium"}),
		orgRow(t, syncwire.KindEngineProfile, "ep-cli", map[string]any{"type": "claudecode", "name": "本机 Claude"}),
		orgRow(t, syncwire.KindEngineProfile, "ep-openclaw", map[string]any{
			"type": "openclaw", "name": "OpenClaw", "reasoning_effort": "high"}),
	}
	rows = append(rows,
		// 覆盖与生效配置同源：两项都适用，生效值是覆盖的值。
		orgRow(t, sync_entity.KindAgent, "a-member", map[string]any{
			"name": "Eva",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-provider",
				"model_override": map[string]any{
					"source": "provider", "provider_key": "prov-1", "model_key": "mk-2"},
				"reasoning_effort_override": "high",
			},
		}),
		// 覆盖指向别的供应商：不适用，运行按引擎配置的模型跑；力度与来源无关，仍然适用。
		orgRow(t, sync_entity.KindAgent, "a-stale", map[string]any{
			"name": "Zed",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-provider",
				"model_override": map[string]any{
					"source": "provider", "provider_key": "prov-2", "model_key": "mk-9"},
				"reasoning_effort_override": "max",
			},
		}),
		// 走 CLI 登录：生效值是交给 CLI 的模型。
		orgRow(t, sync_entity.KindAgent, "a-cli", map[string]any{
			"name": "Ken",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-cli",
				"model_override": map[string]any{
					"source": "cli", "runtime": "claudecode", "cli_model": "claude-opus-4-7"},
			},
		}),
		// 运行时不支持成员覆盖：两项都不适用，生效值是引擎配置自己的。
		orgRow(t, sync_entity.KindAgent, "a-openclaw", map[string]any{
			"name": "Old",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-openclaw",
				"model_override": map[string]any{
					"source": "provider", "provider_key": "prov-1", "model_key": "mk-2"},
				"reasoning_effort_override": "low",
			},
		}),
		// 没有覆盖的成员两项都不适用，生效值就是引擎配置的值。
		orgRow(t, sync_entity.KindAgent, "a-plain", map[string]any{
			"name": "Pam", "engine": map[string]any{"engine_profile_sync_id": "ep-provider"},
		}),
	)
	mObj.EXPECT().ListByKinds(ctx, int64(7), orgReadKinds).Return(rows, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}

	member := byID["a-member"]
	require.NotNil(t, member.Engine.Model, "存着的覆盖原样带出")
	assert.Equal(t, "mk-2", member.Engine.Model.ModelKey)
	assert.Equal(t, "high", member.Engine.ReasoningEffort)
	assert.True(t, member.ModelOverrideApplicable)
	assert.True(t, member.ReasoningEffortOverrideApplicable)
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-2", ModelName: "GPT mini"}, member.EffectiveModel)
	assert.Equal(t, "high", member.EffectiveReasoningEffort)

	stale := byID["a-stale"]
	assert.False(t, stale.ModelOverrideApplicable, "覆盖指向别的供应商：不适用")
	assert.True(t, stale.ReasoningEffortOverrideApplicable, "力度与模型来源无关")
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1", ModelName: "GPT"}, stale.EffectiveModel,
		"不适用时运行按引擎配置的模型")
	assert.Equal(t, "max", stale.EffectiveReasoningEffort)

	cli := byID["a-cli"]
	assert.True(t, cli.ModelOverrideApplicable)
	assert.Equal(t, EffectiveModelView{CLIModel: "claude-opus-4-7"}, cli.EffectiveModel)
	assert.False(t, cli.ReasoningEffortOverrideApplicable, "没有力度覆盖")

	openclaw := byID["a-openclaw"]
	assert.False(t, openclaw.ModelOverrideApplicable, "运行时不支持成员覆盖")
	assert.False(t, openclaw.ReasoningEffortOverrideApplicable)
	assert.Empty(t, openclaw.EffectiveModel)
	assert.Equal(t, "high", openclaw.EffectiveReasoningEffort, "生效值是引擎配置的档位")

	plain := byID["a-plain"]
	assert.Nil(t, plain.Engine.Model)
	assert.False(t, plain.ModelOverrideApplicable)
	assert.Equal(t, EffectiveModelView{ProviderKey: "prov-1", ModelKey: "mk-1", ModelName: "GPT"}, plain.EffectiveModel)
	assert.Equal(t, "medium", plain.EffectiveReasoningEffort)
}

// Given 账号里有供应商清单 When 读组织面 Then 供应商来源的生效模型带出人读型号名（供索引行尾直接显示）：
// 固定模型取模型名（无名回落 model_id），供应商默认取默认模型名，默认模型解析不到时取供应商名。
func TestOrgChart_GivenProviderCatalog_ThenResolvesEffectiveModelName(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	rows := []*sync_entity.SyncObject{
		orgRow(t, sync_entity.KindLLMProvider, "prov-1", map[string]any{
			"name": "Anthropic", "type": "anthropic", "enabled": true, "default_model_key": "mk-default",
			"models": []any{
				map[string]any{"model_key": "mk-default", "model_id": "claude-opus-4-5", "name": "Opus 4.5", "enabled": true},
				map[string]any{"model_key": "mk-sonnet", "model_id": "claude-sonnet-4-5", "name": "Sonnet 4.5", "enabled": true},
				map[string]any{"model_key": "mk-noname", "model_id": "claude-haiku-4-5", "name": "", "enabled": true},
			},
		}),
		orgRow(t, syncwire.KindEngineProfile, "ep-provider", map[string]any{
			"type": "claudecode", "name": "标准", "provider_key": "prov-1", "model_key": "mk-default",
		}),
		orgRow(t, sync_entity.KindAgent, "a-fixed", map[string]any{
			"name": "Alice",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-provider",
				"model_override":         map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-sonnet"},
			},
		}),
		orgRow(t, sync_entity.KindAgent, "a-default", map[string]any{
			"name": "Bob",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-provider",
				"model_override":         map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": ""},
			},
		}),
		orgRow(t, sync_entity.KindAgent, "a-noname", map[string]any{
			"name": "Cara",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-provider",
				"model_override":         map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-noname"},
			},
		}),
		// 供应商没有可解析的默认模型：与桌面端组织索引一样回落到供应商名。
		orgRow(t, sync_entity.KindLLMProvider, "prov-2", map[string]any{
			"name": "Bare", "type": "anthropic", "enabled": true, "default_model_key": "",
			"models": []any{},
		}),
		orgRow(t, syncwire.KindEngineProfile, "ep-bare", map[string]any{
			"type": "claudecode", "name": "裸", "provider_key": "prov-2", "model_key": "",
		}),
		orgRow(t, sync_entity.KindAgent, "a-bare", map[string]any{
			"name": "Dan",
			"engine": map[string]any{
				"engine_profile_sync_id": "ep-bare",
				"model_override":         map[string]any{"source": "provider", "provider_key": "prov-2", "model_key": ""},
			},
		}),
	}
	mObj.EXPECT().ListByKinds(ctx, int64(7), orgReadKinds).Return(rows, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}

	assert.Equal(t, "Sonnet 4.5", byID["a-fixed"].EffectiveModel.ModelName)
	assert.Equal(t, "Opus 4.5", byID["a-default"].EffectiveModel.ModelName)
	assert.Equal(t, "claude-haiku-4-5", byID["a-noname"].EffectiveModel.ModelName)
	assert.Equal(t, "Bare", byID["a-bare"].EffectiveModel.ModelName)
}

// Given 成员覆盖的固定模型已停用 / 已删 / 供应商已删 When 读组织面 Then 标为失效目标：不适用，
// 生效模型是引擎配置的模型，力度覆盖照用（规格 2026-12-10 决策 8 与「不适用的判定」末段）。
func TestOrgChart_GivenFixedModelDisabledOrDeleted_ThenUnavailableAndEngineModelEffective(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	member := func(name, providerKey, modelKey string) map[string]any {
		return map[string]any{"name": name, "engine": map[string]any{
			"engine_profile_sync_id":    "ep-provider",
			"model_override":            map[string]any{"source": "provider", "provider_key": providerKey, "model_key": modelKey},
			"reasoning_effort_override": "high",
		}}
	}
	rows := append(overrideAccount(t),
		orgRow(t, sync_entity.KindAgent, "a-disabled", member("Off", "prov-1", "mk-off")),
		orgRow(t, sync_entity.KindAgent, "a-gone", member("Gone", "prov-1", "mk-gone")),
		orgRow(t, sync_entity.KindAgent, "a-fine", member("Fine", "prov-1", "mk-1")),
	)
	rows = append(rows, orgRow(t, sync_entity.KindAgent, "a-deadprov", map[string]any{
		"name": "Dead", "engine": map[string]any{
			"engine_profile_sync_id": "ep-deadprov",
			"model_override":         map[string]any{"source": "provider", "provider_key": "prov-dead", "model_key": "mk-1"},
		}}),
		orgRow(t, syncwire.KindEngineProfile, "ep-deadprov", map[string]any{
			"type": "claudecode", "name": "死供应商", "provider_key": "prov-dead", "model_key": "mk-9"}))
	mObj.EXPECT().ListByKinds(ctx, int64(7), orgReadKinds).Return(rows, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}

	for _, id := range []string{"a-disabled", "a-gone"} {
		a := byID[id]
		assert.True(t, a.ModelOverrideUnavailable, id)
		assert.False(t, a.ModelOverrideApplicable, id)
		assert.Equal(t, "prov-1", a.EffectiveModel.ProviderKey, id)
		assert.Equal(t, "mk-1", a.EffectiveModel.ModelKey, id+"：现在跑的是引擎配置的模型")
		assert.True(t, a.ReasoningEffortOverrideApplicable, id+"：力度覆盖照用")
		assert.Equal(t, "high", a.EffectiveReasoningEffort, id)
	}
	dead := byID["a-deadprov"]
	assert.True(t, dead.ModelOverrideUnavailable, "供应商已删：固定模型同样失效")
	assert.False(t, dead.ModelOverrideApplicable)
	assert.Equal(t, "mk-9", dead.EffectiveModel.ModelKey)

	fine := byID["a-fine"]
	assert.False(t, fine.ModelOverrideUnavailable)
	assert.True(t, fine.ModelOverrideApplicable)
}

// Given 三种运行时 When 读组织面 Then 模型 / 力度是否支持由共享规则给出：antigravity 支持模型覆盖、
// 不下发力度；openclaw 两项都不支持；没有生效配置两项都不支持。
func TestOrgChart_GivenRuntimes_ThenReportsWhichOverridesTheyAccept(t *testing.T) {
	ctx, mObj, _, _, svc := setupWorkspaceTest(t)
	agent := func(name, engine string) map[string]any {
		return map[string]any{"name": name, "engine": map[string]any{
			"engine_profile_sync_id":    engine,
			"reasoning_effort_override": "high",
		}}
	}
	rows := append(overrideAccount(t),
		orgRow(t, syncwire.KindEngineProfile, "ep-anti", map[string]any{
			"type": "antigravity", "name": "Anti", "provider_key": "prov-1", "model_key": "mk-1"}),
		orgRow(t, sync_entity.KindAgent, "a-claude", agent("C", "ep-provider")),
		orgRow(t, sync_entity.KindAgent, "a-anti", agent("A", "ep-anti")),
		orgRow(t, sync_entity.KindAgent, "a-claw", agent("O", "ep-openclaw")),
		orgRow(t, sync_entity.KindAgent, "a-none", map[string]any{"name": "N", "engine": map[string]any{
			"engine_profile_sync_id": "ep-missing"}}),
	)
	mObj.EXPECT().ListByKinds(ctx, int64(7), orgReadKinds).Return(rows, nil)

	got, err := svc.OrgChart(ctx, 7)
	require.NoError(t, err)
	byID := map[string]OrgAgentView{}
	for _, a := range got.Agents {
		byID[a.SyncID] = a
	}
	assert.True(t, byID["a-claude"].ModelOverrideSupported)
	assert.True(t, byID["a-claude"].ReasoningEffortOverrideSupported)
	assert.True(t, byID["a-anti"].ModelOverrideSupported)
	assert.False(t, byID["a-anti"].ReasoningEffortOverrideSupported, "antigravity 不下发思考力度")
	assert.False(t, byID["a-anti"].ReasoningEffortOverrideApplicable)
	assert.False(t, byID["a-claw"].ModelOverrideSupported)
	assert.False(t, byID["a-claw"].ReasoningEffortOverrideSupported)
	assert.False(t, byID["a-none"].ModelOverrideSupported)
	assert.False(t, byID["a-none"].ReasoningEffortOverrideSupported)
}
