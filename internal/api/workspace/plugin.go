package workspace

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/server/mux"
)

// 插件与市场来源的账号级读写端点：全部住在既有的 sync_objects（kind=plugin / plugin_source），
// 账号取自鉴权上下文，载荷由 syncwire.GuardPayload 守卫（绝不包含密钥值与本地目录来源）。

// PluginItem 是一条已同步插件定义；版本与更新时间供控制台做修订冲突检测与展示。
type PluginItem struct {
	SyncID    string                 `json:"sync_id"`
	Version   int64                  `json:"version"`
	UpdatedAt int64                  `json:"updated_at"`
	Payload   syncwire.PluginPayload `json:"payload"`
}

type ListPluginsRequest struct {
	mux.Meta `path:"/v1/workspace/plugins" method:"GET"`
}

// PluginUIOwnerItem 是一项内容（位置加小写名称）此刻由哪个插件显示。
type PluginUIOwnerItem struct {
	Placement string `json:"placement"`
	Name      string `json:"name"`
	SyncID    string `json:"sync_id"`
}

// ListPluginsResponse 的 UIOwners 由 server 按 syncwire.ResolvePluginUIOwners 得出，浏览器不另算；
// 没有插件显示的内容不在其中。
type ListPluginsResponse struct {
	Plugins  []PluginItem        `json:"plugins"`
	UIOwners []PluginUIOwnerItem `json:"ui_owners"`
}

type CreatePluginRequest struct {
	mux.Meta `path:"/v1/workspace/plugins" method:"POST"`
	Payload  syncwire.PluginPayload `json:"payload" binding:"required"`
}

// UpdatePluginRequest 按需覆盖本次请求的插件字段，未提到的键与对端新版本附加的未知键原样保留。
// ExpectedVersion 非空时做修订号校验，不符即返回 409 冲突。
//
// 带界面的插件只接受停用、授权（agent_sync_ids / auto_grant / excluded_agent_sync_ids）、
// 工具设置、配置、运行位置、link 与解绑人员；改动其余字段或启用时整个请求被拒，那些走 /v1/plugins/*。
// 只给出 auto_grant 时，现有成员的可用状态不变。
type UpdatePluginRequest struct {
	mux.Meta               `path:"/v1/workspace/plugins/update" method:"POST"`
	SyncID                 string                    `json:"sync_id" binding:"required,max=255"`
	ExpectedVersion        *int64                    `json:"expected_version,omitempty"`
	Name                   *string                   `json:"name,omitempty" binding:"omitempty,max=255"`
	Version                *string                   `json:"version,omitempty" binding:"omitempty,max=128"`
	Description            *string                   `json:"description,omitempty" binding:"omitempty,max=2000"`
	Icon                   *string                   `json:"icon,omitempty" binding:"omitempty,max=131072"`
	Enabled                *bool                     `json:"enabled,omitempty"`
	Source                 *syncwire.PluginSourceRef `json:"source,omitempty"`
	Manifest               *syncwire.PluginManifest  `json:"manifest,omitempty"`
	Config                 *map[string]string        `json:"config,omitempty"`
	Placement              *syncwire.PluginPlacement `json:"placement,omitempty"`
	ToolModes              *map[string]string        `json:"tool_modes,omitempty"`
	AgentSyncIDs           *[]string                 `json:"agent_sync_ids,omitempty"`
	AutoGrant              *bool                     `json:"auto_grant,omitempty"`
	ExcludedAgentSyncIDs   *[]string                 `json:"excluded_agent_sync_ids,omitempty"`
	Link                   *syncwire.PluginLink      `json:"link,omitempty"`
	RemovePersonExternalID *string                   `json:"remove_person_external_id,omitempty" binding:"omitempty,max=255"`
}

type DeletePluginRequest struct {
	mux.Meta `path:"/v1/workspace/plugins/delete" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
}

// PluginSourceItem 是一条自定义市场来源定义。
type PluginSourceItem struct {
	SyncID    string                       `json:"sync_id"`
	Version   int64                        `json:"version"`
	UpdatedAt int64                        `json:"updated_at"`
	Payload   syncwire.PluginSourcePayload `json:"payload"`
}

type ListPluginSourcesRequest struct {
	mux.Meta `path:"/v1/workspace/plugin-sources" method:"GET"`
}

type ListPluginSourcesResponse struct {
	Sources []PluginSourceItem `json:"sources"`
}

type CreatePluginSourceRequest struct {
	mux.Meta `path:"/v1/workspace/plugin-sources" method:"POST"`
	Name     string `json:"name,omitempty" binding:"omitempty,max=255"`
	URL      string `json:"url" binding:"required,max=2048"`
	Ref      string `json:"ref,omitempty" binding:"omitempty,max=255"`
}

type DeletePluginSourceRequest struct {
	mux.Meta `path:"/v1/workspace/plugin-sources/delete" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
}
