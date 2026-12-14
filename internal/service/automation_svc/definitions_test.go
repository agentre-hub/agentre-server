package automation_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type definitionFixture struct {
	ctx     context.Context
	objects *mock_sync_repo.MockSyncObjectRepo
	states  *mock_sync_repo.MockSyncStateRepo
	devices *mock_device_repo.MockDeviceRepo
	svc     *definitionSvc
}

func setupDefinitionTest(t *testing.T) *definitionFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &definitionFixture{
		objects: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		states:  mock_sync_repo.NewMockSyncStateRepo(ctrl),
		devices: mock_device_repo.NewMockDeviceRepo(ctrl),
	}
	sync_repo.RegisterSyncObject(f.objects)
	sync_repo.RegisterSyncState(f.states)
	device_repo.RegisterDevice(f.devices)
	f.states.EXPECT().LockAccountSeq(gomock.Any(), testUserID).Return(nil).AnyTimes()
	ctx, _ := hubtest.TxDatabase(t)
	t.Cleanup(func() {
		sync_repo.RegisterSyncObject(nil)
		sync_repo.RegisterSyncState(nil)
		device_repo.RegisterDevice(nil)
	})
	f.ctx = ctx
	f.svc = &definitionSvc{now: func() int64 { return testNowMs }}
	return f
}

func definitionFields() map[string]any {
	return map[string]any{
		"name": "daily review", "enabled": true,
		"execution_device_fingerprint": executionFingerprint,
		"schedule_enabled":             true, "schedule_cron": "0 9 * * 1-5", "schedule_timezone": "Asia/Shanghai",
		"webhook_enabled": false, "source_enabled": true, "source_interpreter": "bash",
		"source_script": "echo hi", "source_env": []any{
			map[string]any{"key": "BRANCH", "value": "main", "secret": false},
			map[string]any{"key": "TOKEN", "value": "", "secret": true},
		},
		"project_sync_id": "", "agent_sync_id": "agent-1", "engine_profile_sync_id": "",
		"session_device_fingerprint": "", "llm_provider_key": "", "llm_model_key": "",
		"permission_mode": "", "prompt": "review {{items}}",
	}
}

func definitionRow(syncID, name string) *sync_entity.SyncObject {
	payload, _ := json.Marshal(syncwire.AutomationPayload{
		Name: name, Enabled: true, ExecutionDeviceFingerprint: executionFingerprint,
		ScheduleEnabled: true, ScheduleCron: "0 9 * * 1-5", ScheduleTimezone: "Asia/Shanghai",
		SourceEnabled: false, SourceInterpreter: "bash", Prompt: "review",
		AgentSyncID: "agent-1",
	})
	return &sync_entity.SyncObject{ID: 1, UserID: testUserID, Kind: sync_entity.KindAutomation, SyncID: syncID, Payload: string(payload)}
}

func (f *definitionFixture) expectRefRows(rows ...*sync_entity.SyncObject) {
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).Return(rows, nil).AnyTimes()
}

func (f *definitionFixture) expectRefDevices(devices map[string]*device_entity.Device) {
	f.devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, fingerprint string) (*device_entity.Device, error) {
			return devices[fingerprint], nil
		}).AnyTimes()
}

func desktopDevice(fingerprint string) *device_entity.Device {
	return &device_entity.Device{
		ID: testDeviceID, UserID: testUserID, Kind: device_entity.KindDesktop,
		Fingerprint: fingerprint, Status: consts.ACTIVE,
	}
}

