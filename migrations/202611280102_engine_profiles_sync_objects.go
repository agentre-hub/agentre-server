package migrations

import (
	"crypto/rand"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/oklog/ulid/v2"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// migration202611280102 按规格 2026-11-25「组织成员与执行位置解耦」的迁移规则原地转换
// sync_objects，与桌面端 migrations/202611280101（规则 1、2、3、7）与 202611280103（规则 5）
// 同一套分组与取 sync_id 的口径——账号下各端因此得到同样的引擎配置 sync_id：
//
//  1. 活后端（agent_backend）按「除设备与 CLI 路径外配置完全相同」归组（类型、供应商、
//     模型、环境变量、力度、config；JSON 按语义比较）。组里 sync_id 字典序最小那条**原地**
//     改成 engine_profile：同一个 sync_id、它的名称与配置，去掉设备。必须原地——同一个
//     sync_id 在本表只能有一行（uk_sync_objects_identity），而桌面端那份配置用的正是它。
//     墓碑不参与取身份（各端回收的墓碑不同）：与活组配置相同的墓碑只映射到那份配置；
//     其余墓碑之间归组，组里最小的那条改成 engine_profile 墓碑。桌面端推上来的墓碑不带
//     正文（载荷是 {}），无从归组，各自成组。
//  2. 成员（agent）引用第一档执行目标（agent_exec_target，按 sort_order，指向墓碑后端的档
//     不算）所在组的配置；执行目标覆盖了该组全部设备时约束为「任意设备」，只覆盖一部分时
//     为「指定设备」那几台；技能授权取第一档的。没写设备的后端不算一台可指名的设备：
//     指定设备的名单里没有可指名的设备时放宽成「任意」。没有执行目标的成员跟随部门，
//     载荷不动；已带 engine 的成员（新版桌面端先推上来的）不覆盖。
//  3. 部门成员默认引擎为空 = 部门载荷不带这个键，部门不动。账号默认（engine_profile 的
//     account_default）取 CEO（system_badge=DEFAULT）引用的那份；CEO 没有执行目标时取被
//     成员引用最多的一份（并列取 sync_id 小的），都没被引用时取 sync_id 最小的活配置。
//  5. CLI 路径覆盖：agent_backend_cli 按（后端类型, 设备）取第一条非空覆盖——活后端在前、
//     已删后端垫后，同档按后端 sync_id、再按行——新建 device_cli_path（ScopeSyncID = 运行时
//     类型）。桌面端那一侧的 sync_id 是各自现铸的，两边靠自然键对上：下行时桌面端按
//     （运行时, 设备）认领本机行，桌面端再上行时 server 按 R4b 合并成一行。自然键上已有
//     存活 device_cli_path 的不再新建。正文不带类型的已删后端（{} 墓碑）认不出运行时，跳过。
//  7. 看板任务（issue）的 agent_backend_sync_id 换成它所在组的配置 sync_id（契约在协议
//     切换前仍用这个键名）。
//
// 规则 4（设备顺序）在 server 上**不合成** device_pref：每台桌面端推它自己的那份；某台
// 设备没有 device_pref 时，server 按设备的创建时间排序。规则 6（会话钉住的后端）与规则 8
// （设备本地的 Hermes / OpenClaw 凭据槽位）不在 sync_objects 里，server 没有可转的东西。
//
// 旧 kind 在桌面端协议切换前仍可读：组里其余的后端、执行目标与 agent_backend_cli 原样
// 保留，只有被选为配置身份的那条换了 kind。
//
// 每一处改写与新建都从账号序列取新版本号（被引用者先拿：配置 → CLI 覆盖 → 成员 → 任务），
// 「同一 sync_id + 同一版本 = 同一份正文」因此仍然成立，各端按正常下行收到转换结果。
// 全部账号在一个事务里转换：中途失败整体回滚，重跑面对的仍是迁移前的数据（这条转换
// 不是幂等的——转过一次之后组里最小的那条已不是 agent_backend）。
func migration202611280102() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202611280102",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(tx *gorm.DB) error {
				return convertEngineProfileObjects(tx, time.Now().UnixMilli(), newConvSyncID)
			})
		},
	}
}

func newConvSyncID() string {
	return ulid.MustNew(ulid.Timestamp(time.Now()), rand.Reader).String()
}

// 旧模型的三个 kind 与 agent_backend_cli 的载荷形状已随协议切换从 syncwire 删掉；本迁移读的
// 是迁移那一刻的旧行，所以按当时的契约原样冻结在这里（值与 JSON 形状不变）。
const (
	convKindAgentBackend    = "agent_backend"
	convKindAgentExecTarget = "agent_exec_target"
	convKindAgentBackendCLI = "agent_backend_cli"
)

