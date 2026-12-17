package device_svc

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

const (
	pluginToolModeAllow           = "allow"
	maxPluginSyncIDBytes          = 255
	maxPluginToolNameBytes        = 128
	maxPluginExternalIDBytes      = 256
	maxPluginPersonNameBytes      = 256
	maxPluginWriteConflictRetries = 3
	syncObjectIdentityIndex       = "uk_sync_objects_identity"
)

// PluginWriteSvc 负责设备写回账号插件定义的两条窄路径：工具「以后都允许」与绑定人员。
// 两条写路径都在事务内加锁读并按原始 JSON 对象合并，不覆盖任何其它字段；遇并发修订冲突或
// 死锁时重跑读-改-写，提交后广播 sync_version 以驱动桌面端同步与 agentred 快照刷新。
type PluginWriteSvc interface {
	AllowTool(ctx context.Context, in PluginToolAllowInput) error
	BindPerson(ctx context.Context, in PluginBindPersonInput) error
}

// PluginToolAllowInput 把插件某个工具的档位设为 allow。身份字段全部取自已验证的设备凭据。
type PluginToolAllowInput struct {
	UserID   int64
	DeviceID int64
	Kind     string
	SyncID   string
	Tool     string
}

// PluginBindPersonInput 向固定在调用设备上的插件追加或更新已确认绑定的外部人员。
type PluginBindPersonInput struct {
	UserID     int64
	DeviceID   int64
	Kind       string
	SyncID     string
	ExternalID string
	Name       string
	BoundAt    int64
}

type pluginWriteSvc struct {
	now func() int64
}

func newPluginWriteSvc(now func() int64) *pluginWriteSvc {
	return &pluginWriteSvc{now: now}
}

var defaultPluginWrites PluginWriteSvc = newPluginWriteSvc(func() int64 { return time.Now().UnixMilli() })

// PluginWrites 返回设备写回插件定义的服务实例。
func PluginWrites() PluginWriteSvc { return defaultPluginWrites }

// SetPluginWrites 供测试注入替身；传 nil 恢复默认实现。
func SetPluginWrites(s PluginWriteSvc) {
	if s == nil {
		s = newPluginWriteSvc(func() int64 { return time.Now().UnixMilli() })
	}
	defaultPluginWrites = s
}

