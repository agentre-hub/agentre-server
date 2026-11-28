// Package engine 定义账号级引擎设置的浏览器与设备快照 REST 契约。
package engine

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/server/mux"
)

type Model struct {
	ModelKey      string `json:"model_key"`
	ModelID       string `json:"model_id"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	ContextWindow *int64 `json:"context_window,omitempty"`
	MaxOutput     *int64 `json:"max_output,omitempty"`
}
type Provider struct {
	ProviderKey     string  `json:"provider_key"`
	Name            string  `json:"name"`
	Type            string  `json:"type"`
	BaseURL         string  `json:"base_url"`
	MaskedTail      string  `json:"masked_tail"`
	DefaultModelKey string  `json:"default_model_key"`
	Enabled         bool    `json:"enabled"`
	Models          []Model `json:"models"`
}
type providerFields struct {
	Name            *string  `json:"name" binding:"omitempty,max=255"`
	Type            *string  `json:"type" binding:"omitempty,max=64"`
	BaseURL         *string  `json:"base_url" binding:"omitempty,max=2000"`
	APIKey          *string  `json:"api_key" binding:"omitempty,max=65535"`
	DefaultModelKey *string  `json:"default_model_key" binding:"omitempty,max=255"`
	Models          *[]Model `json:"models"`
	Enabled         *bool    `json:"enabled"`
}
type ListProvidersRequest struct {
	mux.Meta `path:"/v1/engine/providers" method:"GET"`
}
type ListProvidersResponse struct {
	Providers []Provider `json:"providers"`
}
type CreateProviderRequest struct {
	mux.Meta `path:"/v1/engine/providers" method:"POST"`
	providerFields
}
type UpdateProviderRequest struct {
	mux.Meta    `path:"/v1/engine/providers/:provider_key" method:"PATCH"`
	ProviderKey string `uri:"provider_key" binding:"required,max=255"`
	providerFields
}
type DeleteProviderRequest struct {
	mux.Meta    `path:"/v1/engine/providers/:provider_key" method:"DELETE"`
	ProviderKey string `uri:"provider_key" binding:"required,max=255"`
}

// modelFields 是单模型写入（新增/编辑）共用的可选字段；model_key 不在这里——新增时
// 它是请求体里的必填键（CreateProviderModelRequest.ModelKey），编辑/删除时它是 URL
// 里定位目标模型的稳定键（:model_key，不可经请求体改名）。
type modelFields struct {
	ModelID       *string `json:"model_id" binding:"omitempty,max=255"`
	Name          *string `json:"name" binding:"omitempty,max=255"`
	Enabled       *bool   `json:"enabled"`
	ContextWindow *int64  `json:"context_window,omitempty"`
	MaxOutput     *int64  `json:"max_output,omitempty"`
}

// CreateProviderModelRequest 往一个供应商的 models 数组末尾加一个模型（规格「模型
// 开关」：单模型写入只影响这一个模型，其它模型——含页面打开后其它设备新增/改动
// 的——保持服务端当前值）。响应复用 Provider：控制台据此整体刷新缓存的那一份。
type CreateProviderModelRequest struct {
	mux.Meta    `path:"/v1/engine/providers/:provider_key/models" method:"POST"`
	ProviderKey string `uri:"provider_key" binding:"required,max=255"`
	ModelKey    string `json:"model_key" binding:"required,max=255"`
	modelFields
}

// UpdateProviderModelRequest 编辑或启停 :model_key 那一个模型；同 provider 下的其它
// 模型不受影响。
type UpdateProviderModelRequest struct {
	mux.Meta    `path:"/v1/engine/providers/:provider_key/models/:model_key" method:"PATCH"`
	ProviderKey string `uri:"provider_key" binding:"required,max=255"`
	ModelKey    string `uri:"model_key" binding:"required,max=255"`
	modelFields
}

// DeleteProviderModelRequest 只删 :model_key 那一个模型条目。
type DeleteProviderModelRequest struct {
	mux.Meta    `path:"/v1/engine/providers/:provider_key/models/:model_key" method:"DELETE"`
	ProviderKey string `uri:"provider_key" binding:"required,max=255"`
	ModelKey    string `uri:"model_key" binding:"required,max=255"`
}
type CLIByDevice struct {
	Fingerprint string `json:"fingerprint"`
	Status      string `json:"status"`
}
type Backend struct {
	SyncID      string `json:"sync_id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	ProviderKey string `json:"provider_key"`
	ModelKey    string `json:"model_key"`
	// EnvJSON 是这条后端的透传环境变量表（JSON 文本）。它**刻意**下发浏览器：控制台
	// 与桌面端用同一个编辑器，读得到才编辑得动。api_key 与 cli_path 没有跟着松，
	// 见 guard_test.go。
	EnvJSON         string `json:"env_json"`
	ReasoningEffort string `json:"reasoning_effort"`
	// Config 是后端的单类型独占设置对象，键表归 syncwire.AgentBackendConfig
	// （modelRoutes、sandbox、defaultPermissionMode 等 camelCase 键）。
	// 旧平铺格式的行读作 {}。
	Config      json.RawMessage `json:"config"`
	RefCount    int             `json:"ref_count"`
	CLIByDevice []CLIByDevice   `json:"cli_by_device"`
	// DeviceFingerprint 是这个后端的运行设备指纹（决策 5：必填）。它是 sync_objects 既有列
	// agentred_fingerprint 的镜像，不是 agent_backend 载荷里的一个键。
	DeviceFingerprint string `json:"device_fingerprint"`
}
type backendFields struct {
	Name        *string `json:"name" binding:"omitempty,max=255"`
	Type        *string `json:"type" binding:"omitempty,max=64"`
	ProviderKey *string `json:"provider_key" binding:"omitempty,max=255"`
	ModelKey    *string `json:"model_key" binding:"omitempty,max=255"`
	// Config 缺省即不改；带上就整体替换存着的 config。它必须是 JSON 对象，
	// 其它取值（含 null）由服务层拒绝、不落库（engine_svc.checkBackendConfig）。
	Config json.RawMessage `json:"config"`
	// EnvJSON 缺省即不改：整表覆写只在浏览器显式送来这个字段时发生，
	// 只换设备之类的 PATCH 不会顺手抹掉用户存着的表。
	EnvJSON         *string `json:"env_json" binding:"omitempty,max=65535"`
	ReasoningEffort *string `json:"reasoning_effort" binding:"omitempty,max=255"`
	CLIPath         *string `json:"cli_path"`
	// DeviceFingerprint 必填（决策 5）；required 校验落在服务层，好让 CLIPath / builtin 各自的
	// 专属错误码优先命中，就地留空只在这里过 max 长度。
	DeviceFingerprint *string `json:"device_fingerprint" binding:"omitempty,max=128"`
}
type ListBackendsRequest struct {
	mux.Meta `path:"/v1/engine/backends" method:"GET"`
}
type ListBackendsResponse struct {
	Backends []Backend `json:"backends"`
}
type CreateBackendRequest struct {
	mux.Meta `path:"/v1/engine/backends" method:"POST"`
	backendFields
}
type UpdateBackendRequest struct {
	mux.Meta `path:"/v1/engine/backends/:sync_id" method:"PATCH"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
	backendFields
}
type DeleteBackendRequest struct {
	mux.Meta `path:"/v1/engine/backends/:sync_id" method:"DELETE"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
}

