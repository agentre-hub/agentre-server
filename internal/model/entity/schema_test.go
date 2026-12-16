package entity_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/schema"
)

// 迁移里的建表语句**就是**这套 schema 的全部（0.1.0 首发是账号、设备、同步、会话四份
// 按领域划分的基线，其后在末尾追加新迁移）。于是
// 「实体上加了一个字段、迁移里没有对应列」不再是"下一次迁移会补上"，而是直接在第一次
// INSERT 上炸。这条守卫把两边对上：实体的每个列都要在 schema 里存在，建表语句的每张表
// 也都要有实体认领（有实体才谈得上漂移）。
//
// 守卫读的是**建表语句**。将来某条补丁迁移改动了列（加列、改名、删列），这里要跟着学会
// 重放那一类语句，否则守卫会对着建表时的旧形态比对——那时它给出的绿色是假的。

// createTableBlock 匹配一条建表语句。基线里统一是 `CREATE TABLE <name> (` 开头，追加的
// 多表迁移可带 `IF NOT EXISTS`（MySQL 非事务 DDL 中断后重跑安全），统一以 `) ENGINE=`
// 收尾，中间是列与键的定义。
var createTableBlock = regexp.MustCompile(`(?s)CREATE TABLE (?:IF NOT EXISTS )?(?:\x60(\w+)\x60|(\w+)) \((.*?)\n\s*\) ENGINE`)

// columnDefinition 认一行列定义：行内第一个 token 是列名（可能带反引号），后面跟着类型。
//
// 生成列表达式会跨行，续行形如 `peer_fingerprint, agent_sync_id, backend_type,` ——
// 它的第一个 token 以逗号结尾，靠这一点与真正的列定义区分开。
var columnDefinition = regexp.MustCompile(`^\s*\x60?(\w+)\x60?[ \t]+\S`)

// alterTable / addColumnClause 认一条补丁迁移里的加列语句（含一条 ALTER TABLE 里
// 连续多个 ADD COLUMN 的写法）。
var (
	alterTable      = regexp.MustCompile(`(?is)ALTER TABLE\s+\x60?(\w+)\x60?`)
	addColumnClause = regexp.MustCompile(`(?is)\bADD COLUMN\s+\x60?(\w+)\x60?`)
)

// ddlKeyPrefixes 是建表语句里不是列的那些行。
var ddlKeyPrefixes = []string{"PRIMARY ", "UNIQUE ", "KEY ", "INDEX ", "CONSTRAINT ", "FOREIGN ", "CHECK ", "--"}

// parseBaselineDDL 从 migrations 目录的 Go 源码里把每张表的列名读出来。
//
// 建表语句写在 raw string 里，所以这里读的是**源码文本**而不是运行结果：
// 迁移函数没法"跑一下看看"（那需要真库），而源码文本已经足够回答"这一列建了没有"。
func parseBaselineDDL(t *testing.T) map[string]map[string]bool {
	t.Helper()

	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "migrations", "*.go"))
	require.NoError(t, err)
	require.NotEmpty(t, paths, "migrations 目录里没有 Go 文件，守卫会静默不生效")

	tables := map[string]map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path) //nolint:gosec // 守卫读取仓库内枚举出的迁移源码。
		require.NoError(t, err)

		for _, match := range createTableBlock.FindAllStringSubmatch(string(source), -1) {
			name := match[1]
			if name == "" {
				name = match[2]
			}
			columns := map[string]bool{}
			for _, line := range strings.Split(match[3], "\n") {
				trimmed := strings.TrimSpace(line)
				if trimmed == "" || hasAnyPrefix(trimmed, ddlKeyPrefixes) {
					continue
				}
				column := columnDefinition.FindStringSubmatch(line)
				if column == nil {
					continue
				}
				columns[column[1]] = true
			}
			require.NotEmptyf(t, columns, "%s 的建表语句一列都没解析出来，守卫会静默不生效", name)
			tables[name] = columns
		}

		// 文件名以迁移编号开头，Glob 按字典序交回，于是加列/改名按它们真正执行的先后生效。
		// 同一条语句里先加后改：一次迁移若既加了一列又改了它的名字，最终留下的是改后的名字。
		for _, sql := range migrateSQL(t, path, source) {
			tableMatch := alterTable.FindStringSubmatch(sql)
			if tableMatch == nil {
				continue
			}
			table := tableMatch[1]
			for _, match := range addColumnClause.FindAllStringSubmatch(sql, -1) {
				column := match[1]
				columns := tables[table]
				require.NotNilf(t, columns, "%s 给 %s 加列，但此前的 schema 里没有这张表，守卫会静默不生效",
					filepath.Base(path), table)
				require.Falsef(t, columns[column], "%s 加的 %s.%s 此前已经存在，守卫会静默不生效",
					filepath.Base(path), table, column)
				columns[column] = true
			}
		}
	}

	return tables
}

