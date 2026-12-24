package engine_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

// ── 引擎快照（规格 2026-11-25「凭据 › agentred：按需租用」）──────────────────────
//
// agentred 拉到的是共享契约 syncwire.EngineSnapshot：账号下的供应商元数据（含「谁能
// 连到」）、全部引擎配置、这台设备按运行时的 CLI 路径。**里面没有 key**——key 只经
// 租约（任务 22）按需发放，从不落 agentred 的磁盘。

var snapshotKinds = []string{
	sync_entity.KindLLMProvider, syncwire.KindEngineProfile, syncwire.KindDeviceCLIPath,
	// 成员一节：每名成员与它**生效**的引擎配置（要沿部门链解析，因此部门行也要读）。
	sync_entity.KindAgent, sync_entity.KindDepartment,
	// 插件一节：账号下全部同步插件（启用与停用都在，仅此设备插件本就不进同步）。
	sync_entity.KindPlugin,
}

func expectSnapshotRows(t *testing.T, rows []*sync_entity.SyncObject) {
	t.Helper()
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), snapshotKinds).Return(rows, nil)
}

func snapshotJSON(t *testing.T, snap *syncwire.EngineSnapshot) string {
	t.Helper()
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	return string(raw)
}

// Given 账号下有带 key（密文）的供应商、引擎配置与两台设备的 CLI 路径 When 这台设备取快照
// Then 供应商只有元数据与「谁能连到」，引擎配置整份带 config（含 ACP 启动身份），CLI 路径
// 只有这台设备的；整份 JSON 里找不到 api_key 这个键，也找不到 key 的明文或密文。
func TestSnapshot_GivenAccountEngineObjects_ThenCarriesMetadataProfilesAndOnlyThisDevicesPathsWithoutAnyKey(t *testing.T) {
	sealed := sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-secret","default_model_key":"m1","enabled":true,"models":[{"model_key":"m1","model_id":"claude-sonnet","name":"Sonnet","enabled":true,"context_window":200000},{"model_key":"m2","model_id":"deepseek-r1","name":"R1","enabled":true,"text_only":true}],"reach":{"mode":"devices","devices":["fp-1"]}}`)
	expectSnapshotRows(t, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealed},
		{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "ollama", Payload: `{"name":"Ollama","type":"openai","base_url":"http://127.0.0.1:11434","api_key":"","models":[],"reach":{"mode":"any"}}`},
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-acp",
			Payload: `{"type":"acp","name":"ACP","provider_key":"","model_key":"","env_json":"","reasoning_effort":"","config":{"acpCommand":"/opt/acp/agent","acpArgs":["serve","--stdio"]}}`},
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-cc",
			Payload: `{"type":"claudecode","name":"Claude Code","provider_key":"anthropic-main","model_key":"m1","env_json":"{\"HTTPS_PROXY\":\"http://127.0.0.1:7890\"}","reasoning_effort":"high","config":{"sandbox":"workspace-write"},"account_default":true}`},
		// 坏载荷与墓碑：不泄也不 panic。
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-bad", Payload: `{not json`},
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-dead", DeletedAt: 1, Payload: `{"type":"codex","name":"dead","config":{}}`},
		{UserID: 7, Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-1", ScopeSyncID: "claudecode", AgentredFingerprint: "fp-1", Payload: `{"cli_path":"/usr/local/bin/claude"}`},
		{UserID: 7, Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-2", ScopeSyncID: "claudecode", AgentredFingerprint: "fp-2", Payload: `{"cli_path":"/opt/claude"}`},
		{UserID: 7, Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-3", ScopeSyncID: "codex", AgentredFingerprint: "fp-1", DeletedAt: 1, Payload: `{"cli_path":"/opt/codex"}`},
	})

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	require.Len(t, got.Providers, 2)
	assert.Equal(t, syncwire.SnapshotProvider{
		ProviderKey: "anthropic-main", Name: "Anthropic", Type: "anthropic", BaseURL: "https://api.anthropic.com",
		DefaultModelKey: "m1",
		Models: []syncwire.LLMProviderModel{
			{ModelKey: "m1", ModelID: "claude-sonnet", Name: "Sonnet", Enabled: true, ContextWindow: 200000},
			{ModelKey: "m2", ModelID: "deepseek-r1", Name: "R1", Enabled: true, TextOnly: true},
		},
		Reach: syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}},
	}, got.Providers[0])
	assert.Equal(t, syncwire.LLMProviderReach{Mode: "any"}, got.Providers[1].Reach)
	assert.Equal(t, []syncwire.LLMProviderModel{}, got.Providers[1].Models)

	require.Len(t, got.EngineProfiles, 2)
	assert.Equal(t, "ep-acp", got.EngineProfiles[0].SyncID)
	assert.Equal(t, "/opt/acp/agent", got.EngineProfiles[0].Config.ACPCommand)
	assert.Equal(t, []string{"serve", "--stdio"}, got.EngineProfiles[0].Config.ACPArgs)
	assert.Equal(t, syncwire.SnapshotEngineProfile{SyncID: "ep-cc", EngineProfilePayload: syncwire.EngineProfilePayload{
		Type: "claudecode", Name: "Claude Code", ProviderKey: "anthropic-main", ModelKey: "m1",
		EnvJSON: `{"HTTPS_PROXY":"http://127.0.0.1:7890"}`, ReasoningEffort: "high",
		Config: syncwire.EngineProfileConfig{Sandbox: "workspace-write"}, AccountDefault: true,
	}}, got.EngineProfiles[1])

	assert.Equal(t, []syncwire.SnapshotCLIPath{{Runtime: "claudecode", CLIPath: "/usr/local/bin/claude"}}, got.CLIPaths)

	wire := snapshotJSON(t, got)
	assert.NotContains(t, wire, "api_key")
	assert.NotContains(t, wire, "sk-secret")
	assert.NotContains(t, wire, "enc:v1:")
	assert.NotContains(t, wire, "/opt/claude", "另一台设备的路径不随这台的快照下行")
}

