package automation_repo

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
)

// 本文件存触发收件箱（automation_inbox_events）：远程 / Webhook 触发写成一行，执行设备
// 认领后拿 10 分钟租约，确认即删除；过期由定时任务清掉。

//go:generate mockgen -source inbox.go -destination mock_automation_repo/mock_inbox.go

// InboxRepo 是触发收件箱的仓储接口。
type InboxRepo interface {
	// CountPending 数一条自动化还有多少条事件没被处理掉（待取与已租未确认都算）。上限
	// 检查用它：确认即删行，所以这个数就是「排队中」的全部。
	CountPending(ctx context.Context, userID int64, automationSyncID string) (int, error)
	// Enqueue 落一条事件。调用方（automation_svc.Enqueue）已经判过归属、上限与正文。
	Enqueue(ctx context.Context, event *automation_entity.InboxEvent) error
	// Claim 把一条自动化里**可取**的事件租给这台设备，最老的在前，至多 limit 条：
	// 未过期，且待取或租约已到期。锁定读（SELECT … FOR UPDATE）让两个副本、两次重试
	// 永远不会交出同一批事件；more 表示还有没交回的。返回的行已经写好租约字段。
	Claim(ctx context.Context, userID int64, automationSyncIDs []string, deviceFingerprint string,
		nowMs int64, limit int) (events []*automation_entity.InboxEvent, more bool, err error)
	// Ack 删掉这台设备租到的那些事件。别人的、已经处理掉的、未知的 id 都无害。
	Ack(ctx context.Context, userID int64, deviceFingerprint string, eventIDs []string) error
	// LockExpired 锁定读出已经过期的事件（全站，按 expires_at 最老的在前）：待取的，以及
	// 租约已经结束的已租事件。**只能在事务里调用**，删行与写「已过期」记录要和它同一个
	// 事务。
	LockExpired(ctx context.Context, nowMs int64, limit int) ([]*automation_entity.InboxEvent, error)
	// Delete 删掉这次处理过的事件。**只能在事务里调用**。
	Delete(ctx context.Context, userID int64, eventIDs []string) error
	// Automations 按 (user_id, automation_sync_id) 升序分页交出收件箱里还有事件的
	// (账号, 自动化)，至多 limit 条：过期任务据此找出已经删除的自动化留下的孤儿事件，
	// 避免前 limit 条全是存活自动化时后面的已删除自动化永远扫不到。
	Automations(ctx context.Context, afterUserID int64, afterSyncID string, limit int) ([]*InboxAutomation, error)
	// DeleteByAutomation 删掉一条自动化的**全部**事件，交回删掉的行数。只用于自动化已经
	// 删除（或载荷损坏）时的清场：这些事件不写运行记录。
	DeleteByAutomation(ctx context.Context, userID int64, automationSyncID string) (int64, error)
}

// InboxAutomation 是收件箱里还有事件的那条自动化的归属，只用于定期清场。
type InboxAutomation struct {
	UserID           int64  `gorm:"column:user_id"`
	AutomationSyncID string `gorm:"column:automation_sync_id"`
}

const (
	// inboxDeleteChunkSize 是一条 DELETE 的 IN 列表上限。确认与过期删除都按它分块：
	// 一次确认最多 50 条，但过期清理与将来的批量确认可能一次带上很多 id，而 MySQL 的
	// 占位符数量与语句长度都有上限。
	inboxDeleteChunkSize = 200
)

var defaultInbox InboxRepo

// Inbox 取收件箱事件仓储。
func Inbox() InboxRepo { return defaultInbox }

// RegisterInbox 让测试注入替身。
func RegisterInbox(i InboxRepo) { defaultInbox = i }

// NewInbox 造一份真实实现。
func NewInbox() InboxRepo { return &inboxRepo{} }

type inboxRepo struct{}

func (r *inboxRepo) CountPending(ctx context.Context, userID int64, automationSyncID string) (int, error) {
	var count int64
	err := db.Ctx(ctx).Model(&automation_entity.InboxEvent{}).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID).
		Count(&count).Error
	return int(count), err
}

func (r *inboxRepo) Enqueue(ctx context.Context, event *automation_entity.InboxEvent) error {
	return db.Ctx(ctx).Create(event).Error
}

