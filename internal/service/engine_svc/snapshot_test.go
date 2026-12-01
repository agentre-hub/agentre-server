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

var snapshotKinds = []string{sync_entity.KindLLMProvider, syncwire.KindEngineProfile, syncwire.KindDeviceCLIPath}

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
	sealed := sealedFor(t, 7, "anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-secret","default_model_key":"m1","enabled":true,"models":[{"model_key":"m1","model_id":"claude-sonnet","name":"Sonnet","enabled":true,"context_window":200000}],"reach":{"mode":"devices","devices":["fp-1"]}}`)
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
		Models:          []syncwire.LLMProviderModel{{ModelKey: "m1", ModelID: "claude-sonnet", Name: "Sonnet", Enabled: true, ContextWindow: 200000}},
		Reach:           syncwire.LLMProviderReach{Mode: "devices", Devices: []string{"fp-1"}},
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

// 账号下什么都没有：三个数组都是 []，不是 null（agentred 整体替换上一份）。
func TestSnapshot_GivenNothingConfigured_ThenEveryListIsEmptyNotNull(t *testing.T) {
	expectSnapshotRows(t, nil)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.NoError(t, err)
	assert.JSONEq(t, `{"providers":[],"engine_profiles":[],"cli_paths":[]}`, snapshotJSON(t, got))
}

// 读库失败原样上抛，不交出半份快照。
func TestSnapshot_GivenTheReadFails_ThenReturnsTheError(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), snapshotKinds).Return(nil, assert.AnError)

	got, err := New().Snapshot(context.Background(), 7, "fp-1")

	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, got)
}
