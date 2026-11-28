package device

import (
	"reflect"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
)

// routeOf 读一个请求结构体 mux.Meta 上的 path 与 method 标签。
func routeOf(req any) (path, method string) {
	field, _ := reflect.TypeOf(req).Elem().FieldByName("Meta")
	return field.Tag.Get("path"), field.Tag.Get("method")
}

// 设备情况三个端点的路径归共享契约所有：gin 标签写不了常量引用，这里逐字对上
// syncwire 的常量，桌面端与 agentred 照常量发请求，两边不各写一份字面量。
func TestDeviceFactsRoutesMatchTheSyncwireContract(t *testing.T) {
	path, method := routeOf(&ReportDeviceFactsRequest{})
	assert.Equal(t, syncwire.PathDeviceFacts, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&ListDeviceFactsRequest{})
	assert.Equal(t, syncwire.PathDeviceFactsList, path)
	assert.Equal(t, "GET", method)

	path, method = routeOf(&DeviceFactsOfRequest{})
	assert.Equal(t, syncwire.PathDeviceFactsOf(42), strings.Replace(path, ":id", "42", 1))
	assert.Equal(t, "GET", method)
}
