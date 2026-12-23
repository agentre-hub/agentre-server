package ctl_svc

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"sort"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/agentre-hub/agentre/pkg/usagekit"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// readKinds 是一次读要取的全部同步组类型：资源本身，加上它们的关联行（项目成员、项目
// 路径）。
var readKinds = []string{
	sync_entity.KindDepartment, sync_entity.KindAgent,
	sync_entity.KindProject, sync_entity.KindProjectAgent, sync_entity.KindProjectLocation,
	sync_entity.KindLLMProvider, syncwire.KindEngineProfile, sync_entity.KindAutomation,
}

// modelRef 是提供方载荷里的一个模型，连同它派生出来的 ctl id。
type modelRef struct {
	id       int64
	provider *sync_entity.SyncObject
	key      string
	model    syncwire.LLMProviderModel
}

// state 是一次请求读到的账号快照：同步组的存活行、设备，以及由它们建出的索引。
type state struct {
	catalog usagekit.Catalog
	userID  int64
	caller  *device_entity.Device
	devices []*device_entity.Device
	byKind  map[string][]*sync_entity.SyncObject
	byID    map[int64]*sync_entity.SyncObject
	bySync  map[string]*sync_entity.SyncObject
	models  []modelRef
	engines sync_entity.AccountEngines
}

// loadState 读一次账号快照。调用方设备必须属于这个账号且仍在用（鉴权已经判过，这里
// 取的是它的指纹与类型）。
func loadState(ctx context.Context, caller Caller) (*state, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, caller.UserID, readKinds)
	if err != nil {
		return nil, err
	}
	devices, err := device_repo.Device().ListByUser(ctx, caller.UserID)
	if err != nil {
		return nil, err
	}
	st := &state{
		userID: caller.UserID, byKind: map[string][]*sync_entity.SyncObject{},
		byID: map[int64]*sync_entity.SyncObject{}, bySync: map[string]*sync_entity.SyncObject{},
	}
	for _, d := range devices {
		if !d.IsActive() {
			continue
		}
		st.devices = append(st.devices, d)
		if d.ID == caller.DeviceID {
			st.caller = d
		}
	}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		st.byKind[row.Kind] = append(st.byKind[row.Kind], row)
		st.byID[row.ID] = row
		st.bySync[row.SyncID] = row
	}
	for _, kind := range readKinds {
		sort.Slice(st.byKind[kind], func(i, j int) bool { return st.byKind[kind][i].ID < st.byKind[kind][j].ID })
	}
	st.engines = sync_entity.BuildAccountEngines(rows)
	for _, p := range st.byKind[sync_entity.KindLLMProvider] {
		var payload syncwire.LLMProviderPayload
		if json.Unmarshal([]byte(p.Payload), &payload) != nil {
			continue
		}
		for _, m := range payload.Models {
			if m.ModelKey == "" {
				continue
			}
			st.models = append(st.models, modelRef{id: modelID(p.SyncID, m.ModelKey), provider: p, key: m.ModelKey, model: m})
		}
	}
	// 资料只用来答「实际会用的长度」这一个只读格：读不出来时少这一格，不拦住整个请求。
	if len(st.models) > 0 {
		if st.catalog, err = model_catalog_svc.ModelCatalog().Current(ctx); err != nil {
			logger.Ctx(ctx).Warn("ctl_svc: read model catalog failed", zap.Error(err))
		}
	}
	return st, nil
}

// modelID 给模型派生一个稳定的 ctl id：模型住在提供方载荷里，没有自己的行。取
// sha256(提供方同步标识, ModelKey) 的高 53 位，JSON 数字也不会丢精度。
func modelID(providerSyncID, modelKey string) int64 {
	sum := sha256.Sum256([]byte(providerSyncID + "\x00" + modelKey))
	return int64(binary.BigEndian.Uint64(sum[:8]) >> 11)
}

func newModelKey() string { return uuid.NewString() }

// callerFingerprint 是「本机」在 server 路径上的含义：发起请求的那台机器。
func (st *state) callerFingerprint() string {
	if st.caller == nil {
		return ""
	}
	return st.caller.Fingerprint
}

// idOf 把一个同步标识换成 ctl id；空串或指向不存在的行都是 0。
func (st *state) idOf(syncID string) int64 {
	if syncID == "" {
		return 0
	}
	if row, ok := st.bySync[syncID]; ok {
		return row.ID
	}
	return 0
}

// row 按 ctl id 取一类资源的行。
func (st *state) row(kind string, id int64) *sync_entity.SyncObject {
	row, ok := st.byID[id]
	if !ok || row.Kind != kind {
		return nil
	}
	return row
}

func (st *state) modelByID(id int64) *modelRef {
	for i := range st.models {
		if st.models[i].id == id {
			return &st.models[i]
		}
	}
	return nil
}

