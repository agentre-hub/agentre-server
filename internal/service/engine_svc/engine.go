// Package engine_svc 管理账号级 LLM 供应商、引擎配置、每设备 CLI 路径与供应商租约。
package engine_svc

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

type Model struct {
	ModelKey      string `json:"model_key"`
	ModelID       string `json:"model_id"`
	Name          string `json:"name"`
	Enabled       bool   `json:"enabled"`
	ContextWindow *int64 `json:"context_window,omitempty"`
	MaxOutput     *int64 `json:"max_output,omitempty"`
	TextOnly      bool   `json:"text_only"`
	// CatalogContextWindow 只读：模型资料里这个模型的长度（0 = 不知道），见 addCatalogContext。
	CatalogContextWindow int64 `json:"catalog_context_window,omitempty"`
}

type ProviderView struct {
	ProviderKey     string  `json:"provider_key"`
	Name            string  `json:"name"`
	Type            string  `json:"type"`
	BaseURL         string  `json:"base_url"`
	MaskedTail      string  `json:"masked_tail"`
	DefaultModelKey string  `json:"default_model_key"`
	Enabled         bool    `json:"enabled"`
	Models          []Model `json:"models"`
	// Reach 是「谁能连到」，原样取自载荷。
	Reach syncwire.LLMProviderReach `json:"reach"`
}

type ProviderWriteInput struct {
	UserID          int64
	ProviderKey     string
	Name            *string
	Type            *string
	BaseURL         *string
	APIKey          *string
	DefaultModelKey *string
	Models          *[]Model
	Enabled         *bool
	// Reach nil = 不改存着的「谁能连到」。
	Reach *syncwire.LLMProviderReach
}

type EngineSvc interface {
	ListProviders(context.Context, int64) ([]ProviderView, error)
	CreateProvider(context.Context, ProviderWriteInput) (*ProviderView, error)
	UpdateProvider(context.Context, ProviderWriteInput) (*ProviderView, error)
	DeleteProvider(context.Context, int64, string) error
	CreateProviderModel(context.Context, ModelWriteInput) (*ProviderView, error)
	UpdateProviderModel(context.Context, ModelWriteInput) (*ProviderView, error)
	DeleteProviderModel(ctx context.Context, userID int64, providerKey, modelKey string) (*ProviderView, error)
	Snapshot(context.Context, int64, string) (*syncwire.EngineSnapshot, error)
}

type engineSvc struct{ now func() int64 }

func New() EngineSvc { return &engineSvc{now: func() int64 { return time.Now().UnixMilli() }} }

var defaultSvc EngineSvc = New()

func Default() EngineSvc     { return defaultSvc }
func SetDefault(s EngineSvc) { defaultSvc = s }

// 三种载荷的形状归共享契约 syncwire（ProjectPayload 那一族的同一批）：这一侧
// **只消费，不再自己声明一遍**。
//
// 写路径不解进结构体再整体 re-marshal：sync_objects 是整行 last-write-wins，结构体
// 没声明的键每一次控制台编辑都会被静默抹掉。供应商、单个模型与引擎配置都按 JSON
// 键合并（providerDoc / modelDoc / engineProfileDoc），存着的其它键原样保留。
//
// 模型行是唯一一处还要转换的：契约的 LLMProviderModel 用 int（0 = 未知，带
// omitempty），engine_svc 对外的 Model 用 *int64（REST 那一层 internal/api/engine.Model
// 就是这个形状）。见 contractModels / viewModels。

func (s *engineSvc) ListProviders(ctx context.Context, userID int64) ([]ProviderView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{sync_entity.KindLLMProvider})
	if err != nil {
		return nil, err
	}
	out := make([]ProviderView, 0, len(rows))
	for _, row := range rows {
		p, ok, err := decodeOpenedProvider(ctx, userID, row)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, browserProvider(row.SyncID, p))
		}
	}
	views := make([]*ProviderView, len(out))
	for i := range out {
		views[i] = &out[i]
	}
	addCatalogContext(ctx, views...)
	return out, nil
}

