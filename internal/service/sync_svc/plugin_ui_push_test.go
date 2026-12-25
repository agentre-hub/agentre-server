package sync_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// uiPluginPayload 是一个带界面、只有普通配置的插件定义；edit 在此基础上改字段。
func uiPluginPayload(version string, edit func(*syncwire.PluginPayload)) syncwire.PluginPayload {
	p := syncwire.PluginPayload{
		Key: "demo-chart", Name: "Demo Chart", Version: version, Enabled: true,
		Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceGit, URL: "https://example.com/demo.git", Commit: "commit-" + version},
		Manifest: syncwire.PluginManifest{
			Config: []syncwire.PluginConfigItem{{Key: "theme"}},
			UI: &syncwire.PluginManifestUI{
				API: 1, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: "sha-" + version, Size: 1},
				Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "demo-chart"}},
			},
		},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	}
	if edit != nil {
		edit(&p)
	}
	return p
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func storedPlugin(version int64, payload string) *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID: 11, UserID: testUserID, Kind: sync_entity.KindPlugin, SyncID: "plug-1",
		Version: version, OriginFingerprint: "fp-9", Payload: payload,
	}
}

func pluginItem(base int64, payload string) PushItem {
	return PushItem{Kind: sync_entity.KindPlugin, SyncID: "plug-1", BaseVersion: base, UpdatedAt: testNow, Payload: []byte(payload)}
}

func decodePlugin(t *testing.T, raw string) syncwire.PluginPayload {
	t.Helper()
	var p syncwire.PluginPayload
	require.NoError(t, json.Unmarshal([]byte(raw), &p))
	return p
}

// 一台落后的桌面端整份上行旧定义：版本、来源、清单与启停都不能被带回去，授权、工具设置、
// 配置与运行位置照它的写入；应答给的版本低于落库的版本，它下一次拉取才会收下最终结果。
func TestPush_GivenStaleUIPluginDefinition_ThenOnlyUserFieldsAreTakenAndFinalObjectIsRedelivered(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	channel := registerAccountChanStub(t)
	onlineDevice(m)
	expectTx(m)

	stored := uiPluginPayload("2.0.0", func(p *syncwire.PluginPayload) {
		p.Enabled = false
		p.Manifest.Config = []syncwire.PluginConfigItem{{Key: "theme"}, {Key: "scale"}, {Key: "note"}, {Key: "token", Secret: true}}
		p.Config = map[string]string{"theme": "dark", "scale": "2", "note": "old"}
		p.AgentSyncIDs = []string{"agent-1"}
		p.Link = &syncwire.PluginLink{DefaultAgentSyncID: "agent-1"}
	})
	storedRaw := mustJSON(t, stored)
	storedRaw = storedRaw[:len(storedRaw)-1] + `,"future_field":"keep-me"}`
	expectFindMany(m, storedPlugin(9, storedRaw))
	gomock.InOrder(
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil),
		m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(11), nil),
	)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	pushed := uiPluginPayload("1.0.0", func(p *syncwire.PluginPayload) {
		p.Name = "Old Name"
		p.Manifest.Config = []syncwire.PluginConfigItem{{Key: "theme"}, {Key: "note"}, {Key: "legacy"}, {Key: "token"}}
		p.Config = map[string]string{"theme": "light", "legacy": "x", "token": "plain"}
		p.ToolModes = map[string]string{"render": "ask"}
		p.AutoGrant = true
		p.ExcludedAgentSyncIDs = []string{"agent-2"}
		p.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-2"}
	})
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{pluginItem(5, mustJSON(t, pushed))}})
	require.NoError(t, err)

	res := out.Results[0]
	assert.Equal(t, PushStatusConflict, res.Status)
	assert.Equal(t, int64(9), res.OverwrittenVersion)
	assert.JSONEq(t, storedRaw, res.OverwrittenPayload)
	assert.Equal(t, int64(10), res.Version)

	require.Len(t, saved, 1)
	assert.Equal(t, int64(11), saved[0].Version, "落库版本高于应答版本，上行的设备才会收下最终结果")
	want := stored
	want.Config = map[string]string{"theme": "light", "scale": "2"}
	want.ToolModes = pushed.ToolModes
	want.AgentSyncIDs, want.AutoGrant, want.ExcludedAgentSyncIDs = nil, true, []string{"agent-2"}
	want.Placement = pushed.Placement
	assert.JSONEq(t, mustJSON(t, want), mustJSON(t, decodePlugin(t, saved[0].Payload)))
	assert.Contains(t, saved[0].Payload, `"future_field":"keep-me"`)

	calls := channel.recordedCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, int64(11), calls[0].version, "广播的是落库的版本")
}

