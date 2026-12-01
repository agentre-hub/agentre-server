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
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// ── 供应商「谁能连到」（规格 2026-11-25 决策 14、凭据 › agentred：按需租用）──────────────
//
// 控制台读写同一份 llm_provider 载荷里的 reach。收窄时已经发出的租约随之
// 作废（判据 ProviderLeaseRevocation，与桌面端同步上行同一份）；列表里只能是本账号存活的
// 桌面端或 agentred——cli、web、已移除或别人的设备一律 400，不落库。

func reachPtr(mode string, devices ...string) *syncwire.LLMProviderReach {
	return &syncwire.LLMProviderReach{Mode: mode, Devices: devices}
}

func storedReach(t *testing.T, payload string) syncwire.LLMProviderReach {
	t.Helper()
	var p syncwire.LLMProviderPayload
	require.NoError(t, json.Unmarshal([]byte(payload), &p))
	return p.Reach
}

// expectReachUpdate 备好一行存着的供应商（明文 plain，密封后入库），返回落库的那一行。
func expectReachUpdate(t *testing.T, plain string) (context.Context, *frameRecorder, **sync_entity.SyncObject) {
	t.Helper()
	prefDevices(t)
	objects, states := providerMocks(t)
	objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "anthropic-main").Return(&sync_entity.SyncObject{
		ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
		Payload: sealedFor(t, 7, "anthropic-main", plain),
	}, nil)
	saved := new(*sync_entity.SyncObject)
	captureProviderSave(objects, states, saved)
	ctx, txLog := hubtest.TxDatabase(t)
	return ctx, recordFrames(t, txLog), saved
}

func openedPayload(t *testing.T, row *sync_entity.SyncObject) string {
	t.Helper()
	plain, err := openProviderPayload(context.Background(), 7, row)
	require.NoError(t, err)
	return plain
}

func TestUpdateProvider_GivenReachNarrowedFromAnyToDevices_ThenStoresItAndRevokesEveryDeviceAfterCommit(t *testing.T) {
	ctx, rec, saved := expectReachUpdate(t, storedProviderPlain)

	view, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Reach: reachPtr("devices", "fp-mac"),
	})

	require.NoError(t, err)
	assert.Equal(t, *reachPtr("devices", "fp-mac"), storedReach(t, openedPayload(t, *saved)))
	assert.Equal(t, *reachPtr("devices", "fp-mac"), view.Reach)
	assert.Equal(t, []recordedFrame{revokedProvider("anthropic-main", "[BEGIN COMMIT]")}, rec.revocations())
}

func TestUpdateProvider_GivenADeviceDroppedFromTheReachList_ThenRevokesOnlyThatDevice(t *testing.T) {
	plain := `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old","models":[],"reach":{"mode":"devices","devices":["fp-mac","fp-box"]}}`
	ctx, rec, _ := expectReachUpdate(t, plain)

	_, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Reach: reachPtr("devices", "fp-mac"),
	})

	require.NoError(t, err)
	assert.Equal(t, []recordedFrame{{
		frame: accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: []string{"fp-box"}, ProviderKeys: []string{"anthropic-main"}},
		tx:    "[BEGIN COMMIT]",
	}}, rec.revocations())
}

func TestUpdateProvider_GivenReachWidenedToAny_ThenStoresAnyWithoutDevicesAndRevokesNothing(t *testing.T) {
	plain := `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old","models":[],"reach":{"mode":"devices","devices":["fp-mac"]}}`
	ctx, rec, saved := expectReachUpdate(t, plain)

	_, err := New().UpdateProvider(ctx, ProviderWriteInput{
		UserID: 7, ProviderKey: "anthropic-main", Reach: reachPtr("any", "fp-mac"),
	})

	require.NoError(t, err)
	assert.Equal(t, *reachPtr("any"), storedReach(t, openedPayload(t, *saved)))
	assert.Empty(t, rec.revocations())
}

func TestUpdateProvider_GivenReachOmitted_ThenKeepsTheStoredReach(t *testing.T) {
	plain := `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-old","models":[],"reach":{"mode":"devices","devices":["fp-mac"]}}`
	ctx, _, saved := expectReachUpdate(t, plain)

	view, err := New().UpdateProvider(ctx, ProviderWriteInput{UserID: 7, ProviderKey: "anthropic-main", Name: stringPtr("A2")})

	require.NoError(t, err)
	assert.Equal(t, *reachPtr("devices", "fp-mac"), storedReach(t, openedPayload(t, *saved)))
	assert.Equal(t, *reachPtr("devices", "fp-mac"), view.Reach)
}

func TestUpdateProvider_GivenAnInvalidReach_ThenRejectsWithoutWriting(t *testing.T) {
	cases := map[string]*syncwire.LLMProviderReach{
		"unknown mode":         reachPtr("some"),
		"cli device":           reachPtr("devices", "fp-cli"),
		"removed device":       reachPtr("devices", "fp-gone"),
		"another account's fp": reachPtr("devices", "fp-elsewhere"),
		"duplicate":            reachPtr("devices", "fp-mac", "fp-mac"),
	}
	for name, reach := range cases {
		t.Run(name, func(t *testing.T) {
			prefDevices(t)
			providerMocks(t) // 没有任何 FindForUpdate / Save 期望：校验在写入事务之前

			_, err := New().UpdateProvider(context.Background(), ProviderWriteInput{
				UserID: 7, ProviderKey: "anthropic-main", Reach: reach,
			})

			require.Error(t, err)
		})
	}
}

// 没填「谁能连到」的新供应商是任何设备，存的是明确的 any：空模式是坏数据，没有一台设备连得到。
func TestCreateProvider_GivenNoReach_ThenStoresAnyDevice(t *testing.T) {
	objects, states := providerMocks(t)
	saved := new(*sync_entity.SyncObject)
	captureProviderSave(objects, states, saved)
	ctx, _ := hubtest.TxDatabase(t)

	view, err := New().CreateProvider(ctx, ProviderWriteInput{
		UserID: 7, Name: stringPtr("A"), Type: stringPtr("anthropic"), APIKey: stringPtr("sk-secret"),
	})

	require.NoError(t, err)
	plain := openedPayload(t, *saved)
	require.NoError(t, syncwire.RequirePayloadFields(sync_entity.KindLLMProvider, []byte(plain)))
	assert.Equal(t, *reachPtr("any"), storedReach(t, plain))
	assert.Equal(t, *reachPtr("any"), view.Reach)
}

func TestListProviders_ThenCarriesTheStoredReach(t *testing.T) {
	objects, _ := providerMocks(t)
	objects.EXPECT().ListByKinds(gomock.Any(), int64(7), []string{sync_entity.KindLLMProvider}).Return([]*sync_entity.SyncObject{
		{ID: 1, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "p-any", Payload: sealedFor(t, 7, "p-any", storedProviderPlain)},
		{ID: 2, UserID: 7, Kind: sync_entity.KindLLMProvider, SyncID: "p-some", Payload: sealedFor(t, 7, "p-some",
			`{"name":"B","type":"openai","api_key":"sk-b","models":[],"reach":{"mode":"devices","devices":["fp-box"]}}`)},
	}, nil)

	got, err := New().ListProviders(context.Background(), 7)

	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, *reachPtr("any"), got[0].Reach)
	assert.Equal(t, *reachPtr("devices", "fp-box"), got[1].Reach)
}
