package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// 供应商密钥检查（engine_svc.EnsureProviderKeys）只有排在迁移之后、一切会读写供应商 key 的
// 组件之前才有意义：排在迁移前，空库上没有表可查；漏掉或排在 mux 之后，配错密钥的 server
// 会照常对外服务。漏接它不会让任何单测变红——各层都只测自己——所以在这里钉住 main() 里的
// 注册次序（与 repository_wiring_test.go 同一个理由）。cago 按注册次序依次执行 Start。
func TestProviderKeyCheckRunsAfterMigrationsAndBeforeServing(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(moduleRoot(t), "cmd", "server", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]token.Pos{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				at[pkg.Name+"."+sel.Sel.Name] = sel.Pos()
			}
		}
		return true
	})
	order := []string{
		"bootstrap.RegisterDefaults", // 装好加密密钥
		"migrations.RunMigrations",
		"engine_svc.EnsureProviderKeys",
		"task.Task",
		"mux.HTTP",
	}
	for i, name := range order {
		if at[name] == token.NoPos {
			t.Fatalf("cmd/server/main.go 没有用到 %s", name)
		}
		if i > 0 && at[name] <= at[order[i-1]] {
			t.Errorf("%s 必须排在 %s 之后", name, order[i-1])
		}
	}
}

// SQL 日志保护必须在数据库打开之后、任何语句（包括迁移）之前装上：晚一步就可能先把
// 带值的语句打出去；漏装则整套保护形同不存在，而各层单测都只看自己的会话，发现不了。
func TestSQLLoggingIsInstalledAfterDatabaseAndBeforeAnyQuery(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(moduleRoot(t), "cmd", "server", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	at := map[string]token.Pos{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok {
				at[pkg.Name+"."+sel.Sel.Name] = sel.Pos()
			}
		}
		return true
	})
	order := []string{
		"component.Database",          // cago 打开默认库与 dbs
		"bootstrap.InstallSQLLogging", // 先装保护
		"bootstrap.RegisterDefaults",  // 之后才允许装配会碰库的组件
		"migrations.RunMigrations",
		"engine_svc.EnsureProviderKeys",
		"task.Task",
		"mux.HTTP",
	}
	for i, name := range order {
		if at[name] == token.NoPos {
			t.Fatalf("cmd/server/main.go 没有用到 %s", name)
		}
		if i > 0 && at[name] <= at[order[i-1]] {
			t.Errorf("%s 必须排在 %s 之后", name, order[i-1])
		}
	}
}
