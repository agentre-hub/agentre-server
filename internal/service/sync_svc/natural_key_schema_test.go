package sync_svc

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// hasNaturalKey 与 sync_objects.live_natural_key 的名单必须完全相同：代码多一个，撞键时不会
// 合并、整批 INSERT 撞唯一键；库里多一个，就拦下了代码以为不受约束的行。两边各写一份，
// 编译器看不见，只能读建表语句来比。
func TestHasNaturalKey_MatchesTheGeneratedColumnInTheSchema(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "migrations", "2026*.go"))
	require.NoError(t, err)
	// 从列定义（列名后面跟着类型）起找，注释里也写着列名和 kind IN (…)。
	list := regexp.MustCompile(`(?s)live_natural_key\s+varchar[^;]*?kind IN \(([^)]*)\)`)
	// 文件名即迁移编号，按序读；后面的迁移改写这一列时，以最后一次定义为准。
	var inSchema []string
	for _, path := range paths {
		src, err := os.ReadFile(path) //nolint:gosec // 固定目录下的仓库源码
		require.NoError(t, err)
		if m := list.FindSubmatch(src); m != nil {
			inSchema = nil
			for _, kind := range regexp.MustCompile(`'([^']+)'`).FindAllSubmatch(m[1], -1) {
				inSchema = append(inSchema, string(kind[1]))
			}
		}
	}
	require.NotEmpty(t, inSchema, "没找到 live_natural_key 的建表语句，守卫会静默不生效")

	var inCode []string
	for _, kind := range syncwire.Kinds {
		if hasNaturalKey(kind) {
			inCode = append(inCode, kind)
		}
	}
	assert.ElementsMatch(t, inCode, inSchema)
}
