package workspace_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc/uiplugin"
)

var pluginKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)

// PluginRowView 是控制台插件页读取的一条已同步插件定义。
type PluginRowView struct {
	SyncID    string
	Version   int64
	UpdatedAt int64
	Payload   syncwire.PluginPayload
}

// PluginListView 是账号里的全部插件定义，与其中界面插件此刻各显示哪些内容。
type PluginListView struct {
	Plugins  []PluginRowView
	UIOwners []PluginUIOwnerView
}

// PluginUIOwnerView 是一项内容此刻由哪个插件显示；没有插件显示的内容不列出。
type PluginUIOwnerView struct {
	Claim  syncwire.PluginUIClaim
	SyncID string
}

// PluginCreateInput 是一次创建同步插件的入参；UserID 来自鉴权上下文。
type PluginCreateInput struct {
	UserID  int64
	Payload syncwire.PluginPayload
}

// PluginUpdateInput 是一次部分更新同步插件的入参；nil 指针表示本次未修改该字段。
type PluginUpdateInput struct {
	UserID                 int64
	SyncID                 string
	ExpectedVersion        *int64
	Name                   *string
	Version                *string
	Description            *string
	Icon                   *string
	Enabled                *bool
	Source                 *syncwire.PluginSourceRef
	Manifest               *syncwire.PluginManifest
	Config                 *map[string]string
	Placement              *syncwire.PluginPlacement
	ToolModes              *map[string]string
	AgentSyncIDs           *[]string
	AutoGrant              *bool
	ExcludedAgentSyncIDs   *[]string
	Link                   *syncwire.PluginLink
	RemovePersonExternalID *string
}

// PluginSourceRowView 是一条已同步的自定义市场来源。
type PluginSourceRowView struct {
	SyncID    string
	Version   int64
	UpdatedAt int64
	Payload   syncwire.PluginSourcePayload
}

// PluginSourceCreateInput 是一次添加自定义市场来源的入参；UserID 来自鉴权上下文。
type PluginSourceCreateInput struct {
	UserID int64
	Name   string
	URL    string
	Ref    string
}

func (s *workspaceSvc) ListPlugins(ctx context.Context, userID int64) (*PluginListView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPlugin})
	if err != nil {
		return nil, err
	}
	out := make([]PluginRowView, 0, len(rows))
	var holders []syncwire.PluginUIHolder
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var payload syncwire.PluginPayload
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			continue
		}
		if holder, ok := uiplugin.Holder(row.SyncID, payload); ok {
			holders = append(holders, holder)
		}
		out = append(out, PluginRowView{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.SyncUpdatedAt,
			Payload:   payload,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ni := strings.ToLower(out[i].Payload.Name)
		nj := strings.ToLower(out[j].Payload.Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].SyncID < out[j].SyncID
	})
	return &PluginListView{Plugins: out, UIOwners: pluginUIOwners(holders)}, nil
}

func pluginUIOwners(holders []syncwire.PluginUIHolder) []PluginUIOwnerView {
	owners := syncwire.ResolvePluginUIOwners(holders)
	out := make([]PluginUIOwnerView, 0, len(owners))
	for claim, syncID := range owners {
		out = append(out, PluginUIOwnerView{Claim: claim, SyncID: syncID})
	}
	slices.SortFunc(out, func(a, b PluginUIOwnerView) int {
		return cmp.Or(strings.Compare(a.Claim.Placement, b.Claim.Placement), strings.Compare(a.Claim.Name, b.Claim.Name))
	})
	return out
}

