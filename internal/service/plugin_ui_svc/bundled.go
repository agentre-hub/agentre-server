package plugin_ui_svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/pluginspec/bundled"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_preinstall_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 本文件给账号预装随产品附带的插件。身份、来源与「预装过」的约定见 bundled 包。

func (s *pluginUISvc) BundledKeys() []string {
	keys := make([]string, 0, len(s.bundled))
	for _, p := range s.bundled {
		keys = append(keys, p.Key)
	}
	return keys
}

// EnsureBundled 见 PluginUISvc。失败的不写记录，留给下一次；一个失败不影响其余的。
func (s *pluginUISvc) EnsureBundled(ctx context.Context, userID int64) error {
	var errs []error
	for _, p := range s.bundled {
		if err := s.ensureBundled(ctx, userID, p); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p.Key, err))
		}
	}
	return errors.Join(errs...)
}

func (s *pluginUISvc) ensureBundled(ctx context.Context, userID int64, p bundled.Plugin) error {
	if done, err := preinstalled(ctx, userID, p.Key); err != nil || done {
		return err
	}
	// 与安装、更新、文件回收互斥：它们改的是同一批界面文件。不联网，所以不占取回的名额。
	waitCtx, cancel := context.WithTimeout(ctx, s.limits.bundledLockWait)
	defer cancel()
	unlock, err := lockAccount(waitCtx, userID, s.limits.timeout)
	if err != nil {
		return fmt.Errorf("lock account: %w", err)
	}
	defer unlock()

	taken, err := bundledTaken(ctx, userID, p)
	if err != nil {
		return err
	}
	var preview *syncwire.PluginPreview
	if !taken {
		if preview, err = s.storeBundled(ctx, userID, p); err != nil {
			return err
		}
	}

	nowMs := s.now()
	var version int64
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		if done, err := preinstalled(ctx, userID, p.Key); err != nil || done {
			return err
		}
		taken, err := bundledTaken(ctx, userID, p)
		if err != nil {
			return err
		}
		if !taken {
			if preview == nil {
				return errors.New("the plugin holding the key was removed meanwhile")
			}
			if version, err = createBundled(ctx, userID, p, preview, nowMs); err != nil {
				return err
			}
		}
		return plugin_preinstall_repo.Preinstall().Create(ctx, &plugin_preinstall_entity.PluginPreinstall{
			UserID: userID, PluginKey: p.Key, Createtime: nowMs,
		})
	}); err != nil {
		return err
	}
	if version == 0 {
		return nil
	}
	orgwrite.Broadcast(ctx, userID, version)
	logger.Ctx(ctx).Info("plugin_ui_svc: bundled plugin preinstalled",
		zap.Int64("userId", userID), zap.String("pluginKey", p.Key), zap.String("version", p.Version))
	return nil
}

func preinstalled(ctx context.Context, userID int64, key string) (bool, error) {
	rec, err := plugin_preinstall_repo.Preinstall().Find(ctx, userID, key)
	return rec != nil, err
}

// bundledTaken 报告账号里已经有这个标识的插件，或预装的那一份已经在、哪怕只剩墓碑；都不再创建。
func bundledTaken(ctx context.Context, userID int64, p bundled.Plugin) (bool, error) {
	row, err := sync_repo.SyncObject().Find(ctx, userID, p.SyncID())
	if err != nil || row != nil {
		return row != nil, err
	}
	live, err := livePlugins(ctx, userID)
	if err != nil {
		return false, err
	}
	return hasLivePluginKey(live, p.Key), nil
}

// storeBundled 解开附带的插件，把界面文件存到账号名下。
func (s *pluginUISvc) storeBundled(ctx context.Context, userID int64, p bundled.Plugin) (*syncwire.PluginPreview, error) {
	if err := os.MkdirAll(s.tempDir(), 0o750); err != nil {
		return nil, fmt.Errorf("plugin_ui_svc: mkdir temp: %w", err)
	}
	dir, err := os.MkdirTemp(s.tempDir(), "bundled-")
	if err != nil {
		return nil, fmt.Errorf("plugin_ui_svc: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := p.Unpack(dir); err != nil {
		return nil, err
	}
	plugin, _, err := pluginspec.ParsePlugin(dir)
	if err != nil {
		return nil, err
	}
	preview := (&fetchedPlugin{dir: dir, plugin: plugin, source: p.Source()}).preview()
	if _, _, err := s.storeUIFiles(ctx, userID, dir, preview.Manifest.UI.Files()); err != nil {
		return nil, err
	}
	return preview, nil
}

// createBundled 写入预装的那一份，对全部 agent 可用；内容已由别的插件接管时停用着加入。
func createBundled(
	ctx context.Context, userID int64, p bundled.Plugin, preview *syncwire.PluginPreview, nowMs int64,
) (int64, error) {
	live, err := livePlugins(ctx, userID)
	if err != nil {
		return 0, err
	}
	req := syncwire.PluginInstallRequest{
		Disabled: len(claimOccupants(live, p.SyncID(), preview.Manifest.UI)) > 0,
	}
	_, raw, err := buildNewPluginPayload(ctx, preview, req, true)
	if err != nil {
		return 0, err
	}
	return insertNewPluginRow(ctx, userID, p.SyncID(), raw, nowMs)
}

// refuseUninstalledBundled 拒绝用预装的同步标识把卸载过的附带插件装回来：墓碑会被清理，预装记录不会。
func refuseUninstalledBundled(ctx context.Context, userID int64, syncID string) error {
	key, ok := strings.CutPrefix(syncID, bundled.SyncID(""))
	if !ok {
		return nil
	}
	done, err := preinstalled(ctx, userID, key)
	if err == nil && done {
		err = i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
	}
	return err
}

func hasLivePluginKey(rows []*sync_entity.SyncObject, key string) bool {
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var payload syncwire.PluginPayload
		if json.Unmarshal([]byte(row.Payload), &payload) == nil && payload.Key == key {
			return true
		}
	}
	return false
}
