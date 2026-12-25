package device_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/go-sql-driver/mysql"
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
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type pluginWriteBroadcast struct {
	accountID int64
	version   int64
}

type pluginWriteEnv struct {
	ctx        context.Context
	txLog      *hubtest.TxLog
	devices    *mock_device_repo.MockDeviceRepo
	objects    *mock_sync_repo.MockSyncObjectRepo
	states     *mock_sync_repo.MockSyncStateRepo
	svc        *pluginWriteSvc
	broadcasts []pluginWriteBroadcast
}

func setupPluginWriteTest(t *testing.T) *pluginWriteEnv {
	t.Helper()
	ctx, txLog := hubtest.TxDatabase(t)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	mDev := mock_device_repo.NewMockDeviceRepo(ctrl)
	device_repo.RegisterDevice(mDev)
	t.Cleanup(func() { device_repo.RegisterDevice(nil) })

	mObj := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	sync_repo.RegisterSyncObject(mObj)
	t.Cleanup(func() { sync_repo.RegisterSyncObject(nil) })

	mState := mock_sync_repo.NewMockSyncStateRepo(ctrl)
	sync_repo.RegisterSyncState(mState)
	t.Cleanup(func() { sync_repo.RegisterSyncState(nil) })

	env := &pluginWriteEnv{
		ctx:     ctx,
		txLog:   txLog,
		devices: mDev,
		objects: mObj,
		states:  mState,
		svc:     newPluginWriteSvc(func() int64 { return 1_700_000_000_000 }),
	}

	orgwrite.SetBroadcaster(func(_ context.Context, userID, version int64) {
		env.broadcasts = append(env.broadcasts, pluginWriteBroadcast{accountID: userID, version: version})
	})
	t.Cleanup(func() { orgwrite.SetBroadcaster(nil) })

	prevChan := accountchan_svc.Default()
	t.Cleanup(func() { accountchan_svc.SetDefault(prevChan) })

	return env
}

func requirePluginHTTPError(t *testing.T, err error, wantStatus, wantCode int) {
	t.Helper()
	require.Error(t, err)
	var he *httputils.Error
	require.ErrorAs(t, err, &he)
	assert.Equal(t, wantStatus, he.Status)
	assert.Equal(t, wantCode, he.Code)
}

func activeAgentred(userID, deviceID int64, fp string) *device_entity.Device {
	return &device_entity.Device{
		ID:          deviceID,
		UserID:      userID,
		Kind:        device_entity.KindAgentred,
		Fingerprint: fp,
		Status:      consts.ACTIVE,
	}
}

func TestPluginWrite_AllowTool_SetsAllowPreservesOtherFieldsAndBroadcastsAfterCommit(t *testing.T) {
	env := setupPluginWriteTest(t)

	initialPayload := `{
		"key":"github",
		"name":"GitHub",
		"enabled":true,
		"claimed_at":1700000000123,
		"source":{"type":"remote","url":"https://mcp.example/github"},
		"manifest":{"config":[{"key":"API_BASE"}]},
		"config":{"API_BASE":"https://api.github.com"},
		"placement":{"mode":"session"},
		"tool_modes":{"list_issues":"ask","delete_repo":"off"},
		"link":{"people":[{"external_id":"u1","name":"Alice","bound_at":1700000000123}]},
		"future_field":{"nested":42}
	}`
	env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-a"), nil)
	env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-1").Return(&sync_entity.SyncObject{
		UserID:  7,
		Kind:    sync_entity.KindPlugin,
		SyncID:  "plg-1",
		Version: 10,
		Payload: initialPayload,
	}, nil)
	env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).DoAndReturn(func(ctx context.Context, _ int64, _ int64) (int64, error) {
		assert.True(t, hubtest.InTransaction(ctx), "取号必须在事务内")
		return int64(11), nil
	})
	var savedPayload string
	env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
		assert.Equal(t, int64(11), obj.Version)
		assert.Equal(t, orgwrite.ServerOriginFingerprint, obj.OriginFingerprint)
		savedPayload = obj.Payload
		assert.Empty(t, env.broadcasts, "提交前不得广播")
		return nil
	})

	err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
		UserID:   7,
		DeviceID: 9,
		Kind:     device_entity.KindAgentred,
		SyncID:   "plg-1",
		Tool:     "create_issue",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, env.txLog.Events())
	assert.Equal(t, []pluginWriteBroadcast{{accountID: 7, version: 11}}, env.broadcasts)

	var doc map[string]any
	dec := json.NewDecoder(strings.NewReader(savedPayload))
	dec.UseNumber()
	require.NoError(t, dec.Decode(&doc))

	modes := doc["tool_modes"].(map[string]any)
	assert.Equal(t, "allow", modes["create_issue"])
	assert.Equal(t, "ask", modes["list_issues"])
	assert.Equal(t, "off", modes["delete_repo"])
	assert.Equal(t, json.Number("1700000000123"), doc["claimed_at"])
	assert.Equal(t, map[string]any{"nested": json.Number("42")}, doc["future_field"])
	link := doc["link"].(map[string]any)
	people := link["people"].([]any)
	assert.Equal(t, json.Number("1700000000123"), people[0].(map[string]any)["bound_at"])
}

