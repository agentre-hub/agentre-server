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

健康检查应返回 `data.status=ok`、`data.db_ping=true`、`data.redis=true`。数据位于仓库根的 `data/mysql`、`data/redis`，删除即清空。Compose 使用 MySQL `9.7.2`；升级前备份并确认官方升级路径。MySQL `max_allowed_packet` 不要低于 `8 MiB`。

配置文件放在 `deploy/`：`.env` 负责镜像、端口、公开 URL、数据库、Redis、OAuth 等变量；`config.docker.yaml` 负责其余配置并挂载到 `/app/configs/config.yaml`。变量模板见 [`.env.example`](.env.example)。常用变量：`SERVER_IMAGE`、`SERVER_PUBLIC_URL`、`DB_DSN`、`REDIS_ADDR`、`REDIS_PASSWORD`、`GH_CLIENT_ID`、`GH_CLIENT_SECRET`、`TRUSTED_PROXIES`、`PROVIDER_KEY_ENCRYPTION_KEY`、`PROVIDER_KEY_ENCRYPTION_OLD_KEYS`。公开 URL 必须是浏览器实际访问地址；仅在前置反代时设置 `TRUSTED_PROXIES`。

供应商 API key 在库里以 AES-256-GCM 加密存放，密钥来自 `server.provider_key_encryption_key`（env `AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_KEY`，`openssl rand -base64 32` 生成），不进数据库。库里没有加密的 key 时可以不配，但保存带 key 的供应商会报错；取值不是 base64 编码的 32 字节、库里有密文却没配密钥、或密文用的密钥没有配置时，启动失败且不改数据。首次部署用空库，并提前设好、备份这把密钥（与数据库备份分开存放）；以后更换按[更换加密密钥](#更换加密密钥)进行。

GitHub OAuth 回调地址：`<SERVER_PUBLIC_URL>/v1/auth/oauth/github/callback`。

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

镜像默认读取 `/app/configs/config.yaml`；可用环境变量覆盖 `db.dsn`、`redis.*`、`server.public_url`、`server.oauth.github.*`、`server.trusted_proxies`、`server.provider_key_encryption_key`、`server.provider_key_encryption_old_keys`（env 为 `AGENTRE_SERVER_PROVIDER_KEY_ENCRYPTION_OLD_KEYS`）。整份替换配置可挂载到该路径，或追加 `--config /path/to/config.yaml`。本地构建：`make docker`。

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

Chart 只部署 server。除 ConfigMap 中的 etcd 引导信息外，其余配置必须预先写入 `/config/<env>/agentre-server/`；缺键不会回退默认值。供应商 key 的加密密钥同样在 etcd 的 `server` 段里：`provider_key_encryption_key`，换密钥期间再加 `provider_key_encryption_old_keys`。用 `helm status`、`kubectl get pods` 和 `/v1/healthz` 验证。模板见 [`helm/values.yaml`](helm/values.yaml)。

路由用 Gateway API HTTPRoute（`templates/httproute.yaml`），挂到集群入口 Gateway `gateway/public`（Traefik，由 codfrm/k3s-deployment 的 `gateway/` 管理）。证书按 SNI 在网关上选，chart 不再引用证书 secret；HSTS `max-age=31536000; includeSubDomains` 由网关全局下发。端口转发子域挂在同一条路由上：`--set-string httpRoute.forwardHost='*.fw.agentrehub.com'`，并在 etcd 里配 `server.port_forward.base_domain`（与 host 去掉 `*.` 一致）；两者都不配则不提供转发。通配证书（DNS-01，放在 gateway 命名空间并加进 Gateway 的 certificateRefs）与通配 DNS 是部署前提，不由 chart 创建。dev 上的转发域是 `*.fw.agentre.docker.local`，由 docker.local 上的 AdGuard 解析，同样要在 etcd 的 dev 配置里写 `base_domain`。

## 更换加密密钥

每段密文都带着所用密钥的编号（由密钥单向算出，反推不出密钥）。新密文只用当前密钥，旧密钥只用来解密。不要滚动更换：还在用旧配置的副本打不开新密文，也会继续用原密钥写入。

1. 用 `openssl rand -base64 32` 生成新密钥并备份，原密钥的备份先留着。
2. 停掉全部副本并备份数据库（见[停机发布](#停机发布)）。
3. 把原密钥加进 `server.provider_key_encryption_old_keys`（一个逗号分隔的字符串，不是列表），新密钥填进 `server.provider_key_encryption_key`。已有的旧密钥在出现第 5 步的提示之前也要留着。单机 Compose 对应 `.env` 的 `PROVIDER_KEY_ENCRYPTION_OLD_KEYS` 与 `PROVIDER_KEY_ENCRYPTION_KEY`。
4. 启动。server 在迁移之后、对外服务之前先检查全部供应商（包括已删除、还没清理的），有一段密文的密钥没有配置就启动失败、什么都不改，错误里有 `provider key encryption is misconfigured` 与缺的密钥编号；检查通过后把旧密钥的内容换成当前密钥。这一步不改同步版本与更新时间，不触发同步；中断了再启动一次会接着做，多个副本同时启动也没有问题。
5. 日志出现 `old provider key encryption keys are no longer used and can be removed` 之后，才能清空 `provider_key_encryption_old_keys` 并重启。只有全部内容（包括已删除、还没清理的）都不再使用任何旧密钥时才有这条提示。换密钥之前的数据库备份仍然要用当时的密钥才能打开，还要用那些备份时就不能丢掉旧密钥的备份。

没有提示而是出现 `old provider key encryption keys are still in use and must be kept` 时，日志里的 `userId`、`syncId` 指出仍在使用旧密钥的供应商：它的密文已经损坏、无法重新加密，或者换的过程中有副本还在用原密钥写入。旧密钥必须继续留在配置里，否则下次启动会失败。再启动一次会重新检查；仍然出现就是密文损坏。

`stored provider api key is damaged, left unchanged` 表示那个供应商存着的值不是密文或已经损坏。它不影响启动，数据也保持原样，但该账号的桌面端拉取到它时会报错。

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

`healthz` 不通过时检查 MySQL/Redis 地址、凭据及日志；`load config: context deadline exceeded` 检查 etcd 网络、端点和密码；`etcd ... not found` 检查配置键；登录失效时检查公开 URL、反代和 `TRUSTED_PROXIES`。E2E 见 [`../e2e/README.md`](../e2e/README.md)。
