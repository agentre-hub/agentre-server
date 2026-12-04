package deploy

import (
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Dockerfile 的前端编译段只会在真正打镜像时才被执行，Go 测试和 Vitest 都覆盖不到它。
// 曾经这里写死 `corepack enable`，而基础镜像是 node:26-alpine —— Node 26 已不再随包附带
// corepack，整个镜像构建断在第一步。这个测试守住两件事：不用 corepack，pnpm 版本只在
// frontend/package.json 的 packageManager 里维护。

const (
	dockerfilePath  = "Dockerfile"
	packageJSONPath = "../frontend/package.json"
)

func readFile(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(content)
}

// webStage 取出 `FROM ... AS web` 到下一个 FROM 之间的内容。
func webStage(t *testing.T, dockerfile string) string {
	t.Helper()

	lines := strings.Split(dockerfile, "\n")
	start := -1
	for i, line := range lines {
		switch {
		case start < 0 && strings.HasSuffix(strings.TrimSpace(line), "AS web"):
			start = i + 1
		case start >= 0 && strings.HasPrefix(strings.TrimSpace(line), "FROM "):
			return strings.Join(lines[start:i], "\n")
		}
	}
	require.NotEqual(t, -1, start, "Dockerfile 里找不到前端阶段 FROM ... AS web")

	return strings.Join(lines[start:], "\n")
}

// pinnedPnpmVersion 从 packageManager 推导 pnpm 版本，测试本身不复制版本号。
func pinnedPnpmVersion(t *testing.T) string {
	t.Helper()

	var pkg struct {
		PackageManager string `json:"packageManager"`
	}
	require.NoError(t, json.Unmarshal([]byte(readFile(t, packageJSONPath)), &pkg))
	require.True(t, strings.HasPrefix(pkg.PackageManager, "pnpm@"),
		"package.json 的 packageManager 应为 pnpm@<version>，实际是 %q", pkg.PackageManager)

	return strings.TrimPrefix(pkg.PackageManager, "pnpm@")
}

func TestWebStageDoesNotUseCorepack(t *testing.T) {
	t.Parallel()

	dockerfile := readFile(t, dockerfilePath)

	require.NotContains(t, strings.ToLower(dockerfile), "corepack",
		"node:26-alpine 不带 corepack，前端阶段不能用它装 pnpm")
	require.NotContains(t, dockerfile, "|| true",
		"构建步骤不允许吞掉失败")
}

func TestWebStageDerivesPnpmVersionFromPackageManager(t *testing.T) {
	t.Parallel()

	expected := pinnedPnpmVersion(t)
	stage := webStage(t, readFile(t, dockerfilePath))

	require.NotContains(t, stage, expected,
		"Dockerfile 不能写死 pnpm 版本，应从 frontend/package.json 的 packageManager 推导")

	// 取出 Dockerfile 里真正执行的版本推导命令，在仓库根目录跑一遍，确认它读的是
	// package.json 且推导结果就是 pin 住的那个版本。
	derive := regexp.MustCompile(`PNPM_VERSION="\$\((.+)\)"`).FindStringSubmatch(stage)
	require.Len(t, derive, 2, "前端阶段应有一条 PNPM_VERSION=\"$(...)\" 的推导命令")

	cmd := exec.Command("sh", "-c", derive[1])
	cmd.Dir = ".." // 仓库根目录，等价于 Dockerfile 里的 WORKDIR /src
	out, err := cmd.Output()
	require.NoError(t, err, "推导命令执行失败：%s", derive[1])
	require.Equal(t, expected, strings.TrimSpace(string(out)),
		"推导出的 pnpm 版本必须等于 package.json 的 packageManager")
}

func TestWebStageInstallsPnpmFromNpmRegistry(t *testing.T) {
	t.Parallel()

	stage := webStage(t, readFile(t, dockerfilePath))

	require.Contains(t, stage, "ARG NPM_REGISTRY=", "NPM_REGISTRY 构建参数应保留")
	global := regexp.MustCompile(`npm install -g[^\n]*`).FindString(stage)
	require.Contains(t, global, "pnpm@${PNPM_VERSION}", "应用 package.json 推导出的版本安装 pnpm")
	require.Contains(t, global, `--registry="${NPM_REGISTRY}"`, "安装 pnpm 应走 NPM_REGISTRY")

	install := regexp.MustCompile(`(?m)^RUN[^\n]*pnpm install[^\n]*$`).FindString(stage)
	require.NotEmpty(t, install, "前端阶段应有 pnpm install")
	require.Contains(t, install, `--registry="${NPM_REGISTRY}"`, "安装前端依赖应走 NPM_REGISTRY")
	require.Contains(t, install, "--frozen-lockfile", "安装前端依赖应锁定 lockfile")
}
