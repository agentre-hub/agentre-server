// Package model_catalog_svc 维护模型资料（官方价与上下文长度，规格 2026-12-22-token-usage
// 「管理后台 · 模型」）：随程序自带的初始资料叠上管理员的调整，得到一张表；计价、上下文
// 长度查询、下发给桌面端与 agentred、管理后台都用它。
//
// 模型名整理、系列匹配、取价与校验一律调用 usagekit，这里只决定「表里有什么」。
package model_catalog_svc

import (
	"context"
	"errors"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

//go:generate mockgen -source model_catalog.go -destination mock_model_catalog_svc/mock_model_catalog.go

// ModelCatalogSvc 是模型资料服务。
type ModelCatalogSvc interface {
	// Current 交出当前的整张表，供计价与查上下文长度。它在本进程里缓存，任何副本上的
	// 保存 10 秒内可见；交出的内容是共享的，调用方只读，要加自定义价就在自己那份副本上
	// 设置 Custom。
	Current(ctx context.Context) (usagekit.Catalog, error)
	// Read 是下发给桌面端与 agentred 的那一份；revision 与当前一致时只答「没变」。
	Read(ctx context.Context, revision string) (*syncwire.ModelCatalog, error)

	// 以下只给管理后台用，每次都直接读库：保存之后换一个副本刷新也看得到。

	// List 列出整张表；query 按名称或厂商筛选，是完整模型名时另列出它符合的系列，并在
	// Match 里说明价格与上下文长度各取自哪一行。
	List(ctx context.Context, query string) (*List, error)
	// PreviewName 检查一个准备添加的名称：合不合法、是否已存在，系列还列出表里符合它的模型。
	PreviewName(ctx context.Context, name string) (*NamePreview, error)

	// 写操作。DryRun 时只做同样的校验与推算，不写库也不记审计：界面靠它在保存前说清
	// 「会从哪天起重算账单」与受影响的模型。

	Add(ctx context.Context, actor Actor, in AddInput) (*Change, error)
	Reprice(ctx context.Context, actor Actor, in RepriceInput) (*Change, error)
	Correct(ctx context.Context, actor Actor, in CorrectInput) (*Change, error)
	DeletePrice(ctx context.Context, actor Actor, in DeletePriceInput) (*Change, error)
	SetContext(ctx context.Context, actor Actor, in ContextInput) (*Change, error)
	Restore(ctx context.Context, actor Actor, in Target) (*Change, error)
	Delete(ctx context.Context, actor Actor, in Target) (*Change, error)
}

var defaultModelCatalog = New(audit_svc.Audit())

// ModelCatalog 是服务单例。
func ModelCatalog() ModelCatalogSvc { return defaultModelCatalog }

// SetDefault 换掉默认实现，供测试注入。
func SetDefault(s ModelCatalogSvc) { defaultModelCatalog = s }

// Actor 是操作者，原样抄进审计记录。
type Actor struct {
	ID    int64
	Name  string
	Email string
	IP    string
}

// PriceState 是一条价格在今天的状态。
type PriceState string

// 价格状态。
const (
	PricePending PriceState = "pending"
	PriceCurrent PriceState = "current"
	PricePast    PriceState = "past"
)

// PriceRecord 是一项的一条价格记录。
type PriceRecord struct {
	usagekit.DatedPrice
	State PriceState
}

// ContextFact 是上下文长度与它的出处；Length 为 0 表示不知道。
type ContextFact struct {
	Length    int
	SourceURL string
	CheckedOn string
}

// Entry 是表里的一项。
type Entry struct {
	Name   string
	Series bool
	Vendor string
	// HasBuiltin 为真时「丢弃调整」叫恢复内置，否则叫删除。
	HasBuiltin bool
	// PriceAdjusted 与 ContextAdjusted 各自说明这一半是不是后台改过的。
	PriceAdjusted   bool
	ContextAdjusted bool
	Context         ContextFact
	// Prices 按生效日期从新到旧。
	Prices []PriceRecord
	// Version 是并发保存的凭据：写操作原样带回，对不上就是别人先保存了。不透明。
	Version string
}

// List 是一次列表的结果。
type List struct {
	// Today 是 server 时区的今天（YYYY-MM-DD），与活跃统计同一套日界。
	Today   string
	Entries []Entry
	Match   *Match
}

// Match 说明一个完整模型名的价格与上下文长度各取自哪一行，哪一样没有就是 nil。
type Match struct {
	Price   *PriceMatch
	Context *ContextMatch
}

// PriceMatch 是今天取到的价格来自哪一行的哪一条。
type PriceMatch struct {
	Entry         string
	Series        bool
	EffectiveFrom string
}

// ContextMatch 是上下文长度的来源；Entry 为空表示来自名字里的 [1m] 标记。
type ContextMatch struct {
	Entry  string
	Series bool
	Length int
}

// NamePreview 是准备添加的一个名称的检查结果。
type NamePreview struct {
	// Name 是整理后、真正会存下来的写法。
	Name   string
	Series bool
	// Existing 是已经占用这个名称的那一项，空串表示可以添加。
	Existing string
	// Models 是系列会覆盖到的、表里已有的模型。
	Models []SeriesModel
}

// SeriesModel 是一个系列覆盖到的模型。Own* 表示它有自己的价格 / 上下文长度；Uses* 表示
// 加上这个系列后会用系列的那一份——自己没有、又被更具体的系列管着时两者都为假。
type SeriesModel struct {
	Name        string
	Vendor      string
	OwnPrice    bool
	OwnContext  bool
	UsesPrice   bool
	UsesContext bool
}

// PriceInput 是一条价格的表单。
type PriceInput struct {
	EffectiveFrom string
	Cells         usagekit.PriceDraft
	SourceURL     string
}

// AddInput 添加一项：Price.Cells 全空表示只填上下文长度。来源网址只有一个，两样共用。
type AddInput struct {
	Name          string
	Vendor        string
	ContextLength *float64
	Price         PriceInput
	DryRun        bool
}

// Target 指明要改的那一项与打开表单时看到的版本。
type Target struct {
	Name    string
	Version string
	DryRun  bool
}

// RepriceInput 新增一条今天或将来生效的价格。
type RepriceInput struct {
	Target
	Price PriceInput
}

// CorrectInput 修改 EffectiveFrom 那天生效的一条，Price.EffectiveFrom 是新的生效日期。
type CorrectInput struct {
	Target
	EffectiveFrom string
	Price         PriceInput
}

// DeletePriceInput 删除一条尚未生效的价格。
type DeletePriceInput struct {
	Target
	EffectiveFrom string
}

// ContextInput 改上下文长度；ContextLength 为 nil 表示不知道，来源随之清空。
type ContextInput struct {
	Target
	ContextLength *float64
	SourceURL     string
}

// Change 是一次写操作（或它的预演）的结果。
type Change struct {
	// Entry 是改完之后的那一项；已经不在表里时为 nil。预演时 Version 仍是当前的。
	Entry *Entry
	// RecalculateFrom 是旧账从哪天起会重算（YYYY-MM-DD），空串表示不改变旧账。
	RecalculateFrom string
	// RecalculatesEarlier 表示早于那一天的用量也会变：一条都还没生效的日子按最早的一条计价，
	// 而这次换掉了最早的一条。只在 RecalculateFrom 非空时为真。
	RecalculatesEarlier bool
	// Affected 是删除一项后换了取值来源的模型，其它操作为空。
	Affected []AffectedModel
}

// AffectedModel 是删除一项后受影响的一个模型。PriceEntry / ContextEntry 是删除之后改由
// 哪一行提供，空串表示未定价 / 不知道。
type AffectedModel struct {
	Name           string
	PriceChanges   bool
	PriceEntry     string
	ContextChanges bool
	ContextEntry   string
}

// 除 usagekit 的字段之外，表单上还会出错的字段。
const (
	FieldVendor        usagekit.Field = "vendor"
	FieldEffectiveFrom usagekit.Field = "effectiveFrom"
	FieldSourceURL     usagekit.Field = "sourceUrl"
	// FieldPriceDate 指明要删哪一条，不是表单里的新生效日期。
	FieldPriceDate usagekit.Field = "priceDate"
)

// 除 usagekit 的原因码之外的校验原因。
const (
	ReasonTooLong        usagekit.Reason = "too_long"
	ReasonInvalidURL     usagekit.Reason = "invalid_url"
	ReasonInvalidDate    usagekit.Reason = "invalid_date"
	ReasonBeforeToday    usagekit.Reason = "before_today"
	ReasonDuplicateDate  usagekit.Reason = "duplicate_date"
	ReasonNothingToStore usagekit.Reason = "price_or_context_required"
	ReasonAlreadyActive  usagekit.Reason = "already_effective"
)

// InvalidError 是表单里全部不合法的字段。
type InvalidError struct{ Fields []usagekit.FieldError }

func (e *InvalidError) Error() string { return "model catalog: invalid input" }

// NameTakenError 表示要添加的名称已经存在，Name 是已有的那一项。
type NameTakenError struct{ Name string }

func (e *NameTakenError) Error() string { return "model catalog: name taken by " + e.Name }

// PriceExistsError 表示同一项在同一天已有价格，应当更正它而不是再调一次价。
type PriceExistsError struct{ EffectiveFrom string }

func (e *PriceExistsError) Error() string {
	return "model catalog: a price already takes effect on " + e.EffectiveFrom
}

// ErrConflict 表示这一项在打开表单之后被别人改过，要刷新再改。
var ErrConflict = errors.New("model catalog: entry changed since it was read")
