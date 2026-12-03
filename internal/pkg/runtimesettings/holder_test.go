package runtimesettings

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestCurrent_GivenNothingWasEverSet_ThenDefaults 是包级持有人的起点：先读、后写、再读。
// 同一个包里的其它测试只碰局部的 holder，所以这个测试看到的确实是「进程刚起来」。
func TestCurrent_GivenNothingWasEverSet_ThenDefaults(t *testing.T) {
	assert.Equal(t, Defaults(), Current())

	Set(networkValues())
	assert.Equal(t, networkValues(), Current())

	Set(Defaults())
	assert.Equal(t, Defaults(), Current())
}

func TestHolder_GivenNothingSet_WhenCurrent_ThenDefaults(t *testing.T) {
	var h holder
	assert.Equal(t, Defaults(), h.current())
}

func TestHolder_GivenSet_WhenCurrent_ThenTheNewValues(t *testing.T) {
	var h holder
	v := networkValues()

	h.set(v)
	assert.Equal(t, v, h.current())
}

// TestHolder_GivenTheCallerReusesItsSlices_WhenCurrent_ThenTheStoredCopyIsUnchanged 说明 Set
// 自己留了一份切片：调用方之后改自己那份，不影响已生效的设置。
func TestHolder_GivenTheCallerMutatesItsSliceAfterSet_ThenTheStoredValuesAreUnchanged(t *testing.T) {
	var h holder
	domains := []string{"example.com"}
	v := Defaults()
	v.AllowedEmailDomains = domains

	h.set(v)
	domains[0] = "evil.example"

	assert.Equal(t, []string{"example.com"}, h.current().AllowedEmailDomains)
}

// TestHolder_GivenConcurrentSetAndCurrent_ThenAlwaysOneOfTheStoredValues 是 -race 下的那一半：
// 读者永远看到一个完整的 Values，而不是新旧拼接的中间态。
func TestHolder_GivenConcurrentSetAndCurrent_ThenAlwaysOneOfTheStoredValues(t *testing.T) {
	var h holder
	a := Defaults()
	b := authValues()
	b.AllowedEmailDomains = []string{"example.com"}
	h.set(a)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				if i%2 == 0 {
					h.set(a)
				} else {
					h.set(b)
				}
				got := h.current()
				if !assert.ObjectsAreEqual(a, got) && !assert.ObjectsAreEqual(b, got) {
					t.Errorf("iteration %d: current is neither stored value: %+v", j, got)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}
