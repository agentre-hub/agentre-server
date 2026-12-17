package automation_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
)

// Given 控制台把 Webhook 开关打开、再关掉 When 查看地址与公开入口 Then 开关一开就能拿到地址，
// 关掉后入口 404，但地址那一行还在；重新打开还是同一个地址。
func TestDefinitionUpdate_GivenWebhookSwitch_ThenAddressOpensAndSurvivesOff(t *testing.T) {
	f := setupDefinitionTest(t)
	ctrl := gomock.NewController(t)
	hooks := mock_automation_repo.NewMockWebhookRepo(ctrl)
	automation_repo.RegisterWebhook(hooks)
	keys, err := providerkey.ParseKeys(testEncryptionKey)
	require.NoError(t, err)
	SetWebhookConfig(WebhookConfig{
		PublicURL: testWebhookURL,
		Cipher:    keys.Cipher(providerkey.PurposeAutomationWebhook),
	})
	t.Cleanup(func() {
		SetWebhookConfig(WebhookConfig{})
		automation_repo.RegisterWebhook(nil)
	})
	webhooks := newWebhookSvc(func() int64 { return testNowMs }, func() (string, error) {
		return testHookToken, nil
	})

	current := definitionRow(automationSyncID, "daily review")
	var payload syncwire.AutomationPayload
	require.NoError(t, json.Unmarshal([]byte(current.Payload), &payload))
	payload.WebhookEnabled = false
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	current.Payload = string(raw)

	f.objects.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).
		DoAndReturn(func(context.Context, int64, []string) ([]*sync_entity.SyncObject, error) {
			return []*sync_entity.SyncObject{current}, nil
		}).AnyTimes()
	f.objects.EXPECT().FindForUpdate(gomock.Any(), testUserID, automationSyncID).
		DoAndReturn(func(context.Context, int64, string) (*sync_entity.SyncObject, error) {
			return current, nil
		}).AnyTimes()
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		DoAndReturn(func(context.Context, int64, string) (*sync_entity.SyncObject, error) {
			return current, nil
		}).AnyTimes()
	f.objects.EXPECT().Save(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, row *sync_entity.SyncObject) error {
			current = row
			return nil
		}).AnyTimes()
	f.states.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(51), nil).AnyTimes()

	_, err = f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"webhook_enabled": true})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(current.Payload), &payload))
	assert.True(t, payload.WebhookEnabled)

	var created *automation_entity.Webhook
	hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)
	hooks.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, row *automation_entity.Webhook) error {
			created = row
			return nil
		})
	opened, err := webhooks.Open(f.ctx, OpenWebhookInput{UserID: testUserID, AutomationSyncID: automationSyncID})
	require.NoError(t, err)
	require.NotNil(t, created)
	require.NotEmpty(t, opened.URL)

	_, err = f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"webhook_enabled": false})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(current.Payload), &payload))
	assert.False(t, payload.WebhookEnabled)

	hooks.EXPECT().FindByDigest(gomock.Any(), automation_entity.WebhookTokenDigest(testHookToken)).
		Return(created, nil)
	_, err = webhooks.Ingest(f.ctx, IngestHookInput{Token: testHookToken})
	require.ErrorIs(t, err, ErrHookNotFound)
	require.NotNil(t, created, "关掉开关不删地址那一行")

	_, err = f.svc.Update(f.ctx, testUserID, automationSyncID, map[string]any{"webhook_enabled": true})
	require.NoError(t, err)
	hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(created, nil)
	reopened, err := webhooks.Open(f.ctx, OpenWebhookInput{UserID: testUserID, AutomationSyncID: automationSyncID})
	require.NoError(t, err)
	assert.Equal(t, opened.URL, reopened.URL)
}
