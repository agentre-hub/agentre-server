package mirror_svc

import (
	"context"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/rpcerror"

	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
)

// ── 假的保存名单与假的待办表:两者都按真表的语义存状态,断言看的是状态 ──────────

type fakeSaves struct {
	mu   sync.Mutex
	rows []agent_session_entity.SessionSave

	// listByUserCalls 数的是「读整个账号名单」被调用了几次——按机器取范围的路径
	// (Begin、releaseEmptyMachines 等) 改用 ListConversationIDsByMachine 之后,
	// 这个数字不该再随它们的调用次数往上走(要求 9)。
	listByUserCalls int

	// deadlineMachineLists 数带着截止时间的 ListConversationIDsByMachine 调用:请求路径
	// 上的读不带,常驻循环兑现保存提示时的那次重读必须带。
	deadlineMachineLists int
}

// newFakeSaves 造一份保存名单并当场装配进去:名单是镜像范围的唯一来源。
func newFakeSaves(rows ...agent_session_entity.SessionSave) *fakeSaves {
	f := &fakeSaves{rows: rows}
	agent_session_repo.RegisterSave(f)
	return f
}

// saved 造一条保存记录:发起端就是承载它的那台机器自己 —— 桌面端的全部,以及
// 加列迁移回填过的每一行。
func saved(userID int64, fingerprint, conversationID string) agent_session_entity.SessionSave {
	return agent_session_entity.SessionSave{
		UserID: userID, ConversationID: conversationID,
		DeviceFingerprint: fingerprint, PeerFingerprint: fingerprint, FollowedAt: 1000,
	}
}

// savedFromPeer 造一条**别的端发起、这台机器承载**的保存记录(web 控制台派发出去的
// 那些)。两个指纹不是同一个值 —— 身份只有 conversation_id 一个,但「去连哪一台」
// 与「谁发起的」仍是两个不同的问题。
func savedFromPeer(userID int64, machine, initiator, conversationID string) agent_session_entity.SessionSave {
	row := saved(userID, machine, conversationID)
	row.PeerFingerprint = initiator
	return row
}

func (f *fakeSaves) Save(_ context.Context, row *agent_session_entity.SessionSave) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, *row)
	return nil
}

func (f *fakeSaves) Delete(
	_ context.Context, userID int64, conversationID string,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.UserID == userID && row.ConversationID == conversationID {
			continue
		}
		kept = append(kept, row)
	}
	f.rows = kept
	return nil
}

func (f *fakeSaves) FindByIdentity(
	_ context.Context, userID int64, conversationID string,
) (*agent_session_entity.SessionSave, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.rows {
		if row.UserID == userID && row.ConversationID == conversationID {
			copied := row
			return &copied, nil
		}
	}
	return nil, nil
}

func (f *fakeSaves) ListByUser(_ context.Context, userID int64) ([]*agent_session_entity.SessionSave, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listByUserCalls++
	var out []*agent_session_entity.SessionSave
	for _, row := range f.rows {
		if row.UserID != userID {
			continue
		}
		copied := row
		out = append(out, &copied)
	}
	return out, nil
}

// listByUserCallCount 交出「读整个账号名单」被调用的次数，供按机器取范围的路径
// 断言它没有再触发这条全账号扫描。
func (f *fakeSaves) listByUserCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listByUserCalls
}

// resetListByUserCalls 清零那个计数器，供只想看「接下来这一步」触发了几次的用例用
// ——Reconcile 主循环那次账号级读取是有意保留的（决策见 reconcile.go），不该混进
// releaseEmptyMachines 那一段的计数里。
func (f *fakeSaves) resetListByUserCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listByUserCalls = 0
}

func (f *fakeSaves) CountByUser(_ context.Context, userID int64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, row := range f.rows {
		if row.UserID == userID {
			n++
		}
	}
	return n, nil
}

// ListConversationIDsByMachine 是真实索引 idx_agent_session_saves_machine
// (user_id, device_fingerprint) 的假实现：只扫这台机器上的行，不碰账号里别的机器。
func (f *fakeSaves) ListConversationIDsByMachine(
	ctx context.Context, userID int64, fingerprint string,
) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := ctx.Deadline(); ok {
		f.deadlineMachineLists++
	}
	var out []string
	for _, row := range f.rows {
		if row.UserID == userID && row.DeviceFingerprint == fingerprint {
			out = append(out, row.ConversationID)
		}
	}
	return out, nil
}