func (s *workspaceSvc) CreatePlugin(ctx context.Context, in PluginCreateInput) (*OrgWriteResult, error) {
	// 带界面的插件只能经插件的安装接口出现（plugin_ui_svc.Install）。
	if in.Payload.Manifest.UI != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	now := time.Now().UnixMilli()
	payload := normalizePluginPayload(in.Payload)
	payload.ClaimedAt = now // 它以后更新出界面时，按用户安装它的时间决定内容由谁显示
	raw, err := validateAndMarshalPluginPayload(ctx, payload)
	if err != nil {
		return nil, err
	}

	obj := &sync_entity.SyncObject{
		UserID:            in.UserID,
		Kind:              sync_entity.KindPlugin,
		SyncID:            orgwrite.NewSyncID(now),
		Payload:           string(raw),
		SyncUpdatedAt:     now,
		OriginFingerprint: orgwrite.ServerOriginFingerprint,
		Createtime:        now,
		Updatetime:        now,
	}

	if err := orgwrite.WithTx(ctx, in.UserID, func(ctx context.Context) error {
		existing, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{sync_entity.KindPlugin})
		if err != nil {
			return err
		}
		for _, row := range existing {
			if row == nil || row.IsDeleted() {
				continue
			}
			var cur syncwire.PluginPayload
			if json.Unmarshal([]byte(row.Payload), &cur) == nil && cur.Key == payload.Key {
				return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.PluginKeyExists)
			}
		}
		version, err := sync_repo.SyncState().NextVersion(ctx, in.UserID, 1)
		if err != nil {
			return err
		}
		obj.Version = version
		return sync_repo.SyncObject().Save(ctx, obj)
	}); err != nil {
		return nil, err
	}

	logger.Ctx(ctx).Info("workspace_svc.CreatePlugin: plugin created from console",
		zap.Int64("userId", in.UserID), zap.String("syncId", obj.SyncID),
		zap.String("key", payload.Key), zap.Int64("version", obj.Version))
	orgwrite.Broadcast(ctx, in.UserID, obj.Version)
	return &OrgWriteResult{SyncID: obj.SyncID, Version: obj.Version}, nil
}

func (s *workspaceSvc) UpdatePlugin(ctx context.Context, in PluginUpdateInput) (*OrgWriteResult, error) {
	if strings.TrimSpace(in.SyncID) == "" {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	var updated *sync_entity.SyncObject
	var changedKeys []string

	if err := orgwrite.WithTx(ctx, in.UserID, func(ctx context.Context) error {
		row, err := sync_repo.SyncObject().FindForUpdate(ctx, in.UserID, in.SyncID)
		if err != nil {
			return err
		}
		if row == nil || row.Kind != sync_entity.KindPlugin {
			return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
		}
		if row.IsDeleted() {
			return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
		}
		if in.ExpectedVersion != nil && *in.ExpectedVersion > 0 && row.Version != *in.ExpectedVersion {
			return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.PluginVersionConflict)
		}

		var cur syncwire.PluginPayload
		if err := json.Unmarshal([]byte(row.Payload), &cur); err != nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}

		fields := map[string]any{}
		if in.Name != nil {
			fields["name"] = strings.TrimSpace(*in.Name)
		}
		if in.Version != nil {
			fields["version"] = strings.TrimSpace(*in.Version)
		}
		if in.Description != nil {
			fields["description"] = *in.Description
		}
		if in.Icon != nil {
			fields["icon"] = *in.Icon
		}
		if in.Enabled != nil {
			fields["enabled"] = *in.Enabled
		}
		if in.Source != nil {
			fields["source"] = normalizePluginSource(*in.Source)
		}
		if in.Manifest != nil {
			fields["manifest"] = *in.Manifest
		}
		if in.Config != nil {
			fields["config"] = *in.Config
		}
		if in.Placement != nil {
			fields["placement"] = normalizePluginPlacement(*in.Placement)
		}
		if in.ToolModes != nil {
			fields["tool_modes"] = *in.ToolModes
		}
		if in.AgentSyncIDs != nil {
			fields["agent_sync_ids"] = dedupeTrimmedStrings(*in.AgentSyncIDs)
		}
		if in.ExcludedAgentSyncIDs != nil {
			fields["excluded_agent_sync_ids"] = dedupeTrimmedStrings(*in.ExcludedAgentSyncIDs)
		}
		if in.AutoGrant != nil {
			fields["auto_grant"] = *in.AutoGrant
			// 只切换开关时，现有成员的可用状态不变。
			if *in.AutoGrant != cur.AutoGrant && in.AgentSyncIDs == nil && in.ExcludedAgentSyncIDs == nil {
				agents, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{sync_entity.KindAgent})
				if err != nil {
					return err
				}
				agentSyncIDs := make([]string, 0, len(agents))
				for _, agent := range agents {
					agentSyncIDs = append(agentSyncIDs, agent.SyncID)
				}
				fields["agent_sync_ids"], fields["excluded_agent_sync_ids"] = syncwire.TogglePluginAutoGrant(
					cur.AutoGrant, cur.AgentSyncIDs, cur.ExcludedAgentSyncIDs, *in.AutoGrant, agentSyncIDs)
			}
		}
		var nextLink *syncwire.PluginLink
		if in.Link != nil {
			copied := *in.Link
			// 绑定人员只通过绑定流程与解绑接口变更，表单提交不能用旧列表覆盖服务端最新绑定。
			if cur.Link != nil {
				copied.People = slices.Clone(cur.Link.People)
			} else {
				copied.People = nil
			}
			nextLink = &copied
		}
		if in.RemovePersonExternalID != nil {
			target := strings.TrimSpace(*in.RemovePersonExternalID)
			if target != "" && (nextLink != nil || cur.Link != nil) {
				if nextLink == nil {
					copied := *cur.Link
					nextLink = &copied
				}
				filtered := make([]syncwire.PluginBoundPerson, 0, len(nextLink.People))
				for _, person := range nextLink.People {
					if person.ExternalID != target {
						filtered = append(filtered, person)
					}
				}
				nextLink.People = filtered
			}
		}
		if nextLink != nil {
			fields["link"] = *nextLink
		}

		mergedStr, err := orgwrite.MergeFields(row.Payload, fields)
		if err != nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}

		var merged syncwire.PluginPayload
		if err := json.Unmarshal([]byte(mergedStr), &merged); err != nil {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		// 带界面的插件，来源、版本、清单与启用只能经 plugin_ui_svc 修改。
		gainsUI := cur.Manifest.UI == nil && merged.Manifest.UI != nil
		if gainsUI || cur.Manifest.UI != nil && uiplugin.ChangesManagedFields(cur, merged) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if err := validatePluginPayload(ctx, merged, []byte(mergedStr)); err != nil {
			return err
		}

		row.Payload = mergedStr
		changedKeys = orgwrite.KeysOf(fields)
		if err := orgwrite.WriteRow(ctx, in.UserID, row); err != nil {
			return err
		}
		updated = row
		return nil
	}); err != nil {
		return nil, err
	}

	logger.Ctx(ctx).Info("workspace_svc.UpdatePlugin: plugin updated from console",
		zap.Int64("userId", in.UserID), zap.String("syncId", updated.SyncID),
		zap.Int64("version", updated.Version), zap.Strings("fields", changedKeys))
	orgwrite.Broadcast(ctx, in.UserID, updated.Version)
	return &OrgWriteResult{SyncID: updated.SyncID, Version: updated.Version}, nil
}

