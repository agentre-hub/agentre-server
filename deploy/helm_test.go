package deploy

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// 加密密钥不再需要部署者手工生成：Compose 把 /app/data 放进具名数据卷，Helm 首装建
// Secret、升级时沿用，两者都把它注成 AGENTRE_SERVER_ENCRYPTION_KEY。这组测试守住三件
// 容易在改部署文件时悄悄丢掉的事：镜像里 /app/data 归 65532、编排真的挂了具名卷、
// Secret 只在首装生成一次。

const (
	composePath       = "docker-compose.yml"
	composeDevPath    = "docker-compose.dev.yml"
	dockerfileBinPath = "Dockerfile.bin"
	dataMountPath     = "/app/data"
	runAsUser         = "65532:65532"
	helmDir           = "helm"
	encryptionKeyEnv  = "AGENTRE_SERVER_ENCRYPTION_KEY"
)

// runtimeStage 取最后一个 FROM（运行段）到文件末尾的内容。
func runtimeStage(t *testing.T, dockerfile string) string {
	t.Helper()

	lines := strings.Split(dockerfile, "\n")
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "FROM ") {
			start = i + 1
		}
	}
	require.NotEqual(t, -1, start, "找不到运行段")

	return strings.Join(lines[start:], "\n")
}

// namedStage 取 `FROM ... AS <name>` 到下一个 FROM 之间的内容。
func namedStage(t *testing.T, dockerfile, name string) string {
	t.Helper()

	lines := strings.Split(dockerfile, "\n")
	start := -1
	for i, line := range lines {
		switch {
		case start < 0 && strings.HasSuffix(strings.TrimSpace(line), "AS "+name):
			start = i + 1
		case start >= 0 && strings.HasPrefix(strings.TrimSpace(line), "FROM "):
			return strings.Join(lines[start:i], "\n")
		}
	}
	require.NotEqual(t, -1, start, "Dockerfile 里找不到阶段 %s", name)

	return strings.Join(lines[start:], "\n")
}

func TestRuntimeStageCreatesWritableDataDir(t *testing.T) {
	t.Parallel()

	for _, path := range []string{dockerfilePath, dockerfileBinPath} {
		content := readFile(t, path)
		stage := runtimeStage(t, content)

		// 运行段是 distroless static，镜像里既没有 shell 也没有 mkdir：RUN 一定构建失败
		require.NotContains(t, stage, "\nRUN ", "%s 的运行段没有 shell，不能 RUN", path)
		require.Contains(t, stage, "USER "+runAsUser, "%s 的运行段应以 %s 运行", path, runAsUser)

		// data/ 目录只能从有 shell 的阶段整目录 COPY 过来，--chown 才会落到目录本身；
		// 目录里得有一个占位文件，否则空目录 COPY 过去目标目录根本不会被创建。
		copyLine := regexp.MustCompile(`(?m)^COPY --from=(\S+) --chown=` + runAsUser + ` /out/data ` + dataMountPath + `$`).
			FindStringSubmatch(stage)
		require.Len(t, copyLine, 2,
			"%s 的运行段应以 %s 身份把准备好的 /out/data COPY 到 %s，否则这个卷不可写", path, runAsUser, dataMountPath)

		source := namedStage(t, content, copyLine[1])
		require.Contains(t, source, "mkdir -p /out/data", "%s 的 %s 阶段应建出 /out/data", path, copyLine[1])
		require.Contains(t, source, "touch /out/data/.keep", "%s 的 %s 阶段应放一个占位文件，空目录 COPY 不会创建目标", path, copyLine[1])
	}
}

type composeFile struct {
	Services map[string]struct {
		Volumes []string `yaml:"volumes"`
	} `yaml:"services"`
	Volumes map[string]any `yaml:"volumes"`
}

