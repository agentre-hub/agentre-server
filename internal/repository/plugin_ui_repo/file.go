// Package plugin_ui_repo 管理 plugin_ui_files 表的数据访问。
package plugin_ui_repo

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
)

//go:generate mockgen -source file.go -destination mock_plugin_ui_repo/mock_file.go

const batchSize = 200

// FileRepo 是插件界面文件元数据仓储接口。
type FileRepo interface {
	Find(ctx context.Context, userID int64, sha256 string) (*plugin_ui_entity.PluginUIFile, error)
	FindBatch(ctx context.Context, userID int64, sha256s []string) (map[string]*plugin_ui_entity.PluginUIFile, error)
	Create(ctx context.Context, row *plugin_ui_entity.PluginUIFile) error
	TouchReferenced(ctx context.Context, userID int64, sha256 string, nowMs int64) error
	TouchReferencedBatch(ctx context.Context, userID int64, sha256s []string, nowMs int64) error
	SumSizeByUser(ctx context.Context, userID int64) (int64, error)
	ListStaleAfter(ctx context.Context, cutoffMs int64, afterID int64, limit int) ([]*plugin_ui_entity.PluginUIFile, error)
	DeleteIfStale(ctx context.Context, id int64, cutoffMs int64) (int64, error)
}

var defaultRepo FileRepo

// File 返回已注册的仓储单例。
func File() FileRepo { return defaultRepo }

// RegisterFile 注册仓储单例。
func RegisterFile(i FileRepo) { defaultRepo = i }

// NewFile 构造默认 GORM 实现。
func NewFile() FileRepo { return &repo{} }

type repo struct{}

func (r *repo) Find(ctx context.Context, userID int64, sha256 string) (*plugin_ui_entity.PluginUIFile, error) {
	var row plugin_ui_entity.PluginUIFile
	err := db.Ctx(ctx).Where("user_id=? AND sha256=?", userID, sha256).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *repo) FindBatch(ctx context.Context, userID int64, sha256s []string) (map[string]*plugin_ui_entity.PluginUIFile, error) {
	out := make(map[string]*plugin_ui_entity.PluginUIFile, len(sha256s))
	if len(sha256s) == 0 {
		return out, nil
	}
	for start := 0; start < len(sha256s); start += batchSize {
		chunk := sha256s[start:min(start+batchSize, len(sha256s))]
		var rows []*plugin_ui_entity.PluginUIFile
		if err := db.Ctx(ctx).Where("user_id=? AND sha256 IN ?", userID, chunk).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row != nil {
				out[row.SHA256] = row
			}
		}
	}
	return out, nil
}

func (r *repo) Create(ctx context.Context, row *plugin_ui_entity.PluginUIFile) error {
	return db.Ctx(ctx).Create(row).Error
}

func (r *repo) TouchReferenced(ctx context.Context, userID int64, sha256 string, nowMs int64) error {
	return db.Ctx(ctx).Model(&plugin_ui_entity.PluginUIFile{}).
		Where("user_id=? AND sha256=? AND last_referenced_at<?", userID, sha256, nowMs).
		Update("last_referenced_at", nowMs).Error
}

func (r *repo) TouchReferencedBatch(ctx context.Context, userID int64, sha256s []string, nowMs int64) error {
	for start := 0; start < len(sha256s); start += batchSize {
		chunk := sha256s[start:min(start+batchSize, len(sha256s))]
		if err := db.Ctx(ctx).Model(&plugin_ui_entity.PluginUIFile{}).
			Where("user_id=? AND sha256 IN ? AND last_referenced_at<?", userID, chunk, nowMs).
			Update("last_referenced_at", nowMs).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *repo) SumSizeByUser(ctx context.Context, userID int64) (int64, error) {
	var total int64
	err := db.Ctx(ctx).Model(&plugin_ui_entity.PluginUIFile{}).
		Select("COALESCE(SUM(size), 0)").
		Where("user_id=?", userID).
		Scan(&total).Error
	return total, err
}

func (r *repo) ListStaleAfter(ctx context.Context, cutoffMs int64, afterID int64, limit int) ([]*plugin_ui_entity.PluginUIFile, error) {
	var rows []*plugin_ui_entity.PluginUIFile
	err := db.Ctx(ctx).
		Where("id>? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?)", afterID, cutoffMs, cutoffMs).
		Order("id ASC").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}

func (r *repo) DeleteIfStale(ctx context.Context, id int64, cutoffMs int64) (int64, error) {
	res := db.Ctx(ctx).
		Where("id=? AND createtime<? AND (last_referenced_at=0 OR last_referenced_at<?)", id, cutoffMs, cutoffMs).
		Delete(&plugin_ui_entity.PluginUIFile{})
	return res.RowsAffected, res.Error
}