func (f *fakeSaves) ListMachines(_ context.Context) ([]agent_session_repo.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[agent_session_repo.Machine]bool{}
	var out []agent_session_repo.Machine
	for _, row := range f.rows {
		m := agent_session_repo.Machine{UserID: row.UserID, Fingerprint: row.DeviceFingerprint}
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Fingerprint < out[j].Fingerprint })
	return out, nil
}

type fakeTodos struct {
	mu   sync.Mutex
	rows []agent_session_entity.DeleteTodo
}

func newFakeTodos(rows ...agent_session_entity.DeleteTodo) *fakeTodos {
	return &fakeTodos{rows: rows}
}

func todo(userID int64, fingerprint, conversationID string) agent_session_entity.DeleteTodo {
	return agent_session_entity.DeleteTodo{
		UserID: userID, ConversationID: conversationID, DeviceFingerprint: fingerprint,
	}
}

func (f *fakeTodos) AddDeleteTodo(_ context.Context, row *agent_session_entity.DeleteTodo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, *row)
	return nil
}

func (f *fakeTodos) ListDeleteTodosByDevice(
	_ context.Context, userID int64, fingerprint string,
) ([]*agent_session_entity.DeleteTodo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*agent_session_entity.DeleteTodo
	for _, row := range f.rows {
		if row.UserID == userID && row.DeviceFingerprint == fingerprint {
			copied := row
			out = append(out, &copied)
		}
	}
	return out, nil
}

func (f *fakeTodos) RemoveDeleteTodo(
	_ context.Context, userID int64, conversationID, fingerprint string,
) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.UserID == userID && row.ConversationID == conversationID && row.DeviceFingerprint == fingerprint {
			continue
		}
		kept = append(kept, row)
	}
	f.rows = kept
	return nil
}

func (f *fakeTodos) RemoveDeleteTodosByDevice(_ context.Context, userID int64, fingerprint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	kept := f.rows[:0]
	for _, row := range f.rows {
		if row.UserID == userID && row.DeviceFingerprint == fingerprint {
			continue
		}
		kept = append(kept, row)
	}
	f.rows = kept
	return nil
}

func (f *fakeTodos) ListPendingMachines(_ context.Context) ([]agent_session_repo.PendingMachine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[agent_session_repo.PendingMachine]bool{}
	var out []agent_session_repo.PendingMachine
	for _, row := range f.rows {
		m := agent_session_repo.PendingMachine{UserID: row.UserID, DeviceFingerprint: row.DeviceFingerprint}
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceFingerprint < out[j].DeviceFingerprint })
	return out, nil
}

func (f *fakeTodos) pending() []agent_session_entity.DeleteTodo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agent_session_entity.DeleteTodo(nil), f.rows...)
}

// ── 保存:那条对话的镜像当场开起来 ───────────────────────────────────────────

// Given 账号刚在一台在线的机器上保存了一条对话(名单里已经有它,库里一个字都还没有);
// When 保存路径要求镜像开始;Then 这台机器被跟起来,那条对话的转录当场落库。
func TestBegin_SavedConversationOnOnlineMachine_StartsMirroringIt(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "写个爬虫")}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1), durableRow(conv42, 2)}
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).Begin(context.Background(), testUserID, testMachine, conv42))

	assert.True(t, a.sup.follows(testUserID, testMachine), "保存之后这台机器该被跟着")
	assert.Equal(t, []int64{1, 2}, rig.store.rowSeqs(conv42))
}

// Given 一条从 web 控制台派发出去的对话:承载它的是这台机器,而执行端把它键在
// **浏览器**的中继标识下(agentred 的 daemon_sessions.peer_fingerprint 存的就是它,
// session.list 也照样报回来);When 保存路径要求镜像开始;Then 它照样被镜像下来,
// 且落在**发起端**那把身份键上。
//
// 此前这条永远进不来:名单里那一列既当「去连哪台机器」又当身份键的 owner 那一半,
// 而这两者对 web 派发根本不是同一个值 —— Sync 的 wanted 判定于是永远不相等,每一轮
// 巡检都把它当成「你没保存过的、别人的对话」跳过去。用户那一侧看到的是:对话在机器
// 上真的建起来了、账号里也真的保存了,左栏却一行都没有。
func TestBegin_WebDispatchedConversation_MirroredUnderItsInitiator(t *testing.T) {
	const browser = "991b9464868dfb6340bd09eeef14f196"
	rig := newResidentRig(t)
	newFakeSaves(savedFromPeer(testUserID, testMachine, browser, conv42))
	session := machineSession(conv42, "跑一下失败的测试")
	session.PeerFingerprint = browser
	rig.peer.sessions = []*agentrewire.SessionSummary{session}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1), durableRow(conv42, 2)}
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).Begin(context.Background(), testUserID, testMachine, conv42))

	assert.True(t, a.sup.follows(testUserID, testMachine), "连的仍然是承载它的那台机器")
	assert.Equal(t, []int64{1, 2}, rig.store.rowSeqs(conv42),
		"转录该落在发起端那把键上 —— 镜像内容与执行端解会话用的是同一把")
}

