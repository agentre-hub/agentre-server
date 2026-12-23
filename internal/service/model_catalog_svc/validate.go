package model_catalog_svc

import (
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/model_catalog_entity"
)

func fieldError(field usagekit.Field, reason usagekit.Reason) []usagekit.FieldError {
	return []usagekit.FieldError{{Field: field, Reason: reason}}
}

// asFieldErrors 取出 usagekit 的校验错误；它的校验函数只会返回这一种。
func asFieldErrors(err error) []usagekit.FieldError {
	var fe *usagekit.FieldError
	if errors.As(err, &fe) {
		return []usagekit.FieldError{*fe}
	}
	return nil
}

// checkName 整理并校验一个完整模型名或系列写法。
func checkName(raw string) (string, []usagekit.FieldError) {
	name := usagekit.Normalize(raw)
	switch {
	case name == "":
		return "", fieldError(usagekit.FieldName, usagekit.ReasonRequired)
	case utf8.RuneCountInString(name) > model_catalog_entity.MaxNameLength:
		return "", fieldError(usagekit.FieldName, ReasonTooLong)
	case isSeries(name):
		return name, asFieldErrors(usagekit.ValidatePattern(name))
	}
	return name, nil
}

func checkVendor(raw string) (string, []usagekit.FieldError) {
	vendor := strings.TrimSpace(raw)
	switch {
	case vendor == "":
		return "", fieldError(FieldVendor, usagekit.ReasonRequired)
	case utf8.RuneCountInString(vendor) > model_catalog_entity.MaxVendorLength:
		return "", fieldError(FieldVendor, ReasonTooLong)
	}
	return vendor, nil
}

func checkSource(raw string) (string, []usagekit.FieldError) {
	source := strings.TrimSpace(raw)
	if source == "" {
		return "", fieldError(FieldSourceURL, usagekit.ReasonRequired)
	}
	if utf8.RuneCountInString(source) > model_catalog_entity.MaxSourceLength {
		return "", fieldError(FieldSourceURL, ReasonTooLong)
	}
	u, err := url.Parse(source)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", fieldError(FieldSourceURL, ReasonInvalidURL)
	}
	return source, nil
}

func checkDate(day string) []usagekit.FieldError {
	if day == "" {
		return fieldError(FieldEffectiveFrom, usagekit.ReasonRequired)
	}
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return fieldError(FieldEffectiveFrom, ReasonInvalidDate)
	}
	return nil
}

// checkCells 校验五格单价。usagekit 一次只指出第一处，而表单要一次标出全部：把指出的那格
// 换成合法值再问，直到问不出新的。
func checkCells(d usagekit.PriceDraft) (usagekit.Price, []usagekit.FieldError) {
	cells := map[usagekit.Field]**float64{
		usagekit.FieldInput: &d.Input, usagekit.FieldOutput: &d.Output, usagekit.FieldCacheRead: &d.CacheRead,
		usagekit.FieldCacheWrite5m: &d.CacheWrite5m, usagekit.FieldCacheWrite1h: &d.CacheWrite1h,
	}
	var errs []usagekit.FieldError
	for range len(cells) + 1 {
		price, err := usagekit.ValidatePrice(d)
		found := asFieldErrors(err)
		if len(found) == 0 {
			return price, errs
		}
		errs = append(errs, found...)
		*cells[found[0].Field] = new(float64)
	}
	return usagekit.Price{}, errs
}

// checkPrice 校验一条价格；核对日期是保存的这一天。
func checkPrice(in PriceInput, today string) (usagekit.DatedPrice, []usagekit.FieldError) {
	price, errs := checkCells(in.Cells)
	errs = append(errs, checkDate(in.EffectiveFrom)...)
	source, sourceErrs := checkSource(in.SourceURL)
	errs = append(errs, sourceErrs...)
	return usagekit.DatedPrice{
		EffectiveFrom: in.EffectiveFrom, Price: price, SourceURL: source, CheckedOn: today,
	}, errs
}

// checkContext 校验上下文长度与来源；length 为 nil 表示不知道。
func checkContext(length *float64, rawSource, today string) (ContextFact, []usagekit.FieldError) {
	if length == nil {
		return ContextFact{}, nil
	}
	n, err := usagekit.ValidateContextLength(*length)
	errs := asFieldErrors(err)
	source, sourceErrs := checkSource(rawSource)
	return ContextFact{Length: n, SourceURL: source, CheckedOn: today}, append(errs, sourceErrs...)
}