func TestPluginWrite_AllowTool_IdempotentWhenAlreadyAllow(t *testing.T) {
	env := setupPluginWriteTest(t)

	env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-a"), nil)
	env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
	env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-1").Return(&sync_entity.SyncObject{
		UserID:  7,
		Kind:    sync_entity.KindPlugin,
		SyncID:  "plg-1",
		Version: 10,
		Payload: `{"key":"github","name":"GitHub","enabled":true,"tool_modes":{"list_issues":"allow"}}`,
	}, nil)

	err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
		UserID:   7,
		DeviceID: 9,
		Kind:     device_entity.KindAgentred,
		SyncID:   "plg-1",
		Tool:     "list_issues",
	})
	require.NoError(t, err)
	assert.Empty(t, env.broadcasts, "已是 allow 时不产生冗余版本与广播")
}

func TestPluginWrite_AllowTool_MissingDeletedWrongKindOrDisabledReturns404(t *testing.T) {
	cases := []struct {
		name string
		row  *sync_entity.SyncObject
	}{
		{"missing", nil},
		{"tombstone", &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-1", DeletedAt: 1, Payload: `{"enabled":true}`}},
		{"wrong kind", &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindAgent, SyncID: "plg-1", Payload: `{"enabled":true}`}},
		{"disabled", &sync_entity.SyncObject{UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-1", Payload: `{"key":"gh","enabled":false}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := setupPluginWriteTest(t)
			env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-a"), nil)
			env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
			env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-1").Return(tc.row, nil)

			err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
				UserID:   7,
				DeviceID: 9,
				Kind:     device_entity.KindAgentred,
				SyncID:   "plg-1",
				Tool:     "read_file",
			})
			requirePluginHTTPError(t, err, http.StatusNotFound, code.NotFound)
			assert.Empty(t, env.broadcasts)
		})
	}
}

func TestPluginWrite_AllowTool_ValidationAndCallerGuards(t *testing.T) {
	t.Run("non-session device kind forbidden", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		for _, kind := range []string{device_entity.KindCLI, device_entity.KindWeb, ""} {
			err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
				UserID: 7, DeviceID: 9, Kind: kind, SyncID: "plg-1", Tool: "read_file",
			})
			requirePluginHTTPError(t, err, http.StatusForbidden, code.Forbidden)
		}
	})

	t.Run("empty or overlong tool name rejected", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		for _, bad := range []string{"", "   ", strings.Repeat("a", 129), strings.Repeat("工", 43)} {
			err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
				UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-1", Tool: bad,
			})
			requirePluginHTTPError(t, err, http.StatusBadRequest, code.InvalidParameter)
		}
	})

	t.Run("revoked or foreign device rejected", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(&device_entity.Device{
			ID: 9, UserID: 8, Kind: device_entity.KindAgentred, Status: consts.ACTIVE,
		}, nil)
		err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-1", Tool: "read_file",
		})
		requirePluginHTTPError(t, err, http.StatusNotFound, code.DeviceNotFound)
	})
}