func (s *workspaceSvc) DeletePlugin(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error) {
	return deleteSimpleSyncObject(ctx, userID, sync_entity.KindPlugin, syncID, "workspace_svc.DeletePlugin")
}

func (s *workspaceSvc) ListPluginSources(ctx context.Context, userID int64) ([]PluginSourceRowView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindPluginSource})
	if err != nil {
		return nil, err
	}
	out := make([]PluginSourceRowView, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.IsDeleted() {
			continue
		}
		var payload syncwire.PluginSourcePayload
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			continue
		}
		out = append(out, PluginSourceRowView{
			SyncID:    row.SyncID,
			Version:   row.Version,
			UpdatedAt: row.SyncUpdatedAt,
			Payload:   payload,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		ni := strings.ToLower(out[i].Payload.Name)
		nj := strings.ToLower(out[j].Payload.Name)
		if ni != nj {
			return ni < nj
		}
		return out[i].SyncID < out[j].SyncID
	})
	return out, nil
}

func (s *workspaceSvc) CreatePluginSource(ctx context.Context, in PluginSourceCreateInput) (*OrgWriteResult, error) {
	rawURL := strings.TrimSpace(in.URL)
	ref := strings.TrimSpace(in.Ref)
	if !isValidPluginSourceURL(rawURL) || !isValidPluginSourceRef(ref) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = derivePluginSourceName(rawURL)
	}
	payload := syncwire.PluginSourcePayload{
		Name: name,
		URL:  rawURL,
		Ref:  ref,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if err := syncwire.GuardPayload(syncwire.KindPluginSource, raw); err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := syncwire.RequirePayloadFields(syncwire.KindPluginSource, raw); err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	now := time.Now().UnixMilli()
	obj := &sync_entity.SyncObject{
		UserID:            in.UserID,
		Kind:              sync_entity.KindPluginSource,
		SyncID:            orgwrite.NewSyncID(now),
		Payload:           string(raw),
		SyncUpdatedAt:     now,
		OriginFingerprint: orgwrite.ServerOriginFingerprint,
		Createtime:        now,
		Updatetime:        now,
	}

	if err := orgwrite.WithTx(ctx, in.UserID, func(ctx context.Context) error {
		existing, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{sync_entity.KindPluginSource})
		if err != nil {
			return err
		}
		for _, row := range existing {
			if row == nil || row.IsDeleted() {
				continue
			}
			var cur syncwire.PluginSourcePayload
			if json.Unmarshal([]byte(row.Payload), &cur) == nil &&
				strings.EqualFold(strings.TrimSpace(cur.URL), rawURL) &&
				strings.TrimSpace(cur.Ref) == ref {
				return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.PluginSourceExists)
			}
		}
		version, err := sync_repo.SyncState().NextVersion(ctx, in.UserID, 1)
		if err != nil {
			return err
		}
		obj.Version = version
		return sync_repo.SyncObject().Save(ctx, obj)
	}); err != nil {
		return nil, err
	}

	logger.Ctx(ctx).Info("workspace_svc.CreatePluginSource: plugin source created from console",
		zap.Int64("userId", in.UserID), zap.String("syncId", obj.SyncID), zap.Int64("version", obj.Version))
	orgwrite.Broadcast(ctx, in.UserID, obj.Version)
	return &OrgWriteResult{SyncID: obj.SyncID, Version: obj.Version}, nil
}

