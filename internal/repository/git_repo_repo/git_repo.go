// Package git_repo_repo 是 git_repos 表的数据访问层。
package git_repo_repo

import (
	"context"
	"time"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source git_repo.go -destination mock_git_repo_repo/mock_git_repo.go

// GitRepoRepo 是 git_repos 的数据访问接口。查不到的单行读取一律返回 (nil, nil)。
type GitRepoRepo interface {
	Find(ctx context.Context, id int64) (*git_repo_entity.GitRepo, error)
	FindByProject(ctx context.Context, userID int64, projectSyncID string) (*git_repo_entity.GitRepo, error)
	ListByUser(ctx context.Context, userID int64) ([]*git_repo_entity.GitRepo, error)
	Create(ctx context.Context, row *git_repo_entity.GitRepo) error
	UpdateStatus(ctx context.Context, id int64, status int8, nowMs int64) error
	UpdateSizeAndBranch(ctx context.Context, id int64, sizeBytes int64, defaultBranch string, nowMs int64) error
	UpdateUpstreamConfig(ctx context.Context, id int64, upstreamURL, tokenEnc, upstreamState string, nowMs int64) error
	UpdateSyncStatus(ctx context.Context, id int64, syncAt int64, ok bool, errCode, errDetail, upstreamState, pendingPushBranch string, nowMs int64) error
	UpdateUpstreamToken(ctx context.Context, id int64, tokenEnc string, nowMs int64) error
	ListEnabledWithUpstream(ctx context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error)
	ListWithUpstreamToken(ctx context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error)
	Delete(ctx context.Context, id int64) (bool, error)
	SumSizeByUser(ctx context.Context, userID int64) (int64, error)
}

var defaultRepo GitRepoRepo

func GitRepo() GitRepoRepo          { return defaultRepo }
func RegisterGitRepo(i GitRepoRepo) { defaultRepo = i }
func NewGitRepo() GitRepoRepo       { return &repo{} }

type repo struct{}

func (r *repo) Find(ctx context.Context, id int64) (*git_repo_entity.GitRepo, error) {
	return dbutil.FindOne[git_repo_entity.GitRepo](db.Ctx(ctx).Where("id=?", id))
}

func (r *repo) FindByProject(ctx context.Context, userID int64, projectSyncID string) (*git_repo_entity.GitRepo, error) {
	return dbutil.FindOne[git_repo_entity.GitRepo](
		db.Ctx(ctx).Where("user_id=? AND project_sync_id=?", userID, projectSyncID))
}

func (r *repo) ListByUser(ctx context.Context, userID int64) ([]*git_repo_entity.GitRepo, error) {
	var out []*git_repo_entity.GitRepo
	if err := db.Ctx(ctx).Where("user_id=?", userID).Order("id").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) Create(ctx context.Context, row *git_repo_entity.GitRepo) error {
	if row.Createtime == 0 {
		row.Createtime = time.Now().UnixMilli()
	}
	if row.Updatetime == 0 {
		row.Updatetime = row.Createtime
	}
	return db.Ctx(ctx).Create(row).Error
}

func (r *repo) UpdateStatus(ctx context.Context, id int64, status int8, nowMs int64) error {
	return db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).Where("id=?", id).Updates(map[string]any{
		"status":     status,
		"updatetime": nowMs,
	}).Error
}

func (r *repo) UpdateSizeAndBranch(ctx context.Context, id int64, sizeBytes int64, defaultBranch string, nowMs int64) error {
	return db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).Where("id=?", id).Updates(map[string]any{
		"size_bytes":     sizeBytes,
		"default_branch": defaultBranch,
		"updatetime":     nowMs,
	}).Error
}

func (r *repo) UpdateUpstreamConfig(ctx context.Context, id int64, upstreamURL, tokenEnc, upstreamState string, nowMs int64) error {
	updates := map[string]any{
		"upstream_url":       upstreamURL,
		"upstream_token_enc": tokenEnc,
		"upstream_state":     upstreamState,
		"updatetime":         nowMs,
	}
	if upstreamURL == "" {
		updates["last_sync_at"] = int64(0)
		updates["last_sync_ok"] = false
		updates["last_sync_error_code"] = ""
		updates["last_sync_error_detail"] = ""
		updates["pending_push_branch"] = ""
	} else if upstreamState != git_repo_entity.UpstreamStatePendingPush {
		updates["pending_push_branch"] = ""
	}
	return db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).Where("id=?", id).Updates(updates).Error
}

func (r *repo) UpdateSyncStatus(ctx context.Context, id int64, syncAt int64, ok bool, errCode, errDetail, upstreamState, pendingPushBranch string, nowMs int64) error {
	return db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).Where("id=?", id).Updates(map[string]any{
		"last_sync_at":           syncAt,
		"last_sync_ok":           ok,
		"last_sync_error_code":   errCode,
		"last_sync_error_detail": errDetail,
		"upstream_state":         upstreamState,
		"pending_push_branch":    pendingPushBranch,
		"updatetime":             nowMs,
	}).Error
}

func (r *repo) UpdateUpstreamToken(ctx context.Context, id int64, tokenEnc string, nowMs int64) error {
	return db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).Where("id=?", id).Updates(map[string]any{
		"upstream_token_enc": tokenEnc,
		"updatetime":         nowMs,
	}).Error
}

func (r *repo) ListEnabledWithUpstream(ctx context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error) {
	var out []*git_repo_entity.GitRepo
	err := db.Ctx(ctx).
		Where("status=? AND upstream_url<>'' AND id>?", git_repo_entity.StatusEnabled, afterID).
		Order("id").
		Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) ListWithUpstreamToken(ctx context.Context, afterID int64, limit int) ([]*git_repo_entity.GitRepo, error) {
	var out []*git_repo_entity.GitRepo
	err := db.Ctx(ctx).
		Where("upstream_token_enc<>'' AND id>?", afterID).
		Order("id").
		Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (r *repo) Delete(ctx context.Context, id int64) (bool, error) {
	res := db.Ctx(ctx).Where("id=?", id).Delete(&git_repo_entity.GitRepo{})
	return res.RowsAffected > 0, res.Error
}

func (r *repo) SumSizeByUser(ctx context.Context, userID int64) (int64, error) {
	var total int64
	err := db.Ctx(ctx).Model(&git_repo_entity.GitRepo{}).
		Select("COALESCE(SUM(size_bytes), 0)").
		Where("user_id=?", userID).
		Scan(&total).Error
	return total, err
}
