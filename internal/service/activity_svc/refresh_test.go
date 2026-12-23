package activity_svc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// fakeFleet 扮演一批机器：在线态、拨号与拉取。
type fakeFleet struct {
	mu      sync.Mutex
	offline map[string]bool
	changed map[string]bool
	failing map[string]error
	// block 非空时每次拉取都卡在这里，直到它关闭或 ctx 结束。
	block chan struct{}

	pulls            []string
	sessionPulls     int
	running, peak    int
	cancelled        int
	broadcasts       []int64
	broadcastedTypes []string
}

func (f *fakeFleet) IsDaemonOnline(_ context.Context, _ int64, fp string) (bool, error) {
	return !f.offline[fp], nil
}

func (f *fakeFleet) WithMachine(
	_ context.Context, _ int64, _ string, fn func(mirror_svc.StatsClient) error,
) error {
	return fn(nil)
}

func (f *fakeFleet) Pull(context.Context, int64, ActivityPeer, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessionPulls++
	return nil
}

func (f *fakeFleet) PullTokens(ctx context.Context, _ int64, _ UsagePeer, fp string) (bool, error) {
	f.mu.Lock()
	f.pulls = append(f.pulls, fp)
	f.running++
	f.peak = max(f.peak, f.running)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.running--
		if ctx.Err() != nil {
			f.cancelled++
		}
	}()
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return f.changed[fp], f.failing[fp]
}

func (f *fakeFleet) Broadcast(ctx context.Context, accountID int64, frame accountchan_svc.Frame) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broadcasts = append(f.broadcasts, accountID)
	f.broadcastedTypes = append(f.broadcastedTypes, frame.Type)
	return nil
}

func (f *fakeFleet) Subscribe(context.Context, int64) (accountchan_svc.Subscription, error) {
	return nil, errors.New("not used")
}

func (f *fakeFleet) runningNow() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.running
}

// refresher 是一个副本。
func (f *fakeFleet) refresher() *usageRefresher {
	return newUsageRefresher(func() (MachinePuller, bool) {
		return MachinePuller{Machines: f, Presence: f, Stats: f}, true
	})
}

func newFleet(t *testing.T) (*fakeFleet, *mock_device_repo.MockDeviceRepo) {
	t.Helper()
	f := &fakeFleet{offline: map[string]bool{}, changed: map[string]bool{}, failing: map[string]error{}}
	devices := mock_device_repo.NewMockDeviceRepo(gomock.NewController(t))
	device_repo.RegisterDevice(devices)
	accountchan_svc.SetDefault(f)
	t.Cleanup(func() {
		device_repo.RegisterDevice(nil)
		accountchan_svc.SetDefault(nil)
	})
	return f, devices
}

func machinesNamed(fingerprints ...string) []*device_entity.Device {
	var out []*device_entity.Device
	for _, fp := range fingerprints {
		out = append(out, &device_entity.Device{UserID: testUserID, Fingerprint: fp, Kind: device_entity.KindDesktop, Status: consts.ACTIVE})
	}
	return out
}

// Given 几个副本同时收到同一个账号的许多次读取, When 都来触发, Then 一分钟内合计只拉一轮、
// 只通知一次；过了一分钟，下一次读取再拉一轮。
func TestUsageRefresher_ReplicasMakeOneRoundPerAccountPerMinute(t *testing.T) {
	mini := testutils.Redis(t)
	f, devices := newFleet(t)
	f.changed["fp-a"] = true
	devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-a", "fp-b"), nil).Times(2)
	replicas := []*usageRefresher{f.refresher(), f.refresher(), f.refresher()}
	burst := func() {
		var callers sync.WaitGroup
		for range 20 {
			for _, r := range replicas {
				callers.Go(func() { r.Trigger(context.Background(), testUserID) })
			}
		}
		callers.Wait()
		for _, r := range replicas {
			r.rounds.Wait()
		}
	}

	burst()

	assert.ElementsMatch(t, []string{"fp-a", "fp-b"}, f.pulls)
	assert.Equal(t, []int64{testUserID}, f.broadcasts)
	assert.Equal(t, []string{accountchan_svc.FrameTypeUsageUpdated}, f.broadcastedTypes)
	assert.Zero(t, f.sessionPulls, "看用量只拉用量，会话数留给定时的一轮")

	mini.FastForward(time.Minute)
	burst()

	assert.Len(t, f.pulls, 4)
}

// 每分钟读一次的页面，请求总会早到或晚到一点：上一轮只差一小会儿就满一分钟时等到它满，
// 否则这样的页面要两分钟才更新一次。
func TestUsageRefresher_AReadThatIsSlightlyEarlyWaitsForTheMinuteToEnd(t *testing.T) {
	mini := testutils.Redis(t)
	f, devices := newFleet(t)
	devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-a"), nil).Times(2)
	r := f.refresher()
	r.Trigger(context.Background(), testUserID)
	r.rounds.Wait()

	mini.FastForward(time.Minute - time.Second)
	r.Trigger(context.Background(), testUserID)
	assert.Never(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.pulls) > 1 }, 50*time.Millisecond, 10*time.Millisecond)
	mini.FastForward(time.Second) // miniredis 的时钟不随真实时间走
	r.rounds.Wait()

	assert.Len(t, f.pulls, 2)
}