// Given 账号在很多台机器上存了对话,这次保存只涉及其中一台;When 保存路径要求镜像
// 开始;Then 它按机器取这台机器上的名单(ListConversationIDsByMachine),一次都不
// 读整个账号的保存名单——请求路径上每一次保存都不该为了一台机器把全账号名单扫一遍
// （要求 9）。
func TestBegin_DoesNotListTheWholeAccount(t *testing.T) {
	rig := newResidentRig(t)
	saves := newFakeSaves(
		saved(testUserID, testMachine, conv42),
		saved(testUserID, "fp-other-machine-1", conv7),
		saved(testUserID, "fp-other-machine-2", conv43),
	)
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "写个爬虫")}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1)}
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).Begin(context.Background(), testUserID, testMachine, conv42))

	assert.True(t, a.sup.follows(testUserID, testMachine))
	assert.Zero(t, saves.listByUserCallCount(),
		"按机器取范围的路径不该触发一次全账号名单扫描")
}

// Given 这台机器现在联系不上;When 保存路径要求镜像开始;
// Then 如实报错 —— 名单里那一条留着,巡检回头替它接上,但调用方不能被告知「已经在存了」。
func TestBegin_MachineOffline_ReportsFailure(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	a := rig.replica(t, replicaA)
	a.net.setOnline(false)

	err := NewSessions(a.sup).Begin(context.Background(), testUserID, testMachine, conv42)

	require.Error(t, err)
	assert.False(t, a.sup.follows(testUserID, testMachine))
}

// ── 删除:server 上那一份连内容一起没了,而且不会被写回来 ──────────────────────

// Given 一条已经镜像下来的对话(摘要与转录都在库里),这台机器正被本副本跟着;
// When 删除清掉 server 那一份;Then 摘要与转录一行不剩,并且此后这条对话的实时通知
// **不再落库** —— 只清库不停镜像的话,下一帧就把它写回来了。
func TestPurge_ClearsStoredContentAndStopsMirroringThatConversation(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "要删掉的")}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1)}
	a := rig.replica(t, replicaA)
	ctx := context.Background()
	claimed, err := a.sup.Follow(ctx, testUserID, testMachine, savedOn(conv42))
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, []int64{1}, rig.store.rowSeqs(conv42))

	require.NoError(t, NewSessions(a.sup).Purge(ctx, testUserID, testMachine, conv42))

	assert.Empty(t, rig.store.rowSeqs(conv42), "转录要跟着一起清掉")
	assert.Empty(t, rig.store.summaryOf(testUserID, conv42), "摘要也没了,索引里当场看不到它")
	a.net.emit(t, notification(conv42, 2, "删完还在说"))
	assert.Never(t, func() bool { return len(rig.store.rowSeqs(conv42)) > 0 },
		200*time.Millisecond, 5*time.Millisecond, "删掉之后的实时帧一个字都不该再落库")
}

// Given 一条从来没镜像过的对话;When 删除;Then 幂等成功 —— 删一条早已不在的对话不是错误。
func TestPurge_NothingStored_IsIdempotent(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).Purge(context.Background(), testUserID, testMachine, conv42))
}

// ── 把删除传到执行端 ────────────────────────────────────────────────────────

// Given 执行那条对话的机器在线;When 把删除传过去;Then 它收到 typed session.delete,
// 带着这条对话的 conversation_id,而且**不点名对端** —— 这条连接通到的就是它,点名会被拒。
func TestDeleteOnMachine_OnlineMachine_SendsSessionDelete(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).DeleteOnMachine(context.Background(), testUserID, testMachine, conv42))

	deletes := rig.peer.callsOf(agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE)
	require.Len(t, deletes, 1)
	p := deletes[0].(*agentrewire.SessionDeleteRequest)
	assert.Equal(t, conv42, p.GetConversationId())
	assert.Empty(t, p.GetPeerFingerprint(), "连接通到的就是这台机器,点名它自己会被拒")
}

