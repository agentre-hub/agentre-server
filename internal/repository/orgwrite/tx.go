package orgwrite

import (
	"context"
	"fmt"
	"sync"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// Broadcaster 是「这个账号的同步版本推进到 version」那一次广播的出口。实现在
// accountchan_svc（service 层），本包不得 import 它，所以由组合根在 bootstrap 里把
// accountchan_svc.BroadcastBestEffort 注册进来。
//
// 没装上时 Broadcast 只记录一条 error、不发信号——**不静默**：漏了这一步，所有在线端
// 都会退回 30 秒轮询，而写入本身仍然是算数的（通道不是权威）。bootstrap 的守卫用例
// 钉住「生产上一定装上了」。
type Broadcaster func(ctx context.Context, userID, version int64)

var broadcaster Broadcaster

// SetBroadcaster 装上广播出口；bootstrap.RegisterDefaults 调用。
func SetBroadcaster(b Broadcaster) { broadcaster = b }

// BroadcasterInstalled 报告广播出口装上了没有（bootstrap 守卫用）。
func BroadcasterInstalled() bool { return broadcaster != nil }

// WithTx 把一段写入钉在一个事务里。**取版本号必须在其中**，这不是可选的。
//
// 版本号取自 sync_account_seqs 里该账号那一行，它的排他锁持到事务提交：取号在事务里，
// 「谁先取到号」就等于「谁先提交」。下行只认这一个顺序——ListSince 按 version > cursor
// 取，Pull 把游标推到本页见过的最高版本。取在事务外则两件事各自成序，两个副本各写一
// 行时可以这样交错：先取到号（较小）的那个后提交，设备先拉到较大的那个、把游标推过去，
// 较小的那一行对这台设备永远不会再被投递——而浏览器与设备都收到了成功。
//
// 多行的写入还多一层收益：N 行一次全有或全无，中途失败不会留下半份
// 新次序或删了一半的子树（workspace_svc.DeleteOrgObject）。
//
// 广播一律留在外面：通道不是权威，写入的权威性在数据库。放进事务里既会让一次 redis
// 抖动回滚一次已经算数的写入，又会在提交之前就把信号喊出去——另一端赶来拉取时还看不到
// 这一版。
//
// ── 加锁次序 ────────────────────────────────────────────────────────────────
//
// 事务一开头先锁住 sync_account_seqs 上这个账号那一行（LockAccountSeq），userID 因此
// 是必填参数而不是 fn 自己的事。
//
// 这条通道里有一类写入要「读 → 合并 → 写」：先加锁读出存着的载荷（FindForUpdate），
// 按键合并，再落库。它天然是「先拿 sync_objects 的行锁、再取版本号（sync_account_seqs
// 的行锁）」。而设备上行（sync_svc.Push）是反过来的：整批的号一次取完（那一行的 X 锁
// 持到提交），然后才写 sync_objects 的各行。两个次序相反的事务撞在一起就是一个环——
// 各持一把、各等一把，InnoDB 判环回滚其中一条（ERROR 1213）。那不是数据损坏，但一次
// 正常的浏览器保存与一次正常的设备上行撞上就会失败，而这条通道存在的意义正是让这两件
// 事能同时发生。
//
// 所以次序在这里被钉死成与上行同向：**先序列、后行**。锁排在最前面还顺带让整段写入
// 对同一个账号串行，「读到的就是写入时库里的最新值」因此不依赖各条写路径自己记得加锁。
// 代价是同账号的服务端直写按事务串行——与上行本来就付的是同一份代价。
//
// 这条规矩管的是「服务端直写 sync_objects」这条写通道，不是某一个域：组织面
// （workspace_svc）、引擎配置与供应商（engine_svc）、看板（issue_svc）、agrctl
// （ctl_svc）走的都是它，同一个账号级序列，同一个下行游标。它与 WriteRow / SaveRow /
// ServerOriginFingerprint 住在一处，规矩才和它管的东西挨着。
//
// 在 WithBatch 里调用时不另开事务：fn 直接跑在那一批的事务里（账号序列那一行
// 已经锁着），嵌套事务的行为因此无从谈起。
func WithTx(ctx context.Context, userID int64, fn func(context.Context) error) error {
	if b := batchOf(ctx); b != nil {
		if b.userID != userID {
			return fmt.Errorf("orgwrite: account %d written inside a write batch of account %d", userID, b.userID)
		}
		return fn(ctx)
	}
	return withAccountSeqTx(ctx, userID, fn)
}

// withAccountSeqTx 开一个写入事务并先锁住账号序列那一行（理由见 WithTx）。
func withAccountSeqTx(ctx context.Context, userID int64, fn func(context.Context) error) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		// 锁住账号序列那一行，**在 fn 拿到任何 sync_objects 行锁之前**（见上面
		// 「加锁次序」那一段）。取不到序列行时不是错误，见 LockAccountSeq。
		if err := sync_repo.SyncState().LockAccountSeq(txCtx, userID); err != nil {
			return err
		}
		return fn(txCtx)
	})
}