func (s *pluginWriteSvc) AllowTool(ctx context.Context, in PluginToolAllowInput) error {
	if in.UserID == 0 || in.DeviceID == 0 || !device_entity.RunsSessions(in.Kind) {
		return i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	syncID := strings.TrimSpace(in.SyncID)
	tool := strings.TrimSpace(in.Tool)
	if syncID == "" || len(syncID) > maxPluginSyncIDBytes || tool == "" || len(tool) > maxPluginToolNameBytes {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if _, err := s.requireSessionDevice(ctx, in.UserID, in.DeviceID); err != nil {
		return err
	}

	version, err := s.updatePluginPayload(ctx, in.UserID, syncID, func(doc map[string]any) (bool, error) {
		var toolModes map[string]any
		switch existing := doc["tool_modes"].(type) {
		case nil:
			toolModes = map[string]any{}
		case map[string]any:
			toolModes = existing
		default:
			return false, i18n.NewInternalError(ctx, code.ServerError)
		}
		if cur, ok := toolModes[tool].(string); ok && cur == pluginToolModeAllow {
			return false, nil
		}
		toolModes[tool] = pluginToolModeAllow
		doc["tool_modes"] = toolModes
		return true, nil
	})
	if err != nil {
		return err
	}
	if version > 0 {
		logger.Ctx(ctx).Info("device_svc.AllowTool: plugin tool allowed",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID),
			zap.String("syncId", syncID), zap.String("tool", tool), zap.Int64("version", version))
	}
	return nil
}

func (s *pluginWriteSvc) BindPerson(ctx context.Context, in PluginBindPersonInput) error {
	if in.UserID == 0 || in.DeviceID == 0 || !device_entity.RunsSessions(in.Kind) {
		return i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	syncID := strings.TrimSpace(in.SyncID)
	externalID := strings.TrimSpace(in.ExternalID)
	name := strings.TrimSpace(in.Name)
	if syncID == "" || len(syncID) > maxPluginSyncIDBytes ||
		externalID == "" || len(externalID) > maxPluginExternalIDBytes ||
		len(name) > maxPluginPersonNameBytes ||
		in.BoundAt < 0 {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	caller, err := s.requireSessionDevice(ctx, in.UserID, in.DeviceID)
	if err != nil {
		return err
	}

	boundAt := in.BoundAt
	if boundAt == 0 {
		boundAt = s.now()
	}

	version, err := s.updatePluginPayload(ctx, in.UserID, syncID, func(doc map[string]any) (bool, error) {
		if !pluginPinnedToDevice(doc, caller.Fingerprint) {
			return false, i18n.NewForbiddenError(ctx, code.Forbidden)
		}
		var link map[string]any
		switch existing := doc["link"].(type) {
		case nil:
			link = map[string]any{}
		case map[string]any:
			link = existing
		default:
			return false, i18n.NewInternalError(ctx, code.ServerError)
		}
		var people []any
		switch existing := link["people"].(type) {
		case nil:
			people = []any{}
		case []any:
			people = existing
		default:
			return false, i18n.NewInternalError(ctx, code.ServerError)
		}

		for i, raw := range people {
			entry, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			extID, _ := entry["external_id"].(string)
			if extID != externalID {
				continue
			}
			curName, _ := entry["name"].(string)
			curBoundAt, curHasBoundAt := jsonInt64(entry["bound_at"])
			if curName == name && ((in.BoundAt == 0 && curHasBoundAt && curBoundAt > 0) || (curHasBoundAt && curBoundAt == boundAt)) {
				return false, nil
			}
			entry["name"] = name
			entry["bound_at"] = boundAt
			people[i] = entry
			link["people"] = people
			doc["link"] = link
			return true, nil
		}

		people = append(people, map[string]any{
			"external_id": externalID,
			"name":        name,
			"bound_at":    boundAt,
		})
		link["people"] = people
		doc["link"] = link
		return true, nil
	})
	if err != nil {
		return err
	}
	if version > 0 {
		logger.Ctx(ctx).Info("device_svc.BindPerson: plugin person bound",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID),
			zap.String("syncId", syncID), zap.Int64("version", version))
	}
	return nil
}

func (s *pluginWriteSvc) requireSessionDevice(ctx context.Context, userID, deviceID int64) (*device_entity.Device, error) {
	d, err := device_repo.Device().Find(ctx, deviceID)
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.pluginWrite: find device failed",
			zap.Int64("userId", userID), zap.Int64("deviceId", deviceID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	if !d.UsableBy(userID) {
		return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}
	if !device_entity.RunsSessions(d.Kind) {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	return d, nil
}

// updatePluginPayload 在事务内加锁读出存活且启用的插件行，以原始 JSON map 合并修改并落新修订；
// 撞上并发新修订或死锁时整段重跑，避免覆盖并发写入的其它字段；提交后广播 sync_version。
func (s *pluginWriteSvc) updatePluginPayload(
	ctx context.Context, userID int64, syncID string,
	mutate func(doc map[string]any) (changed bool, err error),
) (int64, error) {
	for attempt := 1; attempt <= maxPluginWriteConflictRetries; attempt++ {
		var writtenVersion int64
		err := orgwrite.WithTx(ctx, userID, func(txCtx context.Context) error {
			row, err := sync_repo.SyncObject().FindForUpdate(txCtx, userID, syncID)
			if err != nil {
				return err
			}
			if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindPlugin {
				return i18n.NewNotFoundError(ctx, code.NotFound)
			}
			doc, err := decodeRawJSONObject(row.Payload)
			if err != nil {
				logger.Ctx(txCtx).Error("device_svc.pluginWrite: stored plugin payload is unreadable",
					zap.Int64("userId", userID), zap.String("syncId", syncID), zap.Error(err))
				return i18n.NewInternalError(ctx, code.ServerError)
			}
			enabled, _ := doc["enabled"].(bool)
			if !enabled {
				return i18n.NewNotFoundError(ctx, code.NotFound)
			}
			changed, err := mutate(doc)
			if err != nil || !changed {
				return err
			}
			encoded, err := json.Marshal(doc)
			if err != nil {
				return err
			}
			if err := syncwire.GuardPayload(sync_entity.KindPlugin, encoded); err != nil {
				logger.Ctx(txCtx).Warn("device_svc.pluginWrite: guard rejected payload",
					zap.Int64("userId", userID), zap.String("syncId", syncID), zap.Error(err))
				return i18n.NewError(ctx, code.InvalidParameter)
			}
			row.Payload = string(encoded)
			if err := orgwrite.WriteRow(txCtx, userID, row); err != nil {
				return err
			}
			writtenVersion = row.Version
			return nil
		})
		if err == nil {
			if writtenVersion > 0 {
				orgwrite.Broadcast(ctx, userID, writtenVersion)
			}
			return writtenVersion, nil
		}
		if (dberr.IsDuplicateKey(err, syncObjectIdentityIndex) || dberr.IsDeadlock(err)) && attempt < maxPluginWriteConflictRetries {
			continue
		}
		return 0, err
	}
	return 0, i18n.NewInternalError(ctx, code.ServerError)
}

// decodeRawJSONObject 使用 UseNumber 解码，防止未改动字段里的 int64 时间戳（如 bound_at）
// 经 float64 往返被改写成科学计数法或丢失精度。
func decodeRawJSONObject(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

func pluginPinnedToDevice(doc map[string]any, fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	placement, ok := doc["placement"].(map[string]any)
	if !ok {
		return false
	}
	mode, _ := placement["mode"].(string)
	pinnedFP, _ := placement["device_fingerprint"].(string)
	return mode == syncwire.PluginPlacementDevice && pinnedFP == fingerprint
}

func jsonInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return i, true
		}
		f, err := strconv.ParseFloat(n.String(), 64)
		return int64(f), err == nil
	case int64:
		return n, true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
