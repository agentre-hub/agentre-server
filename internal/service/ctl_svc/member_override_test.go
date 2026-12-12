package ctl_svc

import (
	"context"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// ── 账号模式 agrctl 的成员模型 / 力度覆盖（规格 2026-12-10「agrctl」）──────────
//
// 读：get agent 带上存着的覆盖、它对**生效**引擎配置适不适用，以及成员这一层之后实际跑的
// 值（模型换回 server 侧的数字 id，供应商默认是 0）。
//
// 写：update agent 的 modelOverride / reasoningEffortOverride 写成成员同步载荷里的键，
// 判「能不能落」是 workspace_svc 写入路径上那份共享规则的事（与网页控制台同一个入口），
// 这里只负责把数字 id 翻回供应商 / 模型的 key。

// provWithTwoModels 把 fixture 里那家供应商换成带两个模型的：覆盖才有得可挑。
func provWithTwoModels() string {
	return sealedProvider("prov-1", `{"name":"openrouter","type":"openai","base_url":"https://openrouter.ai/api","api_key":"`+plainAPIKey+`","default_model_key":"mk-1","enabled":true,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT","enabled":true},{"model_key":"mk-2","model_id":"openai/gpt-5.1-mini","name":"GPT mini","enabled":true}],"reach":{"mode":"any"}}`)
}

// agentWith 把 fixture 里那名成员的载荷换成带覆盖的那一份。
func agentWith(payload string) []*sync_entity.SyncObject {
	rows := fixtureRows()
	for _, r := range rows {
		switch r.SyncID {
		case "agent-1":
			r.Payload = payload
		case "prov-1":
			r.Payload = provWithTwoModels()
		}
	}
	return rows
}

// Given 成员生效的引擎配置绑着 prov-1 When get agent Then 存着的覆盖换成 ctl 的数字 id，
// 两项都适用，生效模型是覆盖的那个、力度是覆盖的档位。
func TestGet_GivenApplicableMemberOverride_ThenCarriesStoredApplicableAndEffectiveValues(t *testing.T) {
	h := setupWith(t, agentWith(`{"name":"Eva","department_sync_id":"dept-1","engine":{`+
		`"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"any"},`+
		`"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-2"},`+
		`"reasoning_effort_override":"high"}}`))

	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 20), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()

	require.NotNil(t, a.GetModelOverride())
	assert.Equal(t, "provider", a.GetModelOverride().GetSource())
	assert.Equal(t, int64(50), a.GetModelOverride().GetProviderId(), "供应商换回 CtlProvider.id")
	assert.Equal(t, modelID("prov-1", "mk-2"), a.GetModelOverride().GetModelId(), "模型换回 CtlModel.id")
	assert.Equal(t, "high", a.GetReasoningEffortOverride())
	assert.True(t, a.GetModelOverrideApplicable())
	assert.True(t, a.GetReasoningEffortOverrideApplicable())
	assert.Equal(t, modelID("prov-1", "mk-2"), a.GetEffectiveModelId(), "成员这一层之后实际跑的模型")
	assert.Empty(t, a.GetEffectiveCliModel(), "绑供应商时不写 CLI 模型")
	assert.Equal(t, "high", a.GetEffectiveReasoningEffort())
}

// Given 存着的覆盖指向别的模型来源（生效的是一份走 CLI 自身登录的 codex 配置）
// When get agent Then 覆盖原样带出但标为不适用，生效值按引擎配置自己的写。
func TestGet_GivenInapplicableMemberOverride_ThenMarkedNotApplicableAndEffectiveIsTheEngines(t *testing.T) {
	rows := agentWith(`{"name":"Eva","engine":{` +
		`"engine_profile_sync_id":"be-2","exec_constraint":{"mode":"any"},` +
		`"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-1"},` +
		`"reasoning_effort_override":"max"}}`)
	for _, r := range rows {
		if r.SyncID == "be-2" {
			r.Payload = `{"name":"codex-red","type":"codex","config":{"defaultModel":"gpt-5-codex"}}`
		}
	}
	h := setupWith(t, rows)

	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 20), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()

	require.NotNil(t, a.GetModelOverride(), "不适用的覆盖保留在成员上，不在用户看不到的地方静默删数据")
	assert.False(t, a.GetModelOverrideApplicable())
	assert.True(t, a.GetReasoningEffortOverrideApplicable(), "力度与模型来源无关")
	assert.Zero(t, a.GetEffectiveModelId(), "走 CLI 登录时没有供应商模型")
	assert.Equal(t, "gpt-5-codex", a.GetEffectiveCliModel(), "生效的是引擎配置交给 CLI 的默认模型")
	assert.Equal(t, "max", a.GetEffectiveReasoningEffort())
}

