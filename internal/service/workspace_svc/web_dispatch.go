package workspace_svc

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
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
	bySync map[string]*sync_entity.SyncObject
	byKind map[string][]*sync_entity.SyncObject
}

func indexDispatchRows(rows []*sync_entity.SyncObject) *dispatchAccount {
	a := &dispatchAccount{bySync: map[string]*sync_entity.SyncObject{}, byKind: map[string][]*sync_entity.SyncObject{}}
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

// effectiveEngine 是成员生效的引擎配置：成员自己引用的存活配置 › 所在部门的成员默认引擎 ›
// 上级部门 › 账号默认（与桌面端 agent_svc.EffectiveEngine 同一条规则）。引用指向已删的
// 配置时跟随上一级。都没有时 nil。
func (a *dispatchAccount) effectiveEngine(agent syncwire.AgentPayload) *sync_entity.SyncObject {
	if agent.Engine != nil {
		if p := a.live(syncwire.KindEngineProfile, agent.Engine.EngineProfileSyncID); p != nil {
			return p
		}
	}
	seen := map[string]bool{}
	for dept := agent.DepartmentSyncID; dept != "" && !seen[dept]; {
		seen[dept] = true
		row := a.live(sync_entity.KindDepartment, dept)
		if row == nil {
			break
		}
		var dp syncwire.DepartmentPayload
		if json.Unmarshal([]byte(row.Payload), &dp) != nil {
			break
		}
		if dp.DefaultEngineProfileSyncID != nil {
			if p := a.live(syncwire.KindEngineProfile, *dp.DefaultEngineProfileSyncID); p != nil {
				return p
			}
		}
		dept = dp.ParentSyncID
	}
	return sync_entity.AccountDefaultEngineProfile(a.byKind[syncwire.KindEngineProfile])
}

// devicePrefs 是账号设备顺序（按 sort_order，平局按行 id）与各设备的标签。
func (a *dispatchAccount) devicePrefs() (order []string, labels map[string][]string) {
	rows := slices.Clone(a.byKind[syncwire.KindDevicePref])
	sortOrder := map[*sync_entity.SyncObject]int{}
	labels = map[string][]string{}
	for _, row := range rows {
		var p syncwire.DevicePrefPayload
		_ = json.Unmarshal([]byte(row.Payload), &p)
		sortOrder[row] = p.SortOrder
		labels[row.AgentredFingerprint] = p.Labels
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if sortOrder[rows[i]] != sortOrder[rows[j]] {
			return sortOrder[rows[i]] < sortOrder[rows[j]]
		}
		return rows[i].ID < rows[j].ID
	})
	for _, row := range rows {
		if row.AgentredFingerprint != "" {
			order = append(order, row.AgentredFingerprint)
		}
	}
	return order, labels
}

