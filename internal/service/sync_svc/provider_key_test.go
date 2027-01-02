package sync_svc

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 供应商 key 以应用层加密后存储，账号同步照旧把明文
// 交给账号下的**桌面端**。sync_objects 里落的是密文；桌面端下行（以及冲突应答里被覆盖
// 的那一版）拿到明文；别的设备拿到的载荷里没有 api_key。

const keyedProvider = `{"name":"x","type":"anthropic","base_url":"https://a","api_key":"sk-secret","default_model_key":"m","enabled":true,"models":[],"reach":{"mode":"devices","devices":["fp-a"]}}`

func useProviderKeys(t *testing.T, raw string) *providerkey.Cipher {
	t.Helper()
	c, err := providerkey.ParseKey(raw)
	require.NoError(t, err)
	providerkey.SetDefault(c)
	t.Cleanup(func() { providerkey.SetDefault(nil) })
	return c
}

const (
	serverKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // base64("0123456789abcdef0123456789abcdef")
	otherKey  = "ZmVkY2JhOTg3NjU0MzIxMGZlZGNiYTk4NzY1NDMyMTA=" // base64("fedcba9876543210fedcba9876543210")
)

var provRef = providerkey.Ref{UserID: testUserID, SyncID: "prov-1"}

func sealedProvider(t *testing.T, c *providerkey.Cipher) string {
	t.Helper()
	sealed, err := providerkey.SealPayload(c, provRef, keyedProvider)
	require.NoError(t, err)
	return sealed
}

func payloadMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &out))
	return out
}

func providerPush(payload string) PushItem {
	return PushItem{Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", UpdatedAt: testNow, Payload: []byte(payload)}
}

func TestPush_GivenLLMProviderWithAPIKey_ThenStoresItEncrypted(t *testing.T) {
	convey.Convey("上行的 llm_provider：api_key 落库前加密，其余键原样", t, func() {
		ctx, m, svc := setupSyncTest(t)
		keys := useProviderKeys(t, serverKey)
		onlineDevice(m)
		expectTx(m)
		expectFindMany(m)
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(3), nil)
		var saved []*sync_entity.SyncObject
		captureCreateBatch(m, &saved)

		out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{providerPush(keyedProvider)}})

		require.NoError(t, err)
		assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
		require.Len(t, saved, 1)
		assert.NotContains(t, saved[0].Payload, "sk-secret", "库里不落明文")
		stored := payloadMap(t, saved[0].Payload)
		assert.True(t, providerkey.IsSealed(stored["api_key"].(string)))
		opened, err := providerkey.OpenPayload(keys, provRef, saved[0].Payload)
		require.NoError(t, err)
		assert.JSONEq(t, keyedProvider, opened)
	})
}

// 同一份密文每次加密都不同，判「是不是同一份内容」要比解开后的；key 不同就不是同一份。
func TestPush_GivenTheSameProviderAgain_ThenComparesTheDecryptedKey(t *testing.T) {
	push := func(t *testing.T, payload string) (PushItemResult, int) {
		ctx, m, svc := setupSyncTest(t)
		keys := useProviderKeys(t, serverKey)
		onlineDevice(m)
		expectTx(m)
		expectFindMany(m, &sync_entity.SyncObject{
			ID: 11, UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1",
			Version: 7, OriginFingerprint: pushingFingerprint, Payload: sealedProvider(t, keys),
		})
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)
		var saved []*sync_entity.SyncObject
		captureSave(m, &saved).AnyTimes()

		out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{providerPush(payload)}})

		require.NoError(t, err)
		return out.Results[0], len(saved)
	}

	same, writes := push(t, keyedProvider)
	assert.Equal(t, PushStatusAccepted, same.Status)
	assert.Zero(t, writes)

	changed, writes := push(t, strings.Replace(keyedProvider, "sk-secret", "sk-other", 1))
	assert.Equal(t, PushStatusConflict, changed.Status)
	assert.Equal(t, 1, writes)
}

// 没配加密密钥：带 key 的上行整批失败（不落库、不取号），而不是退回明文存储；
// 桌面端的队列原样留着，配上密钥后重推即成。
func TestPush_GivenLLMProviderWithAPIKeyButNoEncryptionKey_ThenFailsWithoutWriting(t *testing.T) {
	convey.Convey("没配加密密钥时带 key 的上行", t, func() {
		ctx, m, svc := setupSyncTest(t)
		providerkey.SetDefault(nil)
		onlineDevice(m)
		// 没有 expectTx / NextVersion / CreateBatch：一行都不该写。

		_, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{providerPush(keyedProvider)}})

		assert.ErrorIs(t, err, providerkey.ErrNotConfigured)
		assert.NotContains(t, err.Error(), "sk-secret")
	})
}