// Given 覆盖的固定模型 mk-2 已被停用 When get agent Then 标为失效目标：不适用，生效模型是引擎配置的
// 模型（与桌面端、控制台同一条规则），力度覆盖照用。
func TestGet_GivenFixedModelDisabled_ThenModelOverrideUnavailableAndEngineModelIsEffective(t *testing.T) {
	rows := agentWith(`{"name":"Eva","department_sync_id":"dept-1","engine":{` +
		`"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"any"},` +
		`"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-2"},` +
		`"reasoning_effort_override":"high"}}`)
	for _, r := range rows {
		if r.SyncID == "prov-1" {
			r.Payload = sealedProvider("prov-1", `{"name":"openrouter","type":"openai","base_url":"https://openrouter.ai/api","api_key":"`+plainAPIKey+`","default_model_key":"mk-1","enabled":true,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT","enabled":true},{"model_key":"mk-2","model_id":"openai/gpt-5.1-mini","name":"GPT mini","enabled":false}],"reach":{"mode":"any"}}`)
		}
	}
	h := setupWith(t, rows)

	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 20), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()

	require.NotNil(t, a.GetModelOverride(), "失效的覆盖仍然带出")
	assert.True(t, a.GetModelOverrideUnavailable())
	assert.False(t, a.GetModelOverrideApplicable())
	assert.Equal(t, modelID("prov-1", "mk-1"), a.GetEffectiveModelId(), "现在跑的是引擎配置的模型")
	assert.True(t, a.GetReasoningEffortOverrideApplicable())
	assert.Equal(t, "high", a.GetEffectiveReasoningEffort())
}

func agentUpdate(doc *agentrewire.CtlAgent, fields ...string) *agentrewire.CtlRequest {
	return write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 20,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: doc}},
		Fields:   fields,
	})
}

// 成员某一项覆盖写进去时，engine 里只出现那一个子键；别的执行设置（引擎引用、约束、技能
// 授权）一个都不动——控制台那条写通道是按子键合并的。
func TestWrite_GivenMemberModelOverride_ThenWrittenAsTheEngineSubKey(t *testing.T) {
	cases := map[string]struct {
		doc    *agentrewire.CtlAgent
		fields []string
		want   any
	}{
		"供应商的固定模型": {
			doc: &agentrewire.CtlAgent{ModelOverride: &agentrewire.CtlModelOverride{
				Source: "provider", ProviderId: 50, ModelId: modelID("prov-1", "mk-2")}},
			fields: []string{"modelOverride"},
			want:   map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-2"},
		},
		"跟随供应商默认模型": {
			doc:    &agentrewire.CtlAgent{ModelOverride: &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 50}},
			fields: []string{"modelOverride"},
			want:   map[string]any{"source": "provider", "provider_key": "prov-1"},
		},
		"CLI 模型": {
			doc: &agentrewire.CtlAgent{ModelOverride: &agentrewire.CtlModelOverride{
				Source: "cli", Runtime: "claudecode", CliModel: "claude-opus-4-7"}},
			fields: []string{"modelOverride"},
			want:   map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "claude-opus-4-7"},
		},
		"改回跟随引擎配置（覆盖缺席即清除）": {
			doc:    &agentrewire.CtlAgent{},
			fields: []string{"modelOverride"},
			want:   nil,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// 成员上已经存着一项覆盖：这样「改回跟随」才是一次真的改动（不然 update
			// 前后一个样，那条写路径本来就不该落库）。
			h := setupWith(t, agentWith(`{"name":"Eva","department_sync_id":"dept-1","engine":{`+
				`"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"any"},`+
				`"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-1"},`+
				`"reasoning_effort_override":"low"}}`))
			var sent map[string]any
			h.org.EXPECT().UpdateOrgObject(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in workspace_svc.OrgWriteInput) (*workspace_svc.OrgWriteResult, error) {
					sent = in.Fields
					return &workspace_svc.OrgWriteResult{SyncID: "agent-1", Version: 11}, nil
				})

			_, err := h.do(t, fromAgentred, agentUpdate(tc.doc, tc.fields...), false)
			require.NoError(t, err)

			engine, ok := sent["engine"].(map[string]any)
			require.True(t, ok, "成员覆盖写在 engine 对象里，与网页控制台同一条路径")
			assert.Len(t, engine, 1, "只写这次提到的那个子键")
			got, has := engine["model_override"]
			require.True(t, has)
			assert.Equal(t, tc.want, got)
		})
	}
}

