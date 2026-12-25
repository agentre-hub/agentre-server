package relay_svc

import (
	"cmp"
	"slices"
	"sync"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

const (
	// ReplicaBacklogBytes 是一个副本上全部中继积压（每条通道的会话帧、转发数据，以及控制台
	// 转发连接自己的那一处）加起来的上限。
	//
	// pod 的内存上限是 1 GiB（deploy/helm/values.yaml）。Go 的堆在两次回收之间最多涨到存活
	// 量的两倍，所以 256 MiB 积压要按 512 MiB 算，剩下一半留给数据库、HTTP 与连接自身。它
	// 放得下 60 多条流各占满一个下行窗口（4 MiB）；单条通道另有自己的上限
	// （LosslessBacklogBytes），一条通道占不满它。
	ReplicaBacklogBytes = 256 << 20

	// backlogShedSlack 是到顶时多腾出来的那一份，约一条流的一个窗口：只腾刚好够的话，
	// 之后的每一帧都要重新挑一次。
	backlogShedSlack = 4 << 20

	// backlogFrameOverhead 按帧记的固定开销（切片头与分配余量）：不记它，一字节一片的对端
	// 能让真实内存远超上限。
	backlogFrameOverhead = 64
)

func backlogCost(frame []byte) int { return len(frame) + backlogFrameOverhead }

// replicaBacklog 是本进程唯一的一份账：中继的分派器与控制台的转发连接记在同一处。
var replicaBacklog = newBacklogBudget(ReplicaBacklogBytes)

// backlogBudget 给一个副本上全部积压的总量封顶。
//
// 到顶时先挑**占用最多的账号**，再在它里面从最大的一处断起，先断转发数据、不够才动会话帧。
// 按账号挑而不是直接挑最大的一处：一个账号开几千条小积压时，最大的那处往往属于别人。
type backlogBudget struct {
	limit int

	mu       sync.Mutex
	used     int
	accounts map[int64]*accountBacklog
}

type accountBacklog struct {
	used    int
	holders map[*backlogHolder]struct{}
}

// backlogHolder 是一处积压在账上的那一格。它只在有占用时登记，占用归零就自动离开，所以
// 持有者不必注销，但丢弃一处积压之前必须把占用还清。
type backlogHolder struct {
	budget    *backlogBudget
	accountID int64
	// session 为真时装的是会话帧，同一账号里最后才动它。
	session bool
	// shed 腾出至少 need 字节，腾不够就腾到不剩；还账由它自己做完才返回。last 为真时连收尾
	// 通知也不留。调用时不持有账本的锁。
	shed func(need int, last bool)
	// used 由 budget.mu 守着。
	used int
}

func newBacklogBudget(limit int) *backlogBudget {
	return &backlogBudget{limit: limit, accounts: map[int64]*accountBacklog{}}
}

// reserve 为即将排进去的 n 字节占位，到顶就先腾地方。被断掉的可能正是调用者自己这一处，所以
// 占到之后还要看自己是否已经失败。调用者不得持有自己那处积压的锁。
func (h *backlogHolder) reserve(n int) bool {
	b := h.budget
	if n > b.limit {
		return false
	}
	// 并发的写者可能把刚腾出来的又占走；试几次还不行，就由调用者承担。
	for round := range 4 {
		b.mu.Lock()
		if b.used+n <= b.limit {
			h.addLocked(n)
			b.mu.Unlock()
			return true
		}
		need := b.used + n - b.limit + min(backlogShedSlack, b.limit/16)
		accountID, victims := b.heaviestLocked()
		b.mu.Unlock()
		logger.Default().Warn("relay backlog reached the replica limit, shedding the heaviest account",
			zap.Int64("userId", accountID), zap.Int("needBytes", need))
		for _, victim := range victims {
			if need <= 0 {
				break
			}
			victim.holder.shed(need, round > 0)
			need -= victim.used
		}
	}
	return false
}

// force 记下不受上限约束的一小笔（流的失败通知）：它必须送得出去。
func (h *backlogHolder) force(n int) {
	h.budget.mu.Lock()
	defer h.budget.mu.Unlock()
	h.addLocked(n)
}

func (h *backlogHolder) release(n int) {
	if n == 0 {
		return
	}
	h.budget.mu.Lock()
	defer h.budget.mu.Unlock()
	h.addLocked(-n)
}

func (h *backlogHolder) addLocked(n int) {
	account := h.budget.accounts[h.accountID]
	if account == nil {
		account = &accountBacklog{holders: map[*backlogHolder]struct{}{}}
		h.budget.accounts[h.accountID] = account
	}
	h.budget.used += n
	account.used += n
	h.used += n
	if h.used > 0 {
		account.holders[h] = struct{}{}
	} else {
		delete(account.holders, h)
	}
	if len(account.holders) == 0 {
		delete(h.budget.accounts, h.accountID)
	}
}

type backlogVictim struct {
	holder *backlogHolder
	used   int
}

// heaviestLocked 交出占用最多的账号与它的各处积压：转发数据在前，同类里大的在前。
func (b *backlogBudget) heaviestLocked() (accountID int64, victims []backlogVictim) {
	var heaviest *accountBacklog
	for id, account := range b.accounts {
		if heaviest == nil || account.used > heaviest.used {
			accountID, heaviest = id, account
		}
	}
	if heaviest == nil {
		return 0, nil
	}
	victims = make([]backlogVictim, 0, len(heaviest.holders))
	for holder := range heaviest.holders {
		victims = append(victims, backlogVictim{holder: holder, used: holder.used})
	}
	slices.SortFunc(victims, func(x, y backlogVictim) int {
		if x.holder.session != y.holder.session {
			if y.holder.session {
				return -1
			}
			return 1
		}
		return cmp.Compare(y.used, x.used)
	})
	return accountID, victims
}