// 停用是桌面端可以同步的一项；定义本来就一致时不需要再发一次。
func TestPush_GivenUIPluginTurnedOff_ThenStoredWithoutRedelivery(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, storedPlugin(9, mustJSON(t, uiPluginPayload("2.0.0", nil))))
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	off := mustJSON(t, uiPluginPayload("2.0.0", func(p *syncwire.PluginPayload) { p.Enabled = false }))
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{pluginItem(9, off)}})
	require.NoError(t, err)

	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	assert.Equal(t, int64(10), out.Results[0].Version)
	require.Len(t, saved, 1)
	assert.Equal(t, int64(10), saved[0].Version)
	assert.JSONEq(t, off, mustJSON(t, decodePlugin(t, saved[0].Payload)))
}

// 版本落后的定义不带设备位置，而现在的版本必须固定在一台设备上：位置保持原样。
func TestPush_GivenPlacementTheStoredManifestCannotUse_ThenKeepsTheStoredOne(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	placement := syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-9"}
	expectFindMany(m, storedPlugin(9, mustJSON(t, uiPluginPayload("2.0.0", func(p *syncwire.PluginPayload) {
		p.Manifest.Events = []string{"turn.ended"}
		p.Placement = placement
	}))))
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(11), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	_, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
		Items: []PushItem{pluginItem(9, mustJSON(t, uiPluginPayload("1.0.0", nil)))}})
	require.NoError(t, err)
	require.Len(t, saved, 1)
	assert.Equal(t, placement, decodePlugin(t, saved[0].Payload).Placement)
}

// 带界面的插件只能经安装接口出现：上行新建、把没有界面的插件换成有界面的都单条拒绝，
// 同批其余的照常落库。
func TestPush_GivenPushThatWouldIntroduceAUIPlugin_ThenOnlyThatItemIsRejected(t *testing.T) {
	plain := mustJSON(t, uiPluginPayload("1.0.0", func(p *syncwire.PluginPayload) { p.Manifest.UI = nil }))
	withUI := mustJSON(t, uiPluginPayload("2.0.0", nil))
	// 库里的 JSON 会重排键的次序，只有大小写不同的两个键都要看。
	mixedCase := plain[:len(plain)-1] + `,"Manifest":{"ui":{"api":1},"UI":null}}`
	for name, tc := range map[string]struct {
		stored  *sync_entity.SyncObject
		payload string
		version int64
	}{
		"new":              {payload: withUI},
		"plain gains a UI": {stored: storedPlugin(9, plain), payload: withUI, version: 9},
		"key casing":       {stored: storedPlugin(9, plain), payload: mixedCase, version: 9},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, m, svc := setupSyncTest(t)
			onlineDevice(m)
			expectTx(m)
			if tc.stored != nil {
				expectFindMany(m, tc.stored)
			} else {
				expectFindMany(m)
			}
			m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(2)).Return(int64(11), nil)
			var saved []*sync_entity.SyncObject
			captureCreateBatch(m, &saved)

			out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID,
				Items: []PushItem{pluginItem(tc.version, tc.payload), projectItem("sync-p1", 0)}})
			require.NoError(t, err)
			assert.Equal(t, PushItemResult{SyncID: "plug-1", Kind: sync_entity.KindPlugin,
				Status: PushStatusRejected, Reason: PushRejectReasonPayload, Version: tc.version}, out.Results[0])
			assert.Equal(t, PushStatusAccepted, out.Results[1].Status)
			require.Len(t, saved, 1)
			assert.Equal(t, "sync-p1", saved[0].SyncID)
		})
	}
}

// 卸载走原有的墓碑，不需要确认。
func TestPush_GivenUIPluginDeleted_ThenTombstoned(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, storedPlugin(9, mustJSON(t, uiPluginPayload("2.0.0", nil))))
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{
		{Kind: sync_entity.KindPlugin, SyncID: "plug-1", BaseVersion: 9, UpdatedAt: testNow, DeletedAt: testNow},
	}})
	require.NoError(t, err)
	assert.Equal(t, PushStatusAccepted, out.Results[0].Status)
	require.Len(t, saved, 1)
	assert.Equal(t, testNow, saved[0].DeletedAt)
}

