package orgwrite

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 守卫：engine_svc、workspace_svc、sync_svc 之间只许经接口调用，不得调用对方的包级函数；
// 本包（共用事务写入所在的更底层）不得 import 任何 service 包。
//
// 这条边编译期完全合法，只有读语法树才看得见：两个 service 互相 import 之后，调用对方的
// 包级函数与会话一个类型长得一模一样。共用的事务写入因此收在本包里（WithTx / WriteRow…），
// 真正的服务行为（吊销租约、清除项目默认设备）由调用方自己声明窄接口、在 bootstrap 里接上。
//
// 允许的那一半是「只用类型名」：跨服务传输入/输出结构体不算绕过接口——值本身没有行为。
// 接口名也是类型名，所以 `var _ other_svc.Port = impl` 这类结构性满足同样放行。

const (
	// serviceImportPrefix 是仓内 service 包的 import 前缀。
	serviceImportPrefix = "github.com/agentre-hub/agentre-server/internal/service/"
	// lowerPackageName 是本包，也就是「更底层的共用写入」所在的包。
	lowerPackageName = "orgwrite"
)

// guardedServicePackages 是必须只经接口互调的那几个服务包。
var guardedServicePackages = []string{"engine_svc", "sync_svc", "workspace_svc"}

// analyzedPackage 是一个包（只看非测试文件）的对外使用面。
type analyzedPackage struct {
	name string
	// exportedTypes 是本包声明的导出类型名（含接口）。
	exportedTypes map[string]bool
	// serviceImports 是本包 import 的 service 包短名。
	serviceImports map[string]bool
	// selectors 是 service 包短名 → 在代码里用到的标识符。
	selectors map[string]map[string]bool
	// wildcardImports 是 `_` / `.` 这类不点名使用者的 service import。
	wildcardImports map[string]bool
}

// analyzePackage 解析一组同包源文件（filename → 源码）。
func analyzePackage(fset *token.FileSet, name string, files map[string][]byte) (*analyzedPackage, error) {
	p := &analyzedPackage{
		name:            name,
		exportedTypes:   map[string]bool{},
		serviceImports:  map[string]bool{},
		selectors:       map[string]map[string]bool{},
		wildcardImports: map[string]bool{},
	}
	for filename, src := range files {
		file, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		// 本地名（别名）→ service 包短名。
		aliases := map[string]string{}
		for _, spec := range file.Imports {
			importPath := strings.Trim(spec.Path.Value, `"`)
			short, ok := strings.CutPrefix(importPath, serviceImportPrefix)
			if !ok || strings.Contains(short, "/") {
				continue
			}
			p.serviceImports[short] = true
			local := short
			if spec.Name != nil {
				local = spec.Name.Name
			}
			if local == "_" || local == "." {
				p.wildcardImports[short] = true
				continue
			}
			aliases[local] = short
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				p.exportedTypes[ts.Name.Name] = true
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			short, ok := aliases[ident.Name]
			if !ok {
				return true
			}
			if p.selectors[short] == nil {
				p.selectors[short] = map[string]bool{}
			}
			p.selectors[short][sel.Sel.Name] = true
			return true
		})
	}
	return p, nil
}

// crossServiceViolations 交回所有违规，形如「engine_svc → workspace_svc: 调用了 WithOrgWriteTx」。
func crossServiceViolations(pkgs []*analyzedPackage) []string {
	byName := make(map[string]*analyzedPackage, len(pkgs))
	for _, p := range pkgs {
		byName[p.name] = p
	}
	guarded := make(map[string]bool, len(guardedServicePackages))
	for _, name := range guardedServicePackages {
		guarded[name] = true
	}

	var violations []string
	for _, p := range pkgs {
		imports := make([]string, 0, len(p.serviceImports))
		for short := range p.serviceImports {
			imports = append(imports, short)
		}
		sort.Strings(imports)
		for _, short := range imports {
			if short == p.name {
				continue
			}
			if p.name == lowerPackageName {
				violations = append(violations,
					p.name+" 是更底层的共用写入，不得 import service 包 "+short)
				continue
			}
			if !guarded[p.name] || !guarded[short] {
				continue
			}
			if p.wildcardImports[short] {
				violations = append(violations,
					p.name+" → "+short+": import 未点名使用，跨服务只能使用类型名")
			}
			var used []string
			for ident := range p.selectors[short] {
				used = append(used, ident)
			}
			sort.Strings(used)
			target := byName[short]
			for _, ident := range used {
				if target != nil && target.exportedTypes[ident] {
					continue
				}
				violations = append(violations,
					p.name+" → "+short+": 调用了 "+ident+"，跨服务只能使用类型名")
			}
		}
	}
	sort.Strings(violations)
	return violations
}

