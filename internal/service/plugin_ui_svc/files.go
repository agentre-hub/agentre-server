package plugin_ui_svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

const uniqueKeyUserSHA = "uk_plugin_ui_files_user_sha"

// OpenedUIFile 是核对过内容哈希的界面文件句柄；调用方负责关闭 File。
type OpenedUIFile struct {
	File    *os.File
	SHA256  string
	Size    int64
	ModTime time.Time
}

func (s *pluginUISvc) accountDir(userID int64) string {
	return filepath.Join(s.dataDir, strconv.FormatInt(userID, 10))
}

// filePath 仅由已鉴权的整数 userID 与已校验的 64 位小写十六进制哈希拼出，绝不接受外部路径片段。
func (s *pluginUISvc) filePath(userID int64, sha256Hex string) string {
	return filepath.Join(s.accountDir(userID), sha256Hex[:2], sha256Hex)
}

// tempDir 与正式文件在同一个共享卷上，改名才是原子的；崩溃留下的由定时回收收走。
func (s *pluginUISvc) tempDir() string { return filepath.Join(s.dataDir, ".tmp") }

// storeUIFiles 按内容哈希把界面文件存入共享卷并登记元数据；调用方必须已持有账号独占锁。
// 同账号下重复的哈希只计一次配额；超出 200 MB 上限时返回 errStorageFull 且不写任何文件。
func (s *pluginUISvc) storeUIFiles(
	ctx context.Context, userID int64, pluginDir string, files []syncwire.PluginUIFile,
) (hashes []string, totalBytes int64, err error) {
	if len(files) == 0 {
		return nil, 0, nil
	}
	unique := make([]syncwire.PluginUIFile, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	hashes = make([]string, 0, len(files))
	for _, f := range files {
		if !plugin_ui_entity.IsValidSHA256(f.SHA256) {
			return nil, 0, errInvalidRequest
		}
		if _, dup := seen[f.SHA256]; dup {
			continue
		}
		seen[f.SHA256] = struct{}{}
		unique = append(unique, f)
		hashes = append(hashes, f.SHA256)
		totalBytes += f.Size
	}

	repo := plugin_ui_repo.File()
	existing, err := repo.FindBatch(ctx, userID, hashes)
	if err != nil {
		return nil, 0, err
	}

	var addedBytes int64
	for _, f := range unique {
		if existing[f.SHA256] == nil {
			addedBytes += f.Size
		}
	}
	if addedBytes > 0 {
		used, err := repo.SumSizeByUser(ctx, userID)
		if err != nil {
			return nil, 0, err
		}
		if used+addedBytes > s.maxAccountBytes {
			return nil, 0, errStorageFull
		}
	}

	nowMs := s.now()
	for _, f := range unique {
		data, err := pluginspec.ReadUIFile(pluginDir, f)
		if err != nil {
			return nil, 0, specProblem(err, f.Path)
		}
		finalPath := s.filePath(userID, f.SHA256)
		if err := s.writeAtomic(finalPath, data); err != nil {
			return nil, 0, err
		}
		if existing[f.SHA256] != nil {
			if err := repo.TouchReferenced(ctx, userID, f.SHA256, nowMs); err != nil {
				return nil, 0, err
			}
			continue
		}
		err = repo.Create(ctx, &plugin_ui_entity.PluginUIFile{
			UserID:           userID,
			SHA256:           f.SHA256,
			Size:             f.Size,
			LastReferencedAt: nowMs,
			Createtime:       nowMs,
		})
		if err != nil {
			if dberr.IsDuplicateKey(err, uniqueKeyUserSHA) {
				if touchErr := repo.TouchReferenced(ctx, userID, f.SHA256, nowMs); touchErr != nil {
					return nil, 0, touchErr
				}
				continue
			}
			_ = os.Remove(finalPath)
			return nil, 0, err
		}
	}
	return hashes, totalBytes, nil
}

func (s *pluginUISvc) writeAtomic(finalPath string, data []byte) (err error) {
	if err := os.MkdirAll(s.tempDir(), 0o750); err != nil {
		return fmt.Errorf("plugin_ui_svc: mkdir temp: %w", err)
	}
	tmp, err := os.CreateTemp(s.tempDir(), "ui-*")
	if err != nil {
		return fmt.Errorf("plugin_ui_svc: create temp: %w", err)
	}
	tmpPath := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("plugin_ui_svc: write temp: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("plugin_ui_svc: fsync temp: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("plugin_ui_svc: close temp: %w", err)
	}
	if err = os.MkdirAll(filepath.Dir(finalPath), 0o750); err != nil {
		return fmt.Errorf("plugin_ui_svc: mkdir final: %w", err)
	}
	// 内容寻址：同名文件必然同内容，已有的直接被同样的字节替换，也顺带补回丢失的文件。
	if err = os.Rename(tmpPath, finalPath); err != nil {
		return fmt.Errorf("plugin_ui_svc: rename: %w", err)
	}
	return nil
}

func (s *pluginUISvc) OpenFile(ctx context.Context, userID int64, sha256Hex string) (*OpenedUIFile, error) {
	if userID <= 0 || !plugin_ui_entity.IsValidSHA256(sha256Hex) {
		return nil, ErrInvalidHash
	}
	row, err := plugin_ui_repo.File().Find(ctx, userID, sha256Hex)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, ErrFileNotFound
	}

	path := s.filePath(userID, sha256Hex)
	f, err := os.Open(path) //nolint:gosec // 路径仅由已鉴权整数 userID 与 64 位小写十六进制哈希拼出
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrFileNotFound
		}
		return nil, err
	}

	// 读取前核对磁盘文件的真实字节长度与 SHA-256，防止返回损坏或被篡改的文件。
	h := sha256.New()
	written, err := io.Copy(h, io.LimitReader(f, row.Size+1))
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if written != row.Size || hex.EncodeToString(h.Sum(nil)) != sha256Hex {
		_ = f.Close()
		logger.Ctx(ctx).Error("plugin_ui_svc: stored UI file integrity mismatch",
			zap.Int64("userId", userID),
			zap.String("sha256", sha256Hex),
			zap.Int64("expectedSize", row.Size),
			zap.Int64("actualSize", written),
			zap.String("outcome", "corrupted"),
		)
		return nil, errors.New("plugin_ui_svc: stored UI file hash mismatch")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}

	return &OpenedUIFile{
		File:    f,
		SHA256:  sha256Hex,
		Size:    row.Size,
		ModTime: time.UnixMilli(row.Createtime),
	}, nil
}

