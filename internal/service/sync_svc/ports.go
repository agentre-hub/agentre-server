package sync_svc

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
)

// 上行这一侧要用的两件**别处的服务行为**都在这里声明成窄接口，实现在它们自己的域里，
// 由 bootstrap 接上（组合根是唯一同时认识两边的地方）。sync_svc 不 import 那两个包：
// 直接调用对方的包级函数会让「谁改了什么」失去唯一落点，而这里真正需要的只有一句话的
// 契约。

// LeaseRevoker 判一条落了库的供应商改写是否作废已发给 agentred 的租约，判据归
// engine_svc.ProviderLeaseRevocation（控制台写路径用的是同一份）。
type LeaseRevoker interface {
	ProviderLeaseRevocation(before, after *syncwire.LLMProviderPayload) (devices []string, revoke bool)
}

// ProjectDefaultDeviceClearer 在一个**已有的组织写事务**里，把 projects 里默认设备正是
// fingerprint 的那些项目的默认设备清成空串（只改这一个键），各取一个版本号；回这次
// 推进到的最高版本，没有要改的项目时为 0。实现在 workspace_svc。
type ProjectDefaultDeviceClearer interface {
	ClearProjectDefaultDevice(
		ctx context.Context, userID int64, fingerprint string, projects []*sync_entity.SyncObject,
	) (int64, error)
}

var (
	leaseRevoker    LeaseRevoker
	projectDefaults ProjectDefaultDeviceClearer
)

// SetLeaseRevoker 装上租约判定；bootstrap.RegisterDefaults 调用。
func SetLeaseRevoker(r LeaseRevoker) { leaseRevoker = r }

// SetProjectDefaultDeviceClearer 装上「清除项目默认设备」；bootstrap.RegisterDefaults 调用。
func SetProjectDefaultDeviceClearer(c ProjectDefaultDeviceClearer) { projectDefaults = c }

// LeaseRevokerInstalled 报告租约判定装上了没有（bootstrap 守卫用）。
func LeaseRevokerInstalled() bool { return leaseRevoker != nil }

// ProjectDefaultDeviceClearerInstalled 报告「清除项目默认设备」装上了没有。
func ProjectDefaultDeviceClearerInstalled() bool { return projectDefaults != nil }

// leaseRevocationOf 调装上来的判定。没装上时 panic：静默跳过 = 一条本该作废的租约继续
// 有效到 30 分钟到期，而这一步恰恰是「换了 key 立刻生效」的唯一保证。
func leaseRevocationOf(before, after *syncwire.LLMProviderPayload) (devices []string, revoke bool) {
	if leaseRevoker == nil {
		panic("sync_svc: lease revoker not registered; bootstrap.RegisterDefaults must call SetLeaseRevoker")
	}
	return leaseRevoker.ProviderLeaseRevocation(before, after)
}

// clearProjectDefaultDevice 调装上来的清除入口；道理同 leaseRevocationOf。
func clearProjectDefaultDevice(
	ctx context.Context, userID int64, fingerprint string, projects []*sync_entity.SyncObject,
) (int64, error) {
	if projectDefaults == nil {
		panic("sync_svc: project default device clearer not registered; " +
			"bootstrap.RegisterDefaults must call SetProjectDefaultDeviceClearer")
	}
	return projectDefaults.ClearProjectDefaultDevice(ctx, userID, fingerprint, projects)
}