// 快照用不着 key：server 没配加密密钥、或密钥打不开存着的密文时，快照照常下发——一台
// agentred 的引擎配置不该因为凭据存储的状态而整体消失。
func TestSnapshot_GivenKeyStorageCannotOpenTheCiphertext_ThenStillServesTheMetadata(t *testing.T) {
	foreign, err := providerkey.SealPayload(mustKeys(otherEncryptionKey), providerkey.Ref{UserID: 7, SyncID: "anthropic-main"}, storedProviderPlain)
	require.NoError(t, err)
	withoutEncryptionKey(t)
	expectSnapshotRows(t, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: foreign},
	})

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	require.Len(t, got.Providers, 1)
	assert.Equal(t, "Anthropic", got.Providers[0].Name)
	assert.NotContains(t, snapshotJSON(t, got), "enc:v1:")
}

// 账号下什么都没有：五个数组都是 []，不是 null（agentred 整体替换上一份）。
func TestSnapshot_GivenNothingConfigured_ThenEveryListIsEmptyNotNull(t *testing.T) {
	expectSnapshotRows(t, nil)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	assert.JSONEq(t, `{"providers":[],"engine_profiles":[],"cli_paths":[],"members":[],"plugins":[]}`, snapshotJSON(t, got))
}

// 成员一节（规格 2026-12-10「同步契约与协议」）：每名成员一行，带它**生效**的引擎配置
// 〔成员 › 部门链 › 账号默认，与派发、组织面同一份共享规则〕与它存着的覆盖。只点名引擎
// 配置的一轮据此补上成员那一层。快照里仍然一个 key 都没有。
func TestSnapshot_GivenMembers_ThenCarriesTheEffectiveEngineAndOverrideButNoKey(t *testing.T) {
	expectSnapshotRows(t, []*sync_entity.SyncObject{
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-account", Payload: `{"type":"claudecode","name":"账号默认","account_default":true}`},
		{UserID: 7, Kind: syncwire.KindEngineProfile, SyncID: "ep-dept", Payload: `{"type":"codex","name":"部门的"}`},
		{UserID: 7, Kind: syncwire.KindDepartment, SyncID: "dept-1",
			Payload: `{"name":"工程","default_engine_profile_sync_id":"ep-dept"}`},
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-own",
			Payload: `{"name":"Eva","engine":{"engine_profile_sync_id":"ep-account",` +
				`"exec_constraint":{"mode":"any"},"model_override":{"source":"provider","provider_key":"p1","model_key":"m1"},` +
				`"reasoning_effort_override":"high"}}`},
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-follow",
			Payload: `{"name":"Zed","department_sync_id":"dept-1","engine":{"exec_constraint":{"mode":"any"}}}`},
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-none",
			Payload: `{"name":"Old","engine":{"exec_constraint":{"mode":"any"}}}`},
		// 坏载荷与墓碑：不泄也不 panic。
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-bad", Payload: `{not json`},
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-dead", DeletedAt: 1, Payload: `{"name":"gone"}`},
	})

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	require.Len(t, got.Members, 3)
	assert.Equal(t, syncwire.SnapshotMember{
		SyncID: "agent-own", Name: "Eva", EngineProfileSyncID: "ep-account",
		MemberOverride: syncwire.MemberOverride{
			Model:           &syncwire.ModelOverride{Source: "provider", ProviderKey: "p1", ModelKey: "m1"},
			ReasoningEffort: "high",
		},
	}, got.Members[0])
	assert.Equal(t, syncwire.SnapshotMember{SyncID: "agent-follow", Name: "Zed", EngineProfileSyncID: "ep-dept"}, got.Members[1],
		"没引用时沿部门链解析到部门默认")
	assert.Equal(t, syncwire.SnapshotMember{SyncID: "agent-none", Name: "Old", EngineProfileSyncID: "ep-account"}, got.Members[2],
		"成员没引用、也不属于任何部门时落到账号默认（与派发、组织面同一份解析）")
	assert.NotContains(t, snapshotJSON(t, got), "api_key")
}

