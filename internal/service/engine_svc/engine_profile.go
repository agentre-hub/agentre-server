package engine_svc

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// 引擎配置（kind=engine_profile，规格 2026-11-25「组织成员与执行位置解耦」决策 2）是去掉设备的
// 后端：账号级、按 sync_id 寻址、类型不可改，永远至多一份带「账号默认」标记。每设备的 CLI 路径
// 自成 device_cli_path（device_cli_path.go）。
//
// 规则逐条对齐桌面端 internal/service/agent_backend_svc/engine_profile.go（server 不能 import
// 它）：新建时没填名称用运行时名；账号里第一份就是账号默认；账号默认不能删；删除时直接引用它
// 的成员与部门在同一个事务里改为跟随上一级；设为默认时标记从上一份挪过来。
//
// 写路径与供应商 / 后端是同一条服务端直写通道（workspace_svc.WithOrgWriteTx：先锁账号序列、
// 取号与落库同一个事务、提交之后广播），载荷按 JSON 键合并（backendDoc），存着的未知键原样保留。

// EngineProfileView 是控制台看到的一份引擎配置。
type EngineProfileView struct {
	SyncID          string
	Name            string
	Type            string
	ProviderKey     string
	ModelKey        string
	EnvJSON         string
	ReasoningEffort string
	// Config 是存着的 config 对象原文（syncwire.AgentBackendConfig 的键表）；不是对象时读作 {}。
	Config         json.RawMessage
	AccountDefault bool
	// AgentCount 是直接引用它的成员数（跟随部门或账号默认的不算）。只有列表填它。
	AgentCount int
}

// EngineProfileWriteInput 是控制台的一次新建或修改。指针 / 空 Config = 这次不改。
type EngineProfileWriteInput struct {
	UserID int64
	// SyncID 只在修改时有值。
	SyncID string
	// Type 只在新建时生效：类型不可改，修改路径不读它。
	Type            *string
	Name            *string
	ProviderKey     *string
	ModelKey        *string
	Config          json.RawMessage
	EnvJSON         *string
	ReasoningEffort *string
}

// EngineProfileRef 是一个直接引用引擎配置的成员或部门。
type EngineProfileRef struct {
	SyncID string
	Name   string
}

// EngineProfileReferences 是直接引用一份引擎配置的成员与部门（删除确认里列出）。
type EngineProfileReferences struct {
	Agents      []EngineProfileRef
	Departments []EngineProfileRef
}

// ProfileSvc 是引擎配置与每设备 CLI 路径的读写。它不在 EngineSvc 里：ctl_svc 等调用方只依赖
// 它们用得到的那一半（接口隔离）。
type ProfileSvc interface {
	ListEngineProfiles(ctx context.Context, userID int64) ([]EngineProfileView, error)
	GetEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileView, error)
	CreateEngineProfile(ctx context.Context, in EngineProfileWriteInput) (*EngineProfileView, error)
	UpdateEngineProfile(ctx context.Context, in EngineProfileWriteInput) (*EngineProfileView, error)
	// DeleteEngineProfile 落墓碑并让直接引用它的成员与部门跟随上一级，交回受影响的名单。
	// 账号默认那一份不能删。
	DeleteEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, error)
	EngineProfileReferences(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, error)
	SetAccountDefaultEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileView, error)
	ListDeviceCLIPaths(ctx context.Context, userID int64) ([]DeviceCLIPathView, error)
	// SetDeviceCLIPath 设（运行时, 设备）上的 CLI 路径；空路径 = 自动探测 = 没有这一行。
	SetDeviceCLIPath(ctx context.Context, in DeviceCLIPathWriteInput) (*DeviceCLIPathView, error)
	// ListDevicePrefs 是账号设备顺序（只有存活的桌面端与 agentred）与各自的标签。
	ListDevicePrefs(ctx context.Context, userID int64) ([]DevicePrefView, error)
	// ReorderDevices 把账号设备顺序改成 fingerprints（没提到的接在后面），交回新顺序。
	ReorderDevices(ctx context.Context, userID int64, fingerprints []string) ([]DevicePrefView, error)
	// SetDeviceLabels 整组替换一台设备的标签，交回设备顺序。
	SetDeviceLabels(ctx context.Context, userID int64, fingerprint string, labels []string) ([]DevicePrefView, error)
}