// migrateSQL 交出一条迁移 Migrate 闭包里的 SQL 字面量（只取 Migrate，不取 Rollback：
// 回滚里的 DDL 描述的是撤销动作，拿它更新 schema 视图会把守卫带偏）。
//
// 压缩成初始 schema 时它随 RENAME COLUMN 的重放一起被删掉；ADD COLUMN 的重放同样需要它，
// 所以在这里恢复。
func migrateSQL(t *testing.T, path string, source []byte) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	require.NoError(t, err)

	var out []string
	ast.Inspect(file, func(node ast.Node) bool {
		field, ok := node.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if key, ok := field.Key.(*ast.Ident); !ok || key.Name != "Migrate" {
			return true
		}
		ast.Inspect(field.Value, func(inner ast.Node) bool {
			if lit, ok := inner.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if value, err := strconv.Unquote(lit.Value); err == nil {
					out = append(out, value)
				}
			}
			return true
		})
		return false
	})
	return out
}

func hasAnyPrefix(line string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(strings.ToUpper(line), prefix) {
			return true
		}
	}
	return false
}

// TestEntityColumnsExistInBaselineDDL 守住实体与迁移给出的 schema 一一对得上。
//
// 只查会被**写入**的字段：`gorm:"…;->"` 的那两个是查询时 join 出来的投影
// （activity 的 dims_hash、session 的 machine_fingerprint），基线里本就不该有它们
// 对应的列。
func TestEntityColumnsExistInBaselineDDL(t *testing.T) {
	tables := parseBaselineDDL(t)

	cache := &sync.Map{}
	claimed := map[string]bool{}
	for _, model := range allEntities() {
		sch, err := schema.Parse(model, cache, schema.NamingStrategy{})
		require.NoErrorf(t, err, "parse %T", model)
		claimed[sch.Table] = true

		columns, ok := tables[sch.Table]
		if !assert.Truef(t, ok, "实体 %T 的表 %q 在建表语句里不存在", model, sch.Table) {
			continue
		}
		for _, field := range sch.Fields {
			// `gorm:"…;->"` 的字段是**投影**，不是本表的一列：它由查询时的 join
			// 提供（activity 的 dims_hash 是生成列、session 的 machine_fingerprint
			// 来自 agent_session_saves），基线里本就不应该建它。会被写入（Creatable
			// 或 Updatable）的字段才是建表语句必须覆盖的那一批。
			if !field.Creatable && !field.Updatable {
				continue
			}
			assert.Truef(t, columns[field.DBName],
				"实体 %T 的字段 %s 映射到列 %q，但表 %q 的建表语句里没有这一列；"+
					"迁移就是 schema 本身，没有别处会把它补上",
				model, field.Name, field.DBName, sch.Table)
		}
	}

	// 反向：建表语句里的每张表都要有实体认领，否则两边会各走各的。
	var unclaimed []string
	for table := range tables {
		if !claimed[table] {
			unclaimed = append(unclaimed, table)
		}
	}
	sort.Strings(unclaimed)
	// sync_account_seqs 刻意没有实体：它全部走原生 SQL 取号（见 sync_entity 的注释）。
	assert.Equal(t, []string{"sync_account_seqs"}, unclaimed,
		"建表语句里有表没有实体认领；新表要么补实体，要么在这里写明为什么不需要")
}