func (st *state) modelByKey(providerSyncID, key string) *modelRef {
	for i := range st.models {
		if st.models[i].provider.SyncID == providerSyncID && st.models[i].key == key {
			return &st.models[i]
		}
	}
	return nil
}

// deviceName 是一台设备在变更清单与引擎配置文档里的名字：用户起的备注名优先，其次是
// 自报主机名；账号里查不到的指纹原样给出。
func (st *state) deviceName(fingerprint string) string {
	for _, d := range st.devices {
		if d.Fingerprint == fingerprint {
			if strings.TrimSpace(d.DisplayName) != "" {
				return d.DisplayName
			}
			return device_entity.DisplayName(d.Name, d.Fingerprint)
		}
	}
	return fingerprint
}

// ---- 读：五类资源的文档 ----

func (st *state) list(kind agentrewire.CtlKind) ([]*agentrewire.CtlResource, error) {
	var out []*agentrewire.CtlResource
	switch kind {
	case agentrewire.CtlKind_CTL_KIND_AGENT:
		for _, r := range st.byKind[sync_entity.KindAgent] {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Agent{Agent: st.agentDoc(r)}})
		}
	case agentrewire.CtlKind_CTL_KIND_DEPARTMENT:
		for _, r := range st.byKind[sync_entity.KindDepartment] {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Department{Department: st.departmentDoc(r)}})
		}
	case agentrewire.CtlKind_CTL_KIND_PROJECT:
		for _, r := range st.byKind[sync_entity.KindProject] {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Project{Project: st.projectDoc(r)}})
		}
	case agentrewire.CtlKind_CTL_KIND_PROVIDER:
		for _, r := range st.byKind[sync_entity.KindLLMProvider] {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Provider{Provider: st.providerDoc(r)}})
		}
	case agentrewire.CtlKind_CTL_KIND_MODEL:
		for i := range st.models {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Model{Model: st.modelDoc(&st.models[i])}})
		}
	case agentrewire.CtlKind_CTL_KIND_ENGINE:
		for _, r := range st.byKind[syncwire.KindEngineProfile] {
			out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Engine{Engine: st.engineDoc(r)}})
		}
	case agentrewire.CtlKind_CTL_KIND_AUTOMATION:
		for _, r := range st.byKind[sync_entity.KindAutomation] {
			if doc := st.automationDoc(r); doc != nil {
				out = append(out, &agentrewire.CtlResource{Doc: &agentrewire.CtlResource_Automation{Automation: doc}})
			}
		}
	default:
		return nil, badRequest("unknown resource kind %s", kind)
	}
	return out, nil
}

func (st *state) get(kind agentrewire.CtlKind, id int64) (*agentrewire.CtlResource, error) {
	items, err := st.list(kind)
	if err != nil {
		return nil, err
	}
	for _, it := range items {
		if resourceID(it) == id {
			return it, nil
		}
	}
	return nil, notFound(kind, id)
}

func (st *state) agentDoc(r *sync_entity.SyncObject) *agentrewire.CtlAgent {
	var p syncwire.AgentPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	eff := st.engines.Resolve(dispatch.MemberRefs[string]{
		Profile:    p.Engine.EngineProfileSyncID,
		Department: p.DepartmentSyncID,
	})
	// 生效规则只有一份（dispatch.AccountEngines.Resolve）；哪一级都没有时 EngineId 为 0。
	doc := &agentrewire.CtlAgent{
		Id: r.ID, Name: p.Name, Description: p.Description, DepartmentId: st.idOf(p.DepartmentSyncID),
		Pinned: p.Pinned, AvatarColor: p.AvatarColor, AvatarIcon: p.AvatarIcon, SystemBadge: p.SystemBadge,
		SyncId: r.SyncID, EngineFollows: true,
	}
	if eff.Profile != nil {
		doc.EngineId = eff.Profile.ID
		doc.EngineFollows = eff.Source != dispatch.EngineSourceMember
	}
	st.applyMemberOverride(doc, p.Engine.MemberOverride, eff.Profile)
	return doc
}

