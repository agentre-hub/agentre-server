package engine_svc

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
)

// LeaseTTL 是一份供应商租约的寿命（规格 2026-11-25「凭据 › agentred：按需租用」）。agentred
// 在剩三分之一时续租；续租就是再申请一次。
const LeaseTTL = 30 * time.Minute

// LeaseInput 是一次租约申请。哪台设备只取自凭据（DeviceID），不取自请求体。
type LeaseInput struct {
	UserID      int64
	DeviceID    int64
	ProviderKey string
	Purpose     string
}

// LeaseSvc 向 agentred 发放供应商 key 的租约。它不在 EngineSvc
// 里：浏览器与 agrctl 走的那些端点永远不该够得着明文。
type LeaseSvc interface {
	// Issue 在设备是本账号仍在用的 agentred、且在供应商「谁能连到」之内时，交出 key、端点与
	// 到期时刻。拒绝的出口：设备查不到 / 不归你 / 已移除 → DeviceNotFound（404）；不是
	// agentred → EngineLeaseDeviceNotAllowed（403）；供应商不在 → EngineProviderNotFound
	// （404）；连不到 → EngineLeaseProviderUnreachable（403）；已停用且用途是开一轮 →
	// EngineLeaseProviderDisabled（403）；没填 key → EngineLeaseNoCredential（404）。
	Issue(ctx context.Context, in LeaseInput) (*syncwire.LeaseResponse, error)
}

type leaseSvc struct{ now func() time.Time }

// NewLeaseSvc 构造租约服务；now 是到期时刻的时钟。
func NewLeaseSvc(now func() time.Time) LeaseSvc { return &leaseSvc{now: now} }

var defaultLeases = NewLeaseSvc(time.Now)

func Leases() LeaseSvc     { return defaultLeases }
func SetLeases(s LeaseSvc) { defaultLeases = s }

func (s *leaseSvc) Issue(ctx context.Context, in LeaseInput) (*syncwire.LeaseResponse, error) {
	if !syncwire.LeasePurposeValid(in.Purpose) || strings.TrimSpace(in.ProviderKey) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	d, err := device_repo.Device().Find(ctx, in.DeviceID)
	if err != nil {
		logger.Ctx(ctx).Error("engine_svc.Issue: device lookup failed",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	if !d.UsableBy(in.UserID) {
		return nil, s.refuse(ctx, in, "device not usable", i18n.NewNotFoundError(ctx, code.DeviceNotFound))
	}
	if d.Kind != device_entity.KindAgentred {
		return nil, s.refuse(ctx, in, "device is not an agentred", i18n.NewForbiddenError(ctx, code.EngineLeaseDeviceNotAllowed))
	}
	// openedProvider 先判存在：不存在、已删除、不是供应商都回 EngineProviderNotFound，
	// 损坏或打不开的载荷保持它自己的错误。打开之后供应商一定存在，所以下面 CheckProvider
	// 的「存在」一项按 Found=true 参与，实际由这里先判掉。
	p, err := openedProvider(ctx, in.UserID, in.ProviderKey)
	if err != nil {
		return nil, err
	}
	// 存在、已启用与「谁能连到」用共享规则一次判完，与派发同一份、同一个顺序：停用先于
	// 连不到；测试连接与发现模型跳过启用检查。
	switch reason := dispatch.CheckProvider(in.ProviderKey, dispatch.Provider{
		Found: true, Name: p.Name, Enabled: p.Enabled, Reach: p.Reach,
	}, d.Fingerprint, in.Purpose); reason.Code {
	case dispatch.ReasonNone:
	case dispatch.ReasonProviderNotFound:
		return nil, s.refuse(ctx, in, "provider not found", i18n.NewNotFoundError(ctx, code.EngineProviderNotFound))
	case dispatch.ReasonProviderDisabled:
		return nil, s.refuse(ctx, in, "provider disabled", i18n.NewForbiddenError(ctx, code.EngineLeaseProviderDisabled))
	case dispatch.ReasonProviderUnreachable:
		return nil, s.refuse(ctx, in, "device outside provider reach", i18n.NewForbiddenError(ctx, code.EngineLeaseProviderUnreachable))
	default:
		// 共享规则里其余的非空原因在租约这一侧都不该出现，但一律拒绝，绝不发 key。
		return nil, s.refuse(ctx, in, "provider unavailable", i18n.NewForbiddenError(ctx, code.EngineLeaseProviderUnreachable))
	}
	if strings.TrimSpace(p.APIKey) == "" {
		return nil, s.refuse(ctx, in, "provider has no api key", i18n.NewNotFoundError(ctx, code.EngineLeaseNoCredential))
	}
	expiresAt := s.now().Add(LeaseTTL).UnixMilli()
	logger.Ctx(ctx).Info("engine_svc.Issue: provider lease issued",
		zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID),
		zap.String("providerKey", in.ProviderKey), zap.String("purpose", in.Purpose), zap.Int64("expiresAt", expiresAt))
	return &syncwire.LeaseResponse{ProviderKey: in.ProviderKey, APIKey: p.APIKey, BaseURL: p.BaseURL, ExpiresAt: expiresAt}, nil
}

// refuse 记一条拒绝（只有身份与原因，从不带 key）并交回给调用方的错误。
func (s *leaseSvc) refuse(ctx context.Context, in LeaseInput, reason string, err error) error {
	logger.Ctx(ctx).Info("engine_svc.Issue: provider lease refused",
		zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID),
		zap.String("providerKey", in.ProviderKey), zap.String("reason", reason))
	return err
}

// ProviderLeaseRevocation 判一次供应商改写让哪些已发出的租约作废——控制台写路径与账号同步
// 上行（sync_svc）共用这一份判据。after 为 nil 表示供应商被删除。
//
// revoke=false：没有租约作废（只改了名称、模型、开关这类元数据，或「谁能连到」只是放宽）。
// revoke=true 时 devices 是要丢弃这个供应商租约的设备指纹，nil = 账号下每一台：
//   - 删除、改了 key 或端点（租约里带着这两样）→ 每一台；
//   - 「谁能连到」由「任何设备」收窄成列表 → 每一台（被排除的是哪几台这里说不出——账号里的
//     设备不在载荷上；多吊销的那几台下次申请时照常拿到）；
//   - 列表里去掉了几台 → 就是那几台；
//   - 改成空的或不认识的模式 → 每一台（没有一台设备连得到，见 dispatch.Reachable）。
func ProviderLeaseRevocation(before, after *syncwire.LLMProviderPayload) (devices []string, revoke bool) {
	if before == nil {
		return nil, false
	}
	if after == nil || after.APIKey != before.APIKey || after.BaseURL != before.BaseURL {
		return nil, true
	}
	if after.Reach.Mode == syncwire.ReachAny {
		return nil, false
	}
	if after.Reach.Mode != syncwire.ReachDevices || before.Reach.Mode != syncwire.ReachDevices {
		return nil, true
	}
	for _, fp := range before.Reach.Devices {
		if !dispatch.Reachable(after.Reach, fp) && !slices.Contains(devices, fp) {
			devices = append(devices, fp)
		}
	}
	return devices, len(devices) > 0
}
