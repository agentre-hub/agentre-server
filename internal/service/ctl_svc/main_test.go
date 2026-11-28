package ctl_svc

import (
	"os"
	"testing"

	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

// testEncryptionKey 是 base64("0123456789abcdef0123456789abcdef")，只给测试用。
const testEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// TestMain 给整个包装上供应商 key 的加密密钥（规格 2026-11-25「凭据 › server」）：默认执行者
// 经真实的 engine_svc 改写供应商，那条路径落库前要加密。
func TestMain(m *testing.M) {
	keys, err := providerkey.ParseKey(testEncryptionKey)
	if err != nil || keys == nil {
		panic("ctl_svc test: bad encryption key")
	}
	providerkey.SetDefault(keys)
	os.Exit(m.Run())
}
