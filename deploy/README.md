# 部署

`agentre-server` 将前端嵌入单个静态二进制，默认监听 `8443`，运行时不需要 Nginx。

| 文件 | 用途 |
| --- | --- |
| `docker-compose.yml`、`.env.example` | 单机 Compose（server、MySQL、Redis） |
| `Dockerfile`、`config.docker.yaml` | 生产镜像及默认配置 |
| `docker-compose.dev.yml` | dev 目标机（外部 MySQL/Redis/etcd） |
| `Dockerfile.bin` | 装载流水线编好的二进制，两条 Gitea 流水线共用 |
| `helm/` | Kubernetes chart（外部 MySQL/Redis/etcd） |

## Compose 单机

```bash
cp deploy/.env.example deploy/.env
docker compose -f deploy/docker-compose.yml up -d
curl http://localhost:8443/v1/healthz
```

健康检查应返回 `data.status=ok`、`data.db_ping=true`、`data.redis=true`。MySQL 与 Redis 的数据位于仓库根的 `data/mysql`、`data/redis`，删除即清空；服务端的 `data/`（自动生成的加密密钥、托管 git 仓库目录 `data/git` 与审阅附件目录 `data/attachments` 都在里面，托管仓库与附件共用同一账号存储配额）在具名卷 `server-data` 里。运行镜像基于 Alpine 并包含 `git`，继续以非 root `65532:65532` 与只读根文件系统运行（可写目录仅 `/app/data` 与 `/tmp`）。Helm chart 默认创建 `ReadWriteMany` PVC（`persistence.storageClass`，缺省 `ssd-nfs-client`）并挂载到 `/app/data`（`fsGroup: 65532`），同时挂载 `/tmp` `emptyDir`。Compose 使用 MySQL `9.7.2`；升级前备份并确认官方升级路径。MySQL `max_allowed_packet` 不要低于 `8 MiB`。

