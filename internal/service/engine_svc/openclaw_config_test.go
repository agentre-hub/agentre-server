package engine_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// ── OpenClaw 引擎配置的 config（规格 2026-09-22 agrctl-resource-management，修正轮 3）──
//
// 桌面端按 engine_profile_entity 的规则收同步行（agentre 仓库
// internal/model/entity/engine_profile_entity/backend.go 的
// NormalizeOpenClawGatewayURL 与 kinds.go 的 openClawKind.ValidateExtra），过不了的行
// 永远落不了地。server 的写入口因此在落库前按同一规则判，下面的用例表与桌面端
// openclaw_kind_test.go 的 TestOpenClawBackendKind / TestNormalizeOpenClawGatewayURL 逐条对应。

// openClawFields 是一条只带 config 的 OpenClaw 引擎配置（其余载荷键为空，env_json 是 {}）。
func openClawFields(config json.RawMessage) EngineProfileFields {
	return EngineProfileFields{Type: "openclaw", EnvJSON: "{}", Config: config}
}

func openClawConfig(gatewayURL string) json.RawMessage {
	raw, _ := json.Marshal(map[string]string{
		"openclawGatewayUrl": gatewayURL, "openclawSessionMode": "per-agentre-session",
	})
	return raw
}

func TestNormalizeEngineProfileConfig_GivenOpenClawGatewayURL_ThenDesktopRulesApply(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct{ in, want string }{
		{"ws://127.0.0.1:18789", "ws://127.0.0.1:18789"},
		{"wss://gateway.example.com/openclaw", "wss://gateway.example.com/openclaw"},
		{"  ws://LOCALHOST:18789/  ", "ws://localhost:18789/"},
		{"ws://[::1]:18789", "ws://[::1]:18789"},
	} {
		t.Run("Given a valid gateway when normalized then the stable URL is stored: "+tc.in, func(t *testing.T) {
			got, err := NormalizeEngineProfileConfig(ctx, openClawFields(openClawConfig(tc.in)))
			require.NoError(t, err)
			assert.Equal(t, tc.want, rawKey(t, got, "openclawGatewayUrl"))
		})
	}

	for _, tc := range []struct {
		in   string
		code int
	}{
		{"", code.EngineOpenClawGatewayURLRequired},
		{"   ", code.EngineOpenClawGatewayURLRequired},
		{"http://127.0.0.1:18789", code.EngineOpenClawGatewayURLScheme},
		{"127.0.0.1:18789", code.EngineOpenClawGatewayURLInvalid},
		{"ws://192.168.1.10:18789", code.EngineOpenClawGatewayURLPlaintextRemote},
		{"ws://gateway.example.com:18789", code.EngineOpenClawGatewayURLPlaintextRemote},
		{"wss://token@gateway.example.com/openclaw", code.EngineOpenClawGatewayURLCredentials},
		{"wss://gateway.example.com/openclaw?token=secret", code.EngineOpenClawGatewayURLCredentials},
		{"wss://gateway.example.com/openclaw#frag", code.EngineOpenClawGatewayURLCredentials},
		{"wss:///missing-host", code.EngineOpenClawGatewayURLHost},
		{"wss://[::1", code.EngineOpenClawGatewayURLInvalid},
	} {
		t.Run("Given an unsafe or invalid gateway when normalized then the reason is its own code: "+tc.in, func(t *testing.T) {
			_, err := NormalizeEngineProfileConfig(ctx, openClawFields(openClawConfig(tc.in)))
			require.Error(t, err)
			assert.Equal(t, tc.code, engineErrorCode(t, err))
			assert.NotContains(t, err.Error(), "secret", "拒绝原因里不回显 URL 本身")
		})
	}
}

func TestNormalizeEngineProfileConfig_GivenOpenClawSessionMode_ThenEmptyDefaultsAndUnknownIsRejected(t *testing.T) {
	ctx := context.Background()

	t.Run("Given no session mode when normalized then per-agentre-session is filled in like the desktop service", func(t *testing.T) {
		got, err := NormalizeEngineProfileConfig(ctx, openClawFields(json.RawMessage(`{"openclawGatewayUrl":"ws://127.0.0.1:18789","futureKey":1}`)))
		require.NoError(t, err)
		assert.JSONEq(t, `{"openclawGatewayUrl":"ws://127.0.0.1:18789","openclawSessionMode":"per-agentre-session","futureKey":1}`, string(got),
			"config 里服务端不认识的键原样保留")
	})

	t.Run("Given an unknown session mode when normalized then it is rejected", func(t *testing.T) {
		_, err := NormalizeEngineProfileConfig(ctx, openClawFields(json.RawMessage(`{"openclawGatewayUrl":"ws://127.0.0.1:18789","openclawSessionMode":"shared"}`)))
		require.Error(t, err)
		assert.Equal(t, code.EngineOpenClawSessionModeInvalid, engineErrorCode(t, err))
	})
}