func (s *workspaceSvc) DeletePluginSource(ctx context.Context, userID int64, syncID string) (*OrgWriteResult, error) {
	return deleteSimpleSyncObject(ctx, userID, sync_entity.KindPluginSource, syncID, "workspace_svc.DeletePluginSource")
}

func deleteSimpleSyncObject(ctx context.Context, userID int64, kind, syncID, logOp string) (*OrgWriteResult, error) {
	if strings.TrimSpace(syncID) == "" {
		return nil, i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
	}
	var deleted *sync_entity.SyncObject
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, syncID)
		if err != nil {
			return err
		}
		if row == nil || row.Kind != kind {
			return i18n.NewNotFoundError(ctx, code.OrgObjectNotFound)
		}
		if row.IsDeleted() {
			return i18n.NewErrorWithStatus(ctx, http.StatusConflict, code.OrgObjectDeleted)
		}
		row.DeletedAt = time.Now().UnixMilli()
		if err := orgwrite.WriteRow(ctx, userID, row); err != nil {
			return err
		}
		deleted = row
		return nil
	}); err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info(logOp+": object tombstoned from console",
		zap.Int64("userId", userID), zap.String("kind", kind),
		zap.String("syncId", deleted.SyncID), zap.Int64("version", deleted.Version))
	orgwrite.Broadcast(ctx, userID, deleted.Version)
	return &OrgWriteResult{SyncID: deleted.SyncID, Version: deleted.Version}, nil
}

func normalizePluginPayload(p syncwire.PluginPayload) syncwire.PluginPayload {
	p.Key = strings.TrimSpace(p.Key)
	p.Name = strings.TrimSpace(p.Name)
	p.Version = strings.TrimSpace(p.Version)
	p.Source = normalizePluginSource(p.Source)
	p.Placement = normalizePluginPlacement(p.Placement)
	p.AgentSyncIDs = dedupeTrimmedStrings(p.AgentSyncIDs)
	p.ExcludedAgentSyncIDs = dedupeTrimmedStrings(p.ExcludedAgentSyncIDs)
	return p
}

func normalizePluginSource(s syncwire.PluginSourceRef) syncwire.PluginSourceRef {
	s.Type = strings.TrimSpace(s.Type)
	s.URL = strings.TrimSpace(s.URL)
	s.Ref = strings.TrimSpace(s.Ref)
	s.Commit = strings.TrimSpace(s.Commit)
	s.Path = strings.TrimSpace(s.Path)
	s.Archive = strings.TrimSpace(s.Archive)
	s.SHA256 = strings.ToLower(strings.TrimSpace(s.SHA256))
	s.SourceSyncID = strings.TrimSpace(s.SourceSyncID)
	return s
}

