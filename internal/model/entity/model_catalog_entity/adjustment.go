// Package model_catalog_entity 是管理员对模型资料（官方价与上下文长度）的调整
// （model_catalog_adjustments，规格 2026-12-22-token-usage「管理后台 · 模型」）。
// 随程序自带的初始资料不落库：没调整过的一项跟随正在运行的版本，库里只有后台动过的部分。
package model_catalog_entity

import (
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/pkg/usagekit"
)

const (
	// MaxNameLength 与 MaxVendorLength 是列宽（字符）。
	MaxNameLength   = 128
	MaxVendorLength = 64
	// MaxSourceLength 是来源网址的列宽（字符）。
	MaxSourceLength = 2048
)

// ErrInvalid 表示这一行不该写进库：名称没整理过，或哪一格超出列宽。
var ErrInvalid = errors.New("model catalog adjustment invalid")

// Adjustment 是一个完整模型名或一个系列上的后台调整，一个名字一行。
//
// 价格与上下文长度各自判断是否调整过：NULL 表示没动过，跟随内置；动过之后以本行为准，
// 内置资料再更新也不影响它。空的价格表（[]）与上下文长度 0 都是「动过，现在没有值」。
type Adjustment struct {
	ID int64 `gorm:"column:id;primaryKey;autoIncrement"`
	// Name 是 usagekit.Normalize 之后的写法，也是唯一键。
	Name   string `gorm:"column:name"`
	Vendor string `gorm:"column:vendor"`
	// Prices 是整张价格表的 JSON（[]usagekit.DatedPrice）。它是 json 列，所以是 string
	// 而不是 []byte：开着 interpolateParams 时驱动把 []byte 插值成 `_binary'…'`，MySQL
	// 以 Error 3144 拒收。读写走 PriceList / SetPriceList。
	Prices           *string `gorm:"column:prices"`
	ContextLength    *int    `gorm:"column:context_length"`
	ContextSourceURL string  `gorm:"column:context_source_url"`
	// ContextCheckedOn 是核对日期（YYYY-MM-DD），没有上下文长度时为空。
	ContextCheckedOn string `gorm:"column:context_checked_on"`
	// Version 从 1 起，每次保存加一；保存时以它为条件，后保存的一方落空。
	Version    int64 `gorm:"column:version"`
	UpdatedBy  int64 `gorm:"column:updated_by"`
	Createtime int64 `gorm:"column:createtime"`
	Updatetime int64 `gorm:"column:updatetime"`
}

func (*Adjustment) TableName() string { return "model_catalog_adjustments" }

// Check 校验一行待写入的调整。取值规则（单价范围、系列写法、日期）由服务层用 usagekit 判。
func (a *Adjustment) Check() error {
	switch {
	case a == nil || a.Name == "" || a.Name != usagekit.Normalize(a.Name):
		return ErrInvalid
	case utf8.RuneCountInString(a.Name) > MaxNameLength,
		utf8.RuneCountInString(a.Vendor) > MaxVendorLength,
		utf8.RuneCountInString(a.ContextSourceURL) > MaxSourceLength:
		return ErrInvalid
	}
	return nil
}

// PriceList 交出调整过的价格表；adjusted 为 false 表示价格没动过。
func (a *Adjustment) PriceList() (prices []usagekit.DatedPrice, adjusted bool, err error) {
	if a.Prices == nil {
		return nil, false, nil
	}
	if err := json.Unmarshal([]byte(*a.Prices), &prices); err != nil {
		return nil, false, fmt.Errorf("model catalog adjustment %q: decode prices: %w", a.Name, err)
	}
	return prices, true, nil
}

// SetPriceList 把价格表整张换成 prices，从此不再跟随内置。
func (a *Adjustment) SetPriceList(prices []usagekit.DatedPrice) error {
	if prices == nil {
		prices = []usagekit.DatedPrice{}
	}
	raw, err := json.Marshal(prices)
	if err != nil {
		return fmt.Errorf("model catalog adjustment %q: encode prices: %w", a.Name, err)
	}
	value := string(raw)
	a.Prices = &value
	return nil
}