// 力度覆盖同一条路：写的是档位，清掉是空串。
func TestWrite_GivenMemberReasoningEffortOverride_ThenWrittenAsTheEngineSubKey(t *testing.T) {
	cases := map[string]string{"设档位": "high", "清除（跟随引擎配置）": ""}
	for name, effort := range cases {
		t.Run(name, func(t *testing.T) {
			// 成员上已经存着 low：清除才是一次真的改动（同值 update 本来就不该落库）。
			h := setupWith(t, agentWith(`{"name":"Eva","engine":{"engine_profile_sync_id":"be-1",`+
				`"exec_constraint":{"mode":"any"},"reasoning_effort_override":"low"}}`))
			var sent map[string]any
			h.org.EXPECT().UpdateOrgObject(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, in workspace_svc.OrgWriteInput) (*workspace_svc.OrgWriteResult, error) {
					sent = in.Fields
					return &workspace_svc.OrgWriteResult{SyncID: "agent-1", Version: 11}, nil
				})

			_, err := h.do(t, fromAgentred, agentUpdate(
				&agentrewire.CtlAgent{ReasoningEffortOverride: effort}, "reasoningEffortOverride"), false)
			require.NoError(t, err)

			engine, ok := sent["engine"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, effort, engine["reasoning_effort_override"])
			assert.NotContains(t, engine, "model_override", "没提到的覆盖一项不写")
		})
	}
}

// 覆盖只在 update：新建成员时它的生效引擎还要等落进部门之后才定（与桌面端执行者同一条）。
func TestWrite_GivenMemberOverrideOnCreate_ThenBadRequestAndNoWrite(t *testing.T) {
	h := setup(t) // 写端口没有任何期望
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{
			Name: "新人", ModelOverride: &agentrewire.CtlModelOverride{Source: "provider", ProviderId: 50},
		}}},
		Fields: []string{"name", "modelOverride"},
	}), false)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
}

// 变更清单把覆盖写成「来源/值」，取值的写法与 agrctl 的 flag 一致。
func TestWrite_GivenMemberModelOverride_ThenChangeListNamesTheTarget(t *testing.T) {
	h := setupWith(t, agentWith(`{"name":"Eva","engine":{"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"any"}}}`))
	h.org.EXPECT().UpdateOrgObject(gomock.Any(), gomock.Any()).
		Return(&workspace_svc.OrgWriteResult{SyncID: "agent-1", Version: 11}, nil)

	resp, err := h.do(t, fromAgentred, agentUpdate(&agentrewire.CtlAgent{ModelOverride: &agentrewire.CtlModelOverride{
		Source: "provider", ProviderId: 50, ModelId: modelID("prov-1", "mk-2"),
	}}, "modelOverride"), false)
	require.NoError(t, err)
	fields := resp.GetWrite().GetChanges()[0].GetFields()
	require.Len(t, fields, 1)
	assert.Equal(t, "modelOverride", fields[0].GetField())
	assert.Nil(t, fields[0].Before, "没有覆盖时 before 缺省")
	assert.Equal(t, "openrouter/openai/gpt-5.1-mini", fields[0].GetAfter())
}

// CLI 来源与供应商默认的取值写法：运行时/CLI 模型、运行时/cli-default、供应商/provider-default；
// 已有覆盖时 before 也按同一写法给出。
func TestWrite_GivenCLIAndDefaultOverrides_ThenChangeListUsesTheAgrctlFlagSpelling(t *testing.T) {
	cases := map[string]struct {
		next *agentrewire.CtlModelOverride
		want string
	}{
		"CLI 模型":    {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "claudecode", CliModel: "opus"}, "claudecode/opus"},
		"跟随 CLI 默认": {&agentrewire.CtlModelOverride{Source: "cli", Runtime: "codex"}, "codex/cli-default"},
		"跟随供应商默认模型": {&agentrewire.CtlModelOverride{Source: "provider", ProviderId: 50}, "openrouter/provider-default"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := setupWith(t, agentWith(`{"name":"Eva","engine":{"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"any"},`+
				`"model_override":{"source":"cli","runtime":"claudecode","cli_model":"haiku"}}}`))
			h.org.EXPECT().UpdateOrgObject(gomock.Any(), gomock.Any()).
				Return(&workspace_svc.OrgWriteResult{SyncID: "agent-1", Version: 11}, nil)

			resp, err := h.do(t, fromAgentred, agentUpdate(&agentrewire.CtlAgent{ModelOverride: tc.next}, "modelOverride"), false)
			require.NoError(t, err)
			fields := resp.GetWrite().GetChanges()[0].GetFields()
			require.Len(t, fields, 1)
			assert.Equal(t, tc.want, fields[0].GetAfter())
			assert.Equal(t, "claudecode/haiku", fields[0].GetBefore())
		})
	}
}