// convAgentBackendCLIPayload 是旧 kind=agent_backend_cli 的载荷（syncwire.AgentBackendCLIPayload 原样）。
type convAgentBackendCLIPayload struct {
	CLIPath string `json:"cli_path"`
}

// convKinds 是转换要读的 kind：后端、执行目标、成员、任务、两种 CLI 覆盖。
var convKinds = []string{
	convKindAgentBackend, convKindAgentExecTarget, syncwire.KindAgent,
	syncwire.KindIssue, convKindAgentBackendCLI, syncwire.KindDeviceCLIPath,
}

// convObject 是转换读到的一行 sync_objects。只取要用的列，不依赖实体（实体会随后续
// 任务变，迁移读到的必须是这一刻的表形状）。
type convObject struct {
	ID          int64  `gorm:"column:id"`
	UserID      int64  `gorm:"column:user_id"`
	Kind        string `gorm:"column:kind"`
	SyncID      string `gorm:"column:sync_id"`
	ScopeSyncID string `gorm:"column:scope_sync_id"`
	Fingerprint string `gorm:"column:agentred_fingerprint"`
	Payload     string `gorm:"column:payload"`
	DeletedAt   int64  `gorm:"column:deleted_at"`
}

// convWrite 是规划出的一次写入：ID 非零 = 原地改写那一行（墓碑状态不变），否则新建一行
// 存活对象。Kind / ScopeSyncID / Fingerprint / Payload 都是写入后的值。
type convWrite struct {
	ID          int64
	Kind        string
	SyncID      string
	ScopeSyncID string
	Fingerprint string
	Payload     string
}

func convertEngineProfileObjects(tx *gorm.DB, now int64, newSyncID func() string) error {
	var rows []convObject
	if err := tx.Raw(`SELECT id, user_id, kind, sync_id, scope_sync_id, agentred_fingerprint, payload, deleted_at
FROM sync_objects WHERE kind IN ? ORDER BY user_id, id`, convKinds).Scan(&rows).Error; err != nil {
		return err
	}
	accounts, written := 0, 0
	for start := 0; start < len(rows); {
		end := start
		for end < len(rows) && rows[end].UserID == rows[start].UserID {
			end++
		}
		writes, err := planEngineProfileConversion(rows[start:end], newSyncID)
		if err != nil {
			return err
		}
		if len(writes) > 0 {
			if err := applyEngineProfileConversion(tx, rows[start].UserID, writes, now); err != nil {
				return err
			}
			accounts++
			written += len(writes)
		}
		start = end
	}
	logger.Default().Info("migrations.convertEngineProfileObjects: sync objects converted",
		zap.Int("accountCount", accounts), zap.Int("writeCount", written))
	return nil
}

// applyEngineProfileConversion 为一个账号一次取够版本号（与 sync_repo.NextVersion 同一套
// SQL），按规划顺序发放：[last-n+1, last]。改写与新建都算服务端直写（origin_fingerprint
// 为空串）。
func applyEngineProfileConversion(tx *gorm.DB, userID int64, writes []convWrite, now int64) error {
	n := int64(len(writes))
	updated := tx.Exec(`UPDATE sync_account_seqs SET version_seq = version_seq + ?, updatetime = ? WHERE user_id = ?`,
		n, now, userID)
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected == 0 {
		if err := tx.Exec(`INSERT INTO sync_account_seqs (user_id, version_seq, updatetime) VALUES (?, ?, ?)`,
			userID, n, now).Error; err != nil {
			return err
		}
	}
	var last int64
	if err := tx.Raw(`SELECT version_seq FROM sync_account_seqs WHERE user_id = ?`, userID).Scan(&last).Error; err != nil {
		return err
	}
	version := last - n + 1
	for _, w := range writes {
		var err error
		if w.ID != 0 {
			err = tx.Exec(`UPDATE sync_objects SET kind = ?, scope_sync_id = ?, agentred_fingerprint = ?, payload = ?, version = ?, origin_fingerprint = '', updatetime = ? WHERE id = ?`,
				w.Kind, w.ScopeSyncID, w.Fingerprint, w.Payload, version, now, w.ID).Error
		} else {
			err = tx.Exec(`INSERT INTO sync_objects (user_id, kind, sync_id, scope_sync_id, agentred_fingerprint, payload, version, updated_at, origin_fingerprint, deleted_at, createtime, updatetime)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', 0, ?, ?)`,
				userID, w.Kind, w.SyncID, w.ScopeSyncID, w.Fingerprint, w.Payload, version, now, now, now).Error
		}
		if err != nil {
			return err
		}
		version++
	}
	return nil
}

