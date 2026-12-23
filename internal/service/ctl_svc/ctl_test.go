package ctl_svc

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/ctl_svc/mock_ctl_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

const (
	userID      = int64(7)
	agentredID  = int64(3)
	desktopID   = int64(4)
	plainAPIKey = "sk-or-1234567890abcd"
)

// fixture 是一个账号的同步组：两个部门（dept-2 挂在 dept-1 下）、一个 Agent（在 dept-1，
// 引用引擎配置 be-1、只在带 gpu 标签的设备上跑）、两份引擎配置（ctl 的 engine 资源，be-1
// 是账号默认）、一个提供方（一个模型、是默认）、一个项目（成员 agent-1，agentred 上有
// 路径），以及账号里那一个系统 Agent（不属于部门、没有上级）。
func fixtureRows() []*sync_entity.SyncObject {
	return []*sync_entity.SyncObject{
		{ID: 10, Kind: sync_entity.KindDepartment, SyncID: "dept-1", Payload: `{"name":"研发部"}`},
		{ID: 11, Kind: sync_entity.KindDepartment, SyncID: "dept-2", Payload: `{"name":"平台","parent_sync_id":"dept-1"}`},
		{ID: 20, Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"Eva","department_sync_id":"dept-1","pinned":true,` +
			`"engine":{"engine_profile_sync_id":"be-1","exec_constraint":{"mode":"labels","labels":["gpu"]},"skill_grants_json":"[\"s1\"]"}}`},
		{ID: 40, Kind: syncwire.KindEngineProfile, SyncID: "be-1",
			Payload: `{"name":"claude-red","type":"claudecode","provider_key":"prov-1","model_key":"mk-1","env_json":"{\"A\":\"1\"}","config":{"sandbox":"workspace"},"account_default":true}`},
		{ID: 41, Kind: syncwire.KindEngineProfile, SyncID: "be-2", Payload: `{"name":"codex-red","type":"codex"}`},
		{ID: 50, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: sealedProvider("prov-1", `{"name":"openrouter","type":"openai","base_url":"https://openrouter.ai/api","api_key":"`+plainAPIKey+`","default_model_key":"mk-1","enabled":true,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT","enabled":true,"context_window":400000}],"reach":{"mode":"any"}}`)},
		{ID: 60, Kind: sync_entity.KindProject, SyncID: "proj-1", Payload: `{"name":"agentre"}`},
		{ID: 61, Kind: sync_entity.KindProjectAgent, SyncID: "pa-1", Payload: `{"project_sync_id":"proj-1","agent_sync_id":"agent-1"}`},
		{ID: 62, Kind: sync_entity.KindProjectLocation, SyncID: "loc-1", ScopeSyncID: "proj-1", AgentredFingerprint: "fp-red", Payload: `{"path":"/srv/agentre"}`},
		{ID: 19, Kind: sync_entity.KindAgent, SyncID: "agent-sys", Payload: `{"name":"CEO","system_badge":"ceo"}`},
	}
}

// sealedProvider 把供应商载荷里的 key 换成落库的样子：用 TestMain 装的那把测试密钥加密，
// 绑在这个账号与这个供应商上。
func sealedProvider(syncID, payload string) string {
	out, err := providerkey.SealPayload(providerkey.Default(), providerkey.Ref{UserID: userID, SyncID: syncID}, payload)
	if err != nil {
		panic("ctl_svc test: seal provider fixture: " + err.Error())
	}
	return out
}

type harness struct {
	svc      *ctlSvc
	objects  *mock_sync_repo.MockSyncObjectRepo
	org      *mock_ctl_svc.MockOrgWriter
	engine   *mock_ctl_svc.MockEngineWriter
	profiles *mock_ctl_svc.MockProfileWriter
}

func setup(t *testing.T) *harness {
	t.Helper()
	return setupWith(t, fixtureRows())
}

// setupWith 同 setup，只是同步组换成 rows（删除的连带效果要一份专门的组织形状）。
func setupWith(t *testing.T, rows []*sync_entity.SyncObject) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	sync_repo.RegisterSyncObject(objects)
	device_repo.RegisterDevice(devices)
	objects.EXPECT().ListByKinds(gomock.Any(), userID, readKinds).Return(rows, nil).AnyTimes()
	devices.EXPECT().ListByUser(gomock.Any(), userID).Return([]*device_entity.Device{
		{ID: agentredID, UserID: userID, Kind: device_entity.KindAgentred, Fingerprint: "fp-red", Name: "red-box", Status: consts.ACTIVE},
		{ID: desktopID, UserID: userID, Kind: device_entity.KindDesktop, Fingerprint: "fp-mac", Name: "mac", Status: consts.ACTIVE},
	}, nil).AnyTimes()
	h := &harness{
		objects: objects, org: mock_ctl_svc.NewMockOrgWriter(ctrl), engine: mock_ctl_svc.NewMockEngineWriter(ctrl),
		profiles: mock_ctl_svc.NewMockProfileWriter(ctrl),
	}
	h.svc = New(h.org, h.engine, h.profiles).(*ctlSvc)
	h.svc.newKey = func() string { return "mk-new" }
	h.svc.writeBatch = runInline
	return h
}

// runInline 顶替写入批：这里的写端口是 mock，事务与广播由 write_tx_test.go 经真实写路径断言。
func runInline(ctx context.Context, _ int64, fn func(context.Context) error) error { return fn(ctx) }

var fromAgentred = Caller{UserID: userID, DeviceID: agentredID}

func (h *harness) do(t *testing.T, caller Caller, req *agentrewire.CtlRequest, preview bool) (*agentrewire.CtlResponse, error) {
	t.Helper()
	return h.svc.Handle(i18n.WithLanguage(context.Background(), "en"), caller, req, preview)
}