func (s *pluginUISvc) ListEnabledUI(ctx context.Context, userID int64) (*syncwire.PluginUIList, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPlugin})
	if err != nil {
		return nil, err
	}
	plugins := make([]syncwire.EnabledPluginUI, 0)
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var payload syncwire.PluginPayload
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			continue
		}
		if !payload.Enabled || payload.Manifest.UI == nil {
			continue
		}
		plugins = append(plugins, syncwire.EnabledPluginUI{
			SyncID:  row.SyncID,
			Key:     payload.Key,
			Name:    payload.Name,
			Version: payload.Version,
			UI:      *payload.Manifest.UI.Clone(),
			Config:  nonSecretConfig(payload.Config, payload.Manifest.Config),
		})
	}
	sort.SliceStable(plugins, func(i, j int) bool {
		if plugins[i].Key != plugins[j].Key {
			return plugins[i].Key < plugins[j].Key
		}
		return plugins[i].SyncID < plugins[j].SyncID
	})
	return &syncwire.PluginUIList{Plugins: plugins}, nil
}

func nonSecretConfig(cfg map[string]string, schema []syncwire.PluginConfigItem) map[string]string {
	if len(cfg) == 0 {
		return nil
	}
	secretKeys := make(map[string]struct{})
	for _, item := range schema {
		if item.Secret {
			secretKeys[item.Key] = struct{}{}
		}
	}
	out := make(map[string]string, len(cfg))
	for k, v := range cfg {
		if _, isSecret := secretKeys[k]; isSecret {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *pluginUISvc) PurgeAccountDir(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return nil
	}
	if err := os.RemoveAll(s.accountDir(userID)); err != nil {
		logger.Ctx(ctx).Warn("plugin_ui_svc: purge account dir failed",
			zap.Int64("userId", userID), zap.Error(err))
		return err
	}
	return nil
}