type profileSvc struct{ now func() int64 }

// NewProfiles 构造 ProfileSvc。
func NewProfiles() ProfileSvc {
	return &profileSvc{now: func() int64 { return time.Now().UnixMilli() }}
}

var defaultProfiles = NewProfiles()

func Profiles() ProfileSvc     { return defaultProfiles }
func SetProfiles(s ProfileSvc) { defaultProfiles = s }
func profileKind() string      { return syncwire.KindEngineProfile }
func profileNotFound(ctx context.Context) error {
	return i18n.NewNotFoundError(ctx, code.EngineProfileNotFound)
}

// 引擎配置载荷里的两个键：账号默认标记，与成员 / 部门引用配置用的键。
const (
	keyAccountDefault       = "account_default"
	keyAgentEngine          = "engine"
	keyAgentEngineProfile   = "engine_profile_sync_id"
	keyDepartmentEngineName = "default_engine_profile_sync_id"
)

// runtimeDisplayNames 是运行时的产品名，新建时没填名称就用它（桌面端
// agent_backend_entity.runtimeDisplayNames 同一张表；未知类型退回类型串本身）。
var runtimeDisplayNames = map[string]string{
	"claudecode":  "Claude Code",
	"codex":       "Codex",
	"piagent":     "Pi Agent",
	"openclaw":    "OpenClaw",
	"hermes":      "Hermes",
	"acp":         "ACP",
	"antigravity": "Antigravity",
}

func defaultProfileName(typ string) string {
	if name, ok := runtimeDisplayNames[typ]; ok {
		return name
	}
	return typ
}

func (s *profileSvc) ListEngineProfiles(ctx context.Context, userID int64) ([]EngineProfileView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{profileKind(), sync_entity.KindAgent})
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	out := make([]EngineProfileView, 0)
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindAgent:
			if id := agentEngineProfile(row.Payload); id != "" {
				counts[id]++
			}
		case profileKind():
			if doc, ok := parseBackendDoc(row.Payload); ok {
				out = append(out, profileView(row.SyncID, doc))
			}
		}
	}
	for i := range out {
		out[i].AgentCount = counts[out[i].SyncID]
	}
	return out, nil
}

