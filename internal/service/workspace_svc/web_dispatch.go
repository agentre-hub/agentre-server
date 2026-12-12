package workspace_svc

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 派发计划（规格 2026-11-25「派发规则」）：判哪台设备跑这条会话的是共享派发函数
// dispatch.Evaluate，与桌面端同一份；这里只负责把账号里的数据拼成它的输入。
//
// 与桌面端的差别只在「调用方是谁」：控制台与 agrctl 账号模式没有「本机」，也就没有本机
// 优先开关，排序就是账号设备顺序；派到 agentred 走账号中继，不要求本机配对。

// dispatchKinds 是一次派发计划要读的同步对象。
var dispatchKinds = []string{
	sync_entity.KindAgent, sync_entity.KindDepartment, syncwire.KindEngineProfile,
	sync_entity.KindLLMProvider, syncwire.KindDevicePref,
	sync_entity.KindProject, sync_entity.KindProjectLocation,
}

// dispatchAccount 是一次派发计划读到的账号数据：存活的同步对象按类型与同步标识建好索引。
type dispatchAccount struct {
	bySync  map[string]*sync_entity.SyncObject
	byKind  map[string][]*sync_entity.SyncObject
	engines sync_entity.AccountEngines
}

func indexDispatchRows(rows []*sync_entity.SyncObject) *dispatchAccount {
	a := &dispatchAccount{
		bySync: map[string]*sync_entity.SyncObject{}, byKind: map[string][]*sync_entity.SyncObject{},
		engines: sync_entity.BuildAccountEngines(rows),
	}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		a.bySync[row.SyncID] = row
		a.byKind[row.Kind] = append(a.byKind[row.Kind], row)
	}
	return a
}

// live 取一个存活的、类型对得上的对象。
func (a *dispatchAccount) live(kind, syncID string) *sync_entity.SyncObject {
	if syncID == "" {
		return nil
	}
	row := a.bySync[syncID]
	if row == nil || row.Kind != kind {
		return nil
	}
	return row
}

// memberEngine 用共享规则解析一名成员生效的引擎配置与它的来源（成员 › 部门链 › 账号默认）；
// 都没有时 Profile 为 nil。
func (a *dispatchAccount) memberEngine(agent syncwire.AgentPayload) dispatch.EffectiveEngine[string, sync_entity.SyncObject] {
	return a.engines.Resolve(dispatch.MemberRefs[string]{
		Profile:    agent.Engine.EngineProfileSyncID,
		Department: agent.DepartmentSyncID,
	})
}

// memberModel 是成员这一层之后实际跑的值：哪一项用了成员的覆盖、这一轮实际跑什么，以及生效
// 引擎配置的运行时（视图据它报告两项覆盖支不支持）。没有生效的引擎配置时是零值（两项都不
// 适用、没有生效值、运行时为空）。规则本身只有共享的 dispatch 那一份，见 ResolveMemberModel。
func (a *dispatchAccount) memberModel(agent syncwire.AgentPayload) (dispatch.MemberModel, string) {
	profile := a.memberEngine(agent).Profile
	if profile == nil {
		return dispatch.MemberModel{}, ""
	}
	var pp syncwire.EngineProfilePayload
	_ = json.Unmarshal([]byte(profile.Payload), &pp)
	op := dispatch.OverrideProfileFrom(pp)
	return ResolveMemberModel(agent.Engine.MemberOverride, op, a.provider), op.Runtime
}

// provider 取一家存活的 LLM 供应商行（没有时为 nil）。
func (a *dispatchAccount) provider(key string) *sync_entity.SyncObject {
	return a.live(sync_entity.KindLLMProvider, key)
}

// ResolveMemberModel 把成员覆盖落到一份引擎配置上，并按账号里的供应商目录核对覆盖指向的固定
// 模型：已停用 / 删除（供应商或模型）时按共享规则标为失效目标，这一轮回落到引擎配置的模型，
// 力度覆盖照用。控制台读接口、新会话「跟随」与账号模式 agrctl 共用这一处；provider 取一家
// 存活的供应商行，没有时返回 nil。
func ResolveMemberModel(
	o syncwire.MemberOverride, p dispatch.OverrideProfile, provider func(key string) *sync_entity.SyncObject,
) dispatch.MemberModel {
	m := dispatch.ApplyMemberOverride(o, p)
	if m.ModelOverridden && dispatch.HasModelTarget(o.Model) && !modelTargetUsable(provider(o.Model.ProviderKey), o.Model.ModelKey) {
		return m.WithUnavailableModelTarget(p)
	}
	return m
}

