package workspace_ctr_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// 组织面写通道的 controller 层守卫（规格 2026-08-18「server 端的组织管理面」）。

// 写入范围只由鉴权上下文圈定：请求体里那两个身份字段是伪造的，端点必须一个都不认，
// 落到 service 的账号只能是会话里的那个。
func TestCreateAgent_TakesAccountFromAuthContextAndIgnoresBodyIdentity(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents", cookie.Value, csrf,
		`{"name":"前端 Agent","prompt_json":"{\"text\":\"你是\"}","user_id":9,"account_id":9}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	var got struct {
		SyncID  string `json:"sync_id"`
		Version int64  `json:"version"`
	}
	testutils.DecodeEnvelope(t, resp, &got)
	assert.Equal(t, "written-1", got.SyncID)
	assert.Equal(t, int64(42), got.Version)

	require.Len(t, stub.orgInputs, 1)
	assert.Equal(t, []string{"create"}, stub.orgOps)
	assert.Equal(t, int64(7), stub.orgInputs[0].UserID, "账号来自会话，不是请求体")
	assert.Equal(t, sync_entity.KindAgent, stub.orgInputs[0].Kind)
	assert.Empty(t, stub.orgInputs[0].SyncID, "新建的同步标识由 server 分配")
	// 请求体里的 user_id / account_id 连进都进不来：请求结构体里没有那两个字段。
	assert.Equal(t, map[string]any{"name": "前端 Agent", "prompt_json": `{"text":"你是"}`},
		stub.orgInputs[0].Fields)
}

// 请求没提到的键不能被翻成零值送下去——送下去就等于让服务端把它写空，
// 而「不提」在这条通道上的含义是「别动它」。
func TestUpdateDepartment_SendsOnlyTheKeysTheRequestMentioned(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/departments/update", cookie.Value, csrf,
		`{"sync_id":"dept-1","name":"平台工程"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 1)
	assert.Equal(t, []string{"update"}, stub.orgOps)
	assert.Equal(t, "dept-1", stub.orgInputs[0].SyncID)
	assert.Equal(t, sync_entity.KindDepartment, stub.orgInputs[0].Kind)
	assert.Equal(t, map[string]any{"name": "平台工程"}, stub.orgInputs[0].Fields,
		"description / icon / parent_sync_id 一个都不该出现")
}

// web 组织面不给部门与 Agent 排序。它们的 sort_order 因此
// 连表达都不该表达得出来——留着一个没有界面、没人要过的写口，只会让某天
// 一次 curl 悄悄打乱另一端读到的次序。
func TestUpdateDepartmentAndAgent_CannotExpressSortOrder(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/departments/update", cookie.Value, csrf,
		`{"sync_id":"dept-1","name":"平台工程","sort_order":9}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","name":"Eva","sort_order":9}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 2)
	for _, in := range stub.orgInputs {
		assert.NotContains(t, in.Fields, "sort_order",
			"排序不在 web 组织面能管的清单里")
	}
}

// 显式传空串是一个**有意义**的值（取消归属），必须原样送下去——把它与「没提到」
// 混为一谈，用户就再也取消不掉一个部门归属。
func TestUpdateAgent_ExplicitEmptyStringIsSentThrough(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","department_sync_id":""}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 1)
	assert.Equal(t, map[string]any{"department_sync_id": ""}, stub.orgInputs[0].Fields)
}

// service 的拒绝必须原样回到浏览器：这九个端点的成功回执只有标识与版本号，
// 吞掉错误返回一个空回执与成功在正文上不可分辨。
func TestOrgWrite_PropagatesServiceFailureInsteadOfEmptySuccess(t *testing.T) {
	stub := &stubWorkspaceSvc{orgErr: errors.New("create org object failed")}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/departments", cookie.Value, csrf,
		`{"name":"工程"}`)
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	require.Len(t, stub.orgInputs, 1, "失败的这一次仍然应当走到 service")
}

// 未登录不得建改删任何人的组织架构；凭 cookie 鉴权的写还必须出示 CSRF 令牌。
func TestOrgWrite_RejectsUnauthenticatedAndCSRFLess(t *testing.T) {
	paths := []string{
		"/v1/workspace/org/departments",
		"/v1/workspace/org/departments/update",
		"/v1/workspace/org/departments/delete",
		"/v1/workspace/org/agents",
		"/v1/workspace/org/agents/update",
		"/v1/workspace/org/agents/delete",
	}
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, _ := newSessionCookieWithCSRF(t, 7)

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			anonymous := testutils.PostJSON(t, server.URL+path, "", "", `{"sync_id":"x-1","name":"x"}`)
			assert.Equal(t, http.StatusUnauthorized, anonymous.StatusCode)

			noCSRF := testutils.PostJSON(t, server.URL+path, cookie.Value, "", `{"sync_id":"x-1","name":"x"}`)
			assert.Equal(t, http.StatusForbidden, noCSRF.StatusCode)
		})
	}
	assert.Empty(t, stub.orgInputs, "一次都不该走到 service")
}

// 引擎配置走 /v1/engine/profiles：这条组织面通道里**没有**建或改引擎配置的端点，
// 路由上根本不存在。与 service 那一侧的 kind 白名单是两道独立的守卫——只有 service
// 那道时，新加一条路由就能悄悄把它绕过去。
func TestOrgWrite_HasNoEngineProfileEndpoint(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	for _, path := range []string{
		"/v1/workspace/org/engine-profiles",
		"/v1/workspace/org/engine-profiles/update",
		"/v1/workspace/org/engine-profiles/delete",
	} {
		t.Run(path, func(t *testing.T) {
			resp := testutils.PostJSON(t, server.URL+path, cookie.Value, csrf, `{"name":"claude","cli_path":"/x"}`)
			assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		})
	}
	assert.Empty(t, stub.orgInputs)
}

// 成员的执行设置按子键写：请求只提到「在哪跑」时，交给 service 的 engine 里只有那一块，
// 引擎配置引用与技能授权由 service 原样留下（workspace_svc.WithOrgFields 的嵌套合并）。
func TestUpdateAgent_GivenEngineSubset_ThenOnlyTheMentionedSubKeysAreSent(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","engine":{"exec_constraint":{"mode":"labels","labels":["gpu"]}}}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","engine":{"engine_profile_sync_id":""}}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 2)
	assert.Equal(t, map[string]any{"engine": map[string]any{
		"exec_constraint": map[string]any{"mode": "labels", "labels": []string{"gpu"}},
	}}, stub.orgInputs[0].Fields)
	assert.Equal(t, map[string]any{"engine": map[string]any{"engine_profile_sync_id": ""}},
		stub.orgInputs[1].Fields, "空串 = 跟随部门，照样送下去")
}

// 「在哪跑」只有三种模式；别的取值在绑定层就拒，走不到 service。
func TestUpdateAgent_GivenUnknownConstraintMode_ThenRejected(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","engine":{"exec_constraint":{"mode":"anywhere"}}}`)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, stub.orgInputs)
}