func (f *definitionFixture) expectValidationRefs(rows ...*sync_entity.SyncObject) {
	agent := &sync_entity.SyncObject{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"Eva"}`}
	f.expectRefRows(append(rows, agent)...)
	f.expectRefDevices(map[string]*device_entity.Device{
		executionFingerprint: desktopDevice(executionFingerprint),
	})
}

func requireDefinitionError(t *testing.T, err error, status, bizCode int, contains string) {
	t.Helper()
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, status, he.Status)
	assert.Equal(t, bizCode, he.Code)
	if contains != "" {
		assert.Contains(t, he.Msg, contains)
	}
}

// Given 一份完整的定义 When 创建 Then 落一行停用不了的自动化、执行设备与引用都在载荷里，
// 并交回新建那一行的标识与版本号。
func TestDefinitionCreate_GivenAValidDraft_ThenPayloadDefaultsAndRowCreated(t *testing.T) {
	f := setupDefinitionTest(t)
	f.expectValidationRefs()
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(31), nil)
	var saved *sync_entity.SyncObject
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		row.ID = 77
		return nil
	})

	res, err := f.svc.Create(f.ctx, testUserID, definitionFields())
	require.NoError(t, err)
	require.NotNil(t, saved)
	assert.Equal(t, int64(77), res.ID)
	assert.Equal(t, int64(31), res.Version)
	assert.Equal(t, sync_entity.KindAutomation, saved.Kind)
	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
	assert.Equal(t, "daily review", p.Name)
	assert.Equal(t, executionFingerprint, p.ExecutionDeviceFingerprint)
	assert.Equal(t, "agent-1", p.AgentSyncID)
	assert.Equal(t, "bash", p.SourceInterpreter)
	assert.Len(t, p.SourceEnv, 2)
	assert.Equal(t, "main", p.SourceEnv[0].Value)
	assert.Equal(t, "", p.SourceEnv[1].Value, "secret 的值不落库")
	assert.True(t, p.SourceEnv[1].Secret)
}

// Given 密钥环境变量带着值 When 创建或更新 Then 拒绝，消息指出去执行设备上填，且一个字节都不落库。
func TestDefinitionWrite_GivenASecretValue_ThenRefusedBeforeAnyWrite(t *testing.T) {
	fields := definitionFields()
	fields["source_env"] = []any{map[string]any{"key": "TOKEN", "value": "s3cr3t", "secret": true}}

	t.Run("create", func(t *testing.T) {
		f := setupDefinitionTest(t)
		_, err := f.svc.Create(f.ctx, testUserID, fields)
		requireDefinitionError(t, err, http.StatusUnprocessableEntity, code.AutomationSecretValueRefused, "执行设备")
		assert.NotContains(t, err.Error(), "s3cr3t")
	})
	t.Run("update", func(t *testing.T) {
		f := setupDefinitionTest(t)
		f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(definitionRow(automationSyncID, "daily review"), nil)
		_, err := f.svc.Update(f.ctx, testUserID, automationSyncID, fields)
		requireDefinitionError(t, err, http.StatusUnprocessableEntity, code.AutomationSecretValueRefused, "执行设备")
		assert.NotContains(t, err.Error(), "s3cr3t")
	})
}

// Given 名称与另一条自动化重名 When 保存 Then 422，且不落库。
func TestDefinitionCreate_GivenADuplicateName_ThenRejected(t *testing.T) {
	f := setupDefinitionTest(t)
	f.expectValidationRefs(definitionRow("a-other", "daily review"))
	_, err := f.svc.Create(f.ctx, testUserID, definitionFields())
	requireDefinitionError(t, err, http.StatusUnprocessableEntity, code.AutomationNameDuplicated, "名称")
}

// Given 只改名称 When 更新 Then 在同一事务里带锁读出原载荷、只合并这一个键，其余字段原样留下。
func TestDefinitionUpdate_GivenOneField_ThenTheRestOfThePayloadSurvives(t *testing.T) {
	f := setupDefinitionTest(t)
	current := definitionRow(automationSyncID, "daily review")
	f.expectValidationRefs(current)
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(current, nil)
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(32), nil)
	var saved *sync_entity.SyncObject
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
		saved = row
		return nil
	})

	_, err := f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"name": "renamed"})
	require.NoError(t, err)
	require.NotNil(t, saved)
	var p syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
	assert.Equal(t, "renamed", p.Name)
	assert.Equal(t, "review", p.Prompt, "没提到的字段原样留下")
	assert.Equal(t, "agent-1", p.AgentSyncID)
}

// Given 一条自动化 When 删除 Then 落墓碑而不是物理删除；When 启停 Then 只改 enabled。
func TestDefinitionDeleteAndToggle(t *testing.T) {
	t.Run("delete", func(t *testing.T) {
		f := setupDefinitionTest(t)
		current := definitionRow(automationSyncID, "daily review")
		f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(current, nil)
		f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(33), nil)
		f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
			assert.Greater(t, row.DeletedAt, int64(0))
			return nil
		})
		_, err := f.svc.Delete(f.ctx, testUserID, automationSyncID)
		require.NoError(t, err)
	})
	t.Run("toggle", func(t *testing.T) {
		f := setupDefinitionTest(t)
		current := definitionRow(automationSyncID, "daily review")
		f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).Return(current, nil)
		f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(34), nil)
		var saved *sync_entity.SyncObject
		f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
			saved = row
			return nil
		})
		_, err := f.svc.SetEnabled(f.ctx, testUserID, automationSyncID, false)
		require.NoError(t, err)
		var p syncwire.AutomationPayload
		require.NoError(t, json.Unmarshal([]byte(saved.Payload), &p))
		assert.False(t, p.Enabled)
	})
}

// Given 另一账号的同名自动化 When 读列表 Then 只看见本账号那一行；读不存在的同步标识是 404。
func TestDefinitionRead_IsScopedByAccount(t *testing.T) {
	f := setupDefinitionTest(t)
	rows := []*sync_entity.SyncObject{definitionRow("a-1", "mine")}
	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, []string{sync_entity.KindAutomation}).Return(rows, nil)
	items, err := f.svc.List(f.ctx, testUserID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "mine", items[0].Name)

	f.objects.EXPECT().Find(gomock.Any(), testUserID, "a-other").Return(nil, nil)
	_, err = f.svc.Get(f.ctx, testUserID, "a-other")
	requireDefinitionError(t, err, http.StatusNotFound, code.NotFound, "")
}

var _ = orgwrite.ServerOriginFingerprint
