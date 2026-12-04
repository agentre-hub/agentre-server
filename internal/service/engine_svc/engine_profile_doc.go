package engine_svc

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// engineProfileDoc 是引擎配置载荷（syncwire.EngineProfilePayload）的顶层 JSON 键表。
//
// 控制台写引擎配置时不把载荷解进契约结构体再整体编码：那样结构体没声明的键（桌面端比本仓
// pin 先加的键）每编辑一次就被抹掉一次（规格 backend-config-sync 问题 6）。这里只按键改
// 请求涉及的那几个，其余原文保留。
type engineProfileDoc map[string]json.RawMessage

// parseEngineProfileDoc 解出存着的载荷；不是 JSON 对象时 ok=false。
func parseEngineProfileDoc(payload string) (engineProfileDoc, bool) {
	var doc engineProfileDoc
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		return nil, false
	}
	if doc == nil {
		doc = engineProfileDoc{}
	}
	return doc, true
}

func (d engineProfileDoc) setString(key string, v *string) {
	if v == nil {
		return
	}
	raw, err := json.Marshal(*v)
	if err != nil {
		return
	}
	d[key] = raw
}

// str 读一个字符串键；缺席或不是字符串都读作空串。
func (d engineProfileDoc) str(key string) string {
	var v string
	_ = json.Unmarshal(d[key], &v)
	return v
}

// config 读出存着的 config 对象原文。没有这个键、或取值不是对象，都读作 {}，
// 不让一行坏数据挡住整张列表。
func (d engineProfileDoc) config() json.RawMessage {
	if raw := d["config"]; isJSONObject(raw) {
		return raw
	}
	return json.RawMessage(`{}`)
}

func (d engineProfileDoc) encode() (string, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// normalizeConfig 按桌面端的规则校验并规范化存着的 config（NormalizeEngineProfileConfig）。
// 规范化没有改动时不碰 config 键：没有 config 的行不会凭空多出一个。
func (d engineProfileDoc) normalizeConfig(ctx context.Context) error {
	current := d.config()
	out, err := NormalizeEngineProfileConfig(ctx, EngineProfileFields{
		Type: d.str("type"), ProviderKey: d.str("provider_key"), ModelKey: d.str("model_key"),
		EnvJSON: d.str("env_json"), ReasoningEffort: d.str("reasoning_effort"), Config: current,
	})
	if err != nil {
		return err
	}
	if !bytes.Equal(out, current) {
		d["config"] = out
	}
	return nil
}

// checkEngineProfileConfig 拒绝不是 JSON 对象的 config（含 null）。缺席（空）表示不改，放行。
// 它在任何读写之前判，拒绝时不开事务、不落库。
func checkEngineProfileConfig(ctx context.Context, config json.RawMessage) error {
	if len(config) == 0 || isJSONObject(config) {
		return nil
	}
	return i18n.NewError(ctx, code.InvalidParameter)
}

func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed)
}
