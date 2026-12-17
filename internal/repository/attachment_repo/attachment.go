// Package attachment_repo 管理 review_attachments 表的数据访问。
package attachment_repo

import (
	"context"
	"errors"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
)

//go:generate mockgen -source attachment.go -destination mock_attachment_repo/mock_attachment_repo.go

const touchBatchSize = 200

// AttachmentRepo 是审阅附件元数据仓储接口。
type AttachmentRepo interface {
	Find(ctx context.Context, accountID int64, sha256 string) (*attachment_entity.ReviewAttachment, error)
	FindBatch(ctx context.Context, accountID int64, sha256s []string) (map[string]*attachment_entity.ReviewAttachment, error)
	Create(ctx context.Context, row *attachment_entity.ReviewAttachment) error
	TouchReferenced(ctx context.Context, accountID int64, sha256 string, nowMs int64) error
	TouchReferencedBatch(ctx context.Context, accountID int64, sha256s []string, nowMs int64) error
	SumSizeByAccount(ctx context.Context, accountID int64) (int64, error)
	StorageBytesByAllAccounts(ctx context.Context) (map[int64]int64, error)
	ListStaleAfter(ctx context.Context, cutoffMs int64, afterID int64, limit int) ([]*attachment_entity.ReviewAttachment, error)
	DeleteIfStale(ctx context.Context, id int64, cutoffMs int64) (int64, error)
}

var defaultRepo AttachmentRepo

// Attachment 返回已注册的仓储单例。
func Attachment() AttachmentRepo { return defaultRepo }

// RegisterAttachment 注册仓储单例。
func RegisterAttachment(i AttachmentRepo) { defaultRepo = i }

// NewAttachment 构造默认 GORM 实现。
func NewAttachment() AttachmentRepo { return &repo{} }

type repo struct{}

func (r *repo) Find(ctx context.Context, accountID int64, sha256 string) (*attachment_entity.ReviewAttachment, error) {
	var row attachment_entity.ReviewAttachment
	err := db.Ctx(ctx).Where("account_id=? AND sha256=?", accountID, sha256).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *repo) FindBatch(ctx context.Context, accountID int64, sha256s []string) (map[string]*attachment_entity.ReviewAttachment, error) {
	out := make(map[string]*attachment_entity.ReviewAttachment, len(sha256s))
	if len(sha256s) == 0 {
		return out, nil
	}
	for start := 0; start < len(sha256s); start += touchBatchSize {
		chunk := sha256s[start:min(start+touchBatchSize, len(sha256s))]
		var rows []*attachment_entity.ReviewAttachment
		if err := db.Ctx(ctx).Where("account_id=? AND sha256 IN ?", accountID, chunk).Find(&rows).Error; err != nil {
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

func (r *repo) Create(ctx context.Context, row *attachment_entity.ReviewAttachment) error {
	return db.Ctx(ctx).Create(row).Error
}

func (r *repo) TouchReferenced(ctx context.Context, accountID int64, sha256 string, nowMs int64) error {
	return db.Ctx(ctx).Model(&attachment_entity.ReviewAttachment{}).
		Where("account_id=? AND sha256=? AND last_referenced_at<?", accountID, sha256, nowMs).
		Update("last_referenced_at", nowMs).Error
}

func (r *repo) TouchReferencedBatch(ctx context.Context, accountID int64, sha256s []string, nowMs int64) error {
	for start := 0; start < len(sha256s); start += touchBatchSize {
		chunk := sha256s[start:min(start+touchBatchSize, len(sha256s))]
		if err := db.Ctx(ctx).Model(&attachment_entity.ReviewAttachment{}).
			Where("account_id=? AND sha256 IN ? AND last_referenced_at<?", accountID, chunk, nowMs).
			Update("last_referenced_at", nowMs).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *repo) SumSizeByAccount(ctx context.Context, accountID int64) (int64, error) {
	var total int64
	err := db.Ctx(ctx).Model(&attachment_entity.ReviewAttachment{}).
		Select("COALESCE(SUM(size), 0)").
		Where("account_id=?", accountID).
		Scan(&total).Error
	return total, err
}

func (r *repo) ListStaleAfter(ctx context.Context, cutoffMs int64, afterID int64, limit int) ([]*attachment_entity.ReviewAttachment, error) {
	var rows []*attachment_entity.ReviewAttachment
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
		Delete(&attachment_entity.ReviewAttachment{})
	return res.RowsAffected, res.Error
}