// convBackend 是一条后端对象与它解出来的配置。
type convBackend struct {
	obj  convObject
	body map[string]json.RawMessage
	// typ 是后端类型；空 = 正文不带类型（{} 墓碑），无从归组、认不出运行时。
	typ string
	key string
}

func (b *convBackend) live() bool { return b.obj.DeletedAt == 0 }

// convGroup 一组「除设备与 CLI 路径外配置完全相同」的后端。
type convGroup struct {
	live bool
	// members 决定配置的身份，按 sync_id、再按行排；members[0] 就是配置。
	members []*convBackend
	// devices 是组里活后端所在的设备；没写设备的后端记成空串（不是一台可指名的设备，
	// 但它让「覆盖了全部设备」不成立，与桌面端把它当成本机时同形）。
	devices map[string]bool
}

func (g *convGroup) syncID() string { return g.members[0].obj.SyncID }

func backendObjBefore(a, b *convBackend) bool {
	if a.obj.SyncID != b.obj.SyncID {
		return a.obj.SyncID < b.obj.SyncID
	}
	return a.obj.ID < b.obj.ID
}

// planEngineProfileConversion 为一个账号的对象规划全部写入（规则见 migration202611280102），
// 按版本号发放的顺序返回。纯函数：不碰库。
func planEngineProfileConversion(objs []convObject, newSyncID func() string) ([]convWrite, error) {
	byKind := map[string][]convObject{}
	for _, o := range objs {
		byKind[o.Kind] = append(byKind[o.Kind], o)
	}
	backends := make([]*convBackend, 0, len(byKind[convKindAgentBackend]))
	backendBySyncID := map[string]*convBackend{}
	for _, o := range byKind[convKindAgentBackend] {
		b := parseConvBackend(o)
		backends = append(backends, b)
		backendBySyncID[o.SyncID] = b
	}
	if len(backends) == 0 {
		return nil, nil
	}

	groups, groupOf := groupConvBackends(backends)

	agentWrites, refs, ceo, err := planConvMembers(byKind, backendBySyncID, groupOf)
	if err != nil {
		return nil, err
	}
	def := ceo
	if def == nil {
		best := -1
		for _, g := range groups {
			if g.live && refs[g] > best {
				def, best = g, refs[g]
			}
		}
	}

	var writes []convWrite
	for _, g := range groups {
		rep := g.members[0]
		body := make(map[string]json.RawMessage, len(rep.body)+1)
		for k, v := range rep.body {
			body[k] = v
		}
		delete(body, "cli_path")
		delete(body, "account_default")
		if g == def {
			body["account_default"] = json.RawMessage("true")
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		writes = append(writes, convWrite{
			ID: rep.obj.ID, Kind: syncwire.KindEngineProfile, SyncID: rep.obj.SyncID, Payload: string(payload),
		})
	}

	cliWrites, err := planConvCLIPaths(byKind, backendBySyncID, newSyncID)
	if err != nil {
		return nil, err
	}
	writes = append(writes, cliWrites...)
	writes = append(writes, agentWrites...)

	issueWrites, err := planConvIssues(byKind[syncwire.KindIssue], groupOf)
	if err != nil {
		return nil, err
	}
	return append(writes, issueWrites...), nil
}

func parseConvBackend(o convObject) *convBackend {
	b := &convBackend{obj: o}
	if err := json.Unmarshal([]byte(o.Payload), &b.body); err != nil || b.body == nil {
		b.body = map[string]json.RawMessage{}
	}
	var p struct {
		Type            string          `json:"type"`
		ProviderKey     string          `json:"provider_key"`
		ModelKey        string          `json:"model_key"`
		EnvJSON         string          `json:"env_json"`
		ReasoningEffort string          `json:"reasoning_effort"`
		Config          json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal([]byte(o.Payload), &p); err != nil || strings.TrimSpace(p.Type) == "" {
		// 正文不带类型：只和自己相同。
		b.key = "\x01" + o.SyncID
		return b
	}
	b.typ = p.Type
	b.key = strings.Join([]string{
		strings.TrimSpace(p.Type),
		strings.TrimSpace(p.ProviderKey),
		strings.TrimSpace(p.ModelKey),
		convCanonicalJSONObject(p.EnvJSON),
		strings.TrimSpace(p.ReasoningEffort),
		convCanonicalJSONObject(string(p.Config)),
	}, "\x00")
	return b
}

// groupConvBackends 落规则 1：活后端先归组（配置身份只从活后端里取），墓碑与活组相同就
// 映射到那份，否则在墓碑之间归组。返回按配置 sync_id 排好的组，以及每条后端 sync_id 所在
// 的组。
func groupConvBackends(backends []*convBackend) ([]*convGroup, map[string]*convGroup) {
	liveByKey := map[string]*convGroup{}
	deadByKey := map[string]*convGroup{}
	groupOf := make(map[string]*convGroup, len(backends))
	var groups []*convGroup
	for _, b := range backends {
		if !b.live() {
			continue
		}
		g := liveByKey[b.key]
		if g == nil {
			g = &convGroup{live: true, devices: map[string]bool{}}
			liveByKey[b.key] = g
			groups = append(groups, g)
		}
		g.members = append(g.members, b)
		g.devices[strings.TrimSpace(b.obj.Fingerprint)] = true
		groupOf[b.obj.SyncID] = g
	}
	for _, b := range backends {
		if b.live() {
			continue
		}
		if g := liveByKey[b.key]; g != nil {
			groupOf[b.obj.SyncID] = g
			continue
		}
		g := deadByKey[b.key]
		if g == nil {
			g = &convGroup{devices: map[string]bool{}}
			deadByKey[b.key] = g
			groups = append(groups, g)
		}
		g.members = append(g.members, b)
		groupOf[b.obj.SyncID] = g
	}
	for _, g := range groups {
		sort.SliceStable(g.members, func(i, j int) bool { return backendObjBefore(g.members[i], g.members[j]) })
	}
	sort.SliceStable(groups, func(i, j int) bool { return backendObjBefore(groups[i].members[0], groups[j].members[0]) })
	return groups, groupOf
}

type convTarget struct {
	obj           convObject
	BackendSyncID string `json:"backend_sync_id"`
	AgentSyncID   string `json:"agent_sync_id"`
	SortOrder     int    `json:"sort_order"`
	SkillsJSON    string `json:"skills_json"`
}

// planConvMembers 落规则 2，并给规则 3 交回每组被活成员引用的次数与 CEO 引用的那组。
func planConvMembers(
	byKind map[string][]convObject, backendBySyncID map[string]*convBackend, groupOf map[string]*convGroup,
) ([]convWrite, map[*convGroup]int, *convGroup, error) {
	byAgent := map[string][]*convTarget{}
	for _, o := range byKind[convKindAgentExecTarget] {
		if o.DeletedAt != 0 {
			continue
		}
		t := &convTarget{obj: o}
		if err := json.Unmarshal([]byte(o.Payload), t); err != nil {
			continue
		}
		// 指向墓碑后端（或已回收的后端）的档已经不是能派发的档，不参与「第一档」。
		if b := backendBySyncID[t.BackendSyncID]; b == nil || !b.live() {
			continue
		}
		byAgent[t.AgentSyncID] = append(byAgent[t.AgentSyncID], t)
	}
	for _, list := range byAgent {
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].SortOrder != list[j].SortOrder {
				return list[i].SortOrder < list[j].SortOrder
			}
			return list[i].obj.ID < list[j].obj.ID
		})
	}

	refs := map[*convGroup]int{}
	var ceo *convGroup
	var writes []convWrite
	for _, o := range byKind[syncwire.KindAgent] {
		if o.DeletedAt != 0 {
			continue
		}
		list := byAgent[o.SyncID]
		if len(list) == 0 {
			continue // 没有执行目标：跟随部门
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(o.Payload), &body); err != nil || body == nil {
			continue
		}
		first := list[0]
		g := groupOf[first.BackendSyncID]
		refs[g]++
		var badge string
		_ = json.Unmarshal(body["system_badge"], &badge)
		if badge == "DEFAULT" {
			ceo = g
		}
		if _, pushed := body["engine"]; pushed {
			continue
		}

		covered := map[string]bool{}
		var devices []string
		for _, t := range list {
			if groupOf[t.BackendSyncID] != g {
				continue
			}
			fp := strings.TrimSpace(backendBySyncID[t.BackendSyncID].obj.Fingerprint)
			if covered[fp] {
				continue
			}
			covered[fp] = true
			if fp != "" {
				devices = append(devices, fp)
			}
		}
		constraint := syncwire.ExecConstraintPayload{Mode: "any"}
		for fp := range g.devices {
			if !covered[fp] && len(devices) > 0 {
				constraint = syncwire.ExecConstraintPayload{Mode: "devices", Devices: devices}
				break
			}
		}
		skills := strings.TrimSpace(first.SkillsJSON)
		if skills == "" {
			skills = "[]"
		}
		engine, err := json.Marshal(syncwire.AgentEnginePayload{
			EngineProfileSyncID: g.syncID(),
			ExecConstraint:      constraint,
			SkillGrantsRuntime:  g.members[0].typ,
			SkillGrantsJSON:     skills,
		})
		if err != nil {
			return nil, nil, nil, err
		}
		body["engine"] = engine
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, nil, nil, err
		}
		writes = append(writes, convWrite{
			ID: o.ID, Kind: o.Kind, SyncID: o.SyncID, ScopeSyncID: o.ScopeSyncID, Fingerprint: o.Fingerprint,
			Payload: string(payload),
		})
	}
	return writes, refs, ceo, nil
}

