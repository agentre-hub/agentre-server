package entity_test

import (
	"database/sql/driver"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

// json 列只能用文本绑定参数。本仓的 DSN 都开着 interpolateParams，驱动把 []byte 插值成
// `_binary'…'`，MySQL 对 json 列拒收 binary 字符集：`Error 3144 (22032): Cannot create a
// JSON value from a string with CHARACTER SET 'binary'`。首次 GitHub 登录就是这么挂的。
// 这条守卫读出基线里所有 json 列，要求映射到它们的实体字段交给驱动的不是 []byte。

// columnWithType 认一行列定义并取出列名与类型名。
var columnWithType = regexp.MustCompile(`^\s*\x60?(\w+)\x60?[ \t]+(\w+)`)

// addColumnWithType 认补丁迁移里的加列语句并取出类型名。
var addColumnWithType = regexp.MustCompile(`(?is)ALTER TABLE\s+\x60?(\w+)\x60?\s+ADD COLUMN\s+\x60?(\w+)\x60?\s+(\w+)`)

// baselineJSONColumns 交回迁移里类型为 json 的列，键是「表.列」。
func baselineJSONColumns(t *testing.T) map[string]bool {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "migrations", "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, paths, "migrations 目录里没有 Go 文件，守卫会静默不生效")

	out := map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path) //nolint:gosec // 守卫读取仓库内枚举出的迁移源码。
		require.NoError(t, err)

		for _, match := range createTableBlock.FindAllStringSubmatch(string(source), -1) {
			table := match[1]
			if table == "" {
				table = match[2]
			}
			for _, line := range strings.Split(match[3], "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || hasAnyPrefix(trimmed, ddlKeyPrefixes) {
					continue
				}
				if column := columnWithType.FindStringSubmatch(line); column != nil &&
					strings.EqualFold(column[2], "json") {
					out[table+"."+column[1]] = true
				}
			}
		}
		for _, sql := range migrateSQL(t, path, source) {
			for _, match := range addColumnWithType.FindAllStringSubmatch(sql, -1) {
				if strings.EqualFold(match[3], "json") {
					out[match[1]+"."+match[2]] = true
				}
			}
		}
	}
	return out
}

var valuerType = reflect.TypeOf((*driver.Valuer)(nil)).Elem()

// bindsBytes 报告这个字段类型交给驱动的值是不是 []byte。
func bindsBytes(typ reflect.Type) bool {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ.Implements(valuerType) {
		value, err := reflect.New(typ).Elem().Interface().(driver.Valuer).Value()
		if err != nil {
			return false
		}
		_, isBytes := value.([]byte)
		return isBytes
	}
	return (typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array) && typ.Elem().Kind() == reflect.Uint8
}

func TestJSONColumnsBindTextNotBytes(t *testing.T) {
	jsonColumns := baselineJSONColumns(t)
	require.NotEmpty(t, jsonColumns, "基线里一条 json 列都没解析出来，守卫会静默不生效")

	cache := &sync.Map{}
	mapped := map[string]bool{}
	for _, model := range allEntities() {
		sch, err := schema.Parse(model, cache, schema.NamingStrategy{})
		require.NoErrorf(t, err, "parse %T", model)
		for _, field := range sch.Fields {
			key := sch.Table + "." + field.DBName
			if !jsonColumns[key] {
				continue
			}
			mapped[key] = true
			assert.Falsef(t, bindsBytes(field.FieldType),
				"实体 %T 的字段 %s（%s）映射到 json 列 %s，交给驱动的是 []byte；开着 interpolateParams 时"+
					"MySQL 以 Error 3144 拒收，json 列一律用 string 绑定",
				model, field.Name, field.FieldType, key)
		}
	}

	// 反向：每条 json 列都要有实体字段认领，否则这条守卫查不到它。
	var unmapped []string
	for key := range jsonColumns {
		if !mapped[key] {
			unmapped = append(unmapped, key)
		}
	}
	sort.Strings(unmapped)
	assert.Empty(t, unmapped, "这些 json 列没有实体字段映射，守卫覆盖不到它们的写入")
}