func (s *engineSvc) CreateProvider(ctx context.Context, in ProviderWriteInput) (*ProviderView, error) {
	// 新建时不接受「要求启用」，能不能启用由默认模型决定（见下）；判在这里，哪条入口都绕不过去。
	if in.Enabled != nil && *in.Enabled {
		return nil, i18n.NewError(ctx, code.EngineProviderEnabledOnCreate)
	}
	if err := validateProviderReach(ctx, in.UserID, in.Reach); err != nil {
		return nil, err
	}
	doc := newProviderDoc()
	doc.apply(in)
	// 不带 enabled 时，默认模型在这次请求里且已启用才启用（与桌面端相同），否则停用。
	if in.Enabled == nil {
		enabled := enabledByDefaultModel(in.Models, doc.str("default_model_key"))
		doc.setBool("enabled", &enabled)
	}
	if !validProviderDoc(doc) || strings.TrimSpace(doc.str("api_key")) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	plain, err := doc.encode()
	if err != nil {
		return nil, err
	}
	key := orgwrite.NewSyncID(s.now())
	// 加密在写入事务之外：没配密钥时一个号都不取、一行都不写。
	payload, err := sealProviderPayload(ctx, in.UserID, key, plain)
	if err != nil {
		return nil, err
	}
	row := &sync_entity.SyncObject{UserID: in.UserID, Kind: sync_entity.KindLLMProvider, SyncID: key, Createtime: s.now(), Payload: payload}
	if err := orgwrite.SaveRow(ctx, in.UserID, row); err != nil {
		return nil, err
	}
	out := doc.view(key)
	addCatalogContext(ctx, &out)
	return &out, nil
}

// UpdateProvider 只改请求涉及的载荷键：与 UpdateEngineProfile 同一套道理（问题 6）——存着的
// 其它键（含服务端不认识的键）原样保留，models 数组同理，不带 Models 就不重编那个
// 键，数组元素里服务端不认识的键跟着活下来。读、合并、写在同一个事务里并锁住该行
// （writeLockedProvider，问题 7）。
//
// 改了 key 或端点时，已经发给 agentred 的租约随之作废（ProviderLeaseRevocation），吊销在
// 写入提交之后发出。
func (s *engineSvc) UpdateProvider(ctx context.Context, in ProviderWriteInput) (*ProviderView, error) {
	if err := validateProviderReach(ctx, in.UserID, in.Reach); err != nil {
		return nil, err
	}
	var view ProviderView
	var before, after syncwire.LLMProviderPayload
	if _, err := writeLockedProvider(ctx, in.UserID, in.ProviderKey, func(ctx context.Context, row *sync_entity.SyncObject) error {
		before, _ = decodeProvider(row)
		doc, ok := parseProviderDoc(row.Payload)
		if !ok {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		doc.apply(in)
		if !validProviderDoc(doc) {
			return i18n.NewError(ctx, code.InvalidParameter)
		}
		payload, err := doc.encode()
		if err != nil {
			return err
		}
		row.Payload = payload
		after, _ = decodeProvider(row)
		view = doc.view(row.SyncID)
		return nil
	}); err != nil {
		return nil, err
	}
	revokeProviderLeasesAfterCommit(ctx, in.UserID, in.ProviderKey, &before, &after)
	addCatalogContext(ctx, &view)
	return &view, nil
}

func (s *engineSvc) DeleteProvider(ctx context.Context, userID int64, key string) error {
	// 删除只落墓碑，用不着明文：不走 writeLockedProvider 的解开 / 加密，存着的密文原样
	// 留在墓碑里——配置里的密钥打不开它时也删得掉。
	_, err := writeLockedRow(ctx, userID, key, sync_entity.KindLLMProvider, code.EngineProviderNotFound, func(_ context.Context, row *sync_entity.SyncObject) error {
		row.DeletedAt = s.now()
		return nil
	})
	if err != nil {
		return err
	}
	// 供应商没了，账号下每一台 agentred 手里的这份租约都作废。
	revokeProviderLeasesAfterCommit(ctx, userID, key, &syncwire.LLMProviderPayload{}, nil)
	return nil
}

// revokeProviderLeasesAfterCommit 按 ProviderLeaseRevocation 的判据发吊销，时机在写入提交
// 之后：在 agrctl 的外层批次里时等那一批提交，回滚就不发（orgwrite.AfterCommit）。
func revokeProviderLeasesAfterCommit(ctx context.Context, userID int64, providerKey string, before, after *syncwire.LLMProviderPayload) {
	devices, revoke := ProviderLeaseRevocation(before, after)
	if !revoke {
		return
	}
	orgwrite.AfterCommit(ctx, func(ctx context.Context) {
		accountchan_svc.RevokeLeasesBestEffort(ctx, userID, devices, []string{providerKey})
	})
}

// writeLockedProvider 是供应商改写共用的那一段，规矩见 writeLockedRow：
// 读、改、写同在一个事务里，读带行锁（问题 7），单模型端点（provider_model.go）也
// 走这一条骨架，只是 mutate 改的是 models 数组里的一个元素。
//
// mutate 看到的 row.Payload 是解开的明文形态，写回之前再用当前密钥整体加密（换一个
// nonce）。解不开就整体失败、不落库。
func writeLockedProvider(
	ctx context.Context, userID int64, key string,
	mutate func(ctx context.Context, row *sync_entity.SyncObject) error,
) (*sync_entity.SyncObject, error) {
	return writeLockedRow(ctx, userID, key, sync_entity.KindLLMProvider, code.EngineProviderNotFound,
		func(ctx context.Context, row *sync_entity.SyncObject) error {
			plain, err := openProviderPayload(ctx, userID, row)
			if err != nil {
				return err
			}
			row.Payload = plain
			if err := mutate(ctx, row); err != nil {
				return err
			}
			sealed, err := sealProviderPayload(ctx, userID, row.SyncID, row.Payload)
			if err != nil {
				return err
			}
			row.Payload = sealed
			return nil
		})
}

// writeLockedRow 是账号级引擎对象改/删共用的骨架：读、改、写同在一个事务里，读带
// 行锁（FindForUpdate），提交之后广播。
//
// 读在事务外时，设备在读与写之间推上来的那一版会被旧副本整行覆盖——orgwrite.WriteRow 取到
// 的版本号更大，落库照样成立（规格 backend-config-sync 问题 7）。mutate 返回错误即
// 整体回滚、不烧版本号、不广播。
func writeLockedRow(
	ctx context.Context, userID int64, id, kind string, notFoundCode int,
	mutate func(ctx context.Context, row *sync_entity.SyncObject) error,
) (*sync_entity.SyncObject, error) {
	var locked *sync_entity.SyncObject
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		row, err := sync_repo.SyncObject().FindForUpdate(ctx, userID, id)
		if err != nil {
			return err
		}
		if row == nil || row.IsDeleted() || row.Kind != kind {
			return i18n.NewNotFoundError(ctx, notFoundCode)
		}
		if err := mutate(ctx, row); err != nil {
			return err
		}
		locked = row
		return orgwrite.WriteRow(ctx, userID, row)
	}); err != nil {
		return nil, err
	}
	orgwrite.Broadcast(ctx, userID, locked.Version)
	return locked, nil
}