func list(kind agentrewire.CtlKind) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_List{List: &agentrewire.CtlListRequest{Kind: kind}}}
}

func get(kind agentrewire.CtlKind, id int64) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_Get{Get: &agentrewire.CtlGetRequest{Kind: kind, Id: id}}}
}

func write(w *agentrewire.CtlWriteRequest) *agentrewire.CtlRequest {
	return &agentrewire.CtlRequest{Op: &agentrewire.CtlRequest_Write{Write: w}}
}

func statusOf(t *testing.T, err error) int {
	t.Helper()
	var e *Error
	if errors.As(err, &e) {
		return e.Status
	}
	var he *httputils.Error
	require.True(t, errors.As(err, &he), "want *ctl_svc.Error or *httputils.Error, got %v", err)
	return he.Status
}

func strp(s string) *string { return &s }
func boolp(v bool) *bool    { return &v }

// ---- 读 ----

func TestList_GivenProvider_ThenNoKeyCharactersAndOnlyAPIKeySet(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_PROVIDER), false)
	require.NoError(t, err)
	items := resp.GetList().GetItems()
	require.Len(t, items, 1)
	p := items[0].GetProvider()
	assert.Equal(t, int64(50), p.GetId())
	assert.Empty(t, p.GetApiKey(), "API key 只写：连掩码也不给")
	assert.True(t, p.GetApiKeySet())
	assert.Equal(t, int32(1), p.GetBackendRefs())
	raw, err := protojson.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), plainAPIKey)
	assert.NotContains(t, string(raw), "sk-o")
	assert.NotContains(t, string(raw), "••")
}

func TestGet_GivenProvider_ThenNoKeyCharactersAndOnlyAPIKeySet(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_PROVIDER, 50), false)
	require.NoError(t, err)
	p := resp.GetGet().GetResource().GetProvider()
	require.NotNil(t, p)
	assert.Empty(t, p.GetApiKey(), "API key 只写：连掩码也不给")
	assert.True(t, p.GetApiKeySet())
	raw, err := protojson.Marshal(resp)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), plainAPIKey)
	assert.NotContains(t, string(raw), "sk-o")
	assert.NotContains(t, string(raw), "••")
}

// 成员的 engine_id 是它生效的引擎配置（与 CtlEngine.id 同一套 id）：自己引用的那份，否则沿
// 部门链的成员默认引擎，再否则账号默认；engine_follows 说明是不是继承来的。
func TestGet_GivenAgent_ThenEngineIDIsTheEffectiveEngineProfile(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 20), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()
	assert.Equal(t, "Eva", a.GetName())
	assert.Equal(t, int64(10), a.GetDepartmentId())
	assert.Equal(t, int64(40), a.GetEngineId())
	assert.False(t, a.GetEngineFollows(), "成员自己指定了 be-1")
	assert.True(t, a.GetPinned())

	resp, err = h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 19), false)
	require.NoError(t, err)
	sys := resp.GetGet().GetResource().GetAgent()
	assert.Equal(t, int64(40), sys.GetEngineId(), "没有部门的成员跟随账号默认 be-1")
	assert.True(t, sys.GetEngineFollows())
}

func TestGet_GivenAgentFollowingItsDepartmentChain_ThenEngineIDIsTheNearestDepartmentDefault(t *testing.T) {
	rows := fixtureRows()
	for _, r := range rows {
		if r.SyncID == "dept-1" {
			r.Payload = `{"name":"研发部","default_engine_profile_sync_id":"be-2"}`
		}
	}
	rows = append(rows,
		&sync_entity.SyncObject{ID: 21, Kind: sync_entity.KindAgent, SyncID: "agent-2",
			Payload: `{"name":"Zed","department_sync_id":"dept-2","engine":{"engine_profile_sync_id":"be-gone","exec_constraint":{"mode":"any"}}}`})
	h := setupWith(t, rows)
	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 21), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()
	assert.Equal(t, int64(41), a.GetEngineId(), "引用的配置已不在：dept-2 没有默认，沿上级 dept-1 取 be-2")
	assert.True(t, a.GetEngineFollows())

	list, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_ENGINE), false)
	require.NoError(t, err)
	ids := []int64{}
	for _, it := range list.GetList().GetItems() {
		ids = append(ids, it.GetEngine().GetId())
	}
	assert.Contains(t, ids, a.GetEngineId(), "engine_id 与 CtlEngine.id 是同一套 id")
}

func TestGet_GivenNoEngineProfileAnywhere_ThenAgentEngineIDIsZeroAndItFollows(t *testing.T) {
	rows := slices.DeleteFunc(fixtureRows(), func(r *sync_entity.SyncObject) bool {
		return r.Kind == syncwire.KindEngineProfile
	})
	h := setupWith(t, rows)
	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 20), false)
	require.NoError(t, err)
	a := resp.GetGet().GetResource().GetAgent()
	assert.Zero(t, a.GetEngineId())
	assert.True(t, a.GetEngineFollows())
}

// engine_id 是只读的：成员的引擎配置在组织页（或桌面端）改，ctl 写它是用法错误。
func TestWrite_GivenAgentEngineID_ThenReadOnlyBadRequestAndNoWrite(t *testing.T) {
	h := setup(t) // 写端口没有任何期望
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 20,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{EngineId: 41}}},
		Fields:   []string{"engineId"},
	}), false)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
}