// orgWriteBatch 是一批并成一个事务的写入：记下批内推进到的最高版本，提交后广播一次。
type orgWriteBatch struct {
	userID  int64
	mu      sync.Mutex
	version int64
	// afterCommit 是批内登记的提交后副作用（AfterCommit），按登记顺序在提交之后跑。
	afterCommit []func(context.Context)
}

type orgWriteBatchKey struct{}

func batchOf(ctx context.Context) *orgWriteBatch {
	b, _ := ctx.Value(orgWriteBatchKey{}).(*orgWriteBatch)
	return b
}

// WithBatch 把 fn 里的若干次完整写入（每一次本身就是一次 web 写：
// workspace_svc.CreateOrgObject、DeleteOrgObject、engine_svc 的写……）并成
// **一个**事务，提交之后只广播**一次**、带批内推进到的最高版本。
//
// 给 agrctl 用：一次 ctl 写入常常要落好几行（删 Agent 先摘负责人、上移下级；删引擎配置
// 连带让引用跟随上一级；项目连成员带路径），逐次各自提交时中途失败会留下一个谁也没要
// 过的中间态，而它照常同步到每一台机器上；逐次各自广播则让每台桌面端为同一次操作白拉
// N 次。批内的写路径与 web 走的是同一套代码：它们的 WithTx 并进这一个事务，
// 它们的 Broadcast 只记下版本号。
//
// fn 返回错误即整体回滚、不广播，因此批内任一步的错误都必须原样上抛。已经在一批里时
// 直接并进外面那一批（广播归外面那一次）。
func WithBatch(ctx context.Context, userID int64, fn func(context.Context) error) error {
	if batchOf(ctx) != nil {
		return WithTx(ctx, userID, fn)
	}
	b := &orgWriteBatch{userID: userID}
	if err := withAccountSeqTx(ctx, userID, func(txCtx context.Context) error {
		return fn(context.WithValue(txCtx, orgWriteBatchKey{}, b))
	}); err != nil {
		return err
	}
	// 广播留在提交之后（理由见 WithTx）；批内一行都没写时版本号是 0，不广播。
	Broadcast(ctx, userID, b.version)
	for _, fn := range b.afterCommit {
		fn(ctx)
	}
	return nil
}

// AfterCommit 登记一件**提交之后**才该发生的副作用（例如吊销 agentred 缓存的租约）。
// 与 Broadcast 同一套时机：不在 WithBatch 里时当场执行（调用方已经提交了自己的写入）；
// 在一批里时留到那一批提交之后按登记顺序执行，回滚则一次都不执行。
func AfterCommit(ctx context.Context, fn func(context.Context)) {
	if b := batchOf(ctx); b != nil {
		b.mu.Lock()
		b.afterCommit = append(b.afterCommit, fn)
		b.mu.Unlock()
		return
	}
	fn(ctx)
}

// Broadcast 是服务端直写提交之后的那一次广播。在 WithBatch 里时只记下版本号，由
// 那一批提交之后统一广播一次；否则交给注册进来的出口（见 Broadcaster）。
//
// version<=0 什么都不发：没有新版本号就没有变化可广播，发一条空信号只会让在线的连接
// 白拉一页。这条规矩落实在这里而不是各写入方各记一遍：各抄一份实现，就是各漏一条规矩
// 的机会。
func Broadcast(ctx context.Context, userID, version int64) {
	if version <= 0 {
		return
	}
	if b := batchOf(ctx); b != nil {
		b.mu.Lock()
		b.version = max(b.version, version)
		b.mu.Unlock()
		return
	}
	if broadcaster == nil {
		logger.Ctx(ctx).Error("orgwrite: broadcaster not registered, sync-version signal skipped",
			zap.Int64("userId", userID), zap.Int64("version", version))
		return
	}
	broadcaster(ctx, userID, version)
}