// 插件一节：返回账号下全部存活的同步插件（无论启用/停用、无论固定在哪台设备），
// 带完整载荷（不含密钥值），坏载荷与墓碑跳过。
func TestSnapshot_GivenPlugins_ThenCarriesEnabledAndDisabledWithFullPayload(t *testing.T) {
	enabledPayload := `{
		"key":"github","name":"GitHub","version":"1.2.0","description":"GitHub MCP","enabled":true,"claimed_at":1700000000123,
		"source":{"type":"remote","url":"https://mcp.example/github"},
		"manifest":{"servers":[{"name":"main","type":"http","url":"https://mcp.example/github","header_keys":["Authorization"]}],"config":[{"key":"API_BASE","secret":false},{"key":"TOKEN","secret":true}]},
		"config":{"API_BASE":"https://api.github.com"},
		"placement":{"mode":"session"},
		"tool_modes":{"list_issues":"allow"},
		"agent_sync_ids":["agent-1"]
	}`
	disabledFixedPayload := `{
		"key":"telegram","name":"Telegram","version":"0.9.0","enabled":false,
		"source":{"type":"git","url":"https://github.com/agentre-hub/extensions","commit":"abc123","path":"plugins/telegram"},
		"manifest":{"events":["turn.ended"],"callbacks":["reply","approve"]},
		"placement":{"mode":"device","device_fingerprint":"fp-other"},
		"link":{"events":{"turn.ended":true},"can":{"reply":true,"approve":true,"create":false},"people":[{"external_id":"u1","name":"Alice","bound_at":1700000000000}]}
	}`
	expectSnapshotRows(t, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plug-1", Payload: enabledPayload},
		{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plug-2", Payload: disabledFixedPayload},
		{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plug-bad", Payload: `{not json`},
		{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plug-dead", DeletedAt: 1, Payload: enabledPayload},
	})

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	require.Len(t, got.Plugins, 2)
	assert.Equal(t, "plug-1", got.Plugins[0].SyncID)
	assert.Equal(t, "github", got.Plugins[0].Key)
	assert.True(t, got.Plugins[0].Enabled)
	assert.Equal(t, int64(1700000000123), got.Plugins[0].ClaimedAt)
	assert.Contains(t, snapshotJSON(t, got), `"claimed_at":1700000000123`)
	assert.Equal(t, map[string]string{"API_BASE": "https://api.github.com"}, got.Plugins[0].Config)
	assert.Equal(t, []string{"agent-1"}, got.Plugins[0].AgentSyncIDs)

	assert.Equal(t, "plug-2", got.Plugins[1].SyncID)
	assert.Equal(t, "telegram", got.Plugins[1].Key)
	assert.False(t, got.Plugins[1].Enabled)
	assert.Equal(t, "fp-other", got.Plugins[1].Placement.DeviceFingerprint)
	require.NotNil(t, got.Plugins[1].Link)
	assert.Len(t, got.Plugins[1].Link.People, 1)
	assert.NotContains(t, snapshotJSON(t, got), "api_key")
}

// 账号里一份引擎配置都没有：成员的生效配置写成空串（agentred 那边就是「哪一级都没有」），
// 存着的覆盖照旧带出——它只是不适用，由 agentred 按共享规则判。
func TestSnapshot_GivenNoEngineProfile_ThenTheMembersEngineIsEmptyAndTheOverrideStays(t *testing.T) {
	expectSnapshotRows(t, []*sync_entity.SyncObject{
		{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "agent-1",
			Payload: `{"name":"Eva","department_sync_id":"dept-gone","engine":{"exec_constraint":{"mode":"any"},` +
				`"model_override":{"source":"cli","runtime":"codex","cli_model":"gpt-5-codex"}}}`},
	})

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	require.Len(t, got.Members, 1)
	assert.Equal(t, "Eva", got.Members[0].Name)
	assert.Empty(t, got.Members[0].EngineProfileSyncID)
	assert.Equal(t, &syncwire.ModelOverride{Source: "cli", Runtime: "codex", CLIModel: "gpt-5-codex"}, got.Members[0].Model)
}

// 读库失败原样上抛，不交出半份快照。
func TestSnapshot_GivenTheReadFails_ThenReturnsTheError(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), snapshotKinds).Return(nil, assert.AnError)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
}
