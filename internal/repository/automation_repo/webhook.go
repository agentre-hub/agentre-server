package automation_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

// 本文件存自动化 Webhook 的地址（automation_webhooks）：一条自动化一行，token 的摘要
// 用来按地址找行，token 与签名密钥的密文用来把地址与「设了没设」一直答得出来。
//
// 管理端的三条写都是同一行上的整格替换（换 token、换签名密钥），入口只有一条只读查询。

//go:generate mockgen -source webhook.go -destination mock_automation_repo/mock_webhook.go

// WebhookRepo 是自动化 Webhook 地址的仓储接口。
type WebhookRepo interface {
	// Find 取一条自动化的地址行，查不到返回 (nil, nil)。所有查询按账号圈定范围。
	Find(ctx context.Context, userID int64, automationSyncID string) (*automation_entity.Webhook, error)
	// FindByDigest 按 token 的摘要全局定位一行：入口手里只有 token，账号就在这一行上。
	FindByDigest(ctx context.Context, digest string) (*automation_entity.Webhook, error)
	// Create 落一行（首次开启）。摘要撞唯一键时的错误原样交回，由服务层区分「另一份
	// 并发请求刚刚建好」与「摘要碰撞」。
	Create(ctx context.Context, row *automation_entity.Webhook) error
	// Rotate 换掉同一行上的 token（摘要 + 密文），交回是否真的改到了一行——没有这一行
	// （自动化刚被删）时服务层据此回 404，而不是假装成功。
	Rotate(ctx context.Context, userID int64, automationSyncID, digest, sealedToken string, nowMs int64) (bool, error)
	// SetSecret 只写签名密钥那一格（空串 = 清除），交回是否真的改到了一行。
	SetSecret(ctx context.Context, userID int64, automationSyncID, sealedSecret string, nowMs int64) (bool, error)
	// ListAllAfter 跨账号按主键升序取 id > afterID 的行，至多 limit 行。
	// 只服务启动期加密密钥检查与轮换，不是某个账号的读路径。
	ListAllAfter(ctx context.Context, afterID int64, limit int) ([]*automation_entity.Webhook, error)
	// ResealToken 仅在当前行的 token_sealed 仍等于 oldSealed 时替换为 newSealed，
	// 不动 token_digest 与 updatetime。0 行受影响（已被并发 Rotate、别的副本重封或删除）
	// 交回 (false, nil)。
	ResealToken(ctx context.Context, id int64, oldSealed, newSealed string) (bool, error)
	// ResealSecret 仅在当前行的 secret_sealed 仍等于 oldSealed 时替换为 newSealed，
	// 不动 token_digest、token_sealed 与 updatetime。0 行受影响交回 (false, nil)。
	ResealSecret(ctx context.Context, id int64, oldSealed, newSealed string) (bool, error)
}

var defaultWebhook WebhookRepo

// Webhook 取自动化 Webhook 地址仓储。
func Webhook() WebhookRepo { return defaultWebhook }

// RegisterWebhook 让测试注入替身。
func RegisterWebhook(w WebhookRepo) { defaultWebhook = w }

// NewWebhook 造一份真实实现。
func NewWebhook() WebhookRepo { return &webhookRepo{} }

type webhookRepo struct{}

func (r *webhookRepo) Find(ctx context.Context, userID int64, automationSyncID string) (*automation_entity.Webhook, error) {
	return dbutil.FindOne[automation_entity.Webhook](db.Ctx(ctx).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID))
}

func (r *webhookRepo) FindByDigest(ctx context.Context, digest string) (*automation_entity.Webhook, error) {
	if digest == "" {
		return nil, nil
	}
	return dbutil.FindOne[automation_entity.Webhook](db.Ctx(ctx).Where("token_digest=?", digest))
}

func (r *webhookRepo) Create(ctx context.Context, row *automation_entity.Webhook) error {
	return db.Ctx(ctx).Create(row).Error
}

func (r *webhookRepo) Rotate(
	ctx context.Context, userID int64, automationSyncID, digest, sealedToken string, nowMs int64,
) (bool, error) {
	if digest == "" || sealedToken == "" {
		return false, nil
	}
	res := db.Ctx(ctx).Model(&automation_entity.Webhook{}).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID).
		Updates(map[string]any{
			"token_digest": digest,
			"token_sealed": sealedToken,
			"updatetime":   nowMs,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *webhookRepo) SetSecret(
	ctx context.Context, userID int64, automationSyncID, sealedSecret string, nowMs int64,
) (bool, error) {
	res := db.Ctx(ctx).Model(&automation_entity.Webhook{}).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID).
		Updates(map[string]any{"secret_sealed": sealedSecret, "updatetime": nowMs})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *webhookRepo) ListAllAfter(ctx context.Context, afterID int64, limit int) ([]*automation_entity.Webhook, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []*automation_entity.Webhook
	if err := db.Ctx(ctx).Where("id>?", afterID).Order("id ASC").Limit(limit).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *webhookRepo) ResealToken(ctx context.Context, id int64, oldSealed, newSealed string) (bool, error) {
	if oldSealed == "" || newSealed == "" || oldSealed == newSealed {
		return false, nil
	}
	res := db.Ctx(ctx).Model(&automation_entity.Webhook{}).
		Where("id=? AND token_sealed=?", id, oldSealed).
		Updates(map[string]any{"token_sealed": newSealed})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *webhookRepo) ResealSecret(ctx context.Context, id int64, oldSealed, newSealed string) (bool, error) {
	if oldSealed == "" || newSealed == "" || oldSealed == newSealed {
		return false, nil
	}
	res := db.Ctx(ctx).Model(&automation_entity.Webhook{}).
		Where("id=? AND secret_sealed=?", id, oldSealed).
		Updates(map[string]any{"secret_sealed": newSealed})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}