// Claim 在一个事务里先锁住候选行再写租约。
//
// 只写一条 UPDATE … ORDER BY … LIMIT 是不够的：两个副本会同时选中同一批行，谁最后写
// 谁赢，而两边都已经把它们交给自己的调用方了。锁定读让后到的那一个在行锁上等，等到的
// 时候前一个已经提交，InnoDB 会用最新版本重新判定 WHERE，于是那批行不再落在结果里。
func (r *inboxRepo) Claim(
	ctx context.Context, userID int64, automationSyncIDs []string, deviceFingerprint string,
	nowMs int64, limit int,
) ([]*automation_entity.InboxEvent, bool, error) {
	if userID == 0 || deviceFingerprint == "" || len(automationSyncIDs) == 0 || limit <= 0 {
		return nil, false, nil
	}
	var (
		events []*automation_entity.InboxEvent
		more   bool
	)
	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		// 多取一条只为回答「还有没有」；多出来的那条不交出、不改写。
		if err := db.Ctx(txCtx).
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id=? AND automation_sync_id IN ? AND expires_at>? AND (state=? OR claimed_until<=?)",
				userID, automationSyncIDs, nowMs,
				automation_entity.InboxEventStatePending, nowMs).
			Order("received_at, id").
			Limit(limit + 1).
			Find(&events).Error; err != nil {
			return err
		}
		if len(events) > limit {
			events = events[:limit]
			more = true
		}
		if len(events) == 0 {
			return nil
		}
		ids := make([]string, len(events))
		leaseUntil := nowMs + syncwire.AutomationClaimLeaseMs
		for i, event := range events {
			ids[i] = event.EventID
		}
		if err := db.Ctx(txCtx).Model(&automation_entity.InboxEvent{}).
			Where("user_id=? AND event_id IN ?", userID, ids).
			Updates(map[string]any{
				"state":         automation_entity.InboxEventStateClaimed,
				"claimed_by":    deviceFingerprint,
				"claimed_until": leaseUntil,
				"updatetime":    nowMs,
			}).Error; err != nil {
			return err
		}
		for _, event := range events {
			event.State = automation_entity.InboxEventStateClaimed
			event.ClaimedBy = deviceFingerprint
			event.ClaimedUntil = leaseUntil
			event.Updatetime = nowMs
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return events, more, nil
}

func (r *inboxRepo) Ack(ctx context.Context, userID int64, deviceFingerprint string, eventIDs []string) error {
	if len(eventIDs) == 0 || deviceFingerprint == "" {
		return nil
	}
	for chunk := range chunks(eventIDs, inboxDeleteChunkSize) {
		if err := db.Ctx(ctx).
			Where("user_id=? AND claimed_by=? AND event_id IN ?", userID, deviceFingerprint, chunk).
			Delete(&automation_entity.InboxEvent{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *inboxRepo) LockExpired(ctx context.Context, nowMs int64, limit int) ([]*automation_entity.InboxEvent, error) {
	if limit <= 0 {
		return nil, nil
	}
	var events []*automation_entity.InboxEvent
	if err := db.Ctx(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		// 已租但租约还没结束的事件不算过期：那台设备可能正在处理它（会话可能停在等你
		// 处理过夜），租约结束后所有端才当它没被取走。
		Where("expires_at<=? AND (state=? OR claimed_until<=?)",
			nowMs, automation_entity.InboxEventStatePending, nowMs).
		Order("expires_at, id").
		Limit(limit).
		Find(&events).Error; err != nil {
		return nil, err
	}
	return events, nil
}

func (r *inboxRepo) Delete(ctx context.Context, userID int64, eventIDs []string) error {
	for chunk := range chunks(eventIDs, inboxDeleteChunkSize) {
		if err := db.Ctx(ctx).
			Where("user_id=? AND event_id IN ?", userID, chunk).
			Delete(&automation_entity.InboxEvent{}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *inboxRepo) Automations(
	ctx context.Context, afterUserID int64, afterSyncID string, limit int,
) ([]*InboxAutomation, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []*InboxAutomation
	q := db.Ctx(ctx).Model(&automation_entity.InboxEvent{}).
		Distinct("user_id", "automation_sync_id")
	if afterUserID > 0 || afterSyncID != "" {
		q = q.Where("(user_id>? OR (user_id=? AND automation_sync_id>?))",
			afterUserID, afterUserID, afterSyncID)
	}
	if err := q.
		Order("user_id, automation_sync_id").
		Limit(limit).
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *inboxRepo) DeleteByAutomation(ctx context.Context, userID int64, automationSyncID string) (int64, error) {
	res := db.Ctx(ctx).
		Where("user_id=? AND automation_sync_id=?", userID, automationSyncID).
		Delete(&automation_entity.InboxEvent{})
	return res.RowsAffected, res.Error
}

// chunks 按 size 切分，产出可以安全放进一条 IN 的那一段（复用底层数组的切片）。
func chunks[T any](items []T, size int) func(func([]T) bool) {
	return func(yield func([]T) bool) {
		for start := 0; start < len(items); start += size {
			end := min(start+size, len(items))
			if !yield(items[start:end]) {
				return
			}
		}
	}
}