// Given 那台机器现在联系不上;When 把删除传过去;Then 报「机器离线」——
// 调用方据此留一条待办,等它回来补删(决策 6)。
func TestDeleteOnMachine_MachineOffline_ReportsOffline(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	a := rig.replica(t, replicaA)
	a.net.setOnline(false)

	err := NewSessions(a.sup).DeleteOnMachine(context.Background(), testUserID, testMachine, conv42)

	require.ErrorIs(t, err, ErrMachineOffline)
}

// Given 执行端对这个 typed RPC method 回了「方法不存在」;When 把删除传过去;
// Then 对端的错误原样上交 —— 这一层不替调用方翻译 wire 错误码(两端版本必须完全相同,
// 少一个方法不是「对面太老」,而是这一次没删成,由调用方按普通失败留待办)。
func TestDeleteOnMachine_MethodNotFound_PreservesProtocolError(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	rig.peer.deleteErr = &rpcerror.Error{Code: rpcerror.CodeMethodNotFound, Message: "Method not found"}
	a := rig.replica(t, replicaA)

	err := NewSessions(a.sup).DeleteOnMachine(context.Background(), testUserID, testMachine, conv42)

	var wireErr *rpcerror.Error
	require.ErrorAs(t, err, &wireErr)
	assert.Equal(t, rpcerror.CodeMethodNotFound, wireErr.Code)
}

// ── 设备被撤销:挂在它上面、永远执行不了的待办一并清掉 ────────────────────────

// Given 一台机器上压着两条删除待办、别的机器上也有一条,而这台机器上还有一条已经
// 镜像下来的对话;
// When 这台设备被撤销,连带清理跑过来;Then 只有这台机器上的待办没了 —— 它已经不归
// 这个账号管,那些指令永远执行不了(决策 7);别的机器一条都不许动,而**账号里那条
// 对话原封不动地留着**:摘要与转录都读得到,它只是从此只读。
func TestPurgeMachineDeleteTodos_ClearsTodosOfThatMachineAndKeepsItsConversations(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "退役机器上的老对话")}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1), durableRow(conv42, 2)}
	todos := newFakeTodos(
		todo(testUserID, testMachine, conv43),
		todo(testUserID, testMachine, conv44),
		todo(testUserID, "fp-other-machine", conv7),
	)
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)
	ctx := context.Background()
	claimed, err := a.sup.Follow(ctx, testUserID, testMachine, savedOn(conv42))
	require.NoError(t, err)
	require.True(t, claimed)

	require.NoError(t, NewSessions(a.sup).PurgeMachineDeleteTodos(ctx, testUserID, testMachine))

	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, "fp-other-machine", conv7)}, todos.pending())
	assert.Equal(t, []int64{1, 2}, rig.store.rowSeqs(conv42), "撤销设备不动账号里的对话")
	assert.NotEmpty(t, rig.store.summaryOf(testUserID, conv42), "索引里它还在,只是此后只读")
}

// ── 攒下的删除待办:那台机器回来时补做 ───────────────────────────────────────

// Given 两条对话是在机器离线时删掉的(server 那份当场就没了,各留下一条待办),
// 而这台机器现在回来了;
// When 巡检补做待办;Then 两条都被送到那台机器上删掉,待办随之勾掉。
//
// 没有这一步,「删了就是删了」在**最常见的那个情形**下只兑现一半:本轮删除的主场景
// 恰恰是机器离线(决策 6 就是为它才允许先删 server 那份),而待办要是没人重放,
// 执行端上那一份就永远留着。
func TestReplayPendingDeletes_MachineBack_DeletesOnPeerAndClearsTodos(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	todos := newFakeTodos(
		todo(testUserID, testMachine, conv42),
		todo(testUserID, testMachine, conv43),
		todo(testUserID, "fp-other-machine", conv7), // 那台还没回来
	)
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)
	a.net.failConnect("fp-other-machine")

	err := NewSessions(a.sup).ReplayPendingDeletes(context.Background())

	require.Error(t, err, "连不上的那台要如实上交,别让这一轮看起来一切正常")
	var sent []string
	for _, request := range rig.peer.callsOf(agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE) {
		p := request.(*agentrewire.SessionDeleteRequest)
		sent = append(sent, p.GetConversationId())
	}
	sort.Strings(sent)
	want := []string{conv42, conv43}
	sort.Strings(want)
	assert.Equal(t, want, sent, "机器回来了,它欠的每一条删除都要补做")
	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, "fp-other-machine", conv7)},
		todos.pending(), "做完的勾掉,别的机器上那条一条都不许动")
}