// 与桌面端 openclaw_kind_test.go:61-83（mutuallyExclusive 表）逐条对应：OpenClaw 自带
// 模型与运行参数，别的后端类型的字段一个都不收——kinds.go:207-219 openClawKind.ValidateExtra；
// hermes / acp 的独占配置则由 engine_profile.go 的 hasHermesConfig / hasACPConfig 拒。
func TestNormalizeEngineProfileConfig_GivenOpenClawWithForeignFields_ThenRejectedWithTheReason(t *testing.T) {
	ctx := context.Background()
	valid := func() EngineProfileFields {
		return openClawFields(openClawConfig("ws://127.0.0.1:18789"))
	}
	withConfig := func(key string, value any) func(*EngineProfileFields) {
		return func(b *EngineProfileFields) {
			var doc map[string]any
			require.NoError(t, json.Unmarshal(b.Config, &doc))
			doc[key] = value
			b.Config, _ = json.Marshal(doc)
		}
	}
	for _, tc := range []struct {
		name  string
		apply func(*EngineProfileFields)
		code  int
	}{
		{"llm provider", func(b *EngineProfileFields) { b.ProviderKey = "provider" }, code.EngineOpenClawProviderModelNotAllowed},
		{"llm model key", func(b *EngineProfileFields) { b.ModelKey = "model-key" }, code.EngineOpenClawProviderModelNotAllowed},
		{"environment", func(b *EngineProfileFields) { b.EnvJSON = `{"TOKEN":"secret"}` }, code.EngineOpenClawEnvNotAllowed},
		{"reasoning effort", func(b *EngineProfileFields) { b.ReasoningEffort = "high" }, code.EngineOpenClawReasoningEffortNotAllowed},
		{"model routes", withConfig("modelRoutes", map[string]any{"OPUS": map[string]string{"providerKey": "p"}}), code.EngineOpenClawCLISettingsNotAllowed},
		{"sandbox", withConfig("sandbox", "workspace-write"), code.EngineOpenClawCLISettingsNotAllowed},
		{"approval", withConfig("approval", "on-request"), code.EngineOpenClawCLISettingsNotAllowed},
		{"permission mode", withConfig("defaultPermissionMode", "default"), code.EngineOpenClawCLISettingsNotAllowed},
		{"legacy default model", withConfig("defaultModel", "wrong-field"), code.EngineOpenClawCLISettingsNotAllowed},
		{"hermes url", withConfig("hermesUrl", "http://127.0.0.1:9119"), code.EngineOpenClawForeignConfigNotAllowed},
		{"hermes auth provider", withConfig("hermesAuthProvider", "github"), code.EngineOpenClawForeignConfigNotAllowed},
		{"hermes user", withConfig("hermesUserId", "u-1"), code.EngineOpenClawForeignConfigNotAllowed},
		{"acp command", withConfig("acpCommand", "hermes"), code.EngineOpenClawForeignConfigNotAllowed},
		{"acp args", withConfig("acpArgs", []string{"acp"}), code.EngineOpenClawForeignConfigNotAllowed},
	} {
		t.Run("Given OpenClaw with "+tc.name+" when normalized then it is rejected", func(t *testing.T) {
			b := valid()
			tc.apply(&b)
			_, err := NormalizeEngineProfileConfig(ctx, b)
			require.Error(t, err)
			assert.Equal(t, tc.code, engineErrorCode(t, err))
			assert.NotContains(t, err.Error(), "secret")
		})
	}

	// 桌面端 isEmptyJSONObject（kinds.go:327）把 "" 与 "{}" 都当空，其余空白值同样放行。
	for _, tc := range []struct {
		name  string
		apply func(*EngineProfileFields)
	}{
		{"empty env_json string", func(b *EngineProfileFields) { b.EnvJSON = "" }},
		{"blank strings", func(b *EngineProfileFields) { b.ProviderKey, b.ModelKey, b.ReasoningEffort = " ", "", " " }},
		{"empty model routes object", withConfig("modelRoutes", map[string]any{})},
		{"blank sandbox", withConfig("sandbox", "  ")},
		{"empty acp args", withConfig("acpArgs", []string{})},
		{"null sandbox", withConfig("sandbox", nil)},
		{"openclaw agent and model", func(b *EngineProfileFields) {
			withConfig("openclawAgentId", "main")(b)
			withConfig("openclawDefaultModel", "anthropic/claude-sonnet-4-6")(b)
		}},
	} {
		t.Run("Given OpenClaw with "+tc.name+" when normalized then it is accepted", func(t *testing.T) {
			b := valid()
			tc.apply(&b)
			_, err := NormalizeEngineProfileConfig(ctx, b)
			require.NoError(t, err)
		})
	}
}

func TestNormalizeEngineProfileConfig_GivenOtherBackendTypes_ThenConfigIsUntouched(t *testing.T) {
	for _, typ := range []string{"claudecode", "codex", "hermes", ""} {
		t.Run(typ, func(t *testing.T) {
			got, err := NormalizeEngineProfileConfig(context.Background(), EngineProfileFields{
				Type: typ, ProviderKey: "prov", EnvJSON: `{"A":"1"}`, ReasoningEffort: "high",
				Config: json.RawMessage(`{"sandbox":"workspace-write"}`),
			})
			require.NoError(t, err)
			assert.JSONEq(t, `{"sandbox":"workspace-write"}`, string(got))
		})
	}
}

func rawKey(t *testing.T, config json.RawMessage, key string) string {
	t.Helper()
	var values map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(config, &values))
	var v string
	require.NoError(t, json.Unmarshal(values[key], &v))
	return v
}