func TestPull_GivenEncryptedLLMProvider_ThenDesktopGetsPlaintextOthersGetNoKey(t *testing.T) {
	convey.Convey("桌面端下行拿到明文", t, func() {
		ctx, m, svc := setupSyncTest(t)
		keys := useProviderKeys(t, serverKey)
		m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return([]*sync_entity.SyncObject{
			{UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: sealedProvider(t, keys), Version: 1},
		}, nil)

		out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

		require.NoError(t, err)
		assert.JSONEq(t, keyedProvider, string(out.Items[0].Payload))
	})
	for _, kind := range []string{device_entity.KindAgentred, device_entity.KindWeb} {
		convey.Convey("非桌面端下行没有 api_key: "+kind, t, func() {
			ctx, m, svc := setupSyncTest(t)
			keys := useProviderKeys(t, serverKey)
			m.deviceKinds[testDeviceID] = kind
			m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return([]*sync_entity.SyncObject{
				{UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: sealedProvider(t, keys), Version: 1},
			}, nil)

			out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

			require.NoError(t, err)
			got := payloadMap(t, string(out.Items[0].Payload))
			assert.NotContains(t, got, "api_key", "连密文也不给")
			assert.Equal(t, "x", got["name"])
		})
	}
}

// 密钥换了（或密文被改过）：下行如实失败，绝不把一段密文当成 key 交给桌面端。
func TestPull_GivenCiphertextTheConfiguredKeyCannotOpen_ThenFails(t *testing.T) {
	convey.Convey("配置里的密钥打不开库里的密文", t, func() {
		ctx, m, svc := setupSyncTest(t)
		writtenWith, err := providerkey.ParseKey(otherKey)
		require.NoError(t, err)
		useProviderKeys(t, serverKey)
		m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return([]*sync_entity.SyncObject{
			{UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: sealedProvider(t, writtenWith), Version: 1},
		}, nil)

		_, err = svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

		assert.ErrorIs(t, err, providerkey.ErrUnopenable)
	})
}

// 存着的 key 不是密文（存活行与墓碑一样）：下行如实失败，不把它当 key 交出去，错误与
// 日志里也没有它。
func TestPull_GivenStoredKeyThatIsNotCiphertext_ThenFailsWithoutExposingIt(t *testing.T) {
	for _, deletedAt := range []int64{0, testNow} {
		ctx, m, svc := setupSyncTest(t)
		useProviderKeys(t, serverKey)
		m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return([]*sync_entity.SyncObject{
			{UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: keyedProvider, Version: 1, DeletedAt: deletedAt},
		}, nil)
		logs := hubtest.Logs(t)

		out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

		assert.Nil(t, out)
		require.ErrorIs(t, err, providerkey.ErrUnopenable)
		assert.NotContains(t, err.Error(), "sk-secret")
		require.NotZero(t, logs.FilterField(zap.String("syncId", "prov-1")).Len(), "失败要指出是哪个供应商")
		for _, entry := range logs.All() {
			assert.NotContains(t, entry.Message+fmt.Sprint(entry.ContextMap()), "sk-secret")
		}
	}
}

// 空 key 是「没填」，不是损坏：没配加密密钥的 server 也照样原样下发。
func TestPull_GivenEmptyAPIKey_ThenDeliveredVerbatimEvenWithoutEncryptionKey(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	providerkey.SetDefault(nil)
	payload := `{"name":"Ollama","api_key":""}`
	m.object.EXPECT().ListSince(gomock.Any(), testUserID, int64(0), DefaultPullLimit).Return([]*sync_entity.SyncObject{
		{UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Payload: payload, Version: 1},
	}, nil)

	out, err := svc.Pull(ctx, PullInput{UserID: testUserID, DeviceID: testDeviceID})

	require.NoError(t, err)
	assert.Equal(t, payload, string(out.Items[0].Payload))
}

// 冲突应答带回的被覆盖正文同样只给桌面端明文（追回要的是那把 key 本身），别的设备
// 拿到的里面没有 api_key——与下行同一条规矩。
func TestPush_GivenConflictOnEncryptedLLMProvider_ThenOverwrittenPayloadFollowsTheDeviceKind(t *testing.T) {
	cases := []struct {
		kind     string
		wantsKey bool
	}{
		{device_entity.KindDesktop, true},
		{device_entity.KindAgentred, false},
		{device_entity.KindWeb, false},
	}
	for _, tc := range cases {
		convey.Convey("冲突应答: "+tc.kind, t, func() {
			ctx, m, svc := setupSyncTest(t)
			keys := useProviderKeys(t, serverKey)
			m.deviceKinds[testDeviceID] = tc.kind
			onlineDevice(m)
			expectTx(m)
			expectFindMany(m, &sync_entity.SyncObject{
				ID: 9, UserID: testUserID, Kind: sync_entity.KindLLMProvider, SyncID: "prov-1", Version: 7,
				OriginFingerprint: "fp-9", Payload: sealedProvider(t, keys),
			})
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(8), nil)
			var saved []*sync_entity.SyncObject
			captureSave(m, &saved)
			item := providerPush(`{"name":"mine","type":"anthropic","api_key":"sk-mine","reach":{"mode":"any"}}`)
			item.BaseVersion = 3

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{item}})

			require.NoError(t, err)
			require.Equal(t, PushStatusConflict, out.Results[0].Status)
			if tc.wantsKey {
				assert.JSONEq(t, keyedProvider, out.Results[0].OverwrittenPayload)
			} else {
				got := payloadMap(t, out.Results[0].OverwrittenPayload)
				assert.NotContains(t, got, "api_key")
				assert.Equal(t, "x", got["name"])
			}
			require.Len(t, saved, 1)
			assert.NotContains(t, saved[0].Payload, "sk-mine", "胜出的这一版同样加密落库")
		})
	}
}