// planConvCLIPaths 落规则 5。
func planConvCLIPaths(
	byKind map[string][]convObject, backendBySyncID map[string]*convBackend, newSyncID func() string,
) ([]convWrite, error) {
	type key struct{ runtime, fp string }
	done := map[key]bool{}
	for _, o := range byKind[syncwire.KindDeviceCLIPath] {
		if o.DeletedAt == 0 {
			done[key{o.ScopeSyncID, o.Fingerprint}] = true
		}
	}
	type candidate struct {
		obj     convObject
		backend *convBackend
		fp      string
		path    string
	}
	var cands []candidate
	for _, o := range byKind[convKindAgentBackendCLI] {
		if o.DeletedAt != 0 {
			continue
		}
		b := backendBySyncID[o.ScopeSyncID]
		if b == nil || b.typ == "" {
			continue
		}
		var p convAgentBackendCLIPayload
		if err := json.Unmarshal([]byte(o.Payload), &p); err != nil {
			continue
		}
		fp, path := strings.TrimSpace(o.Fingerprint), strings.TrimSpace(p.CLIPath)
		if fp == "" || path == "" {
			continue
		}
		cands = append(cands, candidate{obj: o, backend: b, fp: fp, path: path})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if a.backend.live() != b.backend.live() {
			return a.backend.live()
		}
		if a.backend.obj.SyncID != b.backend.obj.SyncID {
			return a.backend.obj.SyncID < b.backend.obj.SyncID
		}
		return a.obj.ID < b.obj.ID
	})
	var writes []convWrite
	for _, c := range cands {
		k := key{c.backend.typ, c.fp}
		if done[k] {
			continue
		}
		done[k] = true
		payload, err := json.Marshal(syncwire.DeviceCLIPathPayload{CLIPath: c.path})
		if err != nil {
			return nil, err
		}
		writes = append(writes, convWrite{
			Kind: syncwire.KindDeviceCLIPath, SyncID: newSyncID(), ScopeSyncID: k.runtime, Fingerprint: k.fp,
			Payload: string(payload),
		})
	}
	return writes, nil
}