// modelTargetUsable 报告供应商行还在、目录里有这个模型并且启用（与写入时的
// checkOverrideModelInProvider 同一条）。
func modelTargetUsable(row *sync_entity.SyncObject, modelKey string) bool {
	if row == nil {
		return false
	}
	var p syncwire.LLMProviderPayload
	return json.Unmarshal([]byte(row.Payload), &p) == nil && providerHasEnabledModel(p, modelKey)
}

// providerModelName 把供应商 + 模型 key（空 = 供应商默认模型）翻成人读型号名（供组织索引行尾
// 显示）。查不到固定模型时返回空串，由前端回落到 model_key；「该供应商默认」解析不到模型时
// 回落到供应商名（再没有就是供应商 key）—— 与桌面端组织索引同一口径。
func (a *dispatchAccount) providerModelName(providerKey, modelKey string) string {
	if providerKey == "" {
		return ""
	}
	var p syncwire.LLMProviderPayload
	if row := a.live(sync_entity.KindLLMProvider, providerKey); row != nil {
		_ = json.Unmarshal([]byte(row.Payload), &p)
	}
	target := modelKey
	if target == "" {
		target = p.DefaultModelKey
	}
	for _, m := range p.Models {
		if target == "" || m.ModelKey != target {
			continue
		}
		if m.Name != "" {
			return m.Name
		}
		return m.ModelID
	}
	if modelKey != "" {
		return ""
	}
	if p.Name != "" {
		return p.Name
	}
	return providerKey
}

// departmentInherited 是部门「跟随上级」会落到的那份配置，没有时 nil。跟随就是它自己没设：
// 仍从它自己走起，部门循环引用时才不会绕回来把它自己的设置当成上级的（与桌面端
// department_svc 同一条规则）。
func (a *dispatchAccount) departmentInherited(syncID string) *sync_entity.SyncObject {
	own := a.engines.Departments[syncID]
	a.engines.Departments[syncID] = dispatch.DepartmentRefs[string]{Parent: own.Parent}
	defer func() { a.engines.Departments[syncID] = own }()
	return a.engines.Resolve(dispatch.MemberRefs[string]{Department: syncID}).Profile
}

// devicePrefs 是各设备在账号设备顺序里的位次（排序归 dispatch.OrderDevices）与标签。
func (a *dispatchAccount) devicePrefs() (order []dispatch.DevicePlace, labels map[string][]string) {
	labels = map[string][]string{}
	for _, row := range a.byKind[syncwire.KindDevicePref] {
		var p syncwire.DevicePrefPayload
		_ = json.Unmarshal([]byte(row.Payload), &p)
		order = append(order, dispatch.DevicePlace{Fingerprint: row.AgentredFingerprint, SortOrder: p.SortOrder})
		labels[row.AgentredFingerprint] = p.Labels
	}
	return order, labels
}

// engineInput 把引擎配置换成判定用的那一份，并查出它会用到的每一家供应商（主供应商与模型
// 分级里的）；查不到或解不开的不放进去，共享规则就按找不到拒绝。
func (a *dispatchAccount) engineInput(row *sync_entity.SyncObject) (dispatch.EngineProfile, map[string]dispatch.Provider) {
	var pp syncwire.EngineProfilePayload
	_ = json.Unmarshal([]byte(row.Payload), &pp)
	engine := dispatch.EngineFrom(row.SyncID, pp)
	providers := map[string]dispatch.Provider{}
	for _, key := range engine.ProviderKeys {
		row := a.live(sync_entity.KindLLMProvider, key)
		var lp syncwire.LLMProviderPayload
		if row != nil && json.Unmarshal([]byte(row.Payload), &lp) == nil {
			providers[key] = dispatch.Provider{Found: true, Name: lp.Name, Enabled: lp.Enabled, Reach: lp.Reach}
		}
	}
	return engine, providers
}

// dispatchResolver 缓存一次计划里会重复问到的事：设备在线态与各设备配了哪些项目的路径。
type dispatchResolver struct {
	// targetPlacer 提供 ctx / userID / deviceByFP 与缓存的 isOnline，与总览页同源。
	*targetPlacer
	rows      []*sync_entity.SyncObject
	locations map[int64]map[string]string
}