func TestPluginWrite_AllowTool_RetriesOnConflictAndPreservesConcurrentRevision(t *testing.T) {
	env := setupPluginWriteTest(t)
	env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-a"), nil)

	conflictErr := &mysql.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-plg-1' for key 'sync_objects.uk_sync_objects_identity'",
	}

	// 第一次尝试读到 v10，落库时遇到并发新修订冲突；第二次尝试重新读到带 tool_a 与新描述的 v11，合并 tool_b 后落库成功。
	gomock.InOrder(
		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil),
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-1").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-1", Version: 10,
			Payload: `{"key":"gh","enabled":true,"description":"v10","tool_modes":{}}`,
		}, nil),
		env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(11), nil),
		env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(conflictErr),

		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil),
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-1").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-1", Version: 11,
			Payload: `{"key":"gh","enabled":true,"description":"v11","tool_modes":{"tool_a":"allow"}}`,
		}, nil),
		env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(12), nil),
		env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			assert.Equal(t, int64(12), obj.Version)
			var p syncwire.PluginPayload
			require.NoError(t, json.Unmarshal([]byte(obj.Payload), &p))
			assert.Equal(t, "v11", p.Description, "并发新修订的其他字段不得被覆盖")
			assert.Equal(t, map[string]string{"tool_a": "allow", "tool_b": "allow"}, p.ToolModes)
			return nil
		}),
	)

	err := env.svc.AllowTool(env.ctx, PluginToolAllowInput{
		UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-1", Tool: "tool_b",
	})
	require.NoError(t, err)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback, hubtest.TxBegin, hubtest.TxCommit}, env.txLog.Events())
	assert.Equal(t, []pluginWriteBroadcast{{accountID: 7, version: 12}}, env.broadcasts)
}

