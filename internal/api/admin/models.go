package admin

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

// 模型资料的后台接口（规格 2026-12-22-token-usage「管理后台 · 模型」）。
//
// 单价单位是美元 / 百万 token；留空的缓存格是 null，按输入价计。日期一律 YYYY-MM-DD。
// version 不透明：写请求原样带回列表给出的那个值，别人先保存过就答 409。
//
// 写请求都能带 dry_run：只做同样的校验与推算，不写库、不记审计，应答里照样有
// recalculate_from 与 affected_models，供保存前的确认框使用。
//
// 除列表外都是自己写信封的裸处理器：失败时要在 data 里说清哪个字段、哪一项，而 mux 的
// 错误信封没有 data。

const (
	ModelsPath             = "/v1/admin/models"
	ModelNamePreviewPath   = "/v1/admin/models/name-preview"
	ModelRepricePath       = "/v1/admin/models/reprice"
	ModelCorrectPath       = "/v1/admin/models/correct"
	ModelDeletePricePath   = "/v1/admin/models/delete-price"
	ModelChangeContextPath = "/v1/admin/models/context"
	ModelRestorePath       = "/v1/admin/models/restore"
	ModelDeletePath        = "/v1/admin/models/delete"
)

// ModelsRequest 列出模型与系列。Q 按名称或厂商搜索；它是完整模型名时另列出符合的系列。
type ModelsRequest struct {
	mux.Meta `path:"/v1/admin/models" method:"GET"`
	Q        string `form:"q"`
}

// ModelsResponse 是整张表（筛选后），不分页。
type ModelsResponse struct {
	// Today 是 server 时区的今天，调价表单的默认生效日。
	Today  string      `json:"today"`
	Models []ModelItem `json:"models"`
	// Match 只在 Q 是一个查得到的模型名时非空。
	Match *ModelMatch `json:"match"`
}

// ModelItem 是一个完整模型名或一个系列。
type ModelItem struct {
	Name   string `json:"name"`
	Series bool   `json:"series"`
	Vendor string `json:"vendor"`
	// HasBuiltin 为真时可以恢复内置，为假时只能删除。
	HasBuiltin      bool `json:"has_builtin"`
	PriceAdjusted   bool `json:"price_adjusted"`
	ContextAdjusted bool `json:"context_adjusted"`
	// Context 为 null 表示不知道。
	Context *ModelContext `json:"context"`
	// Prices 按生效日期从新到旧。
	Prices  []ModelPrice `json:"prices"`
	Version string       `json:"version"`
}

// ModelContext 是上下文长度与出处。
type ModelContext struct {
	Length    int    `json:"length"`
	SourceURL string `json:"source_url"`
	CheckedOn string `json:"checked_on"`
}

// ModelPrice 是一条价格记录；State 是 pending / current / past。
type ModelPrice struct {
	EffectiveFrom string         `json:"effective_from"`
	State         string         `json:"state"`
	Input         usagekit.Rate  `json:"input"`
	Output        usagekit.Rate  `json:"output"`
	CacheRead     *usagekit.Rate `json:"cache_read"`
	CacheWrite5m  *usagekit.Rate `json:"cache_write_5m"`
	CacheWrite1h  *usagekit.Rate `json:"cache_write_1h"`
	SourceURL     string         `json:"source_url"`
	CheckedOn     string         `json:"checked_on"`
}

// ModelMatch 说明一个完整模型名的两样各取自哪一行，哪一样没有就是 null。
type ModelMatch struct {
	Price   *ModelPriceMatch   `json:"price"`
	Context *ModelContextMatch `json:"context"`
}

type ModelPriceMatch struct {
	Entry         string `json:"entry"`
	Series        bool   `json:"series"`
	EffectiveFrom string `json:"effective_from"`
}

// ModelContextMatch 的 Entry 为空串时，长度来自名字里的 [1m] 标记。
type ModelContextMatch struct {
	Entry  string `json:"entry"`
	Series bool   `json:"series"`
	Length int    `json:"length"`
}