func (s *profileSvc) GetEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileView, error) {
	row, doc, err := findLiveProfile(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	view := profileView(row.SyncID, doc)
	return &view, nil
}

func (s *profileSvc) CreateEngineProfile(ctx context.Context, in EngineProfileWriteInput) (*EngineProfileView, error) {
	if err := checkBackendConfig(ctx, in.Config); err != nil {
		return nil, err
	}
	doc := newProfileDoc()
	doc.setString("type", trimmed(in.Type))
	applyProfile(doc, in)
	// 新建时没填名称就用运行时名；同名允许存在（不查重）。
	if doc.str("name") == "" {
		name := defaultProfileName(doc.str("type"))
		doc.setString("name", &name)
	}
	if err := validateProfile(ctx, doc); err != nil {
		return nil, err
	}
	now := s.now()
	row := &sync_entity.SyncObject{UserID: in.UserID, Kind: profileKind(), SyncID: workspace_svc.NewOrgSyncID(now), Createtime: now}
	if err := workspace_svc.WithOrgWriteTx(ctx, in.UserID, func(ctx context.Context) error {
		// 账号默认永远有一份：第一份配置就是它（与桌面端同一条）。
		profiles, err := sync_repo.SyncObject().ListByKinds(ctx, in.UserID, []string{profileKind()})
		if err != nil {
			return err
		}
		if accountDefaultOf(profiles) == nil {
			doc[keyAccountDefault] = json.RawMessage("true")
		}
		payload, err := doc.encode()
		if err != nil {
			return err
		}
		row.Payload = payload
		return workspace_svc.WriteOrgRow(ctx, in.UserID, row)
	}); err != nil {
		return nil, err
	}
	workspace_svc.BroadcastOrgWrite(ctx, in.UserID, row.Version)
	view := profileView(row.SyncID, doc)
	return &view, nil
}

// UpdateEngineProfile 只改请求涉及的键；类型与账号默认标记不经这里改。
func (s *profileSvc) UpdateEngineProfile(ctx context.Context, in EngineProfileWriteInput) (*EngineProfileView, error) {
	if err := checkBackendConfig(ctx, in.Config); err != nil {
		return nil, err
	}
	var view EngineProfileView
	if _, err := writeLockedRow(ctx, in.UserID, in.SyncID, profileKind(), code.EngineProfileNotFound,
		func(ctx context.Context, row *sync_entity.SyncObject) error {
			doc, ok := parseBackendDoc(row.Payload)
			if !ok {
				return i18n.NewError(ctx, code.InvalidParameter)
			}
			applyProfile(doc, in)
			if err := validateProfile(ctx, doc); err != nil {
				return err
			}
			payload, err := doc.encode()
			if err != nil {
				return err
			}
			row.Payload = payload
			view = profileView(row.SyncID, doc)
			return nil
		}); err != nil {
		return nil, err
	}
	return &view, nil
}

func (s *profileSvc) DeleteEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, error) {
	var refs *EngineProfileReferences
	if _, err := writeLockedRow(ctx, userID, syncID, profileKind(), code.EngineProfileNotFound,
		func(ctx context.Context, row *sync_entity.SyncObject) error {
			if doc, ok := parseBackendDoc(row.Payload); ok && doc.accountDefault() {
				return i18n.NewError(ctx, code.EngineProfileAccountDefaultUndeletable)
			}
			// 引用与配置同生共死：只删了配置、引用还指着它，成员就会停在一份选不中的配置上。
			// 引用者先落（版本号更小），配置墓碑最后取号，提交之后一次广播就够。
			var err error
			if refs, err = followUpward(ctx, userID, row.SyncID); err != nil {
				return err
			}
			row.DeletedAt = s.now()
			return nil
		}); err != nil {
		return nil, err
	}
	if n := len(refs.Agents) + len(refs.Departments); n > 0 {
		logger.Ctx(ctx).Info("engine_svc.DeleteEngineProfile: references now follow upward",
			zap.Int64("userId", userID), zap.String("syncId", syncID),
			zap.Int("agentCount", len(refs.Agents)), zap.Int("departmentCount", len(refs.Departments)))
	}
	return refs, nil
}

func (s *profileSvc) EngineProfileReferences(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, error) {
	if _, _, err := findLiveProfile(ctx, userID, syncID); err != nil {
		return nil, err
	}
	refs, _, err := referencesOf(ctx, userID, syncID)
	return refs, err
}

