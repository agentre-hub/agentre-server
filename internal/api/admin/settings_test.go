package admin_test

import (
	"net/http"
	"testing"

	"github.com/cago-frame/cago/server/mux"
	"github.com/stretchr/testify/assert"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
)

// 读端点的 Meta 与写端点用的常量必须是同一个路径：它们是两条不同的注册方式，
// 写错一个不会编译失败，只会让某一边的请求落到 SPA 兜底上。
func TestSettingsPaths_ReadAndWriteAgree(t *testing.T) {
	path, method := mux.Metadata(api.SettingsRequest{})

	assert.Equal(t, api.SettingsPath, path)
	assert.Equal(t, http.MethodGet, method)
}