// Given 同一条对话在两台机器上各挂着一条待办,其中一台回来了、另一台还没;
// When 巡检补做;Then 只勾掉回来的那台的待办 —— 另一台的那条还欠着,不能被带走。
func TestReplayPendingDeletes_SameConversationOnTwoMachines_ClearsOnlyReplayedMachine(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	todos := newFakeTodos(
		todo(testUserID, testMachine, conv42),
		todo(testUserID, "fp-other-machine", conv42),
	)
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)
	a.net.failConnect("fp-other-machine")

	require.Error(t, NewSessions(a.sup).ReplayPendingDeletes(context.Background()))

	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, "fp-other-machine", conv42)},
		todos.pending(), "只勾掉回来的那台;另一台同一条对话的待办原样留着")
}

// Given 那台机器还没回来;When 巡检补做;Then 一次连接都不发起,待办原样留着 ——
// 它下次上线时才轮得到它。
func TestReplayPendingDeletes_MachineStillOffline_KeepsTodos(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	todos := newFakeTodos(todo(testUserID, testMachine, conv42))
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)
	a.net.setOnline(false)

	require.NoError(t, NewSessions(a.sup).ReplayPendingDeletes(context.Background()),
		"机器还没回来不是故障")

	connects, _, _ := a.net.counts()
	assert.Zero(t, connects, "离线的机器一次连接都不该发起")
	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, testMachine, conv42)}, todos.pending())
}

// Given 执行端对 typed session.delete 回了「方法不存在」(RPC -32601);When 巡检补做;
// Then 待办**留着**、下一轮再来 —— 两端版本必须完全相同,所以这不是「对面太老」的
// 永久失败,而是这一次没删成:与其它错误同一条判据,用户的删除请求不能丢。
func TestReplayPendingDeletes_MethodNotFound_KeepsTodoForTheNextPass(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	rig.peer.deleteErr = &rpcerror.Error{Code: rpcerror.CodeMethodNotFound, Message: "Method not found"}
	todos := newFakeTodos(todo(testUserID, testMachine, conv42))
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)

	err := NewSessions(a.sup).ReplayPendingDeletes(context.Background())

	require.Error(t, err, "这一轮如实报错")
	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, testMachine, conv42)}, todos.pending(),
		"用户的删除请求不能被丢掉,下一轮还要再试")
}

// Given 这一次没删成(那一端报了个别的错);When 巡检补做;
// Then 待办留着,下一轮再来 —— 与「方法不存在」同一条判据。
func TestReplayPendingDeletes_PeerFailedThisTime_KeepsTodoForTheNextPass(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves()
	rig.peer.deleteErr = &rpcerror.Error{Code: -32000, Message: "disk is gone"}
	todos := newFakeTodos(todo(testUserID, testMachine, conv42))
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)

	err := NewSessions(a.sup).ReplayPendingDeletes(context.Background())

	require.Error(t, err, "没删成要如实上交")
	assert.Equal(t, []agent_session_entity.DeleteTodo{todo(testUserID, testMachine, conv42)}, todos.pending(),
		"等它下一轮再删一遍就成了,不能当成永远执行不了")
}

// Given 一条对话在机器离线时被删掉(待办还压着),机器回来之后用户又把**同一条**
// 重新保存进了账号;
// When 巡检补做待办;Then 那条删除不发出去,待办直接勾掉 —— 账号此刻的保存名单
// 才是权威(与 Mirror.pruneUnwanted 同一条原则),照着一条已经被用户收回的删除
// 打过去,毁掉的是他刚刚保存的那条对话。
func TestReplayPendingDeletes_ConversationSavedAgain_DoesNotDeleteIt(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	todos := newFakeTodos(todo(testUserID, testMachine, conv42))
	agent_session_repo.RegisterDeleteTodo(todos)
	a := rig.replica(t, replicaA)

	require.NoError(t, NewSessions(a.sup).ReplayPendingDeletes(context.Background()))

	assert.Empty(t, rig.peer.callsOf(agentrewire.RpcMethod_RPC_METHOD_SESSION_DELETE),
		"用户已经把它重新保存了,这条删除不该再发出去")
	assert.Empty(t, todos.pending(), "收回的删除意图也不该一直排在那儿")
}