// 没有界面的插件照旧整份替换：版本、来源与启用都以上行的为准，正文一个字节都不改。
func TestPush_GivenPluginWithoutUI_ThenReplacedAsBefore(t *testing.T) {
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	noUI := func(p *syncwire.PluginPayload) { p.Manifest.UI = nil }
	expectFindMany(m, storedPlugin(9, mustJSON(t, uiPluginPayload("2.0.0", func(p *syncwire.PluginPayload) {
		noUI(p)
		p.Enabled = false
	}))))
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).Return(int64(10), nil)
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)

	pushed := mustJSON(t, uiPluginPayload("1.0.0", noUI))
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{pluginItem(9, pushed)}})
	require.NoError(t, err)
	assert.Equal(t, int64(10), out.Results[0].Version)
	require.Len(t, saved, 1)
	assert.Equal(t, int64(10), saved[0].Version)
	assert.Equal(t, pushed, saved[0].Payload)
}

// linkedPlugin 是一个带界面、又有事件与回调的插件定义，固定在一台设备上。
func linkedPlugin(version string, edit func(*syncwire.PluginPayload)) syncwire.PluginPayload {
	return uiPluginPayload(version, func(p *syncwire.PluginPayload) {
		p.Placement = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementDevice, DeviceFingerprint: "fp-2"}
		p.Manifest.Events = []string{"turn.ended", "turn.started"}
		p.Manifest.EventBody = true
		p.Manifest.Callbacks = []string{"approve", "create", "reply"}
		p.Link = &syncwire.PluginLink{
			Events: map[string]bool{"turn.ended": true, "turn.started": true}, IncludeBody: true,
			Can:                syncwire.PluginLinkCapabilities{Reply: true, Approve: true, Create: true},
			CreateAgentSyncIDs: []string{"agent-1"}, DefaultAgentSyncID: "agent-1",
			People: []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 1700000000123}},
		}
		if edit != nil {
			edit(p)
		}
	})
}

// pushPlugin 对库里版本 9 的 stored 上行一份 pushed，返回应答与落库的那一行。
func pushPlugin(t *testing.T, base int64, stored, pushed syncwire.PluginPayload) (PushItemResult, *sync_entity.SyncObject) {
	t.Helper()
	ctx, m, svc := setupSyncTest(t)
	onlineDevice(m)
	expectTx(m)
	expectFindMany(m, storedPlugin(9, mustJSON(t, stored)))
	next := int64(9)
	m.state.EXPECT().NextVersion(gomock.Any(), testUserID, int64(1)).MinTimes(1).
		DoAndReturn(func(context.Context, int64, int64) (int64, error) { next++; return next, nil })
	var saved []*sync_entity.SyncObject
	captureSave(m, &saved)
	out, err := svc.Push(ctx, PushInput{UserID: testUserID, DeviceID: testDeviceID, Items: []PushItem{pluginItem(base, mustJSON(t, pushed))}})
	require.NoError(t, err)
	require.Len(t, saved, 1)
	return out.Results[0], saved[0]
}

// 选择时间只增不减：陈旧的整份定义带来的旧值或缺省不能把它改小，比 server 时间晚的按此刻算。
// 落库的与推上来的不同时要再发一次。
func TestPush_GivenClaimedAtOnUIPlugin_ThenItOnlyMovesForwardAndNeverPastTheServerClock(t *testing.T) {
	for name, tc := range map[string]struct {
		stored, pushed, want int64
	}{
		"same":                          {testNow - 100, testNow - 100, testNow - 100},
		"later choice on the device":    {testNow - 100, testNow - 50, testNow - 50},
		"first choice of a preinstall":  {0, testNow - 50, testNow - 50},
		"stale":                         {testNow - 50, testNow - 100, testNow - 50},
		"missing":                       {testNow - 50, 0, testNow - 50},
		"device clock ahead":            {testNow - 100, testNow + 60_000, testNow},
		"stored already ahead of clock": {testNow + 5, testNow + 60_000, testNow + 5},
	} {
		t.Run(name, func(t *testing.T) {
			at := func(ms int64) func(*syncwire.PluginPayload) {
				return func(p *syncwire.PluginPayload) { p.ClaimedAt = ms }
			}
			// 停用一并上行：时间之外的规则不受影响，停用的也不会被重新启用。
			stored := uiPluginPayload("2.0.0", at(tc.stored))
			stored.Enabled = false
			res, row := pushPlugin(t, 9, stored, uiPluginPayload("2.0.0", func(p *syncwire.PluginPayload) {
				at(tc.pushed)(p)
				p.Enabled = false
			}))
			got := decodePlugin(t, row.Payload)
			assert.Equal(t, tc.want, got.ClaimedAt)
			assert.False(t, got.Enabled)
			assert.Equal(t, tc.want != tc.pushed, row.Version > res.Version)

			_, row = pushPlugin(t, 9, stored, uiPluginPayload("2.0.0", at(tc.pushed)))
			assert.False(t, decodePlugin(t, row.Payload).Enabled, "带着更晚的选择时间也不能重新启用")
		})
	}
}