type CLIOverlay struct {
	BackendSyncID string `json:"backend_sync_id"`
	Fingerprint   string `json:"fingerprint"`
	Status        string `json:"status"`
	// CLIPath 是那台机器上的可执行文件绝对路径，**刻意**下发（唯一一个这样的浏览器
	// DTO 字段，guard_test.go 钉着这一点）：控制台要配它，就得先读得回配过的值。
	CLIPath string `json:"cli_path"`
}
type ListCLIOverlaysRequest struct {
	mux.Meta `path:"/v1/engine/cli-overlays" method:"GET"`
}
type ListCLIOverlaysResponse struct {
	Overlays []CLIOverlay `json:"overlays"`
}

// ── 引擎配置（规格 2026-11-25「组织成员与执行位置解耦」决策 2，设置 › 引擎配置）──────────
//
// 引擎配置是去掉设备的后端：按 sync_id 寻址，类型只在新建时给、之后不可改（修改请求里就没有
// type），永远至多一份带 account_default。

// EngineProfile 是控制台看到的一份引擎配置。
type EngineProfile struct {
	SyncID      string `json:"sync_id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	ProviderKey string `json:"provider_key"`
	ModelKey    string `json:"model_key"`
	// EnvJSON 与 Backend.EnvJSON 同理**刻意**下发：控制台与桌面端用同一个编辑器。
	EnvJSON         string `json:"env_json"`
	ReasoningEffort string `json:"reasoning_effort"`
	// Config 是单类型独占设置对象，键表归 syncwire.AgentBackendConfig。
	Config         json.RawMessage `json:"config"`
	AccountDefault bool            `json:"account_default"`
	// AgentCount 是直接引用它的成员数（跟随部门 / 账号默认的不算）；只有列表填它，单读为 0。
	AgentCount int `json:"agent_count"`
}

// profileFields 是新建与修改共用的可选字段；缺省 = 不改（新建时缺省即空）。
type profileFields struct {
	Name        *string `json:"name" binding:"omitempty,max=255"`
	ProviderKey *string `json:"provider_key" binding:"omitempty,max=255"`
	ModelKey    *string `json:"model_key" binding:"omitempty,max=255"`
	// Config 缺省即不改；带上就整体替换。它必须是 JSON 对象，其它取值（含 null）由服务层拒绝。
	Config          json.RawMessage `json:"config"`
	EnvJSON         *string         `json:"env_json" binding:"omitempty,max=65535"`
	ReasoningEffort *string         `json:"reasoning_effort" binding:"omitempty,max=255"`
}

type ListEngineProfilesRequest struct {
	mux.Meta `path:"/v1/engine/profiles" method:"GET"`
}
type ListEngineProfilesResponse struct {
	Profiles []EngineProfile `json:"profiles"`
}
type GetEngineProfileRequest struct {
	mux.Meta `path:"/v1/engine/profiles/:sync_id" method:"GET"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
}