// ── 变更落在非属主副本上 ────────────────────────────────────────────────────
//
// 多副本部署里,「跟着这台机器的副本」与「接住这次 HTTP 请求的副本」是两件独立的事:
// 前者由租约决定(同一台机器只被一个副本跟),后者由负载均衡决定。于是每一次保存 /
// 删除都有 (N-1)/N 的概率落在非属主副本上,而那个副本手里根本没有这台机器的连接。
// 下面两条用例把这个交错本身钉住:属主必须**当场**被告知,而不是等某个副本碰巧赢下
// 下一轮 cron 锁(reconcile_session_mirrors 每分钟只有一个副本跑得成,N 个副本下期望
// 延迟约 N 分钟,还带几何分布的长尾)。

// tracksConversation 报告这个副本此刻那条连接上还认不认这条对话。
// 删除方向的判据只能是它:库里空着也可能只是因为下一帧还没到,而「摘掉了没有」
// 决定的正是下一帧会不会把刚删掉的东西写回来。
func (r *replica) tracksConversation(userID int64, fingerprint, conversationID string) bool {
	r.sup.mu.Lock()
	f := r.sup.followers[machineKey{userID: userID, fingerprint: fingerprint}]
	r.sup.mu.Unlock()
	if f == nil {
		return false
	}
	mirror := f.mirrorNow()
	if mirror == nil {
		return false
	}
	_, tracked := mirror.liveSession(conversationID)
	return tracked
}

// Given 副本 A 正跟着这台机器(租约在 A 手里),账号又在这台机器上保存了第二条对话,
// 而这次保存请求落在副本 B 上;When B 让镜像开始;
// Then 那条新对话在 **A 那条连接上**当场跟起来 —— 用户看到的是「存完就有转录」,
// 而不是空白好几分钟。
func TestBegin_SaveLandsOnAnotherReplica_OwnerPicksItUpAtOnce(t *testing.T) {
	rig := newResidentRig(t)
	saves := newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{
		machineSession(conv42, "先保存的"), machineSession(conv77, "刚保存的"),
	}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1)}
	rig.peer.durable[conv77] = []*agentrewire.DurableNotification{durableRow(conv77, 1)}
	a := rig.replica(t, replicaA)
	b := rig.replica(t, replicaB)
	ctx := context.Background()
	require.NoError(t, NewSessions(a.sup).Begin(ctx, testUserID, testMachine, conv42))
	require.True(t, a.sup.follows(testUserID, testMachine), "A 是属主")
	require.Empty(t, rig.store.rowSeqs(conv77))

	// saved_session_svc.Save 的次序:名单先落库,再让镜像开始。
	row := saved(testUserID, testMachine, conv77)
	require.NoError(t, saves.Save(ctx, &row))
	require.NoError(t, NewSessions(b.sup).Begin(ctx, testUserID, testMachine, conv77))

	require.Eventually(t, func() bool {
		return len(rig.store.rowSeqs(conv77)) == 1
	}, 2*time.Second, 5*time.Millisecond,
		"保存落在非属主副本上时,属主必须当场被告知 —— 否则要等它碰巧赢下下一轮 cron 锁")
	connects, attaches, _ := b.net.counts()
	assert.Zero(t, connects, "非属主副本仍然不得自己连上这台机器:租约是唯一的属主判据")
	assert.Zero(t, attaches)
}

