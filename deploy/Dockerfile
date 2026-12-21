# OpsHub 多阶段构建：前端 dist + Go 单二进制 + Ansible 执行器 → 单容器镜像（端口 18080）。
# 基础镜像可通过 --build-arg 替换为内网镜像仓库地址：
#   docker build -f deploy/Dockerfile \
#     --build-arg NODE_IMAGE=registry.example.com/library/node:22-alpine \
#     --build-arg GO_IMAGE=registry.example.com/library/golang:1.27.1-alpine \
#     --build-arg RUNTIME_IMAGE=registry.example.com/library/python:3.12-alpine \
#     -t opshub:1.0.1 .
ARG NODE_IMAGE=node:22-alpine
ARG GO_IMAGE=golang:1.27.1-alpine
ARG RUNTIME_IMAGE=python:3.12-alpine

FROM ${NODE_IMAGE} AS fe
ARG NPM_REGISTRY=
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN if [ -n "$NPM_REGISTRY" ]; then npm config set registry "$NPM_REGISTRY"; fi \
    && npm ci --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

FROM ${GO_IMAGE} AS be
ARG VERSION=1.0.1
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
ARG GOPROXY=https://proxy.golang.org,direct
WORKDIR /src/backend
# go.sum 已固定依赖哈希；关闭 GOSUMDB 以兼容无法访问 sum.golang.org 的构建网络。
ENV CGO_ENABLED=0 GOSUMDB=off
COPY backend/go.mod backend/go.sum ./
RUN GOPROXY="$GOPROXY" go mod download
COPY backend/ ./
RUN go build -trimpath \
      -ldflags "-s -w -X opshub/internal/version.Version=${VERSION} -X opshub/internal/version.Commit=${COMMIT} -X opshub/internal/version.BuildTime=${BUILD_TIME}" \
      -o /out/opshub ./cmd/server

FROM ${RUNTIME_IMAGE} AS runtime
ARG VERSION=1.0.1
ARG PIP_INDEX_URL=
ARG APK_REPOSITORIES=
LABEL org.opencontainers.image.title="OpsHub" \
      org.opencontainers.image.description="Kubernetes 运维平台：多集群管控、告警中心、可视化大盘、数据查询与 Ansible 自动化" \
      org.opencontainers.image.version="${VERSION}"

COPY deploy/ansible-requirements.txt deploy/ansible-smoke.yml /opt/opshub-check/
# 安装控制端依赖，继续使用原有的 ansible.posix 版本。
# 内网/受限网络可通过 --build-arg APK_REPOSITORIES=<镜像源>/alpine/v3.21/main 与 PIP_INDEX_URL 覆盖源。
RUN if [ -n "$APK_REPOSITORIES" ]; then \
      printf '%s\n' "$APK_REPOSITORIES" > /etc/apk/repositories; \
    fi \
    && apk add --no-cache ca-certificates tzdata openssh-client sshpass \
    && python -m pip install --no-cache-dir ${PIP_INDEX_URL:+--index-url "$PIP_INDEX_URL"} \
         -r /opt/opshub-check/ansible-requirements.txt

ARG POSIX_URL=https://galaxy.ansible.com/api/v3/plugin/ansible/content/published/collections/artifacts/ansible-posix-2.1.0.tar.gz
RUN wget -qO /tmp/ansible-posix-2.1.0.tar.gz "$POSIX_URL" \
    && echo "5ff232cf69492a991f2a0990dbb23ef25a600b7e9209de6e33377a6ff08a8a29  /tmp/ansible-posix-2.1.0.tar.gz" | sha256sum -c - \
    && ANSIBLE_HOME=/tmp/galaxy ansible-galaxy collection install --force --offline -p /usr/share/ansible/collections /tmp/ansible-posix-2.1.0.tar.gz \
    && rm /tmp/ansible-posix-2.1.0.tar.gz

# 非 root 运行；/app/data 仅用于可选的本地密钥/known_hosts（K8s 多副本请用环境变量提供共享密钥）。
RUN addgroup -S -g 10001 opshub \
    && adduser -S -D -u 10001 -G opshub -h /home/opshub -s /sbin/nologin opshub \
    && mkdir -p /app/web /app/data /home/opshub/.ssh \
    && chown -R opshub:opshub /app /home/opshub

WORKDIR /app
COPY --from=be /out/opshub /app/opshub
COPY --from=fe /src/frontend/dist /app/web

ENV TZ=Asia/Shanghai \
    HOME=/home/opshub \
    OPSHUB_ADDR=:18080 \
    OPSHUB_STATIC_DIR=/app/web \
    OPSHUB_DATA_DIR=/app/data \
    OPSHUB_ANSIBLE_KNOWN_HOSTS=/app/data/known_hosts

USER 10001:10001
RUN ANSIBLE_HOME=/tmp/ansible-check ansible-playbook -i localhost, /opt/opshub-check/ansible-smoke.yml
EXPOSE 18080
VOLUME ["/app/data"]

# 就绪检查同时验证数据库连通性；K8s 下另有 liveness/readiness 探针。
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
    CMD wget -qO- http://127.0.0.1:18080/readyz >/dev/null 2>&1 || exit 1

STOPSIGNAL SIGTERM
ENTRYPOINT ["/app/opshub"]