func newDispatchResolver(
	ctx context.Context, userID int64,
	devices []*device_entity.Device, rows []*sync_entity.SyncObject,
) *dispatchResolver {
	return &dispatchResolver{
		targetPlacer: newTargetPlacer(ctx, userID, devices),
		rows:         rows,
		locations:    map[int64]map[string]string{},
	}
}

// locationsFor 取每个设备「配了哪些项目的路径」（deviceProjectPaths），每台设备只问一次。
func (r *dispatchResolver) locationsFor(dev *device_entity.Device) (map[string]string, error) {
	if m, ok := r.locations[dev.ID]; ok {
		return m, nil
	}
	m, err := deviceProjectPaths(r.ctx, r.userID, dev, r.rows)
	if err != nil {
		return nil, err
	}
	r.locations[dev.ID] = m
	return m, nil
}

// candidate 把判定用的 Device 拼出来：在线态、标签、上报的情况与项目路径。
//
// 桌面端在账号中继上只登记 Agentre 进程：不在线就是那台电脑上的 Agentre 没开（与桌面端
// 派发服务同一口径）。cli 等不跑会话的设备、已撤销的设备不参与。
func (r *dispatchResolver) candidate(
	dev *device_entity.Device, labels []string, facts *syncwire.DeviceFactsReport, projectSyncID string,
) (dispatch.Device, bool, error) {
	if !dev.IsActive() || (dev.Kind != device_entity.KindDesktop && dev.Kind != device_entity.KindAgentred) {
		return dispatch.Device{}, false, nil
	}
	d := dispatch.Device{Fingerprint: dev.Fingerprint, Kind: dispatch.DeviceKind(dev.Kind), Labels: labels}
	if dev.LastSeenAt > 0 {
		d.LastSeen = time.UnixMilli(dev.LastSeenAt)
	}
	online := r.isOnline(dev.Fingerprint)
	if dev.Kind == device_entity.KindDesktop {
		d.Online, d.AppRunning = true, online
	} else {
		d.Online = online
	}
	d = dispatch.DeviceFromFacts(d, facts)
	if projectSyncID != "" {
		locations, err := r.locationsFor(dev)
		if err != nil {
			return dispatch.Device{}, false, err
		}
		if _, ok := locations[projectSyncID]; ok {
			d.ProjectPaths = map[string]bool{projectSyncID: true}
		}
	}
	return d, true, nil
}

// loadFacts 读账号下各设备最后一份上报；解不开的那一份当作没上报（判没装），不让一台设备的
// 坏数据拖垮整份计划。
func loadFacts(ctx context.Context, userID int64) (map[int64]*syncwire.DeviceFactsReport, error) {
	rows, err := device_facts_repo.DeviceFacts().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*syncwire.DeviceFactsReport, len(rows))
	for _, row := range rows {
		if report, err := row.DecodeReport(); err == nil {
			out[row.DeviceID] = report
		}
	}
	return out, nil
}

// projectPicker 列出选中设备上已配置的项目清单（按 sync_id 排序稳定）。
func (r *dispatchResolver) projectPicker(
	dev *device_entity.Device, a *dispatchAccount,
) ([]ProjectView, error) {
	configured, err := r.locationsFor(dev)
	if err != nil {
		return nil, err
	}
	var out []ProjectView
	for _, id := range slices.Sorted(maps.Keys(configured)) {
		if row := a.live(sync_entity.KindProject, id); row != nil {
			var pp syncwire.ProjectPayload
			if json.Unmarshal([]byte(row.Payload), &pp) == nil && pp.Name != "" {
				out = append(out, ProjectView{SyncID: id, Name: pp.Name, Configured: true})
			}
		}
	}
	return out, nil
}

