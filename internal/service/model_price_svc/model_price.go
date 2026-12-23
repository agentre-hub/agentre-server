// Package model_price_svc 是控制台对账号自定义单价的读写（规格 2026-12-22-token-usage
// 「单价」）。单价是账号同步数据的一种（kind=model_price），控制台直写 sync_objects，与设备
// 上行同一张表、同一个账号级版本序列；校验归 sync_entity，匹配与取价归 usagekit。
package model_price_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/orgwrite"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

//go:generate mockgen -source model_price.go -destination mock_model_price_svc/mock_model_price.go

// ReasonDuplicate 是新写的系列与这家供应商已有的一条相同，和 usagekit 的原因码一起用。
const ReasonDuplicate usagekit.Reason = "duplicate"

// ModelPriceSvc 是账号的自定义单价。
type ModelPriceSvc interface {
	// CustomPrices 交出账号的全部自定义单价，给 usagekit.Catalog.Custom 用。
	CustomPrices(ctx context.Context, userID int64) ([]usagekit.CustomPrice, error)
	// List 是「单价」视图：按供应商分组，取价与归属都已算好。
	List(ctx context.Context, userID int64) ([]PriceGroup, error)
	// PreviewSeries 说明一个还没保存的系列写法会管到哪些模型，或者为什么不能用。
	PreviewSeries(ctx context.Context, in PreviewInput) (*SeriesPreview, error)
	// Save 保存一条单价：同一个键上已有就改那一行。不合法时返回 *usagekit.FieldError。
	Save(ctx context.Context, in SaveInput) error
	// Clear 清除一条单价（恢复官方价）；本来就没有时什么都不做。
	Clear(ctx context.Context, userID int64, providerKey, name string) error
}

// SaveInput 是要保存的一条单价。UserID 来自鉴权。
type SaveInput struct {
	UserID int64
	// ProviderKey 空串 = 未绑定供应商。
	ProviderKey string
	// Name 是完整模型名，或带 * 的系列。
	Name  string
	Price usagekit.PriceDraft
	// Add 表示新写了一个系列：这家供应商已有相同的一条时拒绝，而不是改掉那一条。
	Add bool
}

type modelPriceSvc struct{ now func() time.Time }

var defaultSvc ModelPriceSvc = &modelPriceSvc{now: time.Now}

// ModelPrice 取默认服务。
func ModelPrice() ModelPriceSvc { return defaultSvc }

// SetDefault 换掉默认实现；controller 与路由测试用它注入桩。
func SetDefault(s ModelPriceSvc) { defaultSvc = s }

func (s *modelPriceSvc) CustomPrices(ctx context.Context, userID int64) ([]usagekit.CustomPrice, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{syncwire.KindModelPrice})
	if err != nil {
		return nil, err
	}
	return customPrices(ctx, userID, rows), nil
}

// customPrices 读出 rows 里的单价，按供应商、名字排序。
func customPrices(ctx context.Context, userID int64, rows []*sync_entity.SyncObject) []usagekit.CustomPrice {
	out := make([]usagekit.CustomPrice, 0, len(rows))
	for _, row := range rows {
		if row.Kind != syncwire.KindModelPrice {
			continue
		}
		price, err := sync_entity.ParseModelPrice([]byte(row.Payload))
		if err != nil {
			// 两条写入路径都先校验过，读到这样的一行说明库里的数据坏了。
			logger.Ctx(ctx).Warn("model_price_svc: stored price ignored",
				zap.Int64("userId", userID), zap.String("syncId", row.SyncID), zap.Error(err))
			continue
		}
		out = append(out, price)
	}
	slices.SortFunc(out, func(a, b usagekit.CustomPrice) int {
		return cmp.Or(cmp.Compare(a.ProviderKey, b.ProviderKey), cmp.Compare(a.Name, b.Name))
	})
	return out
}

func (s *modelPriceSvc) Save(ctx context.Context, in SaveInput) error {
	price, err := sync_entity.NewModelPrice(in.ProviderKey, in.Name, in.Price)
	if err != nil {
		return err
	}
	return s.write(ctx, in.UserID, price.ProviderKey, price.Name, func(row *sync_entity.SyncObject) (*sync_entity.SyncObject, error) {
		if row == nil {
			now := s.now().UnixMilli()
			row = &sync_entity.SyncObject{
				UserID: in.UserID, Kind: syncwire.KindModelPrice, SyncID: orgwrite.NewSyncID(now), Createtime: now,
				ScopeSyncID: sync_entity.ModelPriceKey(price.ProviderKey, price.Name),
			}
		} else if in.Add {
			return nil, &usagekit.FieldError{Field: usagekit.FieldName, Reason: ReasonDuplicate}
		}
		var err error
		row.Payload, err = pricePayload(row.Payload, price)
		return row, err
	})
}

func (s *modelPriceSvc) Clear(ctx context.Context, userID int64, providerKey, name string) error {
	return s.write(ctx, userID, providerKey, name, func(row *sync_entity.SyncObject) (*sync_entity.SyncObject, error) {
		if row != nil {
			row.DeletedAt = s.now().UnixMilli()
		}
		return row, nil
	})
}

// write 是保存与清除共用的直写：锁住账号序列后取这个键上存活的那一行交给 change（没有时
// 是 nil），落下它交回的那一行（nil = 不写），提交后广播。
func (s *modelPriceSvc) write(
	ctx context.Context, userID int64, providerKey, name string,
	change func(*sync_entity.SyncObject) (*sync_entity.SyncObject, error),
) error {
	key := sync_repo.NaturalKey{Kind: syncwire.KindModelPrice, ScopeSyncID: sync_entity.ModelPriceKey(providerKey, name)}
	var saved *sync_entity.SyncObject
	if err := orgwrite.WithTx(ctx, userID, func(ctx context.Context) error {
		live, err := sync_repo.SyncObject().FindLiveByNaturalKeys(ctx, userID, []sync_repo.NaturalKey{key})
		if err != nil {
			return err
		}
		if saved, err = change(live[key]); err != nil || saved == nil {
			return err
		}
		return orgwrite.WriteRow(ctx, userID, saved)
	}); err != nil {
		return err
	}
	if saved != nil {
		orgwrite.Broadcast(ctx, userID, saved.Version)
	}
	return nil
}

// pricePayload 把一条单价写进正文：没填的缓存格不留键（按输入价计），本版本不认识的键原样
// 保留。
func pricePayload(stored string, price usagekit.CustomPrice) (string, error) {
	doc := map[string]any{}
	if stored != "" {
		dec := json.NewDecoder(strings.NewReader(stored))
		dec.UseNumber() // 不认识的键里的大整数不能经浮点数走样
		if err := dec.Decode(&doc); err != nil {
			return "", err
		}
	}
	doc["provider_key"], doc["name"] = price.ProviderKey, price.Name
	doc["input"], doc["output"] = price.Price.Input, price.Price.Output
	for key, rate := range map[string]*usagekit.Rate{
		"cache_read":     price.Price.CacheRead,
		"cache_write_5m": price.Price.CacheWrite5m,
		"cache_write_1h": price.Price.CacheWrite1h,
	} {
		if rate == nil {
			delete(doc, key)
			continue
		}
		doc[key] = *rate
	}
	out, err := json.Marshal(doc)
	return string(out), err
}