// SetAccountDefaultEngineProfile 把账号默认标记挪到这一份：别的带标记的行去掉这个键，这一份
// 加上；都在一个事务里，被挪走标记的先取号。已经是默认、也没有别的行带标记时一行都不写。
func (s *profileSvc) SetAccountDefaultEngineProfile(ctx context.Context, userID int64, syncID string) (*EngineProfileView, error) {
	var view EngineProfileView
	var version int64
	if err := workspace_svc.WithOrgWriteTx(ctx, userID, func(ctx context.Context) error {
		target, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, syncID)
		if err != nil {
			return err
		}
		if target == nil || target.IsDeleted() || target.Kind != profileKind() {
			return profileNotFound(ctx)
		}
		doc, ok := parseBackendDoc(target.Payload)
		if !ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		profiles, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{profileKind()})
		if err != nil {
			return err
		}
		for _, row := range profiles {
			if row.SyncID == target.SyncID || row.IsDeleted() {
				continue
			}
			other, ok := parseBackendDoc(row.Payload)
			if !ok || !other.accountDefault() {
				continue
			}
			delete(other, keyAccountDefault)
			if row.Payload, err = other.encode(); err != nil {
				return err
			}
			if err := workspace_svc.WriteOrgRow(ctx, userID, row); err != nil {
				return err
			}
			version = row.Version
		}
		if !doc.accountDefault() {
			doc[keyAccountDefault] = json.RawMessage("true")
			if target.Payload, err = doc.encode(); err != nil {
				return err
			}
			if err := workspace_svc.WriteOrgRow(ctx, userID, target); err != nil {
				return err
			}
			version = target.Version
		}
		view = profileView(target.SyncID, doc)
		return nil
	}); err != nil {
		return nil, err
	}
	if version > 0 {
		workspace_svc.BroadcastOrgWrite(ctx, userID, version)
	}
	return &view, nil
}

// findLiveProfile 读一份存活的引擎配置；查不到、已删、不是引擎配置或载荷不是对象都报
// EngineProfileNotFound。
func findLiveProfile(ctx context.Context, userID int64, syncID string) (*sync_entity.SyncObject, backendDoc, error) {
	row, err := sync_repo.SyncObject().Find(ctx, userID, syncID)
	if err != nil {
		return nil, nil, err
	}
	if row == nil || row.IsDeleted() || row.Kind != profileKind() {
		return nil, nil, profileNotFound(ctx)
	}
	doc, ok := parseBackendDoc(row.Payload)
	if !ok {
		return nil, nil, profileNotFound(ctx)
	}
	return row, doc, nil
}

// referencesOf 找直接引用 syncID 的成员与部门，连同它们的行一起交回（删除要改写它们）。
func referencesOf(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, []*sync_entity.SyncObject, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindAgent, sync_entity.KindDepartment})
	if err != nil {
		return nil, nil, err
	}
	refs := &EngineProfileReferences{Agents: []EngineProfileRef{}, Departments: []EngineProfileRef{}}
	var matched []*sync_entity.SyncObject
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindAgent:
			if agentEngineProfile(row.Payload) == syncID {
				refs.Agents = append(refs.Agents, EngineProfileRef{SyncID: row.SyncID, Name: payloadName(row.Payload)})
				matched = append(matched, row)
			}
		case sync_entity.KindDepartment:
			if departmentEngineProfile(row.Payload) == syncID {
				refs.Departments = append(refs.Departments, EngineProfileRef{SyncID: row.SyncID, Name: payloadName(row.Payload)})
				matched = append(matched, row)
			}
		}
	}
	return refs, matched, nil
}