// 离线的跳过；一台失败不影响另一台；没有任何变化就不通知。
func TestUsageRefresher_SkipsOfflineMachinesAndNotifiesOnlyOnChange(t *testing.T) {
	for name, tc := range map[string]struct {
		changed bool
		want    []int64
	}{"nothing changed": {false, nil}, "one machine changed": {true, []int64{testUserID}}} {
		t.Run(name, func(t *testing.T) {
			testutils.Redis(t)
			f, devices := newFleet(t)
			f.offline["fp-off"] = true
			f.failing["fp-bad"] = errors.New("boom")
			f.changed["fp-ok"] = tc.changed
			devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-bad", "fp-off", "fp-ok"), nil)
			r := f.refresher()

			r.Trigger(context.Background(), testUserID)
			r.rounds.Wait()

			assert.ElementsMatch(t, []string{"fp-bad", "fp-ok"}, f.pulls)
			assert.Equal(t, tc.want, f.broadcasts)
		})
	}
}

// 触发立刻返回；读取的请求结束（ctx 取消）不影响已经开始的一轮。
func TestUsageRefresher_TheRoundOutlivesTheRequest(t *testing.T) {
	testutils.Redis(t)
	f, devices := newFleet(t)
	f.changed["fp-a"] = true
	f.block = make(chan struct{})
	devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-a"), nil)
	r := f.refresher()
	ctx, cancel := context.WithCancel(context.Background())

	r.Trigger(ctx, testUserID)
	require.Eventually(t, func() bool { return f.runningNow() == 1 }, 2*time.Second, time.Millisecond)
	cancel()
	close(f.block)
	r.rounds.Wait()

	assert.Zero(t, f.cancelled)
	assert.Equal(t, []int64{testUserID}, f.broadcasts)
}

// 许多账号同时有人在看：这个副本同时在拉的机器数有上限，一个账号也占不满它。
func TestUsageRefresher_BoundsConcurrentMachines(t *testing.T) {
	testutils.Redis(t)
	f, devices := newFleet(t)
	f.block = make(chan struct{})
	devices.EXPECT().ListByUser(gomock.Any(), gomock.Any()).
		Return(machinesNamed("a", "b", "c", "d", "e", "f"), nil).AnyTimes()
	r := f.refresher()

	r.Trigger(context.Background(), 1)
	require.Eventually(t, func() bool { return f.runningNow() == refreshPerAccount }, 2*time.Second, time.Millisecond)
	for account := range int64(20) {
		r.Trigger(context.Background(), account+2)
	}
	require.Eventually(t, func() bool { return f.runningNow() == refreshMachines }, 2*time.Second, time.Millisecond)
	close(f.block)
	r.rounds.Wait()

	assert.Equal(t, refreshMachines, f.peak)
	assert.Len(t, f.pulls, 21*6, "排队的机器随后都拉到")
}

// 每一轮有自己的预算：卡住的机器不会让它一直挂着。
func TestUsageRefresher_ARoundEndsWithItsBudget(t *testing.T) {
	testutils.Redis(t)
	f, devices := newFleet(t)
	f.block = make(chan struct{})
	devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-a"), nil)
	r := f.refresher()
	r.budget = 30 * time.Millisecond

	r.Trigger(context.Background(), testUserID)
	r.rounds.Wait()

	assert.Equal(t, 1, f.cancelled)
	assert.Less(t, refreshBudget, refreshInterval, "同一个账号的两轮不会重叠")
}

// 进程退出：取消正在跑的、等它收尾，此后不再开新的。
func TestUsageRefresher_StopCancelsWaitsAndRefusesNewRounds(t *testing.T) {
	mini := testutils.Redis(t)
	f, devices := newFleet(t)
	f.block = make(chan struct{})
	devices.EXPECT().ListByUser(gomock.Any(), testUserID).Return(machinesNamed("fp-a"), nil)
	r := f.refresher()
	r.Trigger(context.Background(), testUserID)
	require.Eventually(t, func() bool { return f.runningNow() == 1 }, 2*time.Second, time.Millisecond)

	r.Stop(context.Background())

	assert.Zero(t, f.runningNow())
	assert.Equal(t, 1, f.cancelled)
	mini.FastForward(time.Minute)
	r.Trigger(context.Background(), testUserID)
	r.rounds.Wait()
	assert.Len(t, f.pulls, 1)
}

// 预算用完或进程退出之前已经落库的变化，照样通知到。
func TestNotifyUsageUpdated_StillGoesOutAfterTheContextEnded(t *testing.T) {
	f, _ := newFleet(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	NotifyUsageUpdated(ctx, testUserID)

	assert.Equal(t, []int64{testUserID}, f.broadcasts)
}

// 问不到 Redis 就不拉：没有仲裁时各副本会各拉一轮。没装配镜像的部署同样安静跳过。
func TestUsageRefresher_WithoutArbitrationOrMachinesNothingIsPulled(t *testing.T) {
	t.Run("redis down", func(t *testing.T) {
		mini := testutils.Redis(t)
		mini.Close()
		f, _ := newFleet(t)
		r := f.refresher()
		r.Trigger(context.Background(), testUserID)
		r.rounds.Wait()
		assert.Empty(t, f.pulls)
	})
	t.Run("no mirror", func(t *testing.T) {
		testutils.Redis(t)
		newFleet(t)
		mirror_svc.SetDefault(nil)
		r := newUsageRefresher(DefaultMachinePuller)
		r.Trigger(context.Background(), testUserID)
		r.rounds.Wait()
	})
}
