package engine_svc

import (
	"context"
	"slices"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
)

// reachAny 是 LLMProviderReach.Mode 里「任何设备」那个取值。
const reachAny = "any"

// validateProviderReach 判控制台写来的「谁能连到」：模式只认 any / devices；devices 列表里
// 每一项都得是本账号存活的桌面端或 agentred（与设备顺序同一集合，isDispatchDevice），不得重复。
// 校验在写入事务之外——不合法就一个版本号都不取。nil = 这次不改，不校验。
func validateProviderReach(ctx context.Context, userID int64, reach *syncwire.LLMProviderReach) error {
	if reach == nil {
		return nil
	}
	switch reach.Mode {
	case reachAny:
		return nil
	case reachDevices:
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(reach.Devices))
	for _, fp := range reach.Devices {
		if seen[fp] || !slices.ContainsFunc(devices, func(d *device_entity.Device) bool { return d.Fingerprint == fp && isDispatchDevice(d) }) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		seen[fp] = true
	}
	return nil
}

// normalizedReach 是落库形态：any 不带设备列表（桌面端同样只在 devices 模式下读它）。
func normalizedReach(r syncwire.LLMProviderReach) syncwire.LLMProviderReach {
	if r.Mode != reachDevices {
		return syncwire.LLMProviderReach{Mode: r.Mode}
	}
	return syncwire.LLMProviderReach{Mode: r.Mode, Devices: slices.Clone(r.Devices)}
}
