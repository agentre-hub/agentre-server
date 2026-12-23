package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

// requireStartupOrder 钉住 main() 里这些名字出现的先后。
func requireStartupOrder(t *testing.T, order ...string) {
	t.Helper()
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
	for i, name := range order {
		if at[name] == token.NoPos {
			t.Fatalf("cmd/server/main.go 没有用到 %s", name)
		}
		if i > 0 && at[name] <= at[order[i-1]] {
			t.Errorf("%s 必须排在 %s 之后", name, order[i-1])
		}
	}
}

// 主加密密钥的校验（engine_svc.InstallMasterKey）与全量密文检查和轮换
// （bootstrap.EnsureEncryptionKeys，涵盖供应商 API key 与自动化 Webhook）只有排在迁移
// 之后、一切会读写密文的组件之前才有意义：排在迁移前，空库上没有校验值表或业务表可查；
// 校验步骤漏掉或排到检查之后，检查读到的就不是校验过的那份主密钥集；两者排在 mux 之后，
// 配错密钥的 server 会照常对外服务。漏接不会让任何单测变红——各层都只测自己——所以在这里
// 钉住 main() 里的注册次序（与 repository_wiring_test.go 同一个理由）。cago 按注册次序
// 依次执行 Start。
func TestMasterKeyInstallAndEncryptionKeyCheckRunAfterMigrationsAndBeforeServing(t *testing.T) {
	requireStartupOrder(t,
		"bootstrap.RegisterDefaults", // 启动期默认单例先装好（含 automation_repo.RegisterWebhook）
		"migrations.RunMigrations",
		"engine_svc.InstallMasterKey",
		"bootstrap.EnsureEncryptionKeys",
		"git_repo_svc.EnsureUpstreamTokens",
		"task.Task",
		"mux.HTTP",
	)
}

// 运行设置（setting_svc）从数据库读，因此必须在迁移之后；它要在对外服务之前装进
// 进程内持有人并起刷新循环，漏接或排到 mux 之后，所有副本会带着代码缺省值服务，
// 而管理后台的保存看上去成功、实际没有任何一处生效。
func TestRuntimeSettingsLoadAfterMigrationsAndBeforeServing(t *testing.T) {
	requireStartupOrder(t,
		"migrations.RunMigrations",
		"setting_svc.Setting", // Load + Refresh 循环
		"task.Task",
		"mux.HTTP",
	)
}

// SQL 日志保护必须在数据库打开之后、任何语句（包括迁移）之前装上：晚一步就可能先把
// 带值的语句打出去；漏装则整套保护形同不存在，而各层单测都只看自己的会话，发现不了。
// RegisterDefaults 之后的次序见上一条。
func TestSQLLoggingIsInstalledAfterDatabaseAndBeforeAnyQuery(t *testing.T) {
	requireStartupOrder(t,
		"component.Database",          // cago 打开默认库与 dbs
		"bootstrap.InstallSQLLogging", // 先装保护
		"bootstrap.RegisterDefaults",  // 之后才允许装配会碰库的组件
	)
}

// 读用量会在后台起一轮拉取。cago 按注册的逆序关组件：收工要排在 mux 之后（停止之后不再有
// 请求触发新的一轮），就得注册在它之前；漏掉注册，进程退出时正在写库的一轮没人等。
func TestUsageRefreshIsStoppedAfterTheServerStopsServing(t *testing.T) {
	requireStartupOrder(t, "task.UsageRefreshResident", "mux.HTTP")
}