func (s *workspaceSvc) WebDispatchPlan(
	ctx context.Context, in WebDispatchPlanInput,
) (*WebDispatchPlan, error) {
	dc, err := loadDispatchContext(ctx, in.UserID, nil)
	if err != nil {
		return nil, err
	}
	agentRow := dc.account.live(sync_entity.KindAgent, in.AgentSyncID)
	if agentRow == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	var agent syncwire.AgentPayload
	_ = json.Unmarshal([]byte(agentRow.Payload), &agent)

	memberRow := dc.account.memberEngine(agent).Profile
	engineRow := memberRow
	if in.EngineSyncID != "" {
		// 本会话换用的配置必须存活；找不到不静默回到成员那份。
		if engineRow = dc.account.live(syncwire.KindEngineProfile, in.EngineSyncID); engineRow == nil {
			return nil, i18n.NewNotFoundError(ctx, code.EngineProfileNotFound)
		}
	}
	if engineRow == nil {
		return nil, i18n.NewError(ctx, code.DispatchEngineProfileRequired)
	}
	if in.ProjectSyncID != "" && dc.account.live(sync_entity.KindProject, in.ProjectSyncID) == nil {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	engine, res, err := dc.evaluate(agent, engineRow, in.ProjectSyncID, in.Device)
	if err != nil {
		return nil, err
	}
	plan, err := dc.resolver.view(in, engine, res, dc.account)
	if err != nil {
		return nil, err
	}
	// 新会话「跟随 Agent」的模型与力度（规格 2026-12-10 决策 3/4）：用的是成员生效的那份引擎配置
	// 时按共享规则叠上成员覆盖；会话换用另一份配置时按那份配置本身的值。
	var pp syncwire.EngineProfilePayload
	_ = json.Unmarshal([]byte(engineRow.Payload), &pp)
	override := syncwire.MemberOverride{}
	if memberRow != nil && dispatch.SessionUsesMemberEngine(engineRow.SyncID, memberRow.SyncID) {
		override = agent.Engine.MemberOverride
	}
	resolved := ResolveMemberModel(override, dispatch.OverrideProfileFrom(pp), dc.account.provider)
	plan.EffectiveModel = EffectiveModelView{
		ProviderKey: resolved.ProviderKey, ModelKey: resolved.ModelKey, CLIModel: resolved.CLIModel,
	}
	plan.EffectiveReasoningEffort = resolved.ReasoningEffort
	return plan, nil
}

// dispatchContext 是一次读够的账号派发材料：同步对象、设备、上报的情况与设备偏好。派发计划
// 只判一名成员；总览与设备展开要对每名成员各判一次，共用这一份，不为每名成员重读一遍。
type dispatchContext struct {
	account  *dispatchAccount
	rows     []*sync_entity.SyncObject
	devices  []*device_entity.Device
	facts    map[int64]*syncwire.DeviceFactsReport
	order    []dispatch.DevicePlace
	labels   map[string][]string
	resolver *dispatchResolver
}

// loadDispatchContext 读派发要的全部数据；extraKinds 是调用方另要的同步对象（随 rows 一并返回，
// 不参与判定）。
func loadDispatchContext(ctx context.Context, userID int64, extraKinds []string) (*dispatchContext, error) {
	kinds := append(slices.Clone(dispatchKinds), extraKinds...)
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, kinds)
	if err != nil {
		return nil, err
	}
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	facts, err := loadFacts(ctx, userID)
	if err != nil {
		return nil, err
	}
	account := indexDispatchRows(rows)
	order, labels := account.devicePrefs()
	return &dispatchContext{
		account: account, rows: rows, devices: devices, facts: facts, order: order, labels: labels,
		resolver: newDispatchResolver(ctx, userID, devices, rows),
	}, nil
}

// evaluate 用共享派发函数判这名成员在 engineRow 这份配置下每台设备能不能跑。projectSyncID
// 为空即不做项目路径判定；调用方先确认项目存活。
func (dc *dispatchContext) evaluate(
	agent syncwire.AgentPayload, engineRow *sync_entity.SyncObject, projectSyncID, manualDevice string,
) (dispatch.EngineProfile, dispatch.Result, error) {
	engine, providers := dc.account.engineInput(engineRow)
	input := dispatch.Input{
		Engine: engine, Providers: providers, ManualDevice: manualDevice,
		Constraint: dispatch.ConstraintFrom(agent.Engine.ExecConstraint), AccountOrder: dc.order,
	}
	if projectSyncID != "" {
		var pp syncwire.ProjectPayload
		if project := dc.account.live(sync_entity.KindProject, projectSyncID); project != nil {
			_ = json.Unmarshal([]byte(project.Payload), &pp)
		}
		input.ProjectID, input.ProjectName = projectSyncID, pp.Name
		input.ProjectDefaultDevice = pp.DefaultDeviceFingerprint
	}
	for _, dev := range dc.devices {
		d, ok, err := dc.resolver.candidate(dev, dc.labels[dev.Fingerprint], dc.facts[dev.ID], projectSyncID)
		if err != nil {
			return engine, dispatch.Result{}, err
		}
		if ok {
			input.Devices = append(input.Devices, d)
		}
	}
	return engine, dispatch.Evaluate(input), nil
}