// CreateEngineProfileRequest 新建一份引擎配置。type 必填（服务层校验，builtin 拒绝）；name 留空
// 时取运行时名；账号里第一份自动成为账号默认。
type CreateEngineProfileRequest struct {
	mux.Meta `path:"/v1/engine/profiles" method:"POST"`
	Type     *string `json:"type" binding:"omitempty,max=64"`
	profileFields
}

// UpdateEngineProfileRequest 只改带了的字段；类型不可改，账号默认走 SetAccountDefault。
type UpdateEngineProfileRequest struct {
	mux.Meta `path:"/v1/engine/profiles/:sync_id" method:"PATCH"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
	profileFields
}

// DeleteEngineProfileRequest 删除一份引擎配置：直接引用它的成员与部门改为跟随上一级，响应列出
// 它们。账号默认那一份不能删（30918）。
type DeleteEngineProfileRequest struct {
	mux.Meta `path:"/v1/engine/profiles/:sync_id" method:"DELETE"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
}
type DeleteEngineProfileResponse struct {
	References EngineProfileReferences `json:"references"`
}

// EngineProfileReferencesRequest 是删除确认先问的「谁直接引用它」。
type EngineProfileReferencesRequest struct {
	mux.Meta `path:"/v1/engine/profiles/:sync_id/references" method:"GET"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
}
type EngineProfileRef struct {
	SyncID string `json:"sync_id"`
	Name   string `json:"name"`
}
type EngineProfileReferences struct {
	Agents      []EngineProfileRef `json:"agents"`
	Departments []EngineProfileRef `json:"departments"`
}

// SetAccountDefaultEngineProfileRequest 把账号默认标记挪到这一份（幂等）。
type SetAccountDefaultEngineProfileRequest struct {
	mux.Meta `path:"/v1/engine/profiles/:sync_id/account-default" method:"PUT"`
	SyncID   string `uri:"sync_id" binding:"required,max=255"`
}

// ── 每设备 CLI 路径（设置 › 设备：仅此设备的覆盖，空 = 自动探测）──────────────────────

// DeviceCLIPath 是（运行时, 设备）上的 CLI 路径。cli_path **刻意**下发（与 CLIOverlay 同理，
// guard_test.go 钉着）：控制台要配它，就得读得回配过的值。
type DeviceCLIPath struct {
	Runtime     string `json:"runtime"`
	Fingerprint string `json:"fingerprint"`
	CLIPath     string `json:"cli_path"`
}
type ListDeviceCLIPathsRequest struct {
	mux.Meta `path:"/v1/engine/device-cli-paths" method:"GET"`
}
type ListDeviceCLIPathsResponse struct {
	CLIPaths []DeviceCLIPath `json:"cli_paths"`
}

// SetDeviceCLIPathRequest 设这台设备上这种运行时的 CLI 路径；cli_path 为空 = 回到自动探测
// （删掉这条覆盖）。runtime 只接受自带 CLI 的运行时（claudecode / codex / piagent / antigravity）。
type SetDeviceCLIPathRequest struct {
	mux.Meta    `path:"/v1/engine/device-cli-paths" method:"PUT"`
	Runtime     string `json:"runtime" binding:"required,max=64"`
	Fingerprint string `json:"fingerprint" binding:"required,max=128"`
	CLIPath     string `json:"cli_path" binding:"max=4096"`
}

// ── 设备快照 ────────────────────────────────────────────────────────────────

type SnapshotRequest struct {
	mux.Meta `path:"/v1/engine/snapshot" method:"GET"`
}

// SnapshotResponse 就是共享契约 syncwire.EngineSnapshot（不在这一层再抄一份形状）：供应商元数据
// 与「谁能连到」、全部引擎配置、调用方这台设备按运行时的 CLI 路径。**没有 key**——key 只经租约
// 按需发放，见 guard_test.go。
type SnapshotResponse = syncwire.EngineSnapshot

// ── 供应商租约（agentred）────────────────────────────────────────────────────

// LeaseRequest 是 agentred 申请（与续租）某个供应商的租约：请求体就是共享契约
// syncwire.LeaseRequest（供应商与用途），哪台设备只由凭据决定。
type LeaseRequest struct {
	mux.Meta `path:"/v1/engine/leases" method:"POST"`
	syncwire.LeaseRequest
}

// LeaseResponse 就是共享契约 syncwire.LeaseResponse：key、端点与到期时刻（Unix 毫秒）。它是
// 这个包里**唯一**带 key 的应答，只发给本账号仍在用、且在供应商「谁能连到」之内的 agentred，
// 见 guard_test.go。
type LeaseResponse = syncwire.LeaseResponse