// followUpward 让直接引用 syncID 的成员与部门改为跟随上一级：成员的执行设置去掉引擎配置引用
// （约束与技能授权原样保留），部门的成员默认引擎写成空串（契约里「空串 = 跟随上级」）。
// **只能在写入事务里调用。**
func followUpward(ctx context.Context, userID int64, syncID string) (*EngineProfileReferences, error) {
	refs, rows, err := referencesOf(ctx, userID, syncID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		doc, ok := parseBackendDoc(row.Payload)
		if !ok {
			continue
		}
		switch row.Kind {
		case sync_entity.KindAgent:
			engine := map[string]json.RawMessage{}
			if err := json.Unmarshal(doc[keyAgentEngine], &engine); err != nil {
				return nil, err
			}
			delete(engine, keyAgentEngineProfile)
			raw, err := json.Marshal(engine)
			if err != nil {
				return nil, err
			}
			doc[keyAgentEngine] = raw
		case sync_entity.KindDepartment:
			doc[keyDepartmentEngineName] = json.RawMessage(`""`)
		}
		if row.Payload, err = doc.encode(); err != nil {
			return nil, err
		}
		if err := workspace_svc.WriteOrgRow(ctx, userID, row); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

func agentEngineProfile(payload string) string {
	var p struct {
		Engine *struct {
			EngineProfileSyncID string `json:"engine_profile_sync_id"`
		} `json:"engine"`
	}
	if json.Unmarshal([]byte(payload), &p) != nil || p.Engine == nil {
		return ""
	}
	return p.Engine.EngineProfileSyncID
}

func departmentEngineProfile(payload string) string {
	var p struct {
		DefaultEngineProfileSyncID string `json:"default_engine_profile_sync_id"`
	}
	if json.Unmarshal([]byte(payload), &p) != nil {
		return ""
	}
	return p.DefaultEngineProfileSyncID
}

func payloadName(payload string) string {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal([]byte(payload), &p)
	return p.Name
}

// accountDefaultOf 交回 rows 里带账号默认标记的那一份存活配置；没有时 nil。
func accountDefaultOf(rows []*sync_entity.SyncObject) *sync_entity.SyncObject {
	for _, row := range rows {
		if row.IsDeleted() || row.Kind != profileKind() {
			continue
		}
		if doc, ok := parseBackendDoc(row.Payload); ok && doc.accountDefault() {
			return row
		}
	}
	return nil
}

// newProfileDoc 是新建引擎配置的起点：契约 EngineProfilePayload 零值编码出的键集（config 为
// {}、account_default 缺席），与桌面端写出的一致。
func newProfileDoc() backendDoc {
	raw, err := json.Marshal(syncwire.EngineProfilePayload{})
	if err != nil {
		panic(err) // 零值结构体的编码不会失败
	}
	doc, _ := parseBackendDoc(string(raw))
	return doc
}

// applyProfile 按请求涉及的键改（类型除外）；字符串去掉首尾空白，与桌面端 applyEngineSettings 同。
func applyProfile(doc backendDoc, in EngineProfileWriteInput) {
	doc.setString("name", trimmed(in.Name))
	doc.setString("provider_key", trimmed(in.ProviderKey))
	doc.setString("model_key", trimmed(in.ModelKey))
	doc.setString("env_json", trimmed(in.EnvJSON))
	doc.setString("reasoning_effort", trimmed(in.ReasoningEffort))
	if len(in.Config) > 0 {
		doc["config"] = in.Config
	}
}

// validateProfile 是引擎配置的保存校验：有类型、不是 builtin（浏览器没有执行落点，与后端
// 同一条）、有名称，config 过桌面端同一套规范化（OpenClaw 网关地址等）。
func validateProfile(ctx context.Context, doc backendDoc) error {
	typ := doc.str("type")
	if typ == "builtin" {
		return i18n.NewError(ctx, code.EngineBuiltinForbidden)
	}
	if strings.TrimSpace(typ) == "" || strings.TrimSpace(doc.str("name")) == "" {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return doc.normalizeConfig(ctx)
}

func profileView(syncID string, doc backendDoc) EngineProfileView {
	return EngineProfileView{
		SyncID: syncID, Name: doc.str("name"), Type: doc.str("type"),
		ProviderKey: doc.str("provider_key"), ModelKey: doc.str("model_key"),
		EnvJSON: doc.str("env_json"), ReasoningEffort: doc.str("reasoning_effort"),
		Config: doc.config(), AccountDefault: doc.accountDefault(),
	}
}

// accountDefault 读账号默认标记；缺席或不是布尔都读作 false。
func (d backendDoc) accountDefault() bool {
	var v bool
	_ = json.Unmarshal(d[keyAccountDefault], &v)
	return v
}

func trimmed(v *string) *string {
	if v == nil {
		return nil
	}
	out := strings.TrimSpace(*v)
	return &out
}