// ModelNamePreviewResponse 是 GET name-preview?name= 的应答：准备添加的名称会存成什么、
// 是否已存在，系列还列出它覆盖到的模型。名称不合法时答 400。
type ModelNamePreviewResponse struct {
	Name   string `json:"name"`
	Series bool   `json:"series"`
	// Existing 是已经占用这个名称的那一项，空串表示可以添加。
	Existing string              `json:"existing"`
	Models   []ModelSeriesMember `json:"models"`
}

// ModelSeriesMember 是系列覆盖到的一个模型。own_* 表示它有自己的价格 / 上下文长度、不受
// 影响；uses_* 表示加上这个系列后会用系列的那一份。
type ModelSeriesMember struct {
	Name        string `json:"name"`
	Vendor      string `json:"vendor"`
	OwnPrice    bool   `json:"own_price"`
	OwnContext  bool   `json:"own_context"`
	UsesPrice   bool   `json:"uses_price"`
	UsesContext bool   `json:"uses_context"`
}

// ModelPriceForm 是表单里的一条价格。
type ModelPriceForm struct {
	EffectiveFrom string   `json:"effective_from"`
	Input         *float64 `json:"input"`
	Output        *float64 `json:"output"`
	CacheRead     *float64 `json:"cache_read"`
	CacheWrite5m  *float64 `json:"cache_write_5m"`
	CacheWrite1h  *float64 `json:"cache_write_1h"`
	SourceURL     string   `json:"source_url"`
}

// ModelTarget 指明要改哪一项。
type ModelTarget struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	DryRun  bool   `json:"dry_run"`
}

// ModelAddRequest 添加一项：上下文长度与单价至少填一样；source_url 两样共用。
type ModelAddRequest struct {
	Name          string   `json:"name"`
	Vendor        string   `json:"vendor"`
	ContextLength *float64 `json:"context_length"`
	ModelPriceForm
	DryRun bool `json:"dry_run"`
}

// ModelRepriceRequest 新增一条今天或将来生效的价格。
type ModelRepriceRequest struct {
	ModelTarget
	ModelPriceForm
}

// ModelCorrectRequest 修改一条价格：PriceDate 是它现在的生效日期，effective_from 是新的。
type ModelCorrectRequest struct {
	ModelTarget
	PriceDate string `json:"price_date"`
	ModelPriceForm
}

// ModelDeletePriceRequest 删除一条尚未生效的价格。
type ModelDeletePriceRequest struct {
	ModelTarget
	PriceDate string `json:"price_date"`
}

// ModelContextRequest 改上下文长度，null 表示不知道。
type ModelContextRequest struct {
	ModelTarget
	ContextLength *float64 `json:"context_length"`
	SourceURL     string   `json:"source_url"`
}

// ModelRemoveRequest 恢复内置或删除一项。
type ModelRemoveRequest struct {
	ModelTarget
}

// ModelChangeResponse 是一次写操作或预演的结果。
type ModelChangeResponse struct {
	// Model 是改完之后的那一项，删除后为 null。
	Model *ModelItem `json:"model"`
	// RecalculateFrom 是旧账从哪天起重算，空串表示不改变旧账。
	RecalculateFrom string `json:"recalculate_from"`
	// RecalculatesEarlier 为真时，早于那一天、没有其他生效价格的用量也会变。
	RecalculatesEarlier bool `json:"recalculates_earlier"`
	// AffectedModels 只在删除一项时非空。
	AffectedModels []ModelAffected `json:"affected_models"`
}

// ModelAffected 是删除一项后换了来源的模型；*_entry 是改由哪一行提供，空串表示未定价 /
// 不知道。
type ModelAffected struct {
	Name           string `json:"name"`
	PriceChanges   bool   `json:"price_changes"`
	PriceEntry     string `json:"price_entry"`
	ContextChanges bool   `json:"context_changes"`
	ContextEntry   string `json:"context_entry"`
}

// ModelErrorsData 是 400 的 data：字段名与请求里的键一致，code 是原因码。
type ModelErrorsData struct {
	Errors []ModelFieldError `json:"errors"`
}

type ModelFieldError struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

// ModelExistsData 是「名称已存在」409 的 data。
type ModelExistsData struct {
	Name string `json:"name"`
}

// ModelPriceExistsData 是「这一天已有价格」409 的 data。
type ModelPriceExistsData struct {
	EffectiveFrom string `json:"effective_from"`
}
