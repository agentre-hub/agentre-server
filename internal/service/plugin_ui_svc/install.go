package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
)

// resolveClaimConflicts 检查即将启用（或保持启用）的插件声明的界面接管是否与账号内
// 其它已启用插件冲突；当 replaceSyncIDs 覆盖全部占用者时在当前事务内停用它们并返回空，
// 否则返回占用者清单且不修改任何行。
//
// 任务 27 填入实际的占用检查与原子替换逻辑；当前恒返回无冲突。
func resolveClaimConflicts(
	_ context.Context,
	_ int64,
	_ string,
	_ bool,
	_ *syncwire.PluginManifestUI,
	_ []*sync_entity.SyncObject,
	_ []string,
) ([]syncwire.PluginClaimConflict, error) {
	return nil, nil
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
		if syncID != "" {
			if err := precheckExistingPlugin(ctx, userID, syncID, key); err != nil {
				return err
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

			livePlugins, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPlugin})
			if err != nil {
				return err
			}

			if existing == nil {
				for _, row := range livePlugins {
					if row == nil || row.IsDeleted() {
						continue
					}
					var cur syncwire.PluginPayload
					if json.Unmarshal([]byte(row.Payload), &cur) == nil && cur.Key == preview.Key {
						return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.PluginKeyExists)
					}
				}
				targetSyncID := syncID
				if targetSyncID == "" {
					targetSyncID = s.newSyncID(nowMs)
				}
				payload, raw, err := buildNewPluginPayload(ctx, preview, req)
				if err != nil {
					return err
				}
				conflicts, err := resolveClaimConflicts(
					ctx, userID, targetSyncID, payload.Enabled, payload.Manifest.UI, livePlugins, req.ReplaceSyncIDs,
				)
				if err != nil {
					return err
				}
				if len(conflicts) > 0 {
					outcome = "conflict"
					result = &syncwire.PluginInstallResult{Conflicts: conflicts}
					return nil
				}
				version, err := sync_repo.SyncState().NextVersion(ctx, userID, 1)
				if err != nil {
					return err
				}
				obj := &sync_entity.SyncObject{
					UserID:            userID,
					Kind:              sync_entity.KindPlugin,
					SyncID:            targetSyncID,
					Version:           version,
					Payload:           string(raw),
					SyncUpdatedAt:     nowMs,
					OriginFingerprint: orgwrite.ServerOriginFingerprint,
					Createtime:        nowMs,
					Updatetime:        nowMs,
				}
				if err := sync_repo.SyncObject().Save(ctx, obj); err != nil {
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
			conflicts, err := resolveClaimConflicts(
				ctx, userID, existing.SyncID, payload.Enabled, payload.Manifest.UI, livePlugins, req.ReplaceSyncIDs,
			)
			if err != nil {
				return err
			}
			if len(conflicts) > 0 {
				outcome = "conflict"
				result = &syncwire.PluginInstallResult{Conflicts: conflicts}
				return nil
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

func precheckExistingPlugin(ctx context.Context, userID int64, syncID, key string) error {
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return err
	}
	if row == nil {
		return nil
	}
	if row.Kind != sync_entity.KindPlugin {
		return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	if row.IsDeleted() {
		return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
	}
	var cur syncwire.PluginPayload
	if err := json.Unmarshal([]byte(row.Payload), &cur); err != nil {
		return err
	}
	if cur.Key != key {
		return errInvalidRequest
	}
	return nil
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
	ctx context.Context, preview *syncwire.PluginPreview, req syncwire.PluginInstallRequest,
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
		Placement:   placement,
	}
	raw, err := marshalAndGuardPluginPayload(ctx, payload)
	if err != nil {
		return syncwire.PluginPayload{}, nil, err
	}
	return payload, raw, nil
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
	requiresDevice := manifest.Placement == syncwire.PluginPlacementDevice ||
		len(manifest.Events) > 0 ||
		len(manifest.Callbacks) > 0
	switch pl.Mode {
	case syncwire.PluginPlacementSession:
		if requiresDevice {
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