func TestRead_GivenAgentProjectOrProvider_ThenSyncIDIsTheStoredSyncID(t *testing.T) {
	h := setup(t)
	cases := []struct {
		kind agentrewire.CtlKind
		id   int64
		want string
	}{
		{agentrewire.CtlKind_CTL_KIND_AGENT, 20, "agent-1"},
		{agentrewire.CtlKind_CTL_KIND_PROJECT, 60, "proj-1"},
		{agentrewire.CtlKind_CTL_KIND_PROVIDER, 50, "prov-1"},
	}
	for _, c := range cases {
		resp, err := h.do(t, fromAgentred, get(c.kind, c.id), false)
		require.NoError(t, err)
		r := resp.GetGet().GetResource()
		var got string
		switch c.kind {
		case agentrewire.CtlKind_CTL_KIND_AGENT:
			got = r.GetAgent().GetSyncId()
		case agentrewire.CtlKind_CTL_KIND_PROJECT:
			got = r.GetProject().GetSyncId()
		default:
			got = r.GetProvider().GetSyncId()
		}
		assert.Equal(t, c.want, got, "kind %v get", c.kind)
	}

	resp, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_PROVIDER), false)
	require.NoError(t, err)
	require.Len(t, resp.GetList().GetItems(), 1)
	assert.Equal(t, "prov-1", resp.GetList().GetItems()[0].GetProvider().GetSyncId())
}

func TestList_GivenModels_ThenIDIsDerivedStablyFromProviderAndKey(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_MODEL), false)
	require.NoError(t, err)
	m := resp.GetList().GetItems()[0].GetModel()
	assert.Equal(t, modelID("prov-1", "mk-1"), m.GetId())
	assert.Positive(t, m.GetId())
	assert.Equal(t, int64(50), m.GetProviderId())
	assert.True(t, m.GetIsDefault())
	assert.Equal(t, int64(400000), m.GetContextWindow())
	assert.Equal(t, int32(1), m.GetBackendRefs())

	again, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_MODEL, m.GetId()), false)
	require.NoError(t, err)
	assert.Equal(t, "openai/gpt-5.1", again.GetGet().GetResource().GetModel().GetModelId())
}

func TestGet_GivenProjectAndEngine_ThenCallerLocalValuesAreResolved(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_PROJECT, 60), false)
	require.NoError(t, err)
	p := resp.GetGet().GetResource().GetProject()
	assert.Equal(t, "/srv/agentre", p.GetPath(), "路径是发起请求那台 agentred 上的")
	assert.Equal(t, []int64{20}, p.GetMemberAgentIds())
	require.Len(t, p.GetLocations(), 1)
	assert.Equal(t, "red-box", p.GetLocations()[0].GetDeviceName())

	// engine 资源就是引擎配置：没有设备、也没有 CLI 路径（按运行时与设备单独存）。
	resp, err = h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_ENGINE, 40), false)
	require.NoError(t, err)
	b := resp.GetGet().GetResource().GetEngine()
	assert.Equal(t, "claude-red", b.GetName())
	assert.Equal(t, "claudecode", b.GetType())
	assert.Equal(t, int64(50), b.GetProviderId())
	assert.Equal(t, modelID("prov-1", "mk-1"), b.GetModelId())
	assert.Equal(t, map[string]string{"A": "1"}, b.GetEnv())
	assert.JSONEq(t, `{"sandbox":"workspace"}`, b.GetConfigJson())
	assert.Equal(t, "be-1", b.GetSyncId(), "同步标识原样给出，设备本地凭据按它存取")

	resp, err = h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_ENGINE), false)
	require.NoError(t, err)
	require.Len(t, resp.GetList().GetItems(), 2, "列的是账号下的引擎配置")
}

func TestGet_GivenUnknownIDOrWrongKind_ThenNotFound(t *testing.T) {
	h := setup(t)
	_, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 999), false)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err))
	_, err = h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_AGENT, 10), false)
	assert.Equal(t, http.StatusNotFound, statusOf(t, err), "部门的 id 不是 Agent")
}

// ---- 写：变更清单与服务调用 ----

func updateProvider() *agentrewire.CtlRequest {
	return write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, Id: 50,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: &agentrewire.CtlProvider{
			Name: "or", ApiKey: "sk-new-0000000000000001",
		}}},
		Fields: []string{"name", "apiKey"},
	})
}

func TestWrite_GivenProviderUpdate_ThenEngineGetsOnlyChangedKeysAndSecretIsOnlyMarked(t *testing.T) {
	h := setup(t)
	h.engine.EXPECT().UpdateProvider(gomock.Any(), engine_svc.ProviderWriteInput{
		UserID: userID, ProviderKey: "prov-1", Name: strp("or"), APIKey: strp("sk-new-0000000000000001"),
	}).Return(&engine_svc.ProviderView{}, nil)

	resp, err := h.do(t, fromAgentred, updateProvider(), false)
	require.NoError(t, err)
	w := resp.GetWrite()
	assert.Equal(t, int64(50), w.GetId())
	assert.Equal(t, "openrouter", w.GetName())
	fields := w.GetChanges()[0].GetFields()
	require.Len(t, fields, 2)
	assert.Equal(t, "name", fields[0].GetField())
	assert.Equal(t, "openrouter", fields[0].GetBefore())
	assert.Equal(t, "or", fields[0].GetAfter())
	assert.Equal(t, "apiKey", fields[1].GetField())
	assert.True(t, fields[1].GetSecret())
	assert.Nil(t, fields[1].Before)
	assert.Nil(t, fields[1].After)
	raw, _ := protojson.Marshal(resp)
	assert.NotContains(t, string(raw), "sk-new-0000000000000001")
	assert.NotContains(t, string(raw), plainAPIKey)
}

func TestWrite_GivenPreview_ThenChangesAreComputedButNothingIsWritten(t *testing.T) {
	h := setup(t) // 写端口没有任何期望：被调用即失败
	resp, err := h.do(t, fromAgentred, updateProvider(), true)
	require.NoError(t, err)
	assert.Len(t, resp.GetWrite().GetChanges()[0].GetFields(), 2)
}