// 绑定人员由接受绑定的设备写入并随上行到达；订阅、回调权限与绑定都以上行的为准。
func TestPush_GivenLinkChangesOnUIPlugin_ThenTakenFromThePushedDefinition(t *testing.T) {
	bob := syncwire.PluginBoundPerson{ExternalID: "u2", Name: "Bob", BoundAt: 1700000000456}
	for name, tc := range map[string]struct {
		base   int64
		status string
		edit   func(*syncwire.PluginLink)
	}{
		"bind a person": {9, PushStatusAccepted, func(l *syncwire.PluginLink) { l.People = append(l.People, bob) }},
		"unbind":        {9, PushStatusAccepted, func(l *syncwire.PluginLink) { l.People = nil }},
		"subscriptions and permissions": {9, PushStatusAccepted, func(l *syncwire.PluginLink) {
			l.Events = map[string]bool{"turn.ended": false}
			l.IncludeBody, l.Can = false, syncwire.PluginLinkCapabilities{Approve: true}
			l.CreateAgentSyncIDs, l.DefaultAgentSyncID = []string{"agent-2"}, ""
		}},
		// 基版本落后时照旧后到者胜，被覆盖的那一版随应答带回。
		"stale base": {5, PushStatusConflict, func(l *syncwire.PluginLink) { l.People = []syncwire.PluginBoundPerson{bob} }},
	} {
		t.Run(name, func(t *testing.T) {
			pushed := linkedPlugin("2.0.0", nil)
			tc.edit(pushed.Link)
			res, row := pushPlugin(t, tc.base, linkedPlugin("2.0.0", nil), pushed)
			assert.Equal(t, tc.status, res.Status)
			assert.Equal(t, int64(10), res.Version)
			assert.Equal(t, int64(10), row.Version, "落库的就是推上来的，不需要再发一次")
			assert.JSONEq(t, mustJSON(t, pushed), mustJSON(t, decodePlugin(t, row.Payload)))
		})
	}
}

// 上行的清单较旧：它不认识的事件与回调保持原值，现在的清单已不声明的不写入。
func TestPush_GivenLinkFromAnOlderManifest_ThenOnlyWhatBothManifestsDeclareIsTaken(t *testing.T) {
	stored := linkedPlugin("2.0.0", nil)
	pushed := linkedPlugin("1.0.0", func(p *syncwire.PluginPayload) {
		p.Manifest.Events, p.Manifest.EventBody = []string{"turn.ended", "legacy.event"}, false
		p.Manifest.Callbacks = []string{"reply"}
		p.Link = &syncwire.PluginLink{Events: map[string]bool{"turn.ended": false, "legacy.event": true}}
	})
	res, row := pushPlugin(t, 9, stored, pushed)
	assert.Greater(t, row.Version, res.Version)
	want := *stored.Link
	want.Events = map[string]bool{"turn.ended": false, "turn.started": true}
	want.Can.Reply = false
	want.People = nil
	assert.Equal(t, &want, decodePlugin(t, row.Payload).Link)

	// 反过来，现在的清单声明得更少。
	narrow := linkedPlugin("3.0.0", func(p *syncwire.PluginPayload) {
		p.Manifest.Events, p.Manifest.EventBody, p.Manifest.Callbacks = []string{"turn.ended"}, false, []string{"reply"}
		p.Link = &syncwire.PluginLink{}
	})
	_, row = pushPlugin(t, 9, narrow, linkedPlugin("2.0.0", nil))
	assert.Equal(t, &syncwire.PluginLink{
		Events: map[string]bool{"turn.ended": true}, Can: syncwire.PluginLinkCapabilities{Reply: true}, People: stored.Link.People,
	}, decodePlugin(t, row.Payload).Link)
}

func TestPush_GivenNoLinkInThePushedDefinition_ThenKeptOnlyWhenItsManifestKnowsNoEventsOrCallbacks(t *testing.T) {
	stored := linkedPlugin("2.0.0", nil)
	_, row := pushPlugin(t, 9, stored, uiPluginPayload("1.0.0", nil))
	assert.Equal(t, stored.Link, decodePlugin(t, row.Payload).Link)

	// 清单认识这些内容而没有 link：与没有界面的插件一样，就是清掉了。
	_, row = pushPlugin(t, 9, stored, linkedPlugin("2.0.0", func(p *syncwire.PluginPayload) { p.Link = nil }))
	assert.Nil(t, decodePlugin(t, row.Payload).Link)
}