// view 把判定结果换成视图：每台设备的身份与原因，选中设备的 cwd 与可挑的项目。
func (r *dispatchResolver) view(
	in WebDispatchPlanInput, engine dispatch.EngineProfile, res dispatch.Result, a *dispatchAccount,
) (*WebDispatchPlan, error) {
	plan := &WebDispatchPlan{
		AgentSyncID: in.AgentSyncID, Found: res.Found,
		Engine:  DispatchEngineView{SyncID: engine.SyncID, Name: engine.Name, Runtime: engine.Runtime},
		Devices: make([]DispatchDeviceView, 0, len(res.Devices)),
	}
	for _, d := range res.Devices {
		dev := r.deviceByFP[d.Fingerprint]
		plan.Devices = append(plan.Devices, DispatchDeviceView{
			DeviceID: dev.ID, Fingerprint: d.Fingerprint, Name: dev.EffectiveName(), Kind: dev.Kind,
			Eligible: d.Eligible, Chosen: res.Found && d.Fingerprint == res.Chosen,
			Reason: d.Reason.View(),
		})
	}
	if !res.Found {
		return plan, nil
	}
	plan.ChosenBy = string(res.ChosenBy)
	dev := r.deviceByFP[res.Chosen]
	chosen := &WebDispatchChoice{
		DeviceFingerprint: dev.Fingerprint, DeviceID: dev.ID, DeviceName: dev.EffectiveName(), Kind: dev.Kind,
		EngineSyncID: engine.SyncID, Runtime: engine.Runtime,
	}
	locations, err := r.locationsFor(dev)
	if err != nil {
		return nil, err
	}
	if in.ProjectSyncID != "" {
		// 选中设备的 cwd：所选项目在这台设备上的绝对路径（见 WebDispatchChoice.Cwd）。
		chosen.Cwd = locations[in.ProjectSyncID]
	}
	plan.Chosen = chosen
	if plan.Projects, err = r.projectPicker(dev, a); err != nil {
		return nil, err
	}
	return plan, nil
}

// EngineProfileDeviceView 是引擎配置编辑框「各设备上」的一行：派发判定加上那台设备上报的
// 该运行时版本（没上报或没找到时为空）。
type EngineProfileDeviceView struct {
	DispatchDeviceView
	Version string
}

// EngineProfileAvailability 用共享派发函数判一份引擎配置在每台参与派发的设备上能不能跑：
// 不带成员约束、不带项目、不带手动设备，顺序即账号设备顺序（与桌面端 ListEngineProfileAvailability
// 同一口径）。配置不存在（或已删）时是找不到。
func (s *workspaceSvc) EngineProfileAvailability(
	ctx context.Context, userID int64, engineSyncID string,
) ([]EngineProfileDeviceView, error) {
	dc, err := loadDispatchContext(ctx, userID, nil)
	if err != nil {
		return nil, err
	}
	engineRow := dc.account.live(syncwire.KindEngineProfile, engineSyncID)
	if engineRow == nil {
		return nil, i18n.NewNotFoundError(ctx, code.EngineProfileNotFound)
	}
	engine, res, err := dc.evaluate(syncwire.AgentPayload{}, engineRow, "", "")
	if err != nil {
		return nil, err
	}
	out := make([]EngineProfileDeviceView, 0, len(res.Devices))
	for _, d := range res.Devices {
		dev := dc.resolver.deviceByFP[d.Fingerprint]
		view := EngineProfileDeviceView{DispatchDeviceView: DispatchDeviceView{
			DeviceID: dev.ID, Fingerprint: d.Fingerprint, Name: dev.EffectiveName(), Kind: dev.Kind,
			Eligible: d.Eligible, Reason: d.Reason.View(),
		}}
		if report := dc.facts[dev.ID]; report != nil {
			for _, rt := range report.Runtimes {
				if rt.Runtime == engine.Runtime && rt.Found {
					view.Version = rt.Version
					break
				}
			}
		}
		out = append(out, view)
	}
	return out, nil
}
