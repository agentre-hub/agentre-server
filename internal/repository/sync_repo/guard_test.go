package sync_repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 守卫：载荷与头像正文不进日志、不进 trace，靠的是 sync_objects / sync_avatars 的每条语句
// 都经 session.go 取 gorm 会话（见 internal/pkg/sqllog）。按语法树检查，注释不算：
//
//  1. 本包里碰这两张表的文件不许自己取 gorm 会话。唯一的例外是
//     db.Ctx(ctx).Statement.ConnPool：它走原生连接，不经过 gorm 的日志与 trace。
//  2. 别的包不许写针对这两张表的 SQL；引用这两个实体的文件里，db.Ctx 只能用来开事务。
//
// 它防的是照旧写法复制一条语句，不是语义证明：经别的函数转交实体或拼接表名仍查不出来。
// 本包的 DeleteTombstonesBefore 经 dbutil.DeleteBatched，语句里没有载荷，不受影响。
var syncTableSQL = regexp.MustCompile("(?i)\\b(from|into|update|join|table)\\s+`?sync_(objects|avatars)\\b")

func TestGuard_SyncTableStatementsGoThroughTheRedactingSession(t *testing.T) {
	session, err := os.ReadFile("session.go")
	require.NoError(t, err)
	assert.Contains(t, string(session), "sqllog.Session(", "会话入口必须经 sqllog")

	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	require.NoError(t, err)
	repoDir := filepath.Join(root, "internal", "repository", "sync_repo")
	// 表名的主人：实体的 TableName 与 sqllog 的表名常量。
	owners := []string{
		filepath.Join(root, "internal", "model", "entity", "sync_entity"),
		filepath.Join(root, "internal", "pkg", "sqllog"),
	}
	checked := 0
	for _, dir := range []string{"internal", "cmd"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			for _, owner := range owners {
				if filepath.Dir(path) == owner {
					return nil
				}
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			checked++
			for _, v := range unprotectedStatements(t, path, string(src), filepath.Dir(path) == repoDir) {
				t.Errorf("%s：%s。这两张表的语句只能写在 sync_repo，并经 session.go 取会话，"+
					"否则载荷会进日志与 trace", path, v)
			}
			return nil
		}))
	}
	assert.Greater(t, checked, 100, "守卫没有扫到源码")
}

// 守卫自己也要测：下面几种写法必须查得出来，正常写法不能误报。
func TestGuard_DetectsStatementsThatBypassTheRedactingSession(t *testing.T) {
	cases := []struct {
		name   string
		inRepo bool
		body   string
		want   int
	}{
		{"别的包：原生 UPDATE", false, "db.Ctx(ctx).Exec(\"UPDATE sync_objects SET payload=? WHERE id=1\", p)", 1},
		{"别的包：多行 INSERT", false, "db.Ctx(ctx).Exec(`\nINSERT INTO\n  sync_avatars (content) VALUES (?)`, p)", 1},
		{"别的包：按表名取", false, "db.Ctx(ctx).Table(\"sync_objects\").Create(p)", 1},
		{"别的包：按实体写", false, "db.Ctx(ctx).Create(&sync_entity.SyncObject{Payload: p})", 1},
		{"别的包：开事务再走仓储", false, "db.Ctx(ctx).Transaction(f)\n_ = sync_entity.SyncObject{}", 0},
		{"别的包：只在注释里提到", false, "// UPDATE sync_objects SET payload\ndb.Ctx(ctx).Exec(\"SELECT 1\")", 0},
		{"本包：原生 SQL", true, "db.Ctx(ctx).Exec(\"UPDATE sync_objects SET payload=? WHERE id=1\", p)", 1},
		{"本包：按实体写", true, "db.CtxWith(ctx, \"default\").Create(&sync_entity.SyncAvatar{Content: p})", 1},
		{"本包：经脱敏会话", true, "objectSession(ctx, 1, \"\", \"\").Create(&sync_entity.SyncObject{Payload: p})", 0},
		{"本包：原生连接", true, "db.Ctx(ctx).Statement.ConnPool.ExecContext(ctx, \"UPDATE sync_objects SET payload=?\", p)", 0},
		{"本包：别的表", true, "db.Ctx(ctx).Exec(\"UPDATE sync_account_seqs SET version_seq=1\")", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := unprotectedStatements(t, "x.go", "package x\nfunc f() {\n"+tc.body+"\n}\n", tc.inRepo)
			assert.Len(t, got, tc.want, "%v", got)
		})
	}
}

// unprotectedStatements 列出一份源码里绕过脱敏会话的地方。
func unprotectedStatements(t *testing.T, path, src string, inRepo bool) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	require.NoError(t, err)

	var sql []string
	usesEntity, sessions, allowed := false, 0, 0
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(n.Value)
			if err == nil && (text == "sync_objects" || text == "sync_avatars" || syncTableSQL.MatchString(text)) {
				sql = append(sql, "SQL 或表名 "+n.Value)
			}
		case *ast.CallExpr:
			if isDBSession(n) {
				sessions++
			}
		case *ast.SelectorExpr:
			if pkg, ok := n.X.(*ast.Ident); ok && pkg.Name == "sync_entity" &&
				(n.Sel.Name == "SyncObject" || n.Sel.Name == "SyncAvatar") {
				usesEntity = true
			}
			if !inRepo && n.Sel.Name == "Transaction" && isDBSession(n.X) {
				allowed++
			}
			if stmt, ok := n.X.(*ast.SelectorExpr); ok && inRepo &&
				n.Sel.Name == "ConnPool" && stmt.Sel.Name == "Statement" && isDBSession(stmt.X) {
				allowed++
			}
		}
		return true
	})
	if !inRepo && len(sql) > 0 {
		return sql
	}
	if (usesEntity || len(sql) > 0) && sessions > allowed {
		return []string{"直接取了 gorm 会话"}
	}
	return nil
}

// isDBSession 认出 db.Ctx(…) / db.CtxWith(…) / db.Default()。
func isDBSession(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "db" && (sel.Sel.Name == "Ctx" || sel.Sel.Name == "CtxWith" || sel.Sel.Name == "Default")
}
