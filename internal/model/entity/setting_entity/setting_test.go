package setting_entity

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSetting_TableName(t *testing.T) {
	assert.Equal(t, "server_settings", (&Setting{}).TableName())
}

// value 是 JSON 原文：读回来的是各分节的原始 JSON，交给 runtimesettings.ApplySection
// 时才解释，实体不替它挑一套 Go 结构。
func TestSetting_ValueStaysRawJSON(t *testing.T) {
	s := Setting{Section: "network", Value: json.RawMessage(`{"port_forward_domain":"fw.example.com"}`)}
	assert.JSONEq(t, `{"port_forward_domain":"fw.example.com"}`, string(s.Value))
}