func createProvider(enabled *bool, fields []string) *agentrewire.CtlRequest {
	p := &agentrewire.CtlProvider{Name: "new-provider", Type: "anthropic", ApiKey: "sk-new-0000000000000001"}
	if enabled != nil {
		p.Enabled = *enabled
	}
	return write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_PROVIDER,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: p}},
		Fields:   fields,
	})
}

// 创建时要求启用：预览与执行都在审批和写入之前拒绝，并点名下一步。
func TestWrite_GivenProviderCreateWithEnabled_ThenRefusedInPreviewAndExecuteWithoutWriting(t *testing.T) {
	h := setup(t) // 写端口没有任何期望：拒绝必须发生在执行之前
	for _, preview := range []bool{true, false} {
		req := createProvider(boolp(true), []string{"name", "type", "apiKey", "enabled"})
		req.GetWrite().GetResource().GetProvider().Name = "my provider"
		_, err := h.do(t, fromAgentred, req, preview)
		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
		// 名称带空格时，照抄这条命令也要能用。
		assert.Contains(t, err.Error(), `agrctl update provider "my provider" --enable`)
	}
}

// enabled: false 是合法的：照常交给 engine_svc，由它落成停用。
func TestWrite_GivenProviderCreateWithEnabledFalse_ThenCreatesIt(t *testing.T) {
	h := setup(t)
	h.engine.EXPECT().CreateProvider(gomock.Any(), engine_svc.ProviderWriteInput{
		UserID: userID, Name: strp("new-provider"), Type: strp("anthropic"),
		APIKey: strp("sk-new-0000000000000001"), Enabled: boolp(false),
	}).Return(&engine_svc.ProviderView{ProviderKey: "prov-new"}, nil)
	h.objects.EXPECT().Find(gomock.Any(), userID, "prov-new").Return(&sync_entity.SyncObject{ID: 99, SyncID: "prov-new"}, nil)

	_, err := h.do(t, fromAgentred, createProvider(boolp(false), []string{"name", "type", "apiKey", "enabled"}), false)
	require.NoError(t, err)
}

// 更新时 --enable 照旧：把已停用的供应商重新启用。
func TestWrite_GivenProviderUpdateEnabled_ThenEngineGetsEnabledTrue(t *testing.T) {
	rows := fixtureRows()
	for _, row := range rows {
		if row.SyncID == "prov-1" {
			row.Payload = sealedProvider("prov-1", `{"name":"openrouter","type":"openai","base_url":"https://openrouter.ai/api","api_key":"`+plainAPIKey+`","default_model_key":"mk-1","enabled":false,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT","enabled":true}],"reach":{"mode":"any"}}`)
		}
	}
	h := setupWith(t, rows)
	h.engine.EXPECT().UpdateProvider(gomock.Any(), engine_svc.ProviderWriteInput{
		UserID: userID, ProviderKey: "prov-1", Enabled: boolp(true),
	}).Return(&engine_svc.ProviderView{}, nil)

	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, Id: 50,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: &agentrewire.CtlProvider{Enabled: true}}},
		Fields:   []string{"enabled"},
	}), false)
	require.NoError(t, err)
	assert.Equal(t, "true", resp.GetWrite().GetChanges()[0].GetFields()[0].GetAfter())
}

func TestWrite_GivenDepartmentCreate_ThenOrgPathCreatesAndNewRowIDIsReturned(t *testing.T) {
	h := setup(t)
	h.org.EXPECT().CreateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
		UserID: userID, Kind: sync_entity.KindDepartment,
		Fields: map[string]any{"name": "QA", "parent_sync_id": "dept-1"},
	}).Return(&workspace_svc.OrgWriteResult{SyncID: "dept-new", Version: 12}, nil)
	h.objects.EXPECT().Find(gomock.Any(), userID, "dept-new").Return(&sync_entity.SyncObject{ID: 99, SyncID: "dept-new"}, nil)

	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: &agentrewire.CtlDepartment{
			Name: "QA", ParentId: 10,
		}}},
		Fields: []string{"name", "parentId"},
	}), false)
	require.NoError(t, err)
	w := resp.GetWrite()
	assert.Equal(t, int64(99), w.GetId())
	assert.Equal(t, int64(99), w.GetChanges()[0].GetId())
	fields := w.GetChanges()[0].GetFields()
	assert.Equal(t, "研发部", fields[1].GetAfter(), "引用写成对方的名字")
}

func TestWrite_GivenAgentredCaller_WhenProjectPathSet_ThenLocationIsWrittenForThatMachine(t *testing.T) {
	h := setup(t)
	h.org.EXPECT().SetProjectLocation(gomock.Any(), workspace_svc.SetProjectLocationInput{
		UserID: userID, ProjectSyncID: "proj-1", Fingerprint: "fp-red", Path: "/opt/agentre",
	}).Return(&workspace_svc.OrgWriteResult{}, nil)

	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROJECT, Id: 60,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Path: "/opt/agentre"}}},
		Fields:   []string{"path"},
	}), false)
	require.NoError(t, err)
}

func TestWrite_GivenMembersAddedAndRemoved_ThenMembershipRowsFollow(t *testing.T) {
	h := setup(t)
	h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
		UserID: userID, Kind: sync_entity.KindProjectAgent, SyncID: "pa-1",
	}).Return(&workspace_svc.OrgWriteResult{}, nil)

	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROJECT, Id: 60,
		RemoveMemberAgentIds: []int64{20},
	}), false)
	require.NoError(t, err)
}

func TestWrite_GivenModelCreate_ThenServerGeneratesKeyAndReturnsDerivedID(t *testing.T) {
	h := setup(t)
	h.engine.EXPECT().CreateProviderModel(gomock.Any(), engine_svc.ModelWriteInput{
		UserID: userID, ProviderKey: "prov-1", ModelKey: "mk-new", ModelID: strp("anthropic/claude"),
	}).Return(&engine_svc.ProviderView{}, nil)

	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_MODEL,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{
			ProviderId: 50, ModelId: "anthropic/claude",
		}}},
		Fields: []string{"providerId", "modelId"},
	}), false)
	require.NoError(t, err)
	assert.Equal(t, modelID("prov-1", "mk-new"), resp.GetWrite().GetId())
	assert.Equal(t, "openrouter/anthropic/claude", resp.GetWrite().GetName())
}

