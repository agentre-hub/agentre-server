package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc/uiplugin"
)

// checkClaims 核对新安装的标识没有被占用，并找出还没有得到同意的接管占用者；enabled 为
// false 时插件不参与接管。conflicts 为空时 occupants 是要随这次写入停用的插件。
func checkClaims(
	ctx context.Context, rows []*sync_entity.SyncObject, selfSyncID string, isNew, enabled bool,
	preview *syncwire.PluginPreview, replaceSyncIDs []string,
) (occupants []occupant, conflicts []syncwire.PluginClaimConflict, err error) {
	if isNew {
		for _, row := range rows {
			if row == nil || row.IsDeleted() {
				continue
			}
			var cur syncwire.PluginPayload
			if json.Unmarshal([]byte(row.Payload), &cur) == nil && cur.Key == preview.Key {
				return nil, nil, i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.PluginKeyExists)
			}
		}
	}
	if !enabled {
		return nil, nil, nil
	}
	occupants = claimOccupants(rows, selfSyncID, preview.Manifest.UI)
	if !consented(occupants, replaceSyncIDs) {
		return nil, conflictsOf(occupants), nil
	}
	return occupants, nil, nil
}

func (s *pluginUISvc) Install(
	ctx context.Context, userID int64, req syncwire.PluginInstallRequest,
) (*syncwire.PluginInstallResult, error) {
	started := time.Now()
	key := strings.TrimSpace(req.Key)
	syncID := strings.TrimSpace(req.SyncID)
	if pluginspec.ValidateKey(key) != nil || hasControlChar(syncID) {
		return nil, s.fail(ctx, userID, req.Source, errInvalidRequest)
	}
	source, err := normalizePinnedSource(key, req.Source)
	if err != nil {
		return nil, s.fail(ctx, userID, req.Source, err)
	}

	var (
		result     *syncwire.PluginInstallResult
		broadcastV int64
		fileHashes []string
		totalBytes int64
		outcome    string
		pluginVer  string
	)
	err = s.exclusive(ctx, userID, func(ctx context.Context) error {
		// 触网前先核对已有插件：墓碑不能复活、不能借更新换成别的插件。
		var installed *syncwire.PluginPayload
		if syncID != "" {
			var err error
			if installed, err = precheckExistingPlugin(ctx, userID, syncID, key); err != nil {
				return err
			}
			if installed == nil {
				if err := refuseUninstalledBundled(ctx, userID, syncID); err != nil {
					return err
				}
			}
		}

		fetched, err := s.fetch(ctx, key, source)
		if err != nil {
			// 确认阶段压缩包与预览钉下的校验值不符意味着来源已变化，要求重新预览。
			if errors.Is(err, errChecksumMismatch) {
				return errPreviewStale
			}
			return err
		}
		defer fetched.remove()

		preview := fetched.preview()
		pluginVer = preview.Version
		uiFiles := preview.Manifest.UI.Files()
		if !samePinnedSource(source, preview.Source) || !sameUIFiles(req.Files, uiFiles) {
			return errPreviewStale
		}

		// 撞上占用者时连界面文件也不写。没有加锁，写入时在事务里还要再核对一次。
		if len(uiFiles) > 0 && (installed == nil || installed.Enabled) {
			live, err := livePlugins(ctx, userID)
			if err != nil {
				return err
			}
			_, conflicts, err := checkClaims(ctx, live, syncID, installed == nil,
				installed != nil || !req.Disabled, preview, req.ReplaceSyncIDs)
			if err != nil {
				return err
			}
			if len(conflicts) > 0 {
				outcome = "conflict"
				result = &syncwire.PluginInstallResult{Conflicts: conflicts}
				return nil
			}
		}

		// 先落盘界面文件，再写插件定义；文件落盘失败或超额时不留下半装的插件。
		storedHashes, storedBytes, err := s.storeUIFiles(ctx, userID, fetched.dir, uiFiles)
		if err != nil {
			return err
		}
		fileHashes = storedHashes
		totalBytes = storedBytes

		nowMs := s.now()
		return orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
			var existing *sync_entity.SyncObject
			if syncID != "" {
				var err error
				existing, err = sync_repo.SyncObject().FindForUpdate(ctx, userID, syncID)
				if err != nil {
					return err
				}
				if existing != nil {
					if existing.Kind != sync_entity.KindPlugin {
						return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
					}
					if existing.IsDeleted() {
						return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
					}
				}
			}

			live, err := livePlugins(ctx, userID)
			if err != nil {
				return err
			}

			if existing == nil {
				targetSyncID := syncID
				if targetSyncID == "" {
					targetSyncID = s.newSyncID(nowMs)
				}
				payload, raw, err := buildNewPluginPayload(ctx, preview, req, false)
				if err != nil {
					return err
				}
				occupants, conflicts, err := checkClaims(ctx, live, targetSyncID, true, payload.Enabled, preview, req.ReplaceSyncIDs)
				if err != nil {
					return err
				}
				if len(conflicts) > 0 {
					outcome = "conflict"
					result = &syncwire.PluginInstallResult{Conflicts: conflicts}
					return nil
				}
				if err := disableOccupants(ctx, userID, occupants); err != nil {
					return err
				}
				version, err := insertNewPluginRow(ctx, userID, targetSyncID, raw, nowMs)
				if err != nil {
					return err
				}
				broadcastV = version
				outcome = "installed"
				result = &syncwire.PluginInstallResult{
					SyncID:  targetSyncID,
					Version: version,
					Payload: &payload,
				}
				return nil
			}

			payload, mergedRaw, err := buildUpdatedPluginPayload(ctx, existing.Payload, preview, req)
			if err != nil {
				return err
			}
			occupants, conflicts, err := checkClaims(ctx, live, existing.SyncID, false, payload.Enabled, preview, req.ReplaceSyncIDs)
			if err != nil {
				return err
			}
			if len(conflicts) > 0 {
				outcome = "conflict"
				result = &syncwire.PluginInstallResult{Conflicts: conflicts}
				return nil
			}
			if err := disableOccupants(ctx, userID, occupants); err != nil {
				return err
			}
			existing.Payload = mergedRaw
			if err := orgwrite.WriteRow(ctx, userID, existing); err != nil {
				return err
			}
			broadcastV = existing.Version
			outcome = "updated"
			result = &syncwire.PluginInstallResult{
				SyncID:  existing.SyncID,
				Version: existing.Version,
				Payload: &payload,
			}
			return nil
		})
	})
	if err != nil {
		logger.Ctx(ctx).Warn("plugin_ui_svc: plugin install failed",
			zap.Int64("userId", userID),
			zap.String("pluginKey", key),
			zap.String("version", pluginVer),
			zap.String("sourceType", source.Type),
			zap.Int64("durationMs", time.Since(started).Milliseconds()),
			zap.String("outcome", "failed"),
		)
		return nil, s.fail(ctx, userID, req.Source, err)
	}

	orgwrite.Broadcast(ctx, userID, broadcastV)
	logger.Ctx(ctx).Info("plugin_ui_svc: plugin installed",
		zap.Int64("userId", userID),
		zap.String("syncId", result.SyncID),
		zap.String("pluginKey", key),
		zap.String("version", pluginVer),
		zap.String("sourceType", source.Type),
		zap.Int("fileCount", len(fileHashes)),
		zap.Int64("totalBytes", totalBytes),
		zap.Strings("hashes", fileHashes),
		zap.Int64("durationMs", time.Since(started).Milliseconds()),
		zap.String("outcome", outcome),
	)
	return result, nil
}

