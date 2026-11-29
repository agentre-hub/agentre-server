package workspace_svc

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// 引擎配置编辑框「各设备上」（规格 2026-11-25「引擎配置」）：不带成员约束、不带项目，按账号
// 设备顺序逐台判这份配置能不能跑，并带上那台设备上报的该运行时版本。
func TestEngineProfileAvailability_GivenProfile_ThenEveryDispatchDeviceInAccountOrderWithVersion(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("eng-1", "claudecode", "", true)
	f.device(51, "fp-a", device_entity.KindAgentred, true, 0)
	f.device(52, "fp-b", device_entity.KindAgentred, true, 0)
	f.device(53, "fp-cli", device_entity.KindCLI, true, 0)
	f.runtime(52, "claudecode")
	f.pref("fp-b", 0)
	f.pref("fp-a", 1)

	got, err := f.svc.EngineProfileAvailability(f.ctx, 7, "eng-1")
	require.NoError(t, err)

	require.Len(t, got, 2)
	assert.Equal(t, "fp-b", got[0].Fingerprint)
	assert.True(t, got[0].Eligible)
	assert.Equal(t, "2.0.0", got[0].Version)
	assert.Equal(t, "host-fp-b", got[0].Name)
	assert.Equal(t, "fp-a", got[1].Fingerprint)
	assert.False(t, got[1].Eligible)
	assert.Equal(t, DispatchReasonView{Code: "runtime_missing", Runtime: "claudecode"}, got[1].Reason)
	assert.Empty(t, got[1].Version)
}

// 不存在（或已删）的配置：找不到，不回落到账号默认。
func TestEngineProfileAvailability_GivenUnknownProfile_ThenNotFound(t *testing.T) {
	f := newDispatchFixture(t)
	f.profile("eng-1", "claudecode", "", true)

	_, err := f.svc.EngineProfileAvailability(f.ctx, 7, "eng-missing")
	assertCode(t, err, code.EngineProfileNotFound)
}

var _ = syncwire.KindEngineProfile