// Snapshot 交出 agentred 拉的账号引擎子集（共享契约 syncwire.EngineSnapshot）：供应商元数据
// 与「谁能连到」、全部引擎配置、**这台设备**按运行时的 CLI 路径，以及**成员一节**——每名
// 成员生效的引擎配置与它存着的模型 / 力度覆盖（规格 2026-12-10）：只点名引擎配置的一轮
// 据此按「会话 > 成员 > 引擎配置」补齐设置。
//
// 里面**没有 key**（规格 2026-11-25「凭据 › agentred：按需租用」）：key 只经租约按需发放、
// 只放 agentred 的内存。所以这里读供应商载荷时不解开密文——只解出元数据，存着的 api_key
// 从不进内存里的视图。连带的好处是快照不依赖加密密钥：没配、或配的密钥打不开存着的密文，
// 设备照样拿得到引擎配置。
//
// 坏载荷与墓碑直接跳过，不泄也不 panic。ListByKinds 已在 SQL 里排除墓碑，这里再判一次
// IsDeleted 是防御性的。
func (s *engineSvc) Snapshot(ctx context.Context, userID int64, fingerprint string) (*syncwire.EngineSnapshot, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{
		sync_entity.KindLLMProvider, syncwire.KindEngineProfile, syncwire.KindDeviceCLIPath,
		// 成员一节：成员行与解析生效引擎配置要的部门行。
		sync_entity.KindAgent, sync_entity.KindDepartment,
		// 插件一节：账号下全部同步插件（启用与停用都在，不含密钥值；仅此设备插件本就不进同步）。
		sync_entity.KindPlugin,
	})
	if err != nil {
		return nil, err
	}
	engines := sync_entity.BuildAccountEngines(rows)
	out := &syncwire.EngineSnapshot{
		Providers:      []syncwire.SnapshotProvider{},
		EngineProfiles: []syncwire.SnapshotEngineProfile{},
		CLIPaths:       []syncwire.SnapshotCLIPath{},
		Members:        []syncwire.SnapshotMember{},
		Plugins:        []syncwire.SnapshotPlugin{},
	}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case sync_entity.KindLLMProvider:
			if p, ok := decodeProvider(row); ok {
				out.Providers = append(out.Providers, snapshotProvider(row.SyncID, p))
			}
		case syncwire.KindEngineProfile:
			var p syncwire.EngineProfilePayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				out.EngineProfiles = append(out.EngineProfiles, syncwire.SnapshotEngineProfile{SyncID: row.SyncID, EngineProfilePayload: p})
			}
		case syncwire.KindDeviceCLIPath:
			if row.AgentredFingerprint != fingerprint || row.ScopeSyncID == "" {
				continue
			}
			var p syncwire.DeviceCLIPathPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				out.CLIPaths = append(out.CLIPaths, syncwire.SnapshotCLIPath{Runtime: row.ScopeSyncID, CLIPath: p.CLIPath})
			}
		case sync_entity.KindAgent:
			var p syncwire.AgentPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			member := syncwire.SnapshotMember{
				SyncID:         row.SyncID,
				Name:           p.Name,
				UIEnabled:      p.UIEnabledOrDefault(),
				MemberOverride: p.Engine.MemberOverride,
			}
			// 生效的引擎配置：成员 › 部门链 › 账号默认，与派发、组织面读侧同一份共享规则。
			if profile := engines.Resolve(dispatch.MemberRefs[string]{
				Profile:    p.Engine.EngineProfileSyncID,
				Department: p.DepartmentSyncID,
			}).Profile; profile != nil {
				member.EngineProfileSyncID = profile.SyncID
			}
			out.Members = append(out.Members, member)
		case sync_entity.KindPlugin:
			var p syncwire.PluginPayload
			if json.Unmarshal([]byte(row.Payload), &p) == nil {
				out.Plugins = append(out.Plugins, syncwire.SnapshotPlugin{SyncID: row.SyncID, PluginPayload: p})
			}
		}
	}
	return out, nil
}

