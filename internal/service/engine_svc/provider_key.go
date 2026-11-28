package engine_svc

import (
	"context"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 供应商 key 的应用层加密（规格 2026-11-25「凭据 › server」）在这一层是两道边界：
// 读出一行 llm_provider 时解开（openProviderPayload），写回之前加密
// （sealProviderPayload）。中间的一切——providerDoc 的键合并、掩码尾四位、掩码占位符
// 的识别——都只见明文，与加密之前一字不差。密文绑定在（账号, 供应商同步标识）上。

// ProviderKeySource 交出账号下某个供应商存着的 key 明文。server 上只有两处正当需要
// 明文：账号同步把 key 交给桌面端（sync_svc），以及向 agentred 发放的租约——后者从这里取。
// 它不在 EngineSvc 里：浏览器与 agrctl 走的那些端点永远不该够得着明文。
type ProviderKeySource interface {
	// ProviderAPIKey 交出存活供应商的 key 明文（没填 key 时是空串）。查不到、已删除或
	// 不是供应商时报 EngineProviderNotFound；配置里的密钥打不开时报
	// providerkey.ErrUnopenable，没配密钥时报 providerkey.ErrNotConfigured。
	ProviderAPIKey(ctx context.Context, userID int64, providerKey string) (string, error)
}

// NewProviderKeySource 构造 ProviderKeySource，读的是 providerkey.Default() 那把密钥。
func NewProviderKeySource() ProviderKeySource { return New().(*engineSvc) }

var _ ProviderKeySource = (*engineSvc)(nil)

func (s *engineSvc) ProviderAPIKey(ctx context.Context, userID int64, providerKey string) (string, error) {
	p, err := openedProvider(ctx, userID, providerKey)
	if err != nil {
		return "", err
	}
	return p.APIKey, nil
}

// openedProvider 读出账号下一个存活供应商的明文载荷（ProviderAPIKey 与租约共用）。查不到、
// 已删除或不是供应商时报 EngineProviderNotFound。
func openedProvider(ctx context.Context, userID int64, providerKey string) (syncwire.LLMProviderPayload, error) {
	row, err := sync_repo.SyncObject().Find(ctx, userID, providerKey)
	if err != nil {
		return syncwire.LLMProviderPayload{}, err
	}
	if row == nil || row.IsDeleted() || row.Kind != sync_entity.KindLLMProvider {
		return syncwire.LLMProviderPayload{}, i18n.NewNotFoundError(ctx, code.EngineProviderNotFound)
	}
	p, ok, err := decodeOpenedProvider(ctx, userID, row)
	if err != nil {
		return syncwire.LLMProviderPayload{}, err
	}
	if !ok {
		return syncwire.LLMProviderPayload{}, i18n.NewError(ctx, code.InvalidParameter)
	}
	return p, nil
}

func providerRef(userID int64, providerKey string) providerkey.Ref {
	return providerkey.Ref{UserID: userID, SyncID: providerKey}
}

// openProviderPayload 交回这一行载荷的明文形态。迁移之前的明文原样交回。打不开时如实
// 报错（不拿密文冒充 key），日志里只有账号与同步标识。
func openProviderPayload(ctx context.Context, userID int64, row *sync_entity.SyncObject) (string, error) {
	out, err := providerkey.OpenPayload(providerkey.Default(), providerRef(userID, row.SyncID), row.Payload)
	if err != nil {
		logger.Ctx(ctx).Error("engine_svc.openProviderPayload: provider api key cannot be opened",
			zap.Int64("userId", userID), zap.String("syncId", row.SyncID), zap.Error(err))
		return "", err
	}
	return out, nil
}

// sealProviderPayload 把明文形态的载荷加密成落库形态。没配密钥时报
// providerkey.ErrNotConfigured——从不退回明文存储。
func sealProviderPayload(ctx context.Context, userID int64, providerKey, payload string) (string, error) {
	out, err := providerkey.SealPayload(providerkey.Default(), providerRef(userID, providerKey), payload)
	if err != nil {
		logger.Ctx(ctx).Error("engine_svc.sealProviderPayload: provider api key not stored",
			zap.Int64("userId", userID), zap.String("syncId", providerKey), zap.Error(err))
		return "", err
	}
	return out, nil
}

// decodeOpenedProvider 解开并解码一行 llm_provider；ok=false 表示载荷不是这个形状。
func decodeOpenedProvider(ctx context.Context, userID int64, row *sync_entity.SyncObject) (syncwire.LLMProviderPayload, bool, error) {
	plain, err := openProviderPayload(ctx, userID, row)
	if err != nil {
		return syncwire.LLMProviderPayload{}, false, err
	}
	opened := *row
	opened.Payload = plain
	p, ok := decodeProvider(&opened)
	return p, ok, nil
}