安装带界面的插件时，服务端会先下载并核对，一次请求最长约 150 秒才有应答：前置的反向代理、网关或 CDN 的响应超时不能短于它，否则慢的来源会装不上（见 [`docs/architecture.md`](../docs/architecture.md#plugins-with-an-interface)）。下载与解包写在 `/tmp`，单次解包上限 500 MB，每个副本最多同时 4 个；`/tmp` 挂成 tmpfs 时占的是内存。

配置文件放在 `deploy/`：`.env` 负责镜像、端口、公开 URL、数据库、Redis、OAuth 等变量；`config.docker.yaml` 负责其余配置并挂载到 `/app/configs/config.yaml`。变量模板见 [`.env.example`](.env.example)。常用变量：`SERVER_IMAGE`、`SERVER_PUBLIC_URL`、`DB_DSN`、`REDIS_ADDR`、`REDIS_PASSWORD`、`GH_CLIENT_ID`、`GH_CLIENT_SECRET`、`ENCRYPTION_KEY`、`ENCRYPTION_OLD_KEYS`。公开 URL 必须是浏览器实际访问地址。

配置文件里只剩部署前就要知道的几项：监听地址、数据库、Redis、日志级别、公开 URL、GitHub OAuth 与加密密钥。限流、有效期、注册规则、可信代理、端口转发域名这些运行设置不进配置文件——部署后由管理员在后台「设置」里改，几秒内全部副本生效，不用重启。反代后面部署时，在「设置 › 网络 › 可信代理」里填那一跳的地址或网段：只有这些地址转发来的 `X-Forwarded-For` 才算来源 IP，空表示谁都不信。

配置文件里如果还留着这些已经搬走的键，启动照常，日志会打一条警告列出它们——那些值不再生效。

供应商 API key 与自动化 Webhook 的地址 token / 签名密钥在库里都以 AES-256-GCM 加密存放，用的是由服务端主密钥 `server.encryption_key`（master key，env `AGENTRE_SERVER_ENCRYPTION_KEY`）按用途派生的子密钥；主密钥不进数据库。**不配也能用**：首次启动会自己生成一把写进 `data/secret.key`（权限 `0600`），显式配置优先。取值不是 base64 编码的 32 字节、数据库里有校验值而当前密钥对不上、或密文用的密钥没有配置（没放进 `encryption_old_keys`）时，启动失败且不改数据。密钥怎么存、怎么备份见[主密钥的存放](#主密钥的存放)；以后更换按[更换加密密钥](#更换加密密钥)进行。

GitHub OAuth 回调地址：`<SERVER_PUBLIC_URL>/v1/auth/oauth/github/callback`。

**部署完立即自己登录一次。** 第一个建成的账号自动成为管理员（之后由管理员在后台授予别人）；公网部署时谁先登录谁就是管理员。管理员在控制台左下角的用户菜单里进入「管理后台」。

## 单容器

已有数据库和 Redis 时可直接运行（数据库需预先创建，服务会执行迁移）：

```bash
docker run -d --name agentre-server -p 8443:8443 \
  -e AGENTRE_SERVER_DB_DSN="user:pass@tcp(db:3306)/agentre?charset=utf8mb4&parseTime=True&loc=Local&interpolateParams=true&timeout=5s&readTimeout=60s&writeTimeout=60s" \
  -e AGENTRE_SERVER_REDIS_ADDR='redis:6379' \
  -e AGENTRE_SERVER_PUBLIC_URL='http://host:8443' \
  ghcr.io/agentre-hub/agentre-server:latest
curl http://localhost:8443/v1/healthz
```

镜像默认读取 `/app/configs/config.yaml`；可用环境变量覆盖 `db.dsn`、`redis.*`、`server.public_url`、`server.oauth.github.*`、`server.encryption_key`、`server.encryption_old_keys`（env 为 `AGENTRE_SERVER_ENCRYPTION_OLD_KEYS`）。整份替换配置可挂载到该路径，或追加 `--config /path/to/config.yaml`。本地构建：`make docker`。

不挂 `/app/data` 时自动生成的密钥在容器文件系统里，容器删除重建就跟丢了：补救办法见[主密钥的存放](#主密钥的存放)。

## Dev 目标机

Gitea 的 `dev` 流水线在 runner 执行 `make build`，通过 runner 自带的 OpenSSH 将二进制和编排文件放到 `/srv/agentre-dev/`，目标机用 `Dockerfile.bin` 构建固定镜像 `agentre-server:dev`。该链路不经过 registry，也不创建 MySQL/Redis/etcd；dev 流水线不校验目标机 host key，严格环境应改为由管理员预置 `known_hosts`，不要在流水线里动态扫描后立即信任。

一次性准备：创建 `/srv/agentre-dev/config.yaml`（`env: dev`、`source: etcd`），确保容器用户 `65532` 可读；将 etcd 的 `/config/dev/agentre-server/logger` 中 `logFile.enable` 设为 `false`；配置 Gitea secret `DEV_SSH_KEY`。

```bash
cd /srv/agentre-dev
docker build -f Dockerfile.bin -t agentre-server:dev bin
docker compose -f docker-compose.dev.yml up -d --force-recreate
docker compose -f docker-compose.dev.yml logs -f server
curl http://<目标机>:8443/v1/healthz
```

替换 `bin/server` 后必须重新构建。业务配置在 etcd，修改后无需重新部署。

## Kubernetes / Helm

```bash
helm upgrade --install agentre-server ./deploy/helm \
  --set image.repository=your-registry/agentre-server --set image.tag=latest \
  --set appConfig.env=prod --set-string etcdConfig.endpoints[0]=etcd.example:2379 \
  --set-string etcdConfig.password='***'
```

Chart 只部署 server。除 ConfigMap 中的 etcd 引导信息外，其余部署期配置必须预先写入 `/config/<env>/agentre-server/`；缺键不会回退默认值。运行设置（限流、有效期、可信代理、端口转发域名等）不写进 etcd，部署后由管理员在后台「设置」里改。服务端主密钥由 chart 生成的 Secret 以 `AGENTRE_SERVER_ENCRYPTION_KEY` 注入（见[主密钥的存放](#主密钥的存放)），不需要写进 etcd。用 `helm status`、`kubectl get pods` 和 `/v1/healthz` 验证。模板见 [`helm/values.yaml`](helm/values.yaml)。

路由用 Gateway API HTTPRoute（`templates/httproute.yaml`），挂到集群入口 Gateway `gateway/public`（Traefik，由 codfrm/k3s-deployment 的 `gateway/` 管理）。证书按 SNI 在网关上选，chart 不再引用证书 secret；HSTS `max-age=31536000; includeSubDomains` 由网关全局下发。端口转发子域挂在同一条路由上：`--set-string httpRoute.forwardHost='*.fw.agentrehub.com'`，并在后台「设置 › 网络」里填端口转发域名（与 host 去掉 `*.` 一致）；两者都不配则不提供转发。域名还可以写成 `*-fw.agentrehub.com`：地址是 `<前缀>-fw.agentrehub.com`，`*.agentrehub.com` 的证书就能覆盖（Cloudflare 免费证书只到一级子域）。这时 `forwardHost` 要填 `*.agentrehub.com`（Gateway 的通配只能是整段标签），通配 DNS 同样是 `*.agentrehub.com`；这个域下除控制台地址和带 `-fw` 后缀的名字以外，到达服务的请求一律答 404，所以给同一个服务配了别的控制台域名时不要用这种写法。通配证书（DNS-01，放在 gateway 命名空间并加进 Gateway 的 certificateRefs）与通配 DNS 是部署前提，不由 chart 创建。dev 上的转发域是 `*.fw.agentre.docker.local`，由 docker.local 上的 AdGuard 解析，同样要在后台「设置 › 网络」里填这个域名。

## 主密钥的存放

不配显式的 `server.encryption_key` / `AGENTRE_SERVER_ENCRYPTION_KEY` 时，服务端首次启动自己生成一把写进工作目录下的 `data/secret.key`；显式配置优先。密钥丢了，库里所有加密的供应商 key 都打不开，所以**单独备份，别只跟着数据库一起备**。

- **Compose：** 具名卷 `server-data` 挂到 `/app/data`，容器重建、升级镜像都还在。用 `docker run` 时也要挂这个目录（`-v agentre-data:/app/data`），否则容器重建就换了一把新密钥。
- **Helm：** 首装生成 Secret（键名 `encryption-key`），升级时沿用已有的值，`helm uninstall` 也不删（`helm.sh/resource-policy: keep`）。集群里只有这一份，用 `kubectl -n <namespace> get secret <release>-agentre-server -o jsonpath='{.data.encryption-key}'` 导出来另存。要换成自备的 Secret 就把名字填进 `encryptionKey.existingSecret`；那把密钥原本写在 etcd 或本地文件里的，先搬进 Secret 再升级，否则 chart 会生成新的一把。
- **单容器：** 不挂 `/app/data` 也不传 `AGENTRE_SERVER_ENCRYPTION_KEY` 时，密钥只活在容器里，`docker rm` 之后就没了。补救：挂一个卷（`-v agentre-data:/app/data`），或自己生成后显式传 `-e AGENTRE_SERVER_ENCRYPTION_KEY="$(openssl rand -base64 32)"` 并备份。

## 更换加密密钥

每段密文都带着所用主密钥的编号（由主密钥单向算出，反推不出密钥）。新密文只用当前主密钥，旧主密钥只用来解密。不要滚动更换：还在用旧配置的副本打不开新密文，也会继续用原密钥写入。

1. 用 `openssl rand -base64 32` 生成新主密钥并备份，原密钥的备份先留着（Helm 部署换掉 Secret 里的值，单机 Compose 改 `.env`）。
2. 停掉全部副本并备份数据库（见[停机发布](#停机发布)）。
3. 把原主密钥加进 `server.encryption_old_keys`（一个逗号分隔的字符串，不是列表），新主密钥填进 `server.encryption_key`。已有的旧密钥在出现第 5 步的提示之前也要留着。单机 Compose 对应 `.env` 的 `ENCRYPTION_OLD_KEYS` 与 `ENCRYPTION_KEY`。
4. 启动。server 在迁移之后、对外服务之前先只读检查全部供应商（包括已删除、还没清理的）与全部自动化 Webhook（包括对应自动化已删除或孤立的行），任意一处密文的密钥没有配置就启动失败、什么都不改，错误里有 `provider key encryption is misconfigured` 或 `automation webhook encryption is misconfigured` 与缺的密钥编号；检查通过后把旧密钥的内容换成当前密钥。供应商这一步不改同步版本与更新时间、不触发同步，Webhook 这一步不动 `token_digest`（既有地址持续可用）与更新时间、空签名密钥保持为空；中断了再启动一次会接着做，多个副本同时启动也没有问题。
5. 日志出现 `old encryption keys are no longer used and can be removed` 之后，才能清空 `encryption_old_keys` 并重启。只有全部供应商与全部自动化 Webhook（包括已删除或孤立的行）都不再使用任何旧密钥时才有这条提示。换密钥之前的数据库备份仍然要用当时的密钥才能打开，还要用那些备份时就不能丢掉旧密钥的备份。

没有提示而是出现 `old encryption keys are still in use and must be kept` 时，日志里的 `userId`、`syncId`（供应商）或 `userId`、`automationSyncId`（自动化 Webhook）指出仍在使用旧密钥的行：它的密文已经损坏、无法重新加密，或者换的过程中有副本还在用原密钥写入。旧密钥必须继续留在配置里，否则下次启动会失败。再启动一次会重新检查；仍然出现就是密文损坏。

`stored provider api key is damaged, left unchanged` 或 `stored automation webhook is damaged, left unchanged` 表示对应行存着的值不是密文或已经损坏。它不影响启动，数据也保持原样，但该账号的桌面端拉取该供应商或访问该 Webhook 时会报错。

## 停机发布

发布不兼容的版本或更换加密密钥时，新旧副本不能同时运行。chart 不固定 `Recreate`，按下面的步骤停机（Deployment 的名字以 `kubectl -n <namespace> get deployment,hpa` 为准）：

1. 记下当前副本数，把副本停到 0，等 Pod 全部退出。副本数为 0 时 HPA 自动停用（`ScalingActive` 为 `False`，原因 `ScalingDisabled`），不会把副本拉起来；没有停用就不要继续。

   ```bash
   kubectl -n <namespace> scale deployment/<name> --replicas=0
   kubectl -n <namespace> get pods -l app.kubernetes.io/instance=<release>   # 应为空
   kubectl -n <namespace> describe hpa <name>                                # 没开自动扩缩容时没有 HPA
   ```

2. 备份数据库。
3. 部署新版本（`helm upgrade` 或流水线），或修改 etcd 里的密钥配置。开着自动扩缩容时 chart 不写 `replicas`，部署之后副本仍是 0；没开时部署会直接按 `replicaCount` 启动，所以换密钥要先改好 etcd 再部署。
4. 把副本恢复到原来的数量，HPA 随之恢复，再确认 `/v1/healthz`。

   ```bash
   kubectl -n <namespace> scale deployment/<name> --replicas=<原副本数>
   kubectl -n <namespace> rollout status deployment/<name>
   ```

单机 Compose：`docker compose -f deploy/docker-compose.yml stop server`，备份数据库，改好镜像或 `.env` 后 `docker compose -f deploy/docker-compose.yml up -d`。

## 镜像与流水线

官方镜像：`ghcr.io/agentre-hub/agentre-server`。`latest`、`vX.Y.Z`、`sha-<commit>` 来自 release workflow；`nightly`、`nightly-YYYYMMDD` 来自 nightly workflow。Gitea 的 `Deploy`（k8s）与 `Deploy dev` 都在 runner 上 `make build`，镜像用 `Dockerfile.bin` 只做一层 COPY；前者架构跟随 runner，后者钉 `linux/amd64`。触发条件和 secrets 以对应 workflow 为准。

## 排障

```bash
docker compose -f deploy/docker-compose.yml ps
docker compose -f deploy/docker-compose.yml logs -f server
kubectl describe pod <pod>
kubectl logs <pod>
```

`healthz` 不通过时检查 MySQL/Redis 地址、凭据及日志；`load config: context deadline exceeded` 检查 etcd 网络、端点和密码；`etcd ... not found` 检查配置键；登录失效时检查公开 URL、反代，以及后台「设置 › 网络」里的可信代理。E2E 见 [`../e2e/README.md`](../e2e/README.md)。