func TestModel_TextOnlyReadCreateAndUpdate(t *testing.T) {
	t.Run("read exposes stored text_only", func(t *testing.T) {
		rows := fixtureRows()
		for _, r := range rows {
			if r.SyncID == "prov-1" {
				r.Payload = sealedProvider("prov-1", `{"name":"openrouter","type":"openai","api_key":"`+plainAPIKey+`","default_model_key":"mk-1","enabled":true,"models":[{"model_key":"mk-1","model_id":"openai/gpt-5.1","name":"GPT-5.1","enabled":true,"context_window":400000,"text_only":true}]}`)
			}
		}
		h := setupWith(t, rows)
		resp, err := h.do(t, fromAgentred, get(agentrewire.CtlKind_CTL_KIND_MODEL, modelID("prov-1", "mk-1")), false)
		require.NoError(t, err)
		assert.True(t, resp.GetGet().GetResource().GetModel().GetTextOnly())
	})

	t.Run("create forwards textOnly", func(t *testing.T) {
		h := setup(t)
		textOnly := true
		h.engine.EXPECT().CreateProviderModel(gomock.Any(), engine_svc.ModelWriteInput{
			UserID: userID, ProviderKey: "prov-1", ModelKey: "mk-new",
			ModelID: strp("deepseek/r1"), TextOnly: &textOnly,
		}).Return(&engine_svc.ProviderView{}, nil)

		resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_MODEL,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{
				ProviderId: 50, ModelId: "deepseek/r1", TextOnly: true,
			}}},
			Fields: []string{"providerId", "modelId", "textOnly"},
		}), false)
		require.NoError(t, err)
		assert.Equal(t, modelID("prov-1", "mk-new"), resp.GetWrite().GetId())
	})

	t.Run("update only textOnly calls UpdateProviderModel", func(t *testing.T) {
		h := setup(t)
		textOnly := true
		h.engine.EXPECT().UpdateProviderModel(gomock.Any(), engine_svc.ModelWriteInput{
			UserID: userID, ProviderKey: "prov-1", ModelKey: "mk-1", TextOnly: &textOnly,
		}).Return(&engine_svc.ProviderView{}, nil)

		resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_MODEL,
			Id: modelID("prov-1", "mk-1"),
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: &agentrewire.CtlModel{
				TextOnly: true,
			}}},
			Fields: []string{"textOnly"},
		}), false)
		require.NoError(t, err)
		require.Len(t, resp.GetWrite().GetChanges(), 1)
		fields := resp.GetWrite().GetChanges()[0].GetFields()
		require.Len(t, fields, 1)
		assert.Equal(t, "textOnly", fields[0].GetField())
		assert.Equal(t, "false", fields[0].GetBefore())
		assert.Equal(t, "true", fields[0].GetAfter())
	})
}

// 新建 engine 就是新建一份引擎配置。
func TestWrite_GivenEngineCreate_ThenEngineProfileIsCreated(t *testing.T) {
	h := setup(t)
	h.profiles.EXPECT().CreateEngineProfile(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error) {
			assert.Equal(t, userID, in.UserID)
			assert.Equal(t, strp("codex"), in.Type)
			assert.Equal(t, strp("codex-new"), in.Name)
			return &engine_svc.EngineProfileView{SyncID: "be-new"}, nil
		})
	h.objects.EXPECT().Find(gomock.Any(), userID, "be-new").Return(&sync_entity.SyncObject{ID: 77}, nil)

	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{Name: "codex-new", Type: "codex"}}},
		Fields:   []string{"name", "type"},
	}), false)
	require.NoError(t, err)
	assert.Equal(t, int64(77), resp.GetWrite().GetId())
}

func TestWrite_GivenEngineConfigPatch_ThenOnlyPatchedKeysChangeAndWholeConfigIsSent(t *testing.T) {
	h := setup(t)
	h.profiles.EXPECT().UpdateEngineProfile(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, in engine_svc.EngineProfileWriteInput) (*engine_svc.EngineProfileView, error) {
			assert.Equal(t, "be-1", in.SyncID)
			assert.Nil(t, in.Name, "没改的键不送")
			assert.JSONEq(t, `{"sandbox":"workspace","approval":"never"}`, string(in.Config))
			return &engine_svc.EngineProfileView{}, nil
		})

	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 40,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{ConfigJson: `{"approval":"never"}`}}},
		Fields:   []string{"configJson"},
	}), false)
	require.NoError(t, err)
	f := resp.GetWrite().GetChanges()[0].GetFields()
	require.Len(t, f, 1)
	assert.Equal(t, "config.approval", f[0].GetField())
}

// ---- 删除 ----

func TestWrite_GivenReferencedProvider_ThenDeleteNeedsForce(t *testing.T) {
	h := setup(t)
	del := &agentrewire.CtlWriteRequest{Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, Id: 50}
	_, err := h.do(t, fromAgentred, write(del), false)
	assert.Equal(t, http.StatusConflict, statusOf(t, err))

	h.engine.EXPECT().DeleteProvider(gomock.Any(), userID, "prov-1").Return(nil)
	del.Force = true
	_, err = h.do(t, fromAgentred, write(del), false)
	require.NoError(t, err)
}

