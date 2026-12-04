package admin

import (
	"encoding/json"

	"github.com/cago-frame/cago/server/mux"
)

// SettingsPath 是后台读写运行设置的路径。
//
// 读端点由 mux 绑定（SettingsRequest 的 Meta）；写端点是一条裸 gin 处理器：保存失败要回
// 400，并在 data 里逐字段说清哪里不合法，而 mux 的错误信封（cago 的 httputils.Error）只
// 带 code/msg、没有 data。两条路径的同一个值由 settings_test.go 钉住。
const SettingsPath = "/v1/admin/settings"

// SettingsRequest 读当前运行设置，没有查询参数。
type SettingsRequest struct {
	mux.Meta `path:"/v1/admin/settings" method:"GET"`
}

// SettingsRequestSource 是这次请求的实际来源：remote 是连上来的那一端（TCP 对端，不是
// 转发头里的客户端地址），xff 是 X-Forwarded-For 的原文（没有就是空串）。后台「可信代理」
// 一栏就是照着它填的。
type SettingsRequestSource struct {
	Remote string `json:"remote"`
	XFF    string `json:"xff"`
}

// SettingsResponse 是全部运行设置：每一节的当前值与代码缺省值（键都是分节名），加上这次
// 请求的来源。前端据此显示「默认 X」与「恢复默认」。
type SettingsResponse struct {
	Values   map[string]json.RawMessage `json:"values"`
	Defaults map[string]json.RawMessage `json:"defaults"`
	Request  SettingsRequestSource      `json:"request"`
}

// SettingsSaveRequest 是保存一个分节的正文。Values 原样交给设置服务：字段名、类型与
// 取值范围都由 runtimesettings 判，这里只当一段 JSON 转手。
type SettingsSaveRequest struct {
	Section string          `json:"section"`
	Values  json.RawMessage `json:"values"`
}

// SettingsFieldError 是一个不合法的地方：Field 是分节名或 JSON 字段名，Code 是原因码
// （runtimesettings 的 Code* 常量，前端按码翻译）。正文整体解不开时 Field 是空串。
type SettingsFieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// SettingsErrorsData 是 400 的 data：一次保存只涉及一个分节，逐字段给出不合法的地方。
type SettingsErrorsData struct {
	Errors []SettingsFieldError `json:"errors"`
}

// SettingsSaveResponse 是保存成功后该分节的 JSON。
type SettingsSaveResponse struct {
	Values json.RawMessage `json:"values"`
}
