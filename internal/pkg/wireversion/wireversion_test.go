package wireversion_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/agentre-hub/agentre-server/internal/pkg/wireversion"
)

// pinnedWireVersion 读 frontend/pnpm-lock.yaml，返回 npm 那一侧钉住的
// @agentre-hub/agentre-wire 是哪个版本。它是仓库里**已提交**的那份记录（node_modules
// 不入库，CI 的 test-backend 也不装前端依赖），并且每次改 pin 重装都会跟着动 —— Go
// 读不到 package.json，这是从 Go 侧看得见 npm pin 的唯一锚点。
func pinnedWireVersion(t *testing.T) string {
	t.Helper()

	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok, "resolve guard test path")
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", ".."))

	// lockPath 由本测试文件自身在仓库里的位置推出，不来自输入。
	lockPath := filepath.Join(repoRoot, "frontend", "pnpm-lock.yaml")
	raw, err := os.ReadFile(lockPath)
	require.NoError(t, err)

	// pnpm 12 起 lockfile 是多文档 YAML：第一份只记 pnpm 自身的 packageManagerDependencies
	// （@pnpm/exe.*），项目依赖在后面的文档里；yaml.Unmarshal 只读第一份，要按文档逐个解。
	type lockDoc struct {
		Packages map[string]struct {
			Version    string `yaml:"version"`
			Resolution struct {
				Directory string `yaml:"directory"`
				Type      string `yaml:"type"`
			} `yaml:"resolution"`
		} `yaml:"packages"`
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var pinned []string
	const wirePackage = "@agentre-hub/agentre-wire@"
	for {
		var lock lockDoc
		err := dec.Decode(&lock)
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err)
		for key, entry := range lock.Packages {
			if len(key) > len(wirePackage) && key[:len(wirePackage)] == wirePackage {
				version := entry.Version
				if version == "" && entry.Resolution.Type == "directory" && entry.Resolution.Directory != "" {
					pkgJSON, err := os.ReadFile(filepath.Join(repoRoot, "frontend", entry.Resolution.Directory, "package.json"))
					require.NoError(t, err)
					var pkg struct {
						Version string `json:"version"`
					}
					require.NoError(t, json.Unmarshal(pkgJSON, &pkg))
					version = pkg.Version
				}
				pinned = append(pinned, version)
			}
		}
	}
	require.Len(t, pinned, 1, "锁文件里应当只钉住一个 @agentre-hub/agentre-wire")
	require.NotEmpty(t, pinned[0], "锁文件没记下 @agentre-hub/agentre-wire 的版本")
	return pinned[0]
}

// Given 这个仓库在两条轴上钉同一份 wire 协议 —— go.mod 里 pkg/wire 的 Go module
// revision，与 frontend/pnpm-lock.yaml 里 @agentre-hub/agentre-wire 的 npm pin —— 两边各
// 自有一个客户端在握手里自报版本（Go 侧 mirror_svc，浏览器侧 relay client 的
// PROTOCOL_VERSION）；When 把 npm 那一侧钉住的包版本，与 Go 那一侧从已钉 module 的
// schema 里读出来的 Protocol 对比；Then 两者逐字相等。
//
// 这条守卫已经不是「Go 常量复述了 npm pin」了：Protocol 现在直接来自 schema 自报的那
// 一格，没有抄本可漂。它改瞄准的是另一件事 —— 同一次构建里，浏览器打包的那份 wire 与
// Go 链接的那份 wire 必须声明同一代协议。下面的 TestPins_ 要求两条 pin 指向同一 commit，
// 这条是同一件事的语义面：比的是真的那个版本值，而不是 commit 相等这个代理。
func TestProtocol_GivenTheGoAndNpmPinsOfTheWireProtocol_WhenCompared_ThenBothDeclareTheSameVersion(t *testing.T) {
	t.Parallel()

	require.Equal(t, pinnedWireVersion(t), wireversion.Protocol,
		"go.mod 里 pkg/wire 的 pin 与 frontend/pnpm-lock.yaml 里 @agentre-hub/agentre-wire 的 pin 必须声明同一代协议")
}

