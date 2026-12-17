package automation_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

// 过期清理的分批参数。一批锁定读的行数有上界，单次事务的锁范围因此有界；每次 cron 至多
// 拉这么多批，剩下的下一轮接着清——过期 24 小时之后再多等十分钟没人会察觉。
const (
	expireBatchSize = 500
	maxExpireBatch  = 20
	// inboxAutomationScanLimit 是「收件箱里还有事件的那些自动化」每轮扫多少条。自动化已经
	// 删除的事件要尽早丢掉（规格「删除自动化：收件箱里未处理的事件丢弃」），但这条扫描不该
	// 把全库一次读进内存；一轮清不完，下一轮接着清。
	inboxAutomationScanLimit = 500
)

// InboxSvc 是触发收件箱的服务端：远程 / Webhook 触发排进队列、执行设备认领与确认、过期
// 清理。server 不处理事件本身（不跑脚本、不开会话），只保证「一台设备处理一次」。
type InboxSvc interface {
	// Enqueue 把一次远程 / Webhook 触发写成一条收件箱事件，并在提交之后提醒执行设备。
	// 它是**唯一**的入口：Webhook 入口与 agrctl 账号执行器都走它。自动化停用不影响入队，
	// 不存在 / 已删除才是 404。
	Enqueue(ctx context.Context, in EnqueueInboxInput) (*syncwire.AutomationRunResult, error)
	// Claim 把调用设备是其执行设备的那些自动化里最老的事件租给它，至多
	// syncwire.AutomationInboxClaimLimit 条。
	Claim(ctx context.Context, in ClaimInboxInput) (*syncwire.AutomationInboxClaim, error)
	// Ack 确认调用设备已经持久处理的事件（确认即删除）。
	Ack(ctx context.Context, in AckInboxInput) error
	// Expire 删掉过期事件，并为每条仍然存活的自动化写一条 status=expired 的运行记录；
	// 已删除自动化的遗留事件（不管过期没有）一并清掉，且不写记录。由定时任务按周期触发。
	Expire(ctx context.Context) (InboxExpiryResult, error)
}

// EnqueueInboxInput 是一次入队。UserID 取自已验证的凭据（Webhook 入口取自 token 的归属），
// Body 是请求体原文。
type EnqueueInboxInput struct {
	UserID           int64
	AutomationSyncID string
	// Source 只能是 remote 或 webhook。
	Source  string
	Headers map[string]string
	Body    []byte
}

// ClaimInboxInput 是一次认领。UserID / DeviceID / Kind 取自已验证的凭据。
type ClaimInboxInput struct {
	UserID   int64
	DeviceID int64
	Kind     string
	// Limit <= 0 按契约上限；超过上限就地夹住。
	Limit int
}

// AckInboxInput 是一次确认。UserID / DeviceID / Kind 取自已验证的凭据。
type AckInboxInput struct {
	UserID   int64
	DeviceID int64
	Kind     string
	EventIDs []string
}

// InboxExpiryResult 是一轮过期清理的结果，只用于日志与排查。
type InboxExpiryResult struct {
	// Removed 是删掉的事件数；Runs 是写下的「已过期」记录数（已删除自动化的那些只删不写）。
	Removed int
	Runs    int
}

// OnlineChecker 是这个包需要的窄接口（ISP）：只问「这个指纹的机器现在在线吗」。
// bootstrap 用 relay_svc.Default() 结构性满足它。
type OnlineChecker interface {
	IsDaemonOnline(ctx context.Context, accountID int64, fingerprint string) (bool, error)
}

// noopOnlineChecker 是 SetOnlineChecker 之前的安全占位：未装配时一律按离线回答，而不是对
// nil 接口 panic。与 workspace_svc 的同名占位同一模式。
type noopOnlineChecker struct{}

func (noopOnlineChecker) IsDaemonOnline(context.Context, int64, string) (bool, error) {
	return false, nil
}

var onlineChecker OnlineChecker = noopOnlineChecker{}

// SetOnlineChecker 由 bootstrap 注入真实的 relay_svc；传 nil 时恢复成安全占位。
func SetOnlineChecker(c OnlineChecker) {
	if c == nil {
		onlineChecker = noopOnlineChecker{}
		return
	}
	onlineChecker = c
}

