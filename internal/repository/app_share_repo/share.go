// Package app_share_repo 是应用分享表（app_shares）与网页内容表（app_share_contents）的数据访问层。
package app_share_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source share.go -destination mock_app_share_repo/mock_share.go

// AppShareRepo 抽象应用分享及其网页内容快照的持久化操作。
type AppShareRepo interface {
	Create(ctx context.Context, share *app_share_entity.AppShare) error
	FindByID(ctx context.Context, id int64) (*app_share_entity.AppShare, error)
	FindByPrefix(ctx context.Context, prefix string) (*app_share_entity.AppShare, error)
	FindByTarget(ctx context.Context, userID int64, kind, ref, deviceFingerprint string) (*app_share_entity.AppShare, error)
	ListByUser(ctx context.Context, userID int64) ([]*app_share_entity.AppShare, error)
	Update(ctx context.Context, share *app_share_entity.AppShare) error
	IncrementOpenCount(ctx context.Context, id int64) error
	Delete(ctx context.Context, id int64) error
	DeleteByDevice(ctx context.Context, userID int64, deviceFingerprint string) error

	UpsertContent(ctx context.Context, content *app_share_entity.AppShareContent) error
	FindContent(ctx context.Context, shareID int64) (*app_share_entity.AppShareContent, error)
	DeleteContent(ctx context.Context, shareID int64) error
}

var defaultRepo AppShareRepo

func Share() AppShareRepo          { return defaultRepo }
func RegisterShare(i AppShareRepo) { defaultRepo = i }
func NewShare() AppShareRepo       { return &repo{} }

type repo struct{}

func (r *repo) Create(ctx context.Context, share *app_share_entity.AppShare) error {
	return db.Ctx(ctx).Create(share).Error
}

func (r *repo) FindByID(ctx context.Context, id int64) (*app_share_entity.AppShare, error) {
	return dbutil.FindOne[app_share_entity.AppShare](db.Ctx(ctx).Where("id=?", id))
}

func (r *repo) FindByPrefix(ctx context.Context, prefix string) (*app_share_entity.AppShare, error) {
	return dbutil.FindOne[app_share_entity.AppShare](db.Ctx(ctx).Where("prefix=?", prefix))
}

func (r *repo) FindByTarget(
	ctx context.Context, userID int64, kind, ref, deviceFingerprint string,
) (*app_share_entity.AppShare, error) {
	return dbutil.FindOne[app_share_entity.AppShare](
		db.Ctx(ctx).Where("user_id=? AND kind=? AND ref=? AND device_fingerprint=?",
			userID, kind, ref, deviceFingerprint))
}

func (r *repo) ListByUser(ctx context.Context, userID int64) ([]*app_share_entity.AppShare, error) {
	var rows []*app_share_entity.AppShare
	if err := db.Ctx(ctx).Where("user_id=?", userID).
		Order("createtime DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *repo) Update(ctx context.Context, share *app_share_entity.AppShare) error {
	return db.Ctx(ctx).Model(&app_share_entity.AppShare{}).
		Where("id=?", share.ID).
		Updates(map[string]any{
			"mapping_id":       share.MappingID,
			"prefix":           share.Prefix,
			"status":           share.Status,
			"password_hash":    share.PasswordHash,
			"password_version": share.PasswordVersion,
			"expires_at":       share.ExpiresAt,
			"visitor_aware":    share.VisitorAware,
			"uses_agents":      share.UsesAgents,
			"agent_ack":        share.AgentAck,
			"title":            share.Title,
			"content_sha256":   share.ContentSHA256,
			"updatetime":       share.Updatetime,
		}).Error
}

func (r *repo) IncrementOpenCount(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Model(&app_share_entity.AppShare{}).
		Where("id=?", id).
		UpdateColumn("open_count", gorm.Expr("open_count + 1")).Error
}

func (r *repo) Delete(ctx context.Context, id int64) error {
	return db.Ctx(ctx).Where("id=?", id).Delete(&app_share_entity.AppShare{}).Error
}

func (r *repo) DeleteByDevice(ctx context.Context, userID int64, deviceFingerprint string) error {
	return db.Ctx(ctx).
		Where("user_id=? AND kind=? AND device_fingerprint=?",
			userID, app_share_entity.KindProgram, deviceFingerprint).
		Delete(&app_share_entity.AppShare{}).Error
}

func (r *repo) UpsertContent(ctx context.Context, content *app_share_entity.AppShareContent) error {
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "share_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"html", "updatetime"}),
	}).Create(content).Error
}

func (r *repo) FindContent(ctx context.Context, shareID int64) (*app_share_entity.AppShareContent, error) {
	return dbutil.FindOne[app_share_entity.AppShareContent](db.Ctx(ctx).Where("share_id=?", shareID))
}

func (r *repo) DeleteContent(ctx context.Context, shareID int64) error {
	return db.Ctx(ctx).Where("share_id=?", shareID).Delete(&app_share_entity.AppShareContent{}).Error
}