func TestWrite_GivenDepartmentDeleteWithoutCascade_ThenChildrenMoveUpBeforeTombstone(t *testing.T) {
	h := setup(t)
	gomock.InOrder(
		h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindDepartment, SyncID: "dept-2", Fields: map[string]any{"parent_sync_id": ""},
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
		h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			// 顶层部门没有父部门可上移：它的 Agent 挂到系统 Agent 下（桌面端 department_svc 同口径），
			// 而不是成为既无部门也无上级的孤儿。
			UserID: userID, Kind: sync_entity.KindAgent, SyncID: "agent-1",
			Fields: map[string]any{"department_sync_id": "", "parent_agent_sync_id": "agent-sys"},
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
		h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindDepartment, SyncID: "dept-1",
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
	)
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, Id: 10,
	}), false)
	require.NoError(t, err)
}

func TestWrite_GivenCascadePreview_ThenNoteCountsTheSubtree(t *testing.T) {
	h := setup(t)
	resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, Id: 10, Cascade: true,
	}), true)
	require.NoError(t, err)
	assert.Equal(t, "also deletes 1 sub-department and 1 agent", resp.GetWrite().GetChanges()[0].GetNote())
}

// 级联附注的句式是 agentred 还原审批卡数量的约定（agentre 的 transcript/blocks
// .ParseCtlCascadeNote 用的就是下面这个正则）：0、1、多个都得对得上。
func TestWrite_GivenCascadePreview_ThenNoteMatchesAgentredParserForAnyCount(t *testing.T) {
	agentredParser := regexp.MustCompile(`^also deletes (\d+) sub-departments? and (\d+) agents?$`)
	rows := append(fixtureRows(),
		&sync_entity.SyncObject{ID: 12, Kind: sync_entity.KindDepartment, SyncID: "dept-3", Payload: `{"name":"运维","parent_sync_id":"dept-1"}`},
		&sync_entity.SyncObject{ID: 21, Kind: sync_entity.KindAgent, SyncID: "agent-2", Payload: `{"name":"Kai","department_sync_id":"dept-2"}`},
	)
	h := setupWith(t, rows)
	for id, want := range map[int64]string{
		10: "also deletes 2 sub-departments and 2 agents",
		11: "also deletes 0 sub-departments and 1 agent",
		12: "also deletes 0 sub-departments and 0 agents",
	} {
		resp, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, Id: id, Cascade: true,
		}), true)
		require.NoError(t, err)
		note := resp.GetWrite().GetChanges()[0].GetNote()
		assert.Equal(t, want, note)
		assert.Regexp(t, agentredParser, note)
	}
}

// 与桌面端 agent_svc 同口径：Agent 必须挂在一个部门上（或是某个 Agent 的下级）。create 不给
// 部门、update 把部门清成空，都在预览时就拒绝，审批卡不会出现，也不会写出一个在组织里
// 没有位置的 Agent。
func TestWrite_GivenAgentWithoutDepartment_ThenBadRequestInPreviewAndNoWrite(t *testing.T) {
	h := setup(t) // 写端口没有任何期望
	for _, preview := range []bool{true, false} {
		_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{Name: "Kai"}}},
			Fields:   []string{"name"},
		}), preview)
		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
		assert.Contains(t, err.Error(), "department")

		_, err = h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 20,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: &agentrewire.CtlAgent{}}},
			Fields:   []string{"departmentId"},
		}), preview)
		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
	}
}

// ---- server 路径上不支持的操作 ----

func TestWrite_GivenUnsupportedServerOps_ThenClearRejectionAndNoWrite(t *testing.T) {
	h := setup(t) // 写端口没有任何期望
	_, err := h.do(t, Caller{UserID: userID, DeviceID: desktopID}, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROJECT, Id: 60,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: &agentrewire.CtlProject{Path: "/Users/me/agentre"}}},
		Fields:   []string{"path"},
	}), false)
	assert.Equal(t, http.StatusUnprocessableEntity, statusOf(t, err))
	assert.Contains(t, err.Error(), "desktop")

}

func TestWrite_GivenReadOnlyField_ThenBadRequest(t *testing.T) {
	h := setup(t)
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_PROVIDER, Id: 50,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: &agentrewire.CtlProvider{Type: "x"}}},
		Fields:   []string{"type"},
	}), false)
	assert.Equal(t, http.StatusBadRequest, statusOf(t, err))
}

func TestWrite_GivenSubDepartmentDelete_ThenAgentsMoveToParentDepartment(t *testing.T) {
	rows := fixtureRows()
	rows = append(rows, &sync_entity.SyncObject{ID: 22, Kind: sync_entity.KindAgent, SyncID: "agent-2", Payload: `{"name":"Bo","department_sync_id":"dept-2"}`})
	h := setupWith(t, rows)
	gomock.InOrder(
		h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindAgent, SyncID: "agent-2", Fields: map[string]any{"department_sync_id": "dept-1"},
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
		h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindDepartment, SyncID: "dept-2",
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
	)
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, Id: 11,
	}), false)
	require.NoError(t, err)
}

// ---- 部门环路 ----

func moveDepartment(id, parent int64) *agentrewire.CtlRequest {
	return write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_DEPARTMENT, Id: id,
		Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: &agentrewire.CtlDepartment{ParentId: parent}}},
		Fields:   []string{"parentId"},
	})
}

func TestWrite_GivenDepartmentMovedUnderItsOwnDescendant_ThenBadRequestAndNoWrite(t *testing.T) {
	rows := fixtureRows()
	rows = append(rows, &sync_entity.SyncObject{ID: 12, Kind: sync_entity.KindDepartment, SyncID: "dept-3", Payload: `{"name":"基础","parent_sync_id":"dept-2"}`})
	h := setupWith(t, rows) // 写端口没有任何期望：被调用即失败

	for name, parent := range map[string]int64{"self": 10, "child": 11, "grandchild": 12} {
		_, err := h.do(t, fromAgentred, moveDepartment(10, parent), false)
		require.Error(t, err, name)
		assert.Equal(t, http.StatusBadRequest, statusOf(t, err), name)
		assert.Contains(t, err.Error(), "研发部", name)
	}
}