func TestCrossServiceGuard_GivenTheRepository_ThenNoServiceCallsAnothersPackageFunction(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	fset := token.NewFileSet()

	var pkgs []*analyzedPackage
	dirs := []string{filepath.Join(root, "internal", "repository", lowerPackageName)}
	for _, name := range guardedServicePackages {
		dirs = append(dirs, filepath.Join(root, "internal", "service", name))
	}
	for _, dir := range dirs {
		files, err := productionFiles(dir)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		// 自证不空过：目录没读到文件时全绿是没有意义的。
		if len(files) == 0 {
			t.Fatalf("%s 下没有任何非测试文件，守卫会静默全绿", dir)
		}
		p, err := analyzePackage(fset, filepath.Base(dir), files)
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		pkgs = append(pkgs, p)
	}

	for _, violation := range crossServiceViolations(pkgs) {
		t.Error(violation)
	}
}

// productionFiles 读一个包的非测试源文件：测试偶尔要 import 对方的类型去断言契约，
// 那是「测试读契约」，不是生产依赖方向。
func productionFiles(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files[name] = src
	}
	return files, nil
}

func mustAnalyze(t *testing.T, fset *token.FileSet, name, filename, src string) *analyzedPackage {
	t.Helper()
	p, err := analyzePackage(fset, name, map[string][]byte{filename: []byte(src)})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

// 守卫本身要能抓住违规，否则它只是一份永远绿的摆设。
func TestCrossServiceGuard_GivenAPackageFunctionCallAcrossServices_ThenItIsRejected(t *testing.T) {
	fset := token.NewFileSet()
	caller := mustAnalyze(t, fset, "engine_svc", "engine.go", `package engine_svc

import "github.com/agentre-hub/agentre-server/internal/service/workspace_svc"

func write() {
	workspace_svc.WithOrgWriteTx(nil, 1, nil)
}
`)
	callee := mustAnalyze(t, fset, "workspace_svc", "workspace.go", `package workspace_svc

type OrgWriteInput struct{}

func WithOrgWriteTx(ctx any, userID int64, fn func(any) error) error { return nil }
`)

	got := crossServiceViolations([]*analyzedPackage{caller, callee})

	if len(got) != 1 || !strings.Contains(got[0], "WithOrgWriteTx") {
		t.Fatalf("跨服务调用包级函数必须被拦下，实际：%v", got)
	}
}

func TestCrossServiceGuard_GivenOnlyTypeNamesAcrossServices_ThenItIsAllowed(t *testing.T) {
	fset := token.NewFileSet()
	caller := mustAnalyze(t, fset, "engine_svc", "engine.go", `package engine_svc

import ws "github.com/agentre-hub/agentre-server/internal/service/workspace_svc"

var _ = ws.OrgWriteInput{}
`)
	callee := mustAnalyze(t, fset, "workspace_svc", "workspace.go", `package workspace_svc

type OrgWriteInput struct{}
`)

	if got := crossServiceViolations([]*analyzedPackage{caller, callee}); len(got) != 0 {
		t.Fatalf("只用类型名不应被拦下，实际：%v", got)
	}
}

func TestCrossServiceGuard_GivenTheLowerPackageImportsAService_ThenItIsRejected(t *testing.T) {
	fset := token.NewFileSet()
	lower := mustAnalyze(t, fset, lowerPackageName, "orgwrite.go", `package orgwrite

import "github.com/agentre-hub/agentre-server/internal/service/sync_svc"

func Broadcast() { sync_svc.Default() }
`)
	svc := mustAnalyze(t, fset, "sync_svc", "sync.go", `package sync_svc

type SyncSvc interface{}
`)

	if got := crossServiceViolations([]*analyzedPackage{lower, svc}); len(got) == 0 {
		t.Fatal("更底层的包 import service 包必须被拦下")
	}
}