// snapshotProvider 只搬元数据：SnapshotProvider 在类型层就没有装 key 的字段。
func snapshotProvider(key string, p syncwire.LLMProviderPayload) syncwire.SnapshotProvider {
	models := p.Models
	if models == nil {
		models = []syncwire.LLMProviderModel{}
	}
	return syncwire.SnapshotProvider{
		ProviderKey: key, Name: p.Name, Type: p.Type, BaseURL: p.BaseURL,
		DefaultModelKey: p.DefaultModelKey, Models: models, Reach: p.Reach,
	}
}

// requireActiveAccountDevice 判「所选设备在编辑期间被撤销」：指纹在这个账号下查不到，
// 或查到了但不是活跃状态（Device.IsActive 对 nil 接收者也安全），都拒同一个专属码，
// 不静默落一个指向撤销设备的取值。它与「没填设备」的 InvalidParameter 分开，好让浏览器
// 把「请选一台设备」和「该设备已不在账号内」分别提示。
func requireActiveAccountDevice(ctx context.Context, userID int64, fingerprint string) error {
	d, err := device_repo.Device().FindByFingerprint(ctx, userID, fingerprint)
	if err != nil {
		return err
	}
	if !d.IsActive() {
		return i18n.NewError(ctx, code.EngineProfileDeviceNotFound)
	}
	// 只有跑会话的设备（桌面端、agentred）有 CLI 可配：与设备偏好、「谁能连到」同一条判据。
	if !isDispatchDevice(d) {
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	return nil
}
func decodeProvider(row *sync_entity.SyncObject) (syncwire.LLMProviderPayload, bool) {
	var p syncwire.LLMProviderPayload
	return p, json.Unmarshal([]byte(row.Payload), &p) == nil
}
func browserProvider(key string, p syncwire.LLMProviderPayload) ProviderView {
	return ProviderView{ProviderKey: key, Name: p.Name, Type: p.Type, BaseURL: p.BaseURL, MaskedTail: maskedTail(p.APIKey), DefaultModelKey: p.DefaultModelKey, Enabled: p.Enabled, Models: viewModels(p.Models), Reach: p.Reach}
}

// contractModels / viewModels 把模型行在契约与 web view 两种表达之间搬运。
//
// 「未知的上下文窗口」在两边不是同一个写法：契约是 0（带 omitempty，因此在载荷里
// 缺席，桌面端逐字这么写），view 是 nil（REST 响应里同样是键缺席）。两边各自的
// 「缺席」都表达同一件事，所以这里显式互转，不靠隐式零值糊过去。
func contractModels(models []Model) []syncwire.LLMProviderModel {
	out := make([]syncwire.LLMProviderModel, len(models))
	for i, m := range models {
		out[i] = syncwire.LLMProviderModel{
			ModelKey: m.ModelKey, ModelID: m.ModelID, Name: m.Name, Enabled: m.Enabled,
			ContextWindow: intOrZero(m.ContextWindow), MaxOutput: intOrZero(m.MaxOutput),
			TextOnly: m.TextOnly,
		}
	}
	return out
}

func viewModels(models []syncwire.LLMProviderModel) []Model {
	out := make([]Model, len(models))
	for i, m := range models {
		out[i] = Model{
			ModelKey: m.ModelKey, ModelID: m.ModelID, Name: m.Name, Enabled: m.Enabled,
			ContextWindow: int64OrNil(m.ContextWindow), MaxOutput: int64OrNil(m.MaxOutput),
			TextOnly: m.TextOnly,
		}
	}
	return out
}

func intOrZero(v *int64) int {
	if v == nil {
		return 0
	}
	return int(*v)
}

func int64OrNil(v int) *int64 {
	if v == 0 {
		return nil
	}
	n := int64(v)
	return &n
}

func maskedTail(key string) string {
	r := []rune(key)
	if len(r) <= 4 {
		return key
	}
	return string(r[len(r)-4:])
}