// 部门的成员默认引擎与项目的默认设备各是一个可写的键（空串 = 跟随上级 / 取消默认）。
func TestUpdateDepartmentAndProject_GivenDefaults_ThenSentAsTheirPayloadKeys(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/departments/update", cookie.Value, csrf,
		`{"sync_id":"dept-1","default_engine_profile_sync_id":"ep-1"}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/org/projects/update", cookie.Value, csrf,
		`{"sync_id":"proj-1","default_device_fingerprint":""}`)
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 2)
	assert.Equal(t, map[string]any{"default_engine_profile_sync_id": "ep-1"}, stub.orgInputs[0].Fields)
	assert.Equal(t, map[string]any{"default_device_fingerprint": ""}, stub.orgInputs[1].Fields)
}

// 成员的模型 / 力度覆盖（规格 2026-12-10）：两项与别的执行设置同在 engine 对象里。
//
// 与这条通道上的其它指针字段不同，这两个键必须分清「没提到」与「显式 null」：**不发 =
// 别动它，null = 清除覆盖**（回到跟随引擎配置）。力度用空串表达同一个意思。
func TestUpdateAgent_GivenMemberOverrides_ThenSentOnlyWhenMentioned(t *testing.T) {
	cases := map[string]struct {
		body string
		want map[string]any
	}{
		"设两项": {
			body: `{"sync_id":"agent-1","engine":{"model_override":{"source":"provider","provider_key":"prov-1","model_key":"mk-1"},"reasoning_effort_override":"high"}}`,
			want: map[string]any{"engine": map[string]any{
				"model_override":            map[string]any{"source": "provider", "provider_key": "prov-1", "model_key": "mk-1"},
				"reasoning_effort_override": "high",
			}},
		},
		"CLI 来源": {
			body: `{"sync_id":"agent-1","engine":{"model_override":{"source":"cli","runtime":"claudecode","cli_model":"claude-opus-4-7"}}}`,
			want: map[string]any{"engine": map[string]any{
				"model_override": map[string]any{"source": "cli", "runtime": "claudecode", "cli_model": "claude-opus-4-7"},
			}},
		},
		"清除两项": {
			body: `{"sync_id":"agent-1","engine":{"model_override":null,"reasoning_effort_override":""}}`,
			want: map[string]any{"engine": map[string]any{
				"model_override":            nil,
				"reasoning_effort_override": "",
			}},
		},
		"没提到": {
			body: `{"sync_id":"agent-1","name":"Eva"}`,
			want: map[string]any{"name": "Eva"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stub := &stubWorkspaceSvc{}
			server := newWorkspaceTestServer(t, stub)
			cookie, csrf := newSessionCookieWithCSRF(t, 7)

			resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf, tc.body)
			require.Equal(t, http.StatusOK, resp.StatusCode)

			require.Len(t, stub.orgInputs, 1)
			assert.Equal(t, tc.want, stub.orgInputs[0].Fields)
		})
	}
}

// 覆盖的来源只有两种；别的取值在绑定层就拒，走不到 service。
func TestUpdateAgent_GivenUnknownOverrideSource_ThenRejected(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","engine":{"model_override":{"source":"gateway"}}}`)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Empty(t, stub.orgInputs)
}

// 成员的画界面开关：仅在请求显式传入时写入 fields；省略时不覆盖载荷里的原值。
func TestAgentUIEnabled_SentOnlyWhenExplicitlyProvided(t *testing.T) {
	stub := &stubWorkspaceSvc{}
	server := newWorkspaceTestServer(t, stub)
	cookie, csrf := newSessionCookieWithCSRF(t, 7)

	resp := testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents", cookie.Value, csrf,
		`{"name":"Eva","ui_enabled":false}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","ui_enabled":true}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp = testutils.PostJSON(t, server.URL+"/v1/workspace/org/agents/update", cookie.Value, csrf,
		`{"sync_id":"agent-1","name":"Eva 2"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, stub.orgInputs, 3)
	assert.Equal(t, map[string]any{"name": "Eva", "ui_enabled": false}, stub.orgInputs[0].Fields)
	assert.Equal(t, map[string]any{"ui_enabled": true}, stub.orgInputs[1].Fields)
	assert.Equal(t, map[string]any{"name": "Eva 2"}, stub.orgInputs[2].Fields)
}