// Given 这个仓库从桌面端仓库取四份东西（Go 的 pkg/wire、pkg/syncwire 与 npm 的
// agentre-wire、agentre-ui），各自钉不可变提交；When 对比 go.mod、package.json 与锁文件；
// Then 四处是同一个提交，锁文件装的也是它。少对一处，同一次构建里就会混着两代契约。
func TestPins_GivenTheFourSharedArtifacts_WhenCompared_ThenTheyUseTheSameCommit(t *testing.T) {
	t.Parallel()

	_, filename, _, ok := runtime.Caller(0)
	require.True(t, ok, "resolve guard test path")
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(filename), "..", "..", ".."))
	read := func(parts ...string) string {
		raw, err := os.ReadFile(filepath.Join(append([]string{repoRoot}, parts...)...))
		require.NoError(t, err)
		return string(raw)
	}

	manifest, lock, goMod := read("frontend", "package.json"), read("frontend", "pnpm-lock.yaml"), read("go.mod")

	// 本地联调形态（go.mod 带 replace、frontend/package.json 带 file:/link:）同样要求四处
	// 指向同一份本地桌面端检出目录，不能一半走本地、一半走远端提交。
	if usesLocalSharedArtifacts(manifest, goMod) {
		assertLocalSharedArtifactsAligned(t, repoRoot, manifest, lock, goMod)
		return
	}

	pinned := regexp.MustCompile(`"@agentre-hub/agentre-wire": "github:agentre-hub/agentre#([0-9a-f]{40})&path:`).FindStringSubmatch(manifest)
	require.Len(t, pinned, 2, "frontend/package.json 必须把 agentre-wire 钉到完整提交")
	commit := pinned[1]

	require.Contains(t, manifest, `"@agentre-hub/agentre-ui": "github:agentre-hub/agentre#`+commit+`&path:`,
		"agentre-ui 必须与 agentre-wire 钉到同一个提交")
	for _, module := range []string{"wire", "syncwire"} {
		match := regexp.MustCompile(`agentre/pkg/` + module + ` v0\.0\.0-[0-9]{14}-([0-9a-f]{12})\n`).FindStringSubmatch(goMod)
		require.Len(t, match, 2, "go.mod 必须把 pkg/%s 钉到 pseudo-version", module)
		require.Equal(t, commit[:12], match[1], "go.mod 的 pkg/%s 必须与前端两个包钉到同一个提交", module)
	}

	resolved := regexp.MustCompile(`agentre-hub/agentre(?:/tar\.gz/|#|\.git#)([0-9a-f]{40})`).FindAllStringSubmatch(lock, -1)
	require.NotEmpty(t, resolved, "锁文件里没有桌面端仓库的提交；守卫什么都没查")
	for _, match := range resolved {
		require.Equal(t, commit, match[1], "锁文件装的必须是钉住的那个提交")
	}
}

func usesLocalSharedArtifacts(manifest, goMod string) bool {
	if regexp.MustCompile(`github\.com/agentre-hub/agentre/pkg/(wire|syncwire)\s*=>`).MatchString(goMod) {
		return true
	}
	return regexp.MustCompile(`"@agentre-hub/agentre-(wire|ui)":\s*"(file|link):`).MatchString(manifest)
}

func assertLocalSharedArtifactsAligned(t *testing.T, repoRoot, manifest, lock, goMod string) {
	t.Helper()
	resolveLocal := func(base, raw string) string {
		if filepath.IsAbs(raw) {
			return filepath.Clean(raw)
		}
		return filepath.Clean(filepath.Join(base, raw))
	}
	var pkgJSON struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	require.NoError(t, json.Unmarshal([]byte(manifest), &pkgJSON))

	goReplace := func(module string) string {
		re := regexp.MustCompile(`github\.com/agentre-hub/agentre/pkg/` + module + `\s*=>\s*(\S+)`)
		m := re.FindStringSubmatch(goMod)
		require.Len(t, m, 2, "本地联调时 go.mod 必须用 replace 指向 pkg/%s", module)
		return resolveLocal(repoRoot, m[1])
	}
	wireDir := goReplace("wire")
	syncwireDir := goReplace("syncwire")
	require.Equal(t, filepath.Join("pkg", "wire"), filepath.Join(filepath.Base(filepath.Dir(wireDir)), filepath.Base(wireDir)))
	siblingRoot := filepath.Dir(filepath.Dir(wireDir))
	require.Equal(t, filepath.Join(siblingRoot, "pkg", "syncwire"), syncwireDir,
		"go.mod 的 pkg/wire 与 pkg/syncwire replace 必须指向同一份检出")

	frontendDir := filepath.Join(repoRoot, "frontend")
	for _, name := range []string{"agentre-wire", "agentre-ui"} {
		spec := pkgJSON.Dependencies["@agentre-hub/"+name]
		var rel string
		switch {
		case strings.HasPrefix(spec, "file:"):
			rel = strings.TrimPrefix(spec, "file:")
		case strings.HasPrefix(spec, "link:"):
			rel = strings.TrimPrefix(spec, "link:")
		default:
			require.Failf(t, "local artifact mismatch", "本地联调时 frontend/package.json 的 @agentre-hub/%s 必须使用 file:/link: 指向同一份检出，当前为 %q", name, spec)
		}
		want := filepath.Join(siblingRoot, "frontend", "packages", name)
		require.Equal(t, want, resolveLocal(frontendDir, rel),
			"frontend/package.json 的 @agentre-hub/%s 必须与 go.mod replace 指向同一份检出", name)
		require.Contains(t, lock, "@agentre-hub/"+name+"@", "pnpm-lock.yaml 必须包含 @agentre-hub/%s", name)
	}
}
