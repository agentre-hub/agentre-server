package automation_svc

import (
	"os"
	"testing"

	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
)

// TestMain 给整个包装上供应商 key 的加密密钥：定义校验要打开供应商载荷核对模型键，
// 与生产走同一条解密路径，测试里不退回明文。
func TestMain(m *testing.M) {
	keys, err := providerkey.ParseKey(testEncryptionKey)
	if err != nil || keys == nil {
		panic("automation_svc test: bad encryption key")
	}
	providerkey.SetDefault(keys)
	os.Exit(m.Run())
}