type inboxSvc struct {
	// now 是 server 的当前时刻（毫秒），注入而不是就地 time.Now()。
	now func() int64
	// newEventID / newRunUID 生成服务端的稳定标识（ULID）。注入是为了让测试与黄金样本
	// 拿得到确定的取值。
	newEventID func(nowMs int64) string
	newRunUID  func(nowMs int64) string
}

func newInboxSvc(now func() int64, newEventID, newRunUID func(nowMs int64) string) *inboxSvc {
	return &inboxSvc{now: now, newEventID: newEventID, newRunUID: newRunUID}
}

var defaultInbox InboxSvc = newInboxSvc(
	func() int64 { return time.Now().UnixMilli() },
	automation_entity.NewInboxEventID,
	automation_entity.NewRunUID,
)

// Inbox 取触发收件箱服务。
func Inbox() InboxSvc { return defaultInbox }

// SetInbox 让控制器与接口测试注入替身；传 nil 恢复成默认实现。
func SetInbox(s InboxSvc) {
	if s == nil {
		defaultInbox = newInboxSvc(
			func() int64 { return time.Now().UnixMilli() },
			automation_entity.NewInboxEventID,
			automation_entity.NewRunUID,
		)
		return
	}
	defaultInbox = s
}

func (s *inboxSvc) Enqueue(ctx context.Context, in EnqueueInboxInput) (*syncwire.AutomationRunResult, error) {
	if in.UserID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	if !automation_entity.IsKnownInboxSource(in.Source) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	payload, err := s.livePayload(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	// 执行设备为空（服务端建出来、还没指定设备）时 server 上没有哪台机器能接下这条事件，
	// 排进去只会等到过期；当成「没有这条自动化」回答，与 unknown / deleted 同一个出口。
	fingerprint := payload.ExecutionDeviceFingerprint
	if fingerprint == "" {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	nowMs := s.now()
	pending, err := automation_repo.Inbox().CountPending(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	if pending >= automation_entity.MaxPendingInboxEventsPerAutomation {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusTooManyRequests, code.AutomationInboxFull)
	}
	event, err := automation_entity.NewInboxEvent(in.UserID, s.newEventID(nowMs), in.AutomationSyncID,
		in.Source, in.Headers, in.Body, nowMs)
	if err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := automation_repo.Inbox().Enqueue(ctx, event); err != nil {
		return nil, err
	}
	// 提交之后再提醒：事件已经落库，提醒丢了最多让执行设备等下一次兜底拉取（30 秒级）。
	// 提醒失败**不**让入队失败——权威在数据库，不在通道。
	if err := accountchan_svc.Broadcast(ctx, in.UserID, accountchan_svc.Frame{
		Type: accountchan_svc.FrameTypeAutomationInbox, Devices: []string{fingerprint},
	}); err != nil {
		logger.Ctx(ctx).Warn("automation_svc.Enqueue: inbox signal failed",
			zap.Int64("userId", in.UserID), zap.String("deviceFingerprint", fingerprint), zap.Error(err))
	}
	return &syncwire.AutomationRunResult{
		EventID: event.EventID,
		Device:  s.deviceAnswer(ctx, in.UserID, fingerprint),
	}, nil
}

func (s *inboxSvc) Claim(ctx context.Context, in ClaimInboxInput) (*syncwire.AutomationInboxClaim, error) {
	device, err := usableDesktop(ctx, in.UserID, in.DeviceID, in.Kind)
	if err != nil {
		return nil, err
	}
	automationIDs, err := s.executedAutomations(ctx, in.UserID, device.Fingerprint)
	if err != nil {
		return nil, err
	}
	claim := &syncwire.AutomationInboxClaim{Events: []syncwire.AutomationTriggerEvent{}}
	if len(automationIDs) == 0 {
		return claim, nil
	}
	events, more, err := automation_repo.Inbox().Claim(ctx, in.UserID, automationIDs,
		device.Fingerprint, s.now(), clampInboxClaimLimit(in.Limit))
	if err != nil {
		return nil, err
	}
	for _, event := range events {
		claim.Events = append(claim.Events, event.TriggerEvent())
	}
	claim.More = more
	return claim, nil
}

func (s *inboxSvc) Ack(ctx context.Context, in AckInboxInput) error {
	device, err := usableDesktop(ctx, in.UserID, in.DeviceID, in.Kind)
	if err != nil {
		return err
	}
	ids := validInboxEventIDs(in.EventIDs)
	if len(ids) == 0 {
		return nil
	}
	return automation_repo.Inbox().Ack(ctx, in.UserID, device.Fingerprint, ids)
}

// Expire 分批清理过期事件。记录与删除在同一个事务里：要么事件没了、记录也在，要么两者都
// 没变，重跑的那一轮因此不会写第二条记录。
func (s *inboxSvc) Expire(ctx context.Context) (InboxExpiryResult, error) {
	var total InboxExpiryResult
	// 先清掉已删除自动化的遗留事件：它们既不该占着事件上限，也不该等到 24 小时后才消失
	// （规格「删除自动化」）。这一步不写运行记录——那条自动化已经打不开了。
	dropped, err := s.dropDeletedAutomations(ctx)
	if err != nil {
		return total, err
	}
	total.Removed += dropped
	for range maxExpireBatch {
		removed, runs, err := s.expireBatch(ctx)
		if err != nil {
			return total, err
		}
		total.Removed += removed
		total.Runs += runs
		if removed < expireBatchSize {
			break
		}
	}
	return total, nil
}

// dropDeletedAutomations 删掉那些自动化已经不存在（删除、从没同步上来）或载荷损坏的事件。
// 按 (user_id, automation_sync_id) 游标翻页扫，每页至多 inboxAutomationScanLimit 条，最多
// maxExpireBatch 页：避免前 500 条全是存活自动化时排在后面的已删除自动化永远扫不到。
func (s *inboxSvc) dropDeletedAutomations(ctx context.Context) (int, error) {
	var (
		removed     int
		afterUserID int64
		afterSyncID string
	)
	for range maxExpireBatch {
		refs, err := automation_repo.Inbox().Automations(ctx, afterUserID, afterSyncID, inboxAutomationScanLimit)
		if err != nil {
			return removed, err
		}
		if len(refs) == 0 {
			break
		}
		byUser := make(map[int64][]string)
		for _, ref := range refs {
			byUser[ref.UserID] = append(byUser[ref.UserID], ref.AutomationSyncID)
		}
		for userID, syncIDs := range byUser {
			objects, err := sync_repo.SyncObject().FindMany(ctx, userID, syncIDs)
			if err != nil {
				return removed, err
			}
			for _, syncID := range syncIDs {
				if _, ok := automationPayload(objects[syncID]); ok {
					continue
				}
				deleted, err := automation_repo.Inbox().DeleteByAutomation(ctx, userID, syncID)
				if err != nil {
					return removed, err
				}
				removed += int(deleted)
			}
		}
		if len(refs) < inboxAutomationScanLimit {
			break
		}
		last := refs[len(refs)-1]
		afterUserID, afterSyncID = last.UserID, last.AutomationSyncID
	}
	return removed, nil
}

// expireBatch 开一个事务处理一批过期事件。
func (s *inboxSvc) expireBatch(ctx context.Context) (int, int, error) {
	var removed, runs int
	nowMs := s.now()
	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		events, err := automation_repo.Inbox().LockExpired(txCtx, nowMs, expireBatchSize)
		if err != nil {
			return err
		}
		if len(events) == 0 {
			return nil
		}
		byUser := make(map[int64][]*automation_entity.InboxEvent)
		for _, event := range events {
			byUser[event.UserID] = append(byUser[event.UserID], event)
		}
		for userID, batch := range byUser {
			live, err := s.livePayloadsOf(txCtx, userID, batch)
			if err != nil {
				return err
			}
			for _, group := range groupByAutomation(batch) {
				payload := live[group.automationSyncID]
				if payload == nil {
					// 自动化已经删除或载荷损坏：事件直接丢，不写一条谁也打不开的记录。
					continue
				}
				run, err := s.expiredRun(userID, payload, group, nowMs)
				if err != nil {
					// 事件本身是 server 生成的，落到这里只可能是数据被外部改坏了。写不了记录
					// 也不能把它永远卡在队列里：记一条日志，照常把事件清掉，下一轮不再重复。
					logger.Ctx(ctx).Warn("automation_svc.Expire: cannot record expired events",
						zap.Int64("userId", userID), zap.String("automationSyncId", group.automationSyncID),
						zap.Int("events", len(group.events)), zap.Error(err))
					continue
				}
				if err := automation_repo.Run().Save(txCtx, run); err != nil {
					return err
				}
				// 「每条自动化保留最近 200 条」对 server 自己写的记录同样成立：执行设备也许
				// 再也不会上报（换机、离线），这一路不裁，过期记录就会无限长。
				if err := automation_repo.Run().Trim(txCtx, userID, group.automationSyncID,
					syncwire.AutomationRunsKeptPerAutomation); err != nil {
					return err
				}
				runs++
			}
			ids := make([]string, len(batch))
			for i, event := range batch {
				ids[i] = event.EventID
			}
			if err := automation_repo.Inbox().Delete(txCtx, userID, ids); err != nil {
				return err
			}
			removed += len(batch)
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return removed, runs, nil
}

// expiredRun 把一组过期事件收成一条「已过期」记录：fired_at 取最早那条的收到时刻，触发来源
// 也取它的（同一组通常是同一种来源，混合时以最早的那条为准），item_count 是这组的条数。
func (s *inboxSvc) expiredRun(
	userID int64, payload *syncwire.AutomationPayload,
	group inboxGroup, nowMs int64,
) (*automation_entity.Run, error) {
	oldest := group.events[0]
	for _, event := range group.events[1:] {
		if event.ReceivedAt < oldest.ReceivedAt {
			oldest = event
		}
	}
	return automation_entity.NewRun(userID, payload.ExecutionDeviceFingerprint, syncwire.AutomationRunReport{
		RunUID:           s.newRunUID(nowMs),
		Revision:         1,
		AutomationSyncID: group.automationSyncID,
		Status:           automation_entity.RunStatusExpired,
		Trigger:          oldest.Source,
		FiredAt:          oldest.ReceivedAt,
		ItemCount:        len(group.events),
	}, nowMs)
}

// livePayload 读一条自动化的当前存活载荷。不存在、已删除或载荷损坏一律 404：与运行记录
// 的读路径同一口径，区分开只会多给出一条不存在的自动化的信息。
func (s *inboxSvc) livePayload(
	ctx context.Context, userID int64, automationSyncID string,
) (*syncwire.AutomationPayload, error) {
	obj, err := sync_repo.SyncObject().Find(ctx, userID, automationSyncID)
	if err != nil {
		return nil, err
	}
	payload, ok := automationPayload(obj)
	if !ok {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	return payload, nil
}

// executedAutomations 交出「当前存活载荷里的执行设备就是这台机器」的那些自动化。
// 改执行设备因此自动把未认领的事件转给新设备：判据每次都现读载荷，事件上不存指纹。
func (s *inboxSvc) executedAutomations(
	ctx context.Context, userID int64, fingerprint string,
) ([]string, error) {
	if fingerprint == "" {
		return nil, nil
	}
	objects, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindAutomation})
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(objects))
	for _, obj := range objects {
		payload, ok := automationPayload(obj)
		if !ok || payload.ExecutionDeviceFingerprint != fingerprint {
			continue
		}
		ids = append(ids, obj.SyncID)
	}
	return ids, nil
}

// livePayloadsOf 一批事件涉及的自动化里，仍然存活且载荷可解的那些。
func (s *inboxSvc) livePayloadsOf(
	ctx context.Context, userID int64, events []*automation_entity.InboxEvent,
) (map[string]*syncwire.AutomationPayload, error) {
	seen := make(map[string]struct{}, len(events))
	ids := make([]string, 0, len(events))
	for _, event := range events {
		if _, ok := seen[event.AutomationSyncID]; ok {
			continue
		}
		seen[event.AutomationSyncID] = struct{}{}
		ids = append(ids, event.AutomationSyncID)
	}
	objects, err := sync_repo.SyncObject().FindMany(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	live := make(map[string]*syncwire.AutomationPayload, len(objects))
	for syncID, obj := range objects {
		if payload, ok := automationPayload(obj); ok {
			live[syncID] = payload
		}
	}
	return live, nil
}

// deviceAnswer 是远程运行的应答里那台执行设备：名字取账号级备注名（回落到自报名、再回落到
// 指纹缩写），在线态取自中继登记。设备不在账号里也照常作答，界面据此提示「设备离线，上线后
// 执行（24 小时内）」。
func (s *inboxSvc) deviceAnswer(
	ctx context.Context, userID int64, fingerprint string,
) syncwire.AutomationRunDevice {
	answer := syncwire.AutomationRunDevice{
		Fingerprint: fingerprint,
		Name:        device_entity.DisplayName("", fingerprint),
	}
	device, err := device_repo.Device().FindByFingerprint(ctx, userID, fingerprint)
	switch {
	case err != nil:
		logger.Ctx(ctx).Warn("automation_svc.Enqueue: look up the execution device failed",
			zap.Int64("userId", userID), zap.Error(err))
	case device != nil && device.UsableBy(userID):
		answer.Name = device.EffectiveName()
	}
	online, err := onlineChecker.IsDaemonOnline(ctx, userID, fingerprint)
	if err != nil {
		// 在线态读不出来时按离线回答：界面据此提示「上线后执行」，比谎称在线好。
		logger.Ctx(ctx).Warn("automation_svc.Enqueue: read the device presence failed",
			zap.Int64("userId", userID), zap.String("deviceFingerprint", fingerprint), zap.Error(err))
		return answer
	}
	answer.Online = online
	return answer
}

// inboxGroup 是同一条自动化在一批过期事件里的那一组。
type inboxGroup struct {
	automationSyncID string
	events           []*automation_entity.InboxEvent
}

// groupByAutomation 按自动化分组，组内保持 LockExpired 交回的先后（按 expires_at）。同一条
// 自动化在一批里只写一条「已过期」记录（规格「一次运行」的合并语义）。
func groupByAutomation(events []*automation_entity.InboxEvent) []inboxGroup {
	index := make(map[string]int)
	var groups []inboxGroup
	for _, event := range events {
		if at, ok := index[event.AutomationSyncID]; ok {
			groups[at].events = append(groups[at].events, event)
			continue
		}
		index[event.AutomationSyncID] = len(groups)
		groups = append(groups, inboxGroup{automationSyncID: event.AutomationSyncID, events: []*automation_entity.InboxEvent{event}})
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return groups[i].automationSyncID < groups[j].automationSyncID
	})
	return groups
}

// automationPayload 解一条同步对象的自动化载荷；不是存活自动化、kind 不符或载荷损坏都不算。
func automationPayload(obj *sync_entity.SyncObject) (*syncwire.AutomationPayload, bool) {
	if !isLiveAutomation(obj) {
		return nil, false
	}
	var payload syncwire.AutomationPayload
	if err := json.Unmarshal([]byte(obj.Payload), &payload); err != nil {
		return nil, false
	}
	return &payload, true
}

// usableDesktop 判定调用方是一台可用的桌面端。执行归属只由凭据里的设备决定，请求体里的
// 任何身份都不起作用。
func usableDesktop(ctx context.Context, userID, deviceID int64, kind string) (*device_entity.Device, error) {
	if userID == 0 || deviceID == 0 || kind != device_entity.KindDesktop {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	device, err := device_repo.Device().Find(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if !device.UsableBy(userID) {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	return device, nil
}

// clampInboxClaimLimit 把请求的条数收敛到 [1, syncwire.AutomationInboxClaimLimit]。
func clampInboxClaimLimit(limit int) int {
	switch {
	case limit <= 0:
		return syncwire.AutomationInboxClaimLimit
	case limit > syncwire.AutomationInboxClaimLimit:
		return syncwire.AutomationInboxClaimLimit
	default:
		return limit
	}
}

// validInboxEventIDs 过滤确认清单：空串、超长、含空白或控制字符的丢掉，重复的只留一个。
// 这些 id 只用来在**调用方自己租到的那几行**里删，认不出来的天然无害。
func validInboxEventIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > automation_entity.MaxInboxEventIDBytes {
			continue
		}
		printable := true
		for i := range len(id) {
			if id[i] <= ' ' || id[i] > '~' {
				printable = false
				break
			}
		}
		if !printable {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