func TestPluginWrite_BindPerson_AppendsUpdatesIdempotentlyAndEnforcesPinnedDevice(t *testing.T) {
	t.Run("appends person preserving link fields", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 20,
			Payload: `{
				"key":"telegram","name":"Telegram","enabled":true,
				"placement":{"mode":"device","device_fingerprint":"fp-pinned"},
				"link":{"events":{"turn.ended":true},"include_body":true,"can":{"reply":true,"approve":true,"create":false},"people":[{"external_id":"u1","name":"Alice","bound_at":1000}]}
			}`,
		}, nil)
		env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(21), nil)
		var saved string
		env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			saved = obj.Payload
			return nil
		})

		err := env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u2", Name: "Bob", BoundAt: 2000,
		})
		require.NoError(t, err)
		assert.Equal(t, []pluginWriteBroadcast{{accountID: 7, version: 21}}, env.broadcasts)

		var p syncwire.PluginPayload
		require.NoError(t, json.Unmarshal([]byte(saved), &p))
		require.NotNil(t, p.Link)
		assert.True(t, p.Link.IncludeBody)
		assert.True(t, p.Link.Can.Reply)
		assert.Equal(t, []syncwire.PluginBoundPerson{
			{ExternalID: "u1", Name: "Alice", BoundAt: 1000},
			{ExternalID: "u2", Name: "Bob", BoundAt: 2000},
		}, p.Link.People)
	})

	t.Run("same external_id updates name and bound_at without duplicating", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 21,
			Payload: `{"key":"telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-pinned"},"link":{"people":[{"external_id":"u1","name":"Alice","bound_at":1000}]}}`,
		}, nil)
		env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(22), nil)
		var saved string
		env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			saved = obj.Payload
			return nil
		})

		err := env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u1", Name: "Alice New", BoundAt: 3000,
		})
		require.NoError(t, err)
		var p syncwire.PluginPayload
		require.NoError(t, json.Unmarshal([]byte(saved), &p))
		assert.Equal(t, []syncwire.PluginBoundPerson{
			{ExternalID: "u1", Name: "Alice New", BoundAt: 3000},
		}, p.Link.People)
	})

	t.Run("identical person entry is idempotent", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 22,
			Payload: `{"key":"telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-pinned"},"link":{"people":[{"external_id":"u1","name":"Alice New","bound_at":3000}]}}`,
		}, nil)

		err := env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u1", Name: "Alice New", BoundAt: 3000,
		})
		require.NoError(t, err)
		assert.Empty(t, env.broadcasts)
	})

	t.Run("zero bound_at defaults to server clock and negative bound_at is rejected", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		err := env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u1", Name: "Alice", BoundAt: -1,
		})
		requirePluginHTTPError(t, err, http.StatusBadRequest, code.InvalidParameter)

		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
		env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
		env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
			UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 22,
			Payload: `{"key":"telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-pinned"}}`,
		}, nil)
		env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(23), nil)
		var saved string
		env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
			saved = obj.Payload
			return nil
		})
		require.NoError(t, env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u1", Name: "Alice", BoundAt: 0,
		}))
		var p syncwire.PluginPayload
		require.NoError(t, json.Unmarshal([]byte(saved), &p))
		require.NotNil(t, p.Link)
		assert.Equal(t, []syncwire.PluginBoundPerson{{ExternalID: "u1", Name: "Alice", BoundAt: 1_700_000_000_000}}, p.Link.People)
	})

	t.Run("retries on deadlock and preserves concurrent person", func(t *testing.T) {
		env := setupPluginWriteTest(t)
		env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
		deadlockErr := &mysql.MySQLError{Number: 1213, Message: "Deadlock found when trying to get lock"}
		gomock.InOrder(
			env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil),
			env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
				UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 20,
				Payload: `{"key":"telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-pinned"}}`,
			}, nil),
			env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(21), nil),
			env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).Return(deadlockErr),

			env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil),
			env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
				UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 21,
				Payload: `{"key":"telegram","enabled":true,"placement":{"mode":"device","device_fingerprint":"fp-pinned"},"link":{"people":[{"external_id":"u1","name":"Alice","bound_at":1000}]}}`,
			}, nil),
			env.states.EXPECT().NextVersion(gomock.Any(), int64(7), int64(1)).Return(int64(22), nil),
			env.objects.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, obj *sync_entity.SyncObject) error {
				var p syncwire.PluginPayload
				require.NoError(t, json.Unmarshal([]byte(obj.Payload), &p))
				require.NotNil(t, p.Link)
				assert.Equal(t, []syncwire.PluginBoundPerson{
					{ExternalID: "u1", Name: "Alice", BoundAt: 1000},
					{ExternalID: "u2", Name: "Bob", BoundAt: 2000},
				}, p.Link.People)
				return nil
			}),
		)
		require.NoError(t, env.svc.BindPerson(env.ctx, PluginBindPersonInput{
			UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
			ExternalID: "u2", Name: "Bob", BoundAt: 2000,
		}))
		assert.Equal(t, []pluginWriteBroadcast{{accountID: 7, version: 22}}, env.broadcasts)
	})

	t.Run("rejected with 403 when not pinned to calling device", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			placement string
		}{
			{"session mode", `{"mode":"session"}`},
			{"other device", `{"mode":"device","device_fingerprint":"fp-other"}`},
			{"empty fingerprint", `{"mode":"device","device_fingerprint":""}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := setupPluginWriteTest(t)
				env.devices.EXPECT().Find(gomock.Any(), int64(9)).Return(activeAgentred(7, 9, "fp-pinned"), nil)
				env.states.EXPECT().LockAccountSeq(gomock.Any(), int64(7)).Return(nil)
				env.objects.EXPECT().FindForUpdate(gomock.Any(), int64(7), "plg-tg").Return(&sync_entity.SyncObject{
					UserID: 7, Kind: sync_entity.KindPlugin, SyncID: "plg-tg", Version: 20,
					Payload: `{"key":"telegram","enabled":true,"placement":` + tc.placement + `}`,
				}, nil)

				err := env.svc.BindPerson(env.ctx, PluginBindPersonInput{
					UserID: 7, DeviceID: 9, Kind: device_entity.KindAgentred, SyncID: "plg-tg",
					ExternalID: "u1", Name: "Alice", BoundAt: 1000,
				})
				requirePluginHTTPError(t, err, http.StatusForbidden, code.Forbidden)
				assert.Empty(t, env.broadcasts)
			})
		}
	})
}
