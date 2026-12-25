// Package plugin_preinstall_repo 管理 plugin_preinstalls 表的数据访问。
package plugin_preinstall_repo

import (
	"context"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/consts"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_preinstall_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source preinstall.go -destination mock_plugin_preinstall_repo/mock_preinstall.go

// PreinstallRepo 是附带插件预装记录的数据访问。记录只增不删（账号删除时随账号一起清）。
type PreinstallRepo interface {
	// Find 按（账号, 插件标识）取预装记录，没有返回 (nil, nil)。
	Find(ctx context.Context, userID int64, pluginKey string) (*plugin_preinstall_entity.PluginPreinstall, error)
	// Create 写入一条预装记录；同一个（账号, 插件标识）已有记录时不报错也不覆盖。
	Create(ctx context.Context, row *plugin_preinstall_entity.PluginPreinstall) error
	// ListActiveUserIDsMissing 按账号主键升序交回一批启用中的账号：这些账号至少缺少
	// keys 中的一个预装记录，且 id 大于 afterID。没有缺失时返回空。
	ListActiveUserIDsMissing(ctx context.Context, keys []string, afterID int64, limit int) ([]int64, error)
}

var defaultRepo PreinstallRepo

// Preinstall 返回已注册的仓储单例。
func Preinstall() PreinstallRepo { return defaultRepo }

// RegisterPreinstall 注册仓储单例。
func RegisterPreinstall(i PreinstallRepo) { defaultRepo = i }

// NewPreinstall 构造默认 GORM 实现。
func NewPreinstall() PreinstallRepo { return &preinstallRepo{} }

type preinstallRepo struct{}

func (r *preinstallRepo) Find(ctx context.Context, userID int64, pluginKey string) (*plugin_preinstall_entity.PluginPreinstall, error) {
	return dbutil.FindOne[plugin_preinstall_entity.PluginPreinstall](
		db.Ctx(ctx).Where("user_id=? AND plugin_key=?", userID, pluginKey))
}

func (r *preinstallRepo) Create(ctx context.Context, row *plugin_preinstall_entity.PluginPreinstall) error {
	return db.Ctx(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}

func (r *preinstallRepo) ListActiveUserIDsMissing(
	ctx context.Context, keys []string, afterID int64, limit int,
) ([]int64, error) {
	if len(keys) == 0 || limit <= 0 {
		return nil, nil
	}
	// 每个附带标识一条 NOT EXISTS，落在 uk_plugin_preinstalls_user_key 上；所有账号都
	// 有记录时整条查询直接返回空，不把账号交给上层逐个检查。
	conditions := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)+3)
	args = append(args, consts.ACTIVE, afterID)
	for _, key := range keys {
		conditions = append(conditions, "NOT EXISTS (SELECT 1 FROM plugin_preinstalls p WHERE p.user_id=u.id AND p.plugin_key=?)")
		args = append(args, key)
	}
	args = append(args, limit)
	query := "SELECT u.id FROM users u WHERE u.status=? AND u.id>? AND (" +
		strings.Join(conditions, " OR ") + ") ORDER BY u.id ASC LIMIT ?"
	var ids []int64
	if err := db.Ctx(ctx).Raw(query, args...).Scan(&ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}