func TestComposeMountsNamedVolumeForDataDir(t *testing.T) {
	t.Parallel()

	for _, path := range []string{composePath, composeDevPath} {
		var compose composeFile
		require.NoError(t, yaml.Unmarshal([]byte(readFile(t, path)), &compose), "%s 应能被解析", path)

		server, ok := compose.Services["server"]
		require.True(t, ok, "%s 应有 server 服务", path)

		// 宿主机上的 bind mount 是 root 所有，容器里的 65532 写不进去，只能用具名卷
		// （首次使用时从镜像目录继承属主）。
		var source string
		for _, volume := range server.Volumes {
			parts := strings.Split(volume, ":")
			if len(parts) >= 2 && parts[1] == dataMountPath {
				source = parts[0]
			}
		}
		require.NotEmpty(t, source, "%s 的 server 应把某个体积挂到 %s", path, dataMountPath)
		require.NotContains(t, []string{".", "/"}, source[:1], "%s 的 %s 不能是 bind mount", path, dataMountPath)
		require.Contains(t, compose.Volumes, source, "%s 应在顶层 volumes 里声明具名卷 %s", path, source)
	}
}

func helmTemplate(t *testing.T, name string) string {
	t.Helper()

	return readFile(t, helmDir+"/templates/"+name)
}

func TestHelmSecretGeneratesKeyOnceAndKeepsIt(t *testing.T) {
	t.Parallel()

	secret := helmTemplate(t, "secret.yaml")

	// 已有 Secret 的部署不归 chart 管
	require.Contains(t, secret, "if not .Values.encryptionKey.existingSecret",
		"配置了 encryptionKey.existingSecret 时 chart 不应再建 Secret")
	require.Contains(t, secret, "kind: Secret")
	require.Contains(t, secret, "encryption-key:", "Secret 的键名必须是 encryption-key")

	// 升级时 lookup 拿得到，就必须沿用旧值；只有首装（lookup 为空）才随机生成，
	// 否则每次 helm upgrade 都会换一把密钥，库里的密文全部打不开。
	require.Contains(t, secret, `lookup "v1" "Secret"`)
	require.Contains(t, secret, `index $existing.data "encryption-key"`,
		"lookup 找到已有 Secret 时应复用它的 encryption-key")
	lookupAt := strings.Index(secret, "lookup")
	randomAt := strings.Index(secret, "randBytes 32 | b64enc")
	require.Less(t, lookupAt, randomAt, "先查已有 Secret，查不到才生成")
	require.NotEqual(t, -1, randomAt, "首装应生成 32 字节随机密钥并 b64enc 进 Secret data")

	// uninstall 不能把唯一的密钥副本删掉
	require.Contains(t, secret, "helm.sh/resource-policy: keep")
}

func TestHelmDeploymentInjectsEncryptionKey(t *testing.T) {
	t.Parallel()

	deployment := helmTemplate(t, "deployment.yaml")

	require.Contains(t, deployment, "name: "+encryptionKeyEnv,
		"deployment 应注入 %s", encryptionKeyEnv)
	require.Contains(t, deployment, "key: encryption-key")
	require.Contains(t, deployment, "secretKeyRef:")

	// 注的 Secret 名要能在已有 Secret 与 chart 自建的之间切换，且两处必须是同一个
	// 名字，否则 Pending 在 CreateContainerConfigError
	helpers := helmTemplate(t, "_helpers.tpl")
	require.Contains(t, helpers, `define "agentre-server.encryptionKeySecretName"`)
	require.Contains(t, helpers, ".Values.encryptionKey.existingSecret",
		"配了自备 Secret 时注入的应是它的名字")
	for _, name := range []string{"secret.yaml", "deployment.yaml"} {
		require.Contains(t, helmTemplate(t, name), `include "agentre-server.encryptionKeySecretName"`,
			"%s 应通过 helper 取 Secret 名", name)
	}

	// values.yaml 要把这个开关写出来，部署者才知道自备 Secret 怎么接
	require.Contains(t, readFile(t, helmDir+"/values.yaml"), "existingSecret:")
}