// planConvIssues 落规则 7。
func planConvIssues(issues []convObject, groupOf map[string]*convGroup) ([]convWrite, error) {
	var writes []convWrite
	for _, o := range issues {
		if o.DeletedAt != 0 {
			continue
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal([]byte(o.Payload), &body); err != nil || body == nil {
			continue
		}
		var backendSyncID string
		_ = json.Unmarshal(body["agent_backend_sync_id"], &backendSyncID)
		g := groupOf[backendSyncID]
		if g == nil || g.syncID() == backendSyncID {
			continue
		}
		ref, err := json.Marshal(g.syncID())
		if err != nil {
			return nil, err
		}
		body["agent_backend_sync_id"] = ref
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		writes = append(writes, convWrite{
			ID: o.ID, Kind: o.Kind, SyncID: o.SyncID, ScopeSyncID: o.ScopeSyncID, Fingerprint: o.Fingerprint,
			Payload: string(payload),
		})
	}
	return writes, nil
}

// convCanonicalJSONObject 与桌面端迁移的 canonicalJSONObject 同一口径：去掉空值键、键排序；
// 解析失败原样返回（坏数据只和自己相同）。
func convCanonicalJSONObject(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "{}"
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		return raw
	}
	if obj == nil { // JSON null 与缺席同义
		return "{}"
	}
	for k, v := range obj {
		if convIsEmptyJSONValue(v) {
			delete(obj, k)
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return string(out)
}

func convIsEmptyJSONValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}