// normalizePinnedSource 校验确认安装/更新时带回的来源：必须是预览钉到具体提交或压缩包
// 校验值的形式。
func normalizePinnedSource(key string, in syncwire.PluginSourceRef) (syncwire.PluginSourceRef, error) {
	src, err := normalizeSource(key, in)
	if err != nil {
		return src, err
	}
	switch src.Type {
	case syncwire.PluginSourceGit:
		if src.Commit == "" {
			return src, errInvalidRequest
		}
	case syncwire.PluginSourceIndex:
		if src.Archive == "" || src.SHA256 == "" {
			return src, errInvalidRequest
		}
	default:
		return src, errInvalidRequest
	}
	return src, nil
}

// precheckExistingPlugin 核对要更新的插件并返回它现在的定义；账号里没有时返回 nil。
func precheckExistingPlugin(ctx context.Context, userID int64, syncID, key string) (*syncwire.PluginPayload, error) {
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	if row.Kind != sync_entity.KindPlugin {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if row.IsDeleted() {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
	}
	var cur syncwire.PluginPayload
	if err := json.Unmarshal([]byte(row.Payload), &cur); err != nil {
		return nil, err
	}
	if cur.Key != key {
		return nil, errInvalidRequest
	}
	return &cur, nil
}

func samePinnedSource(expected, actual syncwire.PluginSourceRef) bool {
	return expected.Type == actual.Type &&
		expected.URL == actual.URL &&
		expected.Commit == actual.Commit &&
		expected.Path == actual.Path &&
		expected.Archive == actual.Archive &&
		expected.SHA256 == actual.SHA256
}

func sameUIFiles(expected, actual []syncwire.PluginUIFile) bool {
	if len(expected) != len(actual) {
		return false
	}
	for i := range actual {
		if expected[i].Path != actual[i].Path ||
			expected[i].SHA256 != actual[i].SHA256 ||
			expected[i].Size != actual[i].Size {
			return false
		}
	}
	return true
}

func buildNewPluginPayload(
	ctx context.Context, preview *syncwire.PluginPreview, req syncwire.PluginInstallRequest, autoGrant bool,
) (syncwire.PluginPayload, []byte, error) {
	placement, err := resolvePlacement(preview.Manifest, req.Placement, nil)
	if err != nil {
		return syncwire.PluginPayload{}, nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	payload := syncwire.PluginPayload{
		Key:         preview.Key,
		Name:        preview.Name,
		Version:     preview.Version,
		Description: preview.Description,
		Icon:        preview.Icon,
		Enabled:     !req.Disabled,
		Source:      preview.Source,
		Manifest:    preview.Manifest,
		Config:      defaultConfig(preview.Manifest.Config),
		Placement:   placement,
		AutoGrant:   autoGrant,
		Link:        linkForManifest(nil, syncwire.PluginManifest{}, preview.Manifest),
	}
	raw, err := marshalAndGuardPluginPayload(ctx, payload)
	if err != nil {
		return syncwire.PluginPayload{}, nil, err
	}
	return payload, raw, nil
}

// insertNewPluginRow 为新插件取版本号并落库，须在写入事务里调用。
func insertNewPluginRow(
	ctx context.Context, userID int64, syncID string, raw []byte, nowMs int64,
) (int64, error) {
	version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
	if err != nil {
		return 0, err
	}
	obj := &sync_entity.SyncObject{
		UserID:            userID,
		Kind:              sync_entity.KindPlugin,
		SyncID:            syncID,
		Version:           version,
		Payload:           string(raw),
		SyncUpdatedAt:     nowMs,
		OriginFingerprint: orgwrite.ServerOriginFingerprint,
		Createtime:        nowMs,
		Updatetime:        nowMs,
	}
	if err := sync_repo.SyncObject().Save(ctx, obj); err != nil {
		return 0, err
	}
	return version, nil
}

func buildUpdatedPluginPayload(
	ctx context.Context, curRaw string, preview *syncwire.PluginPreview, req syncwire.PluginInstallRequest,
) (syncwire.PluginPayload, string, error) {
	var cur syncwire.PluginPayload
	if err := json.Unmarshal([]byte(curRaw), &cur); err != nil {
		return syncwire.PluginPayload{}, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	if cur.Key != preview.Key {
		return syncwire.PluginPayload{}, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	placement, err := resolvePlacement(preview.Manifest, req.Placement, &cur.Placement)
	if err != nil {
		return syncwire.PluginPayload{}, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	fields := map[string]any{
		"name":        preview.Name,
		"version":     preview.Version,
		"description": preview.Description,
		"icon":        preview.Icon,
		"source":      preview.Source,
		"manifest":    preview.Manifest,
		"placement":   placement,
	}
	if len(cur.Config) > 0 {
		fields["config"] = pruneConfigForManifest(cur.Config, preview.Manifest.Config)
	}
	if link := linkForManifest(cur.Link, cur.Manifest, preview.Manifest); link != nil {
		fields["link"] = link
	}
	// 没有工具服务就没有工具，原来的工具设置不再指向任何东西。
	if len(preview.Manifest.Servers) == 0 && len(cur.ToolModes) > 0 {
		fields["tool_modes"] = map[string]string{}
	}
	mergedStr, err := orgwrite.MergeFields(curRaw, fields)
	if err != nil {
		return syncwire.PluginPayload{}, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	var merged syncwire.PluginPayload
	if err := json.Unmarshal([]byte(mergedStr), &merged); err != nil {
		return syncwire.PluginPayload{}, "", i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := guardPluginPayload(ctx, []byte(mergedStr)); err != nil {
		return syncwire.PluginPayload{}, "", err
	}
	return merged, mergedStr, nil
}

// defaultConfig 取清单给出的普通配置默认值；密钥的默认值不进同步。
func defaultConfig(schema []syncwire.PluginConfigItem) map[string]string {
	out := map[string]string{}
	for _, item := range schema {
		if !item.Secret && item.Default != "" {
			out[item.Key] = item.Default
		}
	}
	return out
}

// linkForManifest 给出安装或更新后的事件订阅与回调权限，规则与桌面端自己安装时相同：第一次
// 声明的事件、答复与审批默认打开，开新会话要先选 agent、默认关着；用户已有的选择不改，新版本
// 不再声明的也留着。existing 为 nil 时按清单取默认；清单没有事件与回调时原样返回 existing。
func linkForManifest(existing *syncwire.PluginLink, before, after syncwire.PluginManifest) *syncwire.PluginLink {
	if len(after.Events) == 0 && len(after.Callbacks) == 0 {
		return existing
	}
	out := syncwire.PluginLink{IncludeBody: after.EventBody}
	if existing != nil {
		out = *existing
	} else {
		before = syncwire.PluginManifest{}
	}
	events := map[string]bool{}
	maps.Copy(events, out.Events)
	for _, event := range after.Events {
		if _, chosen := events[event]; !chosen && !slices.Contains(before.Events, event) {
			events[event] = true
		}
	}
	out.Events = events
	added := func(callback string) bool {
		return slices.Contains(after.Callbacks, callback) && !slices.Contains(before.Callbacks, callback)
	}
	out.Can.Reply = out.Can.Reply || added(pluginspec.CallbackReply)
	out.Can.Approve = out.Can.Approve || added(pluginspec.CallbackApprove)
	return &out
}

// pruneConfigForManifest 在插件更新时只保留新清单里仍然声明为非密钥的配置键，避免旧版本
// 遗留的已删除或改为密钥的键被 syncwire.GuardPayload 拒收。
func pruneConfigForManifest(cfg map[string]string, schema []syncwire.PluginConfigItem) map[string]string {
	allowed := make(map[string]struct{}, len(schema))
	for _, item := range schema {
		if !item.Secret {
			allowed[item.Key] = struct{}{}
		}
	}
	out := make(map[string]string, len(cfg))
	for k, v := range cfg {
		if _, ok := allowed[k]; ok {
			out[k] = v
		}
	}
	return out
}

func resolvePlacement(
	manifest syncwire.PluginManifest, requested, existing *syncwire.PluginPlacement,
) (syncwire.PluginPlacement, error) {
	var pl syncwire.PluginPlacement
	switch {
	case requested != nil:
		pl = *requested
	case existing != nil:
		pl = *existing
	default:
		pl = syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession}
	}
	pl.Mode = strings.TrimSpace(pl.Mode)
	if pl.Mode == "" {
		pl.Mode = syncwire.PluginPlacementSession
	}
	pl.DeviceFingerprint = strings.TrimSpace(pl.DeviceFingerprint)
	switch pl.Mode {
	case syncwire.PluginPlacementSession:
		if uiplugin.RequiresDevice(manifest) {
			return syncwire.PluginPlacement{}, errInvalidRequest
		}
		pl.DeviceFingerprint = ""
	case syncwire.PluginPlacementDevice:
		if pl.DeviceFingerprint == "" {
			return syncwire.PluginPlacement{}, errInvalidRequest
		}
	default:
		return syncwire.PluginPlacement{}, errInvalidRequest
	}
	return pl, nil
}

func marshalAndGuardPluginPayload(ctx context.Context, p syncwire.PluginPayload) ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err := guardPluginPayload(ctx, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func guardPluginPayload(ctx context.Context, raw []byte) error {
	if err := syncwire.GuardPayload(syncwire.KindPlugin, raw); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := syncwire.RequirePayloadFields(syncwire.KindPlugin, raw); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}
