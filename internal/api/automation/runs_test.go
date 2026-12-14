package automation

import (
	"reflect"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
)

// routeOf 读一个请求结构体 mux.Meta 上的 path 与 method 标签。
func routeOf(req any) (path, method string) {
	field, _ := reflect.TypeOf(req).Elem().FieldByName("Meta")
	return field.Tag.Get("path"), field.Tag.Get("method")
}

// 运行记录端点的路径归共享契约所有：gin 标签写不了常量引用，这里逐字对上 syncwire 的
// 常量，桌面端与网页端照常量发请求，两边不各写一份字面量。
func TestAutomationRoutesMatchTheSyncwireContract(t *testing.T) {
	path, method := routeOf(&ReportRunsRequest{})
	assert.Equal(t, syncwire.PathAutomationRuns, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&ListRunsRequest{})
	assert.Equal(t, syncwire.PathAutomationRuns, path, "上报与读取同一个路径，按方法分开")
	assert.Equal(t, "GET", method)

	path, method = routeOf(&LastRunsRequest{})
	assert.Equal(t, syncwire.PathAutomationLastRuns, path)
	assert.Equal(t, "GET", method)
}