func normalizePluginPlacement(pl syncwire.PluginPlacement) syncwire.PluginPlacement {
	pl.Mode = strings.TrimSpace(pl.Mode)
	if pl.Mode == "" {
		pl.Mode = syncwire.PluginPlacementSession
	}
	pl.DeviceFingerprint = strings.TrimSpace(pl.DeviceFingerprint)
	if pl.Mode == syncwire.PluginPlacementSession {
		pl.DeviceFingerprint = ""
	}
	return pl
}

func validateAndMarshalPluginPayload(ctx context.Context, p syncwire.PluginPayload) ([]byte, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if err := validatePluginPayload(ctx, p, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func validatePluginPayload(ctx context.Context, p syncwire.PluginPayload, raw []byte) error {
	if !pluginKeyRe.MatchString(p.Key) || strings.TrimSpace(p.Name) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if !isValidPluginSourceRef(p.Source.Ref) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	switch p.Source.Type {
	case syncwire.PluginSourceRemote:
		if !isSafeHTTPOrHTTPSURL(p.Source.URL) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	case syncwire.PluginSourceCommand:
		// 本机命令来源由 manifest.servers 描述启动命令。
	case syncwire.PluginSourceGit:
		if !isValidPluginSourceURL(p.Source.URL) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	case syncwire.PluginSourceIndex:
		if p.Source.URL != "" && !isValidPluginSourceURL(p.Source.URL) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if p.Source.Archive != "" && !isSafeHTTPSURL(p.Source.Archive) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		if p.Source.URL == "" && p.Source.Archive == "" {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	default:
		// 禁止本地目录来源（directory）进入账号同步。
		return i18n.NewError(ctx, code.InvalidParameter)
	}

	switch p.Placement.Mode {
	case syncwire.PluginPlacementSession:
		if uiplugin.RequiresDevice(p.Manifest) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	case syncwire.PluginPlacementDevice:
		if strings.TrimSpace(p.Placement.DeviceFingerprint) == "" {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	default:
		return i18n.NewError(ctx, code.InvalidParameter)
	}

	for _, mode := range p.ToolModes {
		switch mode {
		case "allow", "ask", "off":
		default:
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	}

	if p.Link != nil && p.Link.Can.Create {
		def := strings.TrimSpace(p.Link.DefaultAgentSyncID)
		if def == "" || !slices.Contains(p.Link.CreateAgentSyncIDs, def) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
	}

	// 复用共享同步守卫：禁止密钥写入 config、禁止未声明的 config 键、禁止本地自增 ID 等。
	if err := syncwire.GuardPayload(syncwire.KindPlugin, raw); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := syncwire.RequirePayloadFields(syncwire.KindPlugin, raw); err != nil {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}

func isSafeHTTPSURL(raw string) bool {
	if raw == "" || hasControlChar(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https"
}

func isValidPluginSourceRef(ref string) bool {
	return !hasControlChar(ref) && !strings.HasPrefix(ref, "-")
}

func isSafeHTTPOrHTTPSURL(raw string) bool {
	if raw == "" || hasControlChar(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

func isValidPluginSourceURL(raw string) bool {
	if raw == "" || hasControlChar(raw) || strings.HasPrefix(raw, "-") || strings.Contains(raw, "::") {
		return false
	}
	if strings.HasPrefix(raw, "git@") {
		return strings.Contains(raw, ":") && !strings.ContainsAny(raw, " \t\r\n")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	// 以 .json 结尾的市场索引只允许 HTTPS；git 仓库允许 HTTPS 与 SSH。
	if strings.HasSuffix(strings.ToLower(u.Path), ".json") {
		return scheme == "https"
	}
	return scheme == "https" || scheme == "ssh"
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func derivePluginSourceName(rawURL string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(rawURL), ".git")
	if strings.HasPrefix(trimmed, "git@") {
		if _, after, ok := strings.Cut(trimmed, ":"); ok && after != "" {
			return strings.Trim(after, "/")
		}
		return trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	cleanPath := strings.Trim(u.Path, "/")
	if cleanPath != "" {
		return cleanPath
	}
	if u.Host != "" {
		return u.Host
	}
	return trimmed
}

func dedupeTrimmedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, item := range in {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