func TestWrite_GivenDepartmentMovedUnderUnrelatedDepartment_ThenParentIsWritten(t *testing.T) {
	rows := fixtureRows()
	rows = append(rows, &sync_entity.SyncObject{ID: 13, Kind: sync_entity.KindDepartment, SyncID: "dept-4", Payload: `{"name":"销售"}`})
	h := setupWith(t, rows)
	h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
		UserID: userID, Kind: sync_entity.KindDepartment, SyncID: "dept-2", Fields: map[string]any{"parent_sync_id": "dept-4"},
	}).Return(&workspace_svc.OrgWriteResult{}, nil)

	_, err := h.do(t, fromAgentred, moveDepartment(11, 13), false)
	require.NoError(t, err)
}

// ---- Agent 删除的连带效果 ----

// leadAndReports 在 fixture 上加两处引用 agent-1 的地方：它是 dept-1 的负责人，agent-3
// 是它的下级。
func leadAndReports() []*sync_entity.SyncObject {
	rows := fixtureRows()
	rows[0].Payload = `{"name":"研发部","lead_agent_sync_id":"agent-1"}`
	return append(rows, &sync_entity.SyncObject{ID: 23, Kind: sync_entity.KindAgent, SyncID: "agent-3", Payload: `{"name":"Kai","parent_agent_sync_id":"agent-1"}`})
}

func TestWrite_GivenAgentDelete_ThenLeadIsClearedAndReportsMoveUpBeforeTombstone(t *testing.T) {
	h := setupWith(t, leadAndReports())
	gomock.InOrder(
		h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindDepartment, SyncID: "dept-1", Fields: map[string]any{"lead_agent_sync_id": ""},
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
		// 下级接替它的位置：它在哪个部门、上级是谁，下级就挂到哪里（桌面端 agent_svc.Delete 同口径）。
		h.org.EXPECT().UpdateOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindAgent, SyncID: "agent-3",
			Fields: map[string]any{"department_sync_id": "dept-1", "parent_agent_sync_id": ""},
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
		h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
			UserID: userID, Kind: sync_entity.KindAgent, SyncID: "agent-1",
		}).Return(&workspace_svc.OrgWriteResult{}, nil),
	)
	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 20,
	}), false)
	require.NoError(t, err)
}

func TestWrite_GivenSystemAgentDelete_ThenServiceRefusalPassesThroughAndNothingElseIsTouched(t *testing.T) {
	rows := leadAndReports()
	rows[0].Payload = `{"name":"研发部","lead_agent_sync_id":"agent-sys"}`
	rows = append(rows, &sync_entity.SyncObject{ID: 24, Kind: sync_entity.KindAgent, SyncID: "agent-4", Payload: `{"name":"Lu","parent_agent_sync_id":"agent-sys"}`})
	h := setupWith(t, rows)
	refusal := errors.New("the system agent cannot be deleted or moved")
	h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
		UserID: userID, Kind: sync_entity.KindAgent, SyncID: "agent-sys",
	}).Return(nil, refusal) // 没有 UpdateOrgObject 期望：连带改写一条都不能先落

	_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
		Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_AGENT, Id: 19,
	}), false)
	assert.ErrorIs(t, err, refusal)
}

// ---- 项目删除 ----

func withSubProject() []*sync_entity.SyncObject {
	return append(fixtureRows(), &sync_entity.SyncObject{ID: 63, Kind: sync_entity.KindProject, SyncID: "proj-2", Payload: `{"name":"web","parent_sync_id":"proj-1"}`})
}

func deleteProject(id int64) *agentrewire.CtlRequest {
	return write(&agentrewire.CtlWriteRequest{Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_PROJECT, Id: id})
}

func TestWrite_GivenProjectWithSubProjects_ThenDeleteIsRefusedInPreviewAndWrite(t *testing.T) {
	h := setupWith(t, withSubProject()) // 写端口没有任何期望：不能静默删掉整棵子树
	for _, preview := range []bool{true, false} {
		_, err := h.do(t, fromAgentred, deleteProject(60), preview)
		require.Error(t, err)
		assert.Equal(t, http.StatusConflict, statusOf(t, err))
		assert.Equal(t, `project "agentre" has sub-projects; delete or move them first`, err.Error())
	}
}

func TestWrite_GivenLeafProject_ThenDeleteGoesThrough(t *testing.T) {
	h := setupWith(t, withSubProject())
	h.org.EXPECT().DeleteOrgObject(gomock.Any(), workspace_svc.OrgWriteInput{
		UserID: userID, Kind: sync_entity.KindProject, SyncID: "proj-2",
	}).Return(&workspace_svc.OrgWriteResult{}, nil)
	_, err := h.do(t, fromAgentred, deleteProject(63), false)
	require.NoError(t, err)
}

// ---- CLI 路径覆盖不在本 spec 内 ----