// engineInput 把引擎配置换成判定用的那一份；供应商的名字与「谁能连到」一并填上。
func (a *dispatchAccount) engineInput(row *sync_entity.SyncObject) (dispatch.EngineProfile, map[string]dispatch.ProviderReach) {
	var pp syncwire.EngineProfilePayload
	_ = json.Unmarshal([]byte(row.Payload), &pp)
	engine := dispatch.EngineProfile{
		SyncID: row.SyncID, Name: pp.Name, Runtime: pp.Type, ModelSource: dispatch.ModelNative,
	}
	key := strings.TrimSpace(pp.ProviderKey)
	if key == "" {
		return engine, nil
	}
	engine.ModelSource, engine.ProviderKey = dispatch.ModelProvider, key
	prov := a.live(sync_entity.KindLLMProvider, key)
	if prov == nil {
		return engine, nil
	}
	var lp syncwire.LLMProviderPayload
	if json.Unmarshal([]byte(prov.Payload), &lp) != nil {
		return engine, nil
	}
	engine.ProviderName = lp.Name
	if lp.Reach == nil || lp.Reach.Mode != "devices" {
		return engine, nil
	}
	return engine, map[string]dispatch.ProviderReach{key: {Devices: slices.Clone(lp.Reach.Devices)}}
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
	applyFacts(&d, facts)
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

// applyFacts 把设备上报的情况摊进判定用的 Device；没有上报时运行时一项也没有（判没装）。
func applyFacts(d *dispatch.Device, r *syncwire.DeviceFactsReport) {
	if r == nil {
		return
	}
	d.Runtimes = make(map[string]dispatch.RuntimeFact, len(r.Runtimes))
	for _, rt := range r.Runtimes {
		d.Runtimes[rt.Runtime] = dispatch.RuntimeFact{
			Found: rt.Found, Version: rt.Version, BelowMinimum: rt.BelowMinimum,
			NativeLogin: dispatch.NativeLogin(rt.NativeLogin),
		}
	}
	d.ACPResolvable = make(map[string]bool, len(r.ACPEngines))
	for _, e := range r.ACPEngines {
		d.ACPResolvable[e.EngineSyncID] = e.Resolvable
	}
	d.Credentials = make(map[string]bool, len(r.ServiceEngines))
	for _, e := range r.ServiceEngines {
		d.Credentials[e.EngineSyncID] = e.CredentialPresent
	}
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

	engineRow := dc.account.effectiveEngine(agent)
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
	return dc.resolver.view(in, engine, res, dc.account)
}

// dispatchContext 是一次读够的账号派发材料：同步对象、设备、上报的情况与设备偏好。派发计划
// 只判一名成员；总览与设备展开要对每名成员各判一次，共用这一份，不为每名成员重读一遍。
type dispatchContext struct {
	account  *dispatchAccount
	rows     []*sync_entity.SyncObject
	devices  []*device_entity.Device
	facts    map[int64]*syncwire.DeviceFactsReport
	order    []string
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
		Constraint: constraintOf(agent.Engine), AccountOrder: dc.order,
	}
	if projectSyncID != "" {
		var pp syncwire.ProjectPayload
		if project := dc.account.live(sync_entity.KindProject, projectSyncID); project != nil {
			_ = json.Unmarshal([]byte(project.Payload), &pp)
		}
		input.ProjectID, input.ProjectName = projectSyncID, pp.Name
		if pp.DefaultDeviceFingerprint != nil {
			input.ProjectDefaultDevice = *pp.DefaultDeviceFingerprint
		}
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
			Reason: reasonView(d.Reason),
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

func reasonView(r dispatch.Reason) DispatchReasonView {
	v := DispatchReasonView{
		Code: string(r.Code), Runtime: r.Runtime, Labels: r.Labels,
		Project: r.Project, Provider: r.Provider, Engine: r.Engine,
	}
	if !r.LastSeen.IsZero() {
		v.LastSeen = r.LastSeen.UnixMilli()
	}
	return v
}

// constraintOf 读成员的「在哪跑」约束，与桌面端 agent_entity.GetExecConstraint 同一口径：
// 规范化后不合法（labels / devices 清单为空、模式不认识）读作任意设备。
func constraintOf(e *syncwire.AgentEnginePayload) dispatch.Constraint {
	if e == nil {
		return dispatch.Constraint{}
	}
	c, ok := normalizeExecConstraint(e.ExecConstraint)
	if !ok {
		return dispatch.Constraint{}
	}
	switch c.Mode {
	case "labels":
		return dispatch.Constraint{Kind: dispatch.ConstraintLabels, Labels: c.Labels}
	case "devices":
		return dispatch.Constraint{Kind: dispatch.ConstraintDevices, Devices: c.Devices}
	default:
		return dispatch.Constraint{}
	}
}

// normalizeExecConstraint 是桌面端 agent_entity.normalizeExecConstraint 的同一套规范化：标签 /
// 设备去空白、去重；labels 模式至少一个标签，devices 模式至少一台设备；任意设备丢掉残留的
// 清单。第二个返回值为 false 即不合法。
func normalizeExecConstraint(c syncwire.ExecConstraintPayload) (syncwire.ExecConstraintPayload, bool) {
	switch c.Mode {
	case "", "any":
		return syncwire.ExecConstraintPayload{Mode: "any"}, true
	case "labels":
		labels := dedupeTrimmed(c.Labels)
		return syncwire.ExecConstraintPayload{Mode: "labels", Labels: labels}, len(labels) > 0
	case "devices":
		devices := dedupeTrimmed(c.Devices)
		return syncwire.ExecConstraintPayload{Mode: "devices", Devices: devices}, len(devices) > 0
	default:
		return syncwire.ExecConstraintPayload{}, false
	}
}

func dedupeTrimmed(in []string) []string {
	var out []string
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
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
			Eligible: d.Eligible, Reason: reasonView(d.Reason),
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