// applyMemberOverride 把存着的模型 / 力度覆盖、它们对**生效**引擎配置适不适用、以及成员
// 这一层之后实际跑的值投影到文档上（规格 2026-12-10「agrctl」）。判定只有共享的
// dispatch.ApplyMemberOverride 一份；引用换回 ctl 的数字 id——供应商默认与 CLI 默认都是
// 0 / 空串。
func (st *state) applyMemberOverride(
	doc *agentrewire.CtlAgent, o syncwire.MemberOverride, profile *sync_entity.SyncObject,
) {
	// 存着的覆盖原样带出（不适用的也带：界面按「不适用」那一种样子画它）。
	if m := o.Model; m != nil {
		doc.ModelOverride = &agentrewire.CtlModelOverride{
			Source: m.Source, ProviderId: st.idOf(m.ProviderKey),
			ModelId: st.modelIDOf(m.ProviderKey, m.ModelKey), Runtime: m.Runtime, CliModel: m.CLIModel,
		}
	}
	doc.ReasoningEffortOverride = o.ReasoningEffort
	if profile == nil {
		return
	}
	var pp syncwire.EngineProfilePayload
	if json.Unmarshal([]byte(profile.Payload), &pp) != nil {
		return
	}
	model := workspace_svc.ResolveMemberModel(o, dispatch.OverrideProfileFrom(pp), st.liveProvider)
	doc.ModelOverrideApplicable = model.ModelOverridden
	doc.ModelOverrideUnavailable = model.ModelTargetUnavailable
	doc.ReasoningEffortOverrideApplicable = model.EffortOverridden
	if model.ProviderKey == "" {
		// 走 CLI 自身登录：这一轮交给 CLI 的模型（空 = CLI 默认）。
		doc.EffectiveCliModel = model.CLIModel
	} else if ref := st.modelByKey(model.ProviderKey, model.ModelKey); ref != nil {
		doc.EffectiveModelId = ref.id
	}
	doc.EffectiveReasoningEffort = model.ReasoningEffort
}

// liveProvider 取一家存活的 LLM 供应商行（没有时为 nil）。
func (st *state) liveProvider(syncID string) *sync_entity.SyncObject {
	if row := st.bySync[syncID]; row != nil && row.Kind == sync_entity.KindLLMProvider {
		return row
	}
	return nil
}

// modelIDOf 把（供应商同步标识, 模型 key）换成 ctl 的模型 id；供应商默认（key 空）与查不到
// 的都是 0。
func (st *state) modelIDOf(providerSyncID, modelKey string) int64 {
	if modelKey == "" {
		return 0
	}
	if ref := st.modelByKey(providerSyncID, modelKey); ref != nil {
		return ref.id
	}
	return 0
}

func (st *state) departmentDoc(r *sync_entity.SyncObject) *agentrewire.CtlDepartment {
	var p syncwire.DepartmentPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	return &agentrewire.CtlDepartment{
		Id: r.ID, Name: p.Name, Description: p.Description, Icon: p.Icon, AccentColor: p.AccentColor,
		ParentId: st.idOf(p.ParentSyncID), LeadAgentId: st.idOf(p.LeadAgentSyncID),
	}
}

// memberRows 是一个项目的直接成员关系行。
func (st *state) memberRows(projectSyncID string) []*sync_entity.SyncObject {
	var out []*sync_entity.SyncObject
	for _, r := range st.byKind[sync_entity.KindProjectAgent] {
		var p syncwire.ProjectAgentPayload
		if json.Unmarshal([]byte(r.Payload), &p) == nil && p.ProjectSyncID == projectSyncID {
			out = append(out, r)
		}
	}
	return out
}

func memberAgentSyncID(r *sync_entity.SyncObject) string {
	var p syncwire.ProjectAgentPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	return p.AgentSyncID
}

// locationRow 是这个项目在某台 agentred 上的路径行。
func (st *state) locationRow(projectSyncID, fingerprint string) *sync_entity.SyncObject {
	if fingerprint == "" {
		return nil
	}
	for _, r := range st.byKind[sync_entity.KindProjectLocation] {
		if r.ScopeSyncID == projectSyncID && r.AgentredFingerprint == fingerprint {
			return r
		}
	}
	return nil
}

func locationPath(r *sync_entity.SyncObject) string {
	if r == nil {
		return ""
	}
	var p syncwire.ProjectLocationPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	return p.Path
}

// projectDoc：path 是发起请求那台 agentred 上的路径（server 路径上的「本机」）；
// locations 是同步组里各台 agentred 的路径——桌面端的本机路径住在上报组，不在这里。
func (st *state) projectDoc(r *sync_entity.SyncObject) *agentrewire.CtlProject {
	var p syncwire.ProjectPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	doc := &agentrewire.CtlProject{
		Id: r.ID, ParentId: st.idOf(p.ParentSyncID), Name: p.Name, Icon: p.Icon, Color: p.Color,
		Description: p.Description, Path: locationPath(st.locationRow(r.SyncID, st.callerFingerprint())),
		SyncId: r.SyncID,
	}
	for _, m := range st.memberRows(r.SyncID) {
		if id := st.idOf(memberAgentSyncID(m)); id != 0 {
			doc.MemberAgentIds = append(doc.MemberAgentIds, id)
		}
	}
	for _, l := range st.byKind[sync_entity.KindProjectLocation] {
		if l.ScopeSyncID != r.SyncID || l.AgentredFingerprint == "" {
			continue
		}
		doc.Locations = append(doc.Locations, &agentrewire.CtlProjectLocation{
			DeviceId: l.AgentredFingerprint, DeviceName: st.deviceName(l.AgentredFingerprint), Path: locationPath(l),
		})
	}
	return doc
}

