ARG NODE_IMAGE=node:26-alpine
ARG GO_IMAGE=golang:1.27-alpine
ARG RUNTIME_IMAGE=alpine:3.21

FROM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY=https://registry.npmjs.org
ENV npm_config_registry=${NPM_REGISTRY} \
    CI=true
WORKDIR /src
# 只先拷 pin 文件，pnpm 安装层不随前端源码变化
COPY frontend/package.json ./frontend/package.json
# Node 26 不再内置包管理器垫片,pnpm 版本只从 package.json 的 packageManager 取
RUN PNPM_VERSION="$(sed -n 's/.*"packageManager": *"pnpm@\([^"]*\)".*/\1/p' frontend/package.json)" \
 && test -n "${PNPM_VERSION}" \
 && npm install -g --registry="${NPM_REGISTRY}" "pnpm@${PNPM_VERSION}"
COPY frontend ./frontend
RUN cd frontend && pnpm install --frozen-lockfile --registry="${NPM_REGISTRY}" && pnpm build

FROM ${GO_IMAGE} AS go
ARG GOPROXY=https://proxy.golang.org,direct
ARG VERSION=dev
ARG COMMIT=unknown
ENV GOPROXY=${GOPROXY}
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/frontend/dist ./internal/web/dist
RUN CGO_ENABLED=0 go build -ldflags "-s -w \
      -X github.com/agentre-hub/agentre-server/internal/buildinfo.Version=${VERSION} \
      -X github.com/agentre-hub/agentre-server/internal/buildinfo.Commit=${COMMIT}" \
      -o /out/server ./cmd/server
# 运行段是 distroless、没有 shell，data/ 只能在这里建好再整目录 COPY 过去：没配加密密钥
# 时服务端要往 data/secret.key 写一把。空目录 COPY 不会创建目标，所以放一个占位文件；
# --chown 让 65532 能写（具名数据卷首次使用时从镜像目录继承属主）。
RUN mkdir -p /out/data && touch /out/data/.keep

FROM ${RUNTIME_IMAGE}
# 托管 git 仓库需要在运行镜像里调用 git；同时保持以非 root uid 65532 运行。
RUN apk add --no-cache git ca-certificates tzdata \
 && addgroup -g 65532 -S agentre \
 && adduser -u 65532 -S -G agentre -h /app -s /sbin/nologin agentre \
 && mkdir -p /app/data /app/configs \
 && chown -R 65532:65532 /app/data
WORKDIR /app
COPY --from=go --chown=65532:65532 /out/data /app/data
COPY --from=go /out/server /app/server
# 默认配置直接用 compose 那份,它本来就是照容器写的。compose 仍把同一个文件挂到
# 同一位置(改配置不用重打镜像),helm 用自己的 configmap,只有 docker run 吃这份。
COPY deploy/config.docker.yaml /app/configs/config.yaml
EXPOSE 8443
USER 65532:65532
ENTRYPOINT ["/app/server"]