// 实测：agentred 会话里 `agrctl create engine --type openclaw`（没给 --config）经 server
// 建出了网关地址为空的行，桌面端永远收不下它。网关地址与桌面端同一规则，在预览（审批卡
// 出现之前）就拒绝，写端口一次都不碰；拒绝带着说明原因的专属码。
func TestWrite_GivenOpenClawEngineWithInvalidGateway_ThenRejectedInPreviewAndNoWrite(t *testing.T) {
	rows := append(fixtureRows(), &sync_entity.SyncObject{
		ID: 43, Kind: syncwire.KindEngineProfile, SyncID: "be-3",
		Payload: `{"name":"claw-red","type":"openclaw","config":{"openclawGatewayUrl":"ws://127.0.0.1:18789","openclawSessionMode":"per-agentre-session"}}`,
	})
	h := setupWith(t, rows) // 写端口没有任何期望
	cases := []struct {
		name string
		req  *agentrewire.CtlWriteRequest
		code int
	}{
		{"create without config", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				Name: "claw-self", Type: "openclaw",
			}}},
			Fields: []string{"name", "type"},
		}, code.EngineOpenClawGatewayURLRequired},
		{"create with plaintext remote gateway", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				Name: "claw-self", Type: "openclaw", ConfigJson: `{"openclawGatewayUrl":"ws://gateway.example.com:18789"}`,
			}}},
			Fields: []string{"name", "type", "configJson"},
		}, code.EngineOpenClawGatewayURLPlaintextRemote},
		{"update patching in a credentialed gateway", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 43,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				ConfigJson: `{"openclawGatewayUrl":"wss://gateway.example.com/?token=secret"}`,
			}}},
			Fields: []string{"configJson"},
		}, code.EngineOpenClawGatewayURLCredentials},
		{"create bound to a provider", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_CREATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				Name: "claw-self", Type: "openclaw", ProviderId: 50,
				ConfigJson: `{"openclawGatewayUrl":"ws://127.0.0.1:18789"}`,
			}}},
			Fields: []string{"name", "type", "providerId", "configJson"},
		}, code.EngineOpenClawProviderModelNotAllowed},
		{"update adding env", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 43,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				Env: map[string]string{"TOKEN": "secret"},
			}}},
			Fields: []string{"env"},
		}, code.EngineOpenClawEnvNotAllowed},
		{"update setting reasoning effort", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 43,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				ReasoningEffort: "high",
			}}},
			Fields: []string{"reasoningEffort"},
		}, code.EngineOpenClawReasoningEffortNotAllowed},
		{"update patching in a sandbox", &agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_UPDATE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 43,
			Resource: &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: &agentrewire.CtlEngine{
				ConfigJson: `{"sandbox":"workspace-write"}`,
			}}},
			Fields: []string{"configJson"},
		}, code.EngineOpenClawCLISettingsNotAllowed},
	}
	for _, tc := range cases {
		for _, preview := range []bool{true, false} {
			_, err := h.do(t, fromAgentred, write(tc.req), preview)
			require.Error(t, err, tc.name)
			var he *httputils.Error
			require.True(t, errors.As(err, &he), "%s: want *httputils.Error, got %v", tc.name, err)
			assert.Equal(t, http.StatusBadRequest, he.Status, tc.name)
			assert.Equal(t, tc.code, he.Code, tc.name)
			assert.NotEmpty(t, he.Msg, tc.name)
			assert.NotContains(t, he.Msg, "secret", tc.name)
			// 与桌面端 ctl 同一口径：网关地址被拒时点名 agrctl 该改的 --config 字段。
			gatewayURLReject := tc.code >= code.EngineOpenClawGatewayURLRequired && tc.code <= code.EngineOpenClawGatewayURLPlaintextRemote
			assert.Equal(t, gatewayURLReject, strings.Contains(he.Msg, "(--config openclawGatewayUrl)"), "%s: %s", tc.name, he.Msg)
		}
	}
}

// 已经落在 server 上、桌面端收不下的坏行（网关为空、还绑着供应商）仍然删得掉：删除不做
// config 校验，否则用户没有任何办法清掉它。
func TestWrite_GivenInvalidOpenClawEngineRow_ThenDeleteStillGoesThrough(t *testing.T) {
	rows := append(fixtureRows(), &sync_entity.SyncObject{
		ID: 43, Kind: syncwire.KindEngineProfile, SyncID: "be-3",
		Payload: `{"name":"claw-self","type":"openclaw","provider_key":"prov-1","env_json":"","config":{}}`,
	})
	h := setupWith(t, rows)
	h.profiles.EXPECT().DeleteEngineProfile(gomock.Any(), userID, "be-3").Return(&engine_svc.EngineProfileReferences{}, nil)
	for _, preview := range []bool{true, false} {
		_, err := h.do(t, fromAgentred, write(&agentrewire.CtlWriteRequest{
			Op: agentrewire.CtlOp_CTL_OP_DELETE, Kind: agentrewire.CtlKind_CTL_KIND_ENGINE, Id: 43,
		}), preview)
		require.NoError(t, err)
	}
}

// 模型文档同时给出「实际会用的长度」：填过的就是填的数，留空的从模型资料查。
func TestList_GivenModels_ThenEffectiveContextWindowIsFilledOrFromCatalogue(t *testing.T) {
	mock := mock_model_catalog_svc.NewMockModelCatalogSvc(gomock.NewController(t))
	mock.EXPECT().Current(gomock.Any()).Return(usagekit.Catalog{Models: []usagekit.ModelEntry{
		{Name: "openai/gpt-5.1", ContextLength: 123000}, {Name: "glm-5.4", ContextLength: 600000},
	}}, nil).AnyTimes()
	useCatalog(t, mock)
	h := setupWith(t, append(fixtureRows(), &sync_entity.SyncObject{
		ID: 9001, UserID: userID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-follow",
		Payload: `{"name":"F","type":"anthropic","models":[{"model_key":"f","model_id":"glm-5.4","name":"F","enabled":true}]}`,
	}))

	resp, err := h.do(t, fromAgentred, list(agentrewire.CtlKind_CTL_KIND_MODEL), false)

	require.NoError(t, err)
	byModel := map[string]*agentrewire.CtlModel{}
	for _, item := range resp.GetList().GetItems() {
		byModel[item.GetModel().GetModelId()] = item.GetModel()
	}
	assert.EqualValues(t, 400000, byModel["openai/gpt-5.1"].GetEffectiveContextWindow(), "填过的优先")
	assert.EqualValues(t, 0, byModel["glm-5.4"].GetContextWindow())
	assert.EqualValues(t, 600000, byModel["glm-5.4"].GetEffectiveContextWindow())
}
