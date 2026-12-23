package sync_svc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 自定义单价的上行（规格 2026-12-22-token-usage「单价」）：账号内自然键由服务端从载荷算出，
// 不合法的单条拒收，同一个键最后一次为准，删除是墓碑。

func priceItem(syncID, payload string) PushItem {
	return PushItem{
		Kind: syncwire.KindModelPrice, SyncID: syncID, UpdatedAt: testNow,
		ScopeSyncID: "client-supplied", AgentredFingerprint: "client-fp", Payload: []byte(payload),
	}
}

const relayPrice = `{"provider_key":" relay ","name":"Anthropic/Claude-Opus-5-20261001","input":1.5,"output":7}`

// 整理后的键：供应商去首尾空白，名字按 usagekit.Normalize。
var relayPriceKey = syncwire.ModelPriceKey("relay", "claude-opus-5")

func TestPush_GivenModelPrice_ThenTheServerDerivesTheNaturalKeyAndMergesOnIt(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m)
	expectFindLiveByNaturalKeys(m, &sync_entity.SyncObject{
		ID: 55, UserID: testUserID, Kind: syncwire.KindModelPrice, SyncID: "mp-A",
		ScopeSyncID: relayPriceKey, Version: 4, OriginFingerprint: "fp-9",
	})
	gomock.InOrder(
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil),
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(9), nil),
	)
	tombstone := m.object.EXPECT().Tombstone(gomock.Any(), int64(55), int64(8), testNow).Return(int64(1), nil)
	var saved []*sync_entity.SyncObject
	captureCreateBatch(m, &saved).After(tombstone)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{priceItem("mp-B", relayPrice)}})

	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, relayPriceKey, saved[0].ScopeSyncID, "不采信上行带来的键")
	assert.Empty(t, saved[0].AgentredFingerprint)
	assert.Equal(t, int64(9), saved[0].Version)
	assert.Equal(t, "mp-A", out.Results[0].MergedSyncID)
}

func TestPush_GivenInvalidModelPrice_ThenOnlyThatItemIsRejected(t *testing.T) {
	for name, payload := range map[string]string{
		"缺输入":         `{"provider_key":"p","name":"m","output":1}`,
		"缺输出":         `{"provider_key":"p","name":"m","input":1}`,
		"负数":          `{"provider_key":"p","name":"m","input":-1,"output":1}`,
		"超过一万":        `{"provider_key":"p","name":"m","input":1,"output":10000.5}`,
		"缓存格超过一万":     `{"provider_key":"p","name":"m","input":1,"output":1,"cache_read":10001}`,
		"不是数字":        `{"provider_key":"p","name":"m","input":"1","output":1}`,
		"没有 provider": `{"name":"m","input":1,"output":1}`,
		"空名字":         `{"provider_key":"p","name":"  ","input":1,"output":1}`,
		"系列太宽":        `{"provider_key":"p","name":"*a","input":1,"output":1}`,
		"系列永远匹配不到":    `{"provider_key":"p","name":"gpt*-20261001","input":1,"output":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)
			expectFindMany(m)
			expectFindLiveByNaturalKeys(m)
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)
			var saved []*sync_entity.SyncObject
			captureCreateBatch(m, &saved)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{priceItem("mp-bad", payload), priceItem("mp-ok", relayPrice)}})

			require.NoError(t, err)
			assert.Equal(t, PushStatusRejected, out.Results[0].Status)
			assert.Equal(t, PushRejectReasonPayload, out.Results[0].Reason)
			assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
			require.Len(t, saved, 1)
			assert.Equal(t, "mp-ok", saved[0].SyncID)
		})
	}
}

// 恢复官方价：墓碑不带正文也受理；此后旧设备对那一行的写入不复活它。
func TestPush_GivenModelPriceDeleted_ThenAStaleWriteDoesNotReviveIt(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 11, UserID: testUserID, Kind: syncwire.KindModelPrice, SyncID: "mp-A",
		ScopeSyncID: relayPriceKey, Version: 9, DeletedAt: testNow - 1000,
	})
	expectFindLiveByNaturalKeys(m)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{priceItem("mp-A", relayPrice)}})

	require.NoError(t, err)
	assert.Equal(t, PushStatusRejected, out.Results[0].Status)
	assert.Equal(t, PushRejectReasonDeleted, out.Results[0].Reason)
}

func TestPush_GivenModelPriceTombstone_ThenItIsSavedWithoutANaturalKey(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 11, UserID: testUserID, Kind: syncwire.KindModelPrice, SyncID: "mp-A",
		ScopeSyncID: relayPriceKey, Version: 9,
	})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	item := priceItem("mp-A", "")
	item.BaseVersion, item.DeletedAt = 9, testNow
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{item}})

	require.NoError(t, err)
	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	assert.Equal(t, testNow, saved[0].DeletedAt)
	assert.Empty(t, saved[0].ScopeSyncID)
}

// 删除供应商只落供应商自己的墓碑：它的单价不读、不改（mock 上没有别的期望）。
func TestPush_GivenProviderDeleted_ThenItsPricesAreLeftAlone(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, &sync_entity.SyncObject{
		ID: 3, UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "relay", Version: 2, Payload: `{}`,
	})
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	m.state.EXPECT().CurrentVersion(gomock.Any(), gomock.Any()).Times(0)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)
	registerAccountChanStub(t)

	_, err := svc.Push(context.WithoutCancel(ctx), PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{{Kind: sync_entity.KindLLMProvider, SyncID: "relay", BaseVersion: 2, DeletedAt: testNow}}})

	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, sync_entity.KindLLMProvider, saved[0].Kind)
}