// engineProfileRefs 数引用某个提供方（modelKey 为空）或某个模型的引擎配置。
func (st *state) engineProfileRefs(providerSyncID, modelKey string) int32 {
	var n int32
	for _, r := range st.byKind[syncwire.KindEngineProfile] {
		var p syncwire.EngineProfilePayload
		if json.Unmarshal([]byte(r.Payload), &p) != nil || p.ProviderKey != providerSyncID {
			continue
		}
		if modelKey == "" || p.ModelKey == modelKey {
			n++
		}
	}
	return n
}

// providerDoc：API key 不进响应，只留「是否已设置」。
func (st *state) providerDoc(r *sync_entity.SyncObject) *agentrewire.CtlProvider {
	var p syncwire.LLMProviderPayload
	_ = json.Unmarshal([]byte(r.Payload), &p)
	return &agentrewire.CtlProvider{
		Id: r.ID, Name: p.Name, Type: p.Type, BaseUrl: p.BaseURL, Enabled: p.Enabled,
		ApiKey: "", ApiKeySet: p.APIKey != "", // 只写字段：响应里永不带 key，连掩码也不给。
		DefaultModelKey: p.DefaultModelKey, BackendRefs: st.engineProfileRefs(r.SyncID, ""),
		SyncId: r.SyncID,
	}
}

func (st *state) modelDoc(m *modelRef) *agentrewire.CtlModel {
	var p syncwire.LLMProviderPayload
	_ = json.Unmarshal([]byte(m.provider.Payload), &p)
	return &agentrewire.CtlModel{
		Id: m.id, ProviderId: m.provider.ID, Key: m.key, ModelId: m.model.ModelID, Name: m.model.Name,
		ContextWindow: int64(m.model.ContextWindow), EffectiveContextWindow: st.effectiveContextWindow(&m.model), MaxOutput: int64(m.model.MaxOutput),
		Enabled: m.model.Enabled, IsDefault: p.DefaultModelKey == m.key,
		BackendRefs: st.engineProfileRefs(m.provider.SyncID, m.key),
		TextOnly:    m.model.TextOnly,
	}
}

// effectiveContextWindow 是实际会用的长度：填过的就是填的数，留空从模型资料查，都没有为 0。
func (st *state) effectiveContextWindow(m *syncwire.LLMProviderModel) int64 {
	if m.ContextWindow > 0 {
		return int64(m.ContextWindow)
	}
	found, _ := st.catalog.Context(m.ModelID)
	return int64(found.Length)
}

// engineDoc 把一份引擎配置写成 ctl 的 engine 文档。引擎配置没有设备、按设备的 CLI 路径与
// 任何凭据（与桌面端 engineDocFrom 同口径）。
func (st *state) engineDoc(r *sync_entity.SyncObject) *agentrewire.CtlEngine {
	var doc map[string]json.RawMessage
	_ = json.Unmarshal([]byte(r.Payload), &doc)
	str := func(key string) string {
		var v string
		_ = json.Unmarshal(doc[key], &v)
		return v
	}
	out := &agentrewire.CtlEngine{
		Id: r.ID, Name: str("name"), Type: str("type"), ProviderId: st.idOf(str("provider_key")),
		ReasoningEffort: str("reasoning_effort"), ConfigJson: compactObject(doc["config"]),
		SyncId: r.SyncID,
	}
	if m := st.modelByKey(str("provider_key"), str("model_key")); m != nil {
		out.ModelId = m.id
	}
	env := map[string]string{}
	if raw := strings.TrimSpace(str("env_json")); raw != "" && json.Unmarshal([]byte(raw), &env) == nil && len(env) > 0 {
		out.Env = env
	}
	return out
}

// compactObject 把引擎配置的 config 原文收成紧凑 JSON；不是对象（含缺席）读作 {}。
func compactObject(raw json.RawMessage) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return "{}"
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return "{}"
	}
	return string(out)
}

func resourceID(r *agentrewire.CtlResource) int64 {
	switch d := r.GetDoc().(type) {
	case *agentrewire.CtlResource_Agent:
		return d.Agent.GetId()
	case *agentrewire.CtlResource_Department:
		return d.Department.GetId()
	case *agentrewire.CtlResource_Project:
		return d.Project.GetId()
	case *agentrewire.CtlResource_Provider:
		return d.Provider.GetId()
	case *agentrewire.CtlResource_Model:
		return d.Model.GetId()
	case *agentrewire.CtlResource_Engine:
		return d.Engine.GetId()
	case *agentrewire.CtlResource_Automation:
		return d.Automation.GetId()
	}
	return 0
}