// Given 副本 A 正跟着这台机器并已经把 conv42 镜像下来,而删除请求落在副本 B 上;
// When B 清掉 server 上那一份,同时 A 那条连接上帧还在来;
// Then A 摘掉这条对话,库里那一份也不会被**重新物化**出来 —— 摘要与转录都不许回来。
//
// 非属主副本只摘得到自己那条连接(Supervisor.forgetSession 在 B 上是个 no-op),而 A
// 那个仍然活着的 follower 名单里还留着这条对话:下一帧照常落库,用户刚删掉的东西
// 悄悄回来 —— 决策 2 的隐私边界正是破在这里。
func TestPurge_DeleteLandsOnAnotherReplica_OwnerStopsMaterializingIt(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "要删掉的")}
	rig.peer.durable[conv42] = []*agentrewire.DurableNotification{durableRow(conv42, 1)}
	a := rig.replica(t, replicaA)
	b := rig.replica(t, replicaB)
	ctx := context.Background()
	claimed, err := a.sup.Follow(ctx, testUserID, testMachine, savedOn(conv42))
	require.NoError(t, err)
	require.True(t, claimed)
	require.Equal(t, []int64{1}, rig.store.rowSeqs(conv42))

	require.NoError(t, NewSessions(b.sup).Purge(ctx, testUserID, testMachine, conv42))
	// 帧与删除是并发的:这正是「复活」发生的那个窗口。
	a.net.emit(t, notification(conv42, 2, "删完还在说"))

	require.Eventually(t, func() bool {
		return !a.tracksConversation(testUserID, testMachine, conv42) &&
			len(rig.store.rowSeqs(conv42)) == 0 && len(rig.store.summaryOf(testUserID, conv42)) == 0
	}, 2*time.Second, 5*time.Millisecond,
		"删除落在非属主副本上时,属主那个还活着的 follower 会把刚删掉的摘要与帧重新物化出来")
	a.net.emit(t, notification(conv42, 3, "还在说"))
	assert.Never(t, func() bool { return len(rig.store.rowSeqs(conv42)) > 0 },
		200*time.Millisecond, 5*time.Millisecond, "摘掉之后的实时帧一个字都不该再落库")
}

// ── 常驻循环兑现提示时的库调用同样带 Config.CallTimeout 截止（要求 14）────────────
//
// 提示与实时帧、重同步同跑在常驻循环那一条 goroutine 上,而循环的 ctx 永不到期:兑现
// 提示时一次网络黑洞式的慢库调用,会把这条循环连同连接池里的一个连接一起拖到 TCP
// 重传超时。

// Given 副本 A 正跟着这台机器,保存请求落在副本 B 上;When A 的常驻循环兑现这条保存
// 提示、重读这台机器的保存名单;Then 那次读交给数据库的 ctx 带着截止时间。
func TestBegin_OwnerRereadsTheSavedListFromItsLoop_WithADeadline(t *testing.T) {
	rig := newResidentRig(t)
	saves := newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{
		machineSession(conv42, "先保存的"), machineSession(conv77, "刚保存的"),
	}
	a := rig.replica(t, replicaA)
	b := rig.replica(t, replicaB)
	ctx := context.Background()
	require.NoError(t, NewSessions(a.sup).Begin(ctx, testUserID, testMachine, conv42))
	require.True(t, a.sup.follows(testUserID, testMachine), "A 是属主")

	row := saved(testUserID, testMachine, conv77)
	require.NoError(t, saves.Save(ctx, &row))
	require.NoError(t, NewSessions(b.sup).Begin(ctx, testUserID, testMachine, conv77))

	require.Eventually(t, func() bool {
		return saves.machineListsWithDeadline() > 0
	}, 2*time.Second, 5*time.Millisecond,
		"属主常驻循环兑现保存提示时重读名单的那次库调用没有截止时间")
}

// Given 副本 A 正跟着这台机器,删除请求落在副本 B 上;When A 的常驻循环兑现这条删除
// 提示、摘掉之后再清一次库里那一份;Then 那次清除交给数据库的 ctx 带着截止时间。
func TestPurge_OwnerClearsTheStoredCopyFromItsLoop_WithADeadline(t *testing.T) {
	rig := newResidentRig(t)
	newFakeSaves(saved(testUserID, testMachine, conv42))
	rig.peer.sessions = []*agentrewire.SessionSummary{machineSession(conv42, "要删掉的")}
	a := rig.replica(t, replicaA)
	b := rig.replica(t, replicaB)
	ctx := context.Background()
	claimed, err := a.sup.Follow(ctx, testUserID, testMachine, savedOn(conv42))
	require.NoError(t, err)
	require.True(t, claimed)

	require.NoError(t, NewSessions(b.sup).Purge(ctx, testUserID, testMachine, conv42))

	require.Eventually(t, func() bool {
		return rig.store.frameDeletesWithDeadline() > 0
	}, 2*time.Second, 5*time.Millisecond,
		"属主常驻循环兑现删除提示时清库的那次调用没有截止时间")
}

// machineListsWithDeadline 报带着截止时间的 ListConversationIDsByMachine 调用有几次。
func (f *fakeSaves) machineListsWithDeadline() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deadlineMachineLists
}
