package runtimesettings

import "sync/atomic"

// holder 是进程内那一份设置。读多写少，用 atomic.Pointer 换整份值：读者要么看到旧的，
// 要么看到新的，不会看到两次 Set 拼起来的中间态。
type holder struct {
	cur atomic.Pointer[Values]
}

// current 交回当前值；还没 set 过时是 Defaults。
func (h *holder) current() Values {
	if p := h.cur.Load(); p != nil {
		return *p
	}
	return Defaults()
}

// set 换上一份值。切片复制一份，调用方之后改自己那份不影响已生效的设置。
func (h *holder) set(v Values) {
	v.AllowedEmailDomains = cloneStrings(v.AllowedEmailDomains)
	v.TrustedProxies = cloneStrings(v.TrustedProxies)
	h.cur.Store(&v)
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

var defaultHolder holder

// Current 交回当前生效的设置；还没设置过时是 Defaults。
//
// 返回的值是拷贝，但其中的切片与内部共享：**调用方只能读**，不能 append、不能改元素。
func Current() Values {
	return defaultHolder.current()
}

// Set 换上一份已经校验过的设置（校验是设置服务的责任），对其它 goroutine 立即可见。
func Set(v Values) {
	defaultHolder.set(v)
}
