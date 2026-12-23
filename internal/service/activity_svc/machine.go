package activity_svc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/agentre-hub/agentre-server/internal/service/mirror_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

// machineBudget 是一台机器上一种统计分到的时间（会话数与用量各一份，一方卡住不吃掉另一方
// 的）。卡住的那台不该占住整轮。
const machineBudget = 30 * time.Second

// Machines 是「拨一台机器、用完就关」这一件事，由 mirror_svc.Supervisor 满足。
type Machines interface {
	WithMachine(
		ctx context.Context, userID int64, fingerprint string,
		fn func(mirror_svc.StatsClient) error,
	) error
}

// Presence 是「这台机器现在在不在线」。
type Presence interface {
	IsDaemonOnline(ctx context.Context, accountID int64, fingerprint string) (bool, error)
}

// StatsPuller 是一次拉取本体。开关、天窗口、落库与上报时刻都在它后面。
type StatsPuller interface {
	Pull(ctx context.Context, userID int64, peer ActivityPeer, peerFingerprint string) error
	PullTokens(ctx context.Context, userID int64, peer UsagePeer, peerFingerprint string) (bool, error)
}

// MachinePuller 从一台机器拉统计：定时的一轮（PullAll）与有人在看用量时的一轮
// （PullTokens）共用。
type MachinePuller struct {
	Machines Machines
	Presence Presence
	Stats    StatsPuller
}

// DefaultMachinePuller 用本进程装配好的那几份。没装配镜像的部署交回 false：那不是故障，
// 调用方安静跳过。
func DefaultMachinePuller() (MachinePuller, bool) {
	sup := mirror_svc.Default()
	if sup == nil {
		return MachinePuller{}, false
	}
	return MachinePuller{Machines: sup, Presence: relay_svc.Default(), Stats: Activity()}, true
}

// MachineResult 是一台机器这一次的结果；与错误同时交回时仍然有效。
type MachineResult struct {
	// Offline 表示机器不在线，什么都没问。
	Offline bool
	// TokensChanged 表示它的 token 用量换成了新的数字。
	TokensChanged bool
}

// PullAll 在同一条连接上分开取会话数与 token 用量，分开落库，一方失败另一方照做。
func (p MachinePuller) PullAll(ctx context.Context, userID int64, fingerprint string) (MachineResult, error) {
	return p.dial(ctx, userID, fingerprint, 2*machineBudget,
		func(ctx context.Context, peer mirror_svc.StatsClient, out *MachineResult) error {
			// mirror_svc 与本包各自声明窄接口，结构等价因此直接过得去：统计这条通道两端都
			// 只够得着数字，够不着转录。
			return errors.Join(
				withBudget(ctx, func(ctx context.Context) error {
					return p.Stats.Pull(ctx, userID, peer, fingerprint)
				}),
				p.tokens(ctx, userID, peer, fingerprint, out),
			)
		})
}

// PullTokens 只取 token 用量。
func (p MachinePuller) PullTokens(ctx context.Context, userID int64, fingerprint string) (MachineResult, error) {
	return p.dial(ctx, userID, fingerprint, machineBudget,
		func(ctx context.Context, peer mirror_svc.StatsClient, out *MachineResult) error {
			return p.tokens(ctx, userID, peer, fingerprint, out)
		})
}

func (p MachinePuller) tokens(
	ctx context.Context, userID int64, peer UsagePeer, fingerprint string, out *MachineResult,
) error {
	return withBudget(ctx, func(ctx context.Context) (err error) {
		out.TokensChanged, err = p.Stats.PullTokens(ctx, userID, peer, fingerprint)
		return err
	})
}

// dial 判在线、拨号并交给 pull。在线判定、拨号与拉取共用 budget：卡在哪一步都一样占着整轮
// 的时间。
//
// 拨号那一刻发现机器不在了同样算离线：在线判定与真正拨过去之间永远有一个窗口，把它记成
// 故障只会让日志里每一轮都挂着几条其实什么都没坏的错误。
func (p MachinePuller) dial(
	ctx context.Context, userID int64, fingerprint string, budget time.Duration,
	pull func(context.Context, mirror_svc.StatsClient, *MachineResult) error,
) (MachineResult, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	online, err := p.Presence.IsDaemonOnline(ctx, userID, fingerprint)
	if err != nil {
		return MachineResult{}, fmt.Errorf("check presence: %w", err)
	}
	if !online {
		return MachineResult{Offline: true}, nil
	}
	var out MachineResult
	err = p.Machines.WithMachine(ctx, userID, fingerprint, func(peer mirror_svc.StatsClient) error {
		return pull(ctx, peer, &out)
	})
	if errors.Is(err, mirror_svc.ErrMachineOffline) {
		out.Offline = true
		return out, nil
	}
	return out, err
}

// withBudget 给一次拉取自己的 machineBudget。
func withBudget(ctx context.Context, pull func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, machineBudget)
	defer cancel()
	return pull(ctx)
}
