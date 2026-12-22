# 部署指南（Docker Compose / Kubernetes）

OpsHub 是**单进程平台**：前端静态资源、REST API、WebSocket 终端、Ansible 执行器与审计/队列后台任务都在同一个镜像 `opshub` 中（端口 18080）。生产部署只需要一个 PostgreSQL 16+ 数据库和 1 个或多个无状态平台副本。

- 单机版：`deploy/docker-compose.yml`（平台 + PostgreSQL 一起启动），或单副本 Kubernetes。
- 多副本版：Kubernetes 多副本（数据库使用外部 PostgreSQL，不在 K8s 内编排）；副本间通过数据库协调，不需要共享存储、不需要会话粘滞。
- 本地开发调试：`deploy/docker-compose.dev.yml` 只启动 PostgreSQL（仅监听 127.0.0.1:5432），前后端本地 `go run` / `vite` 运行。

目录：

- [一、Docker Compose 单机版](#一docker-compose-单机版)
- [二、Kubernetes 部署](#二kubernetes-部署)
- [三、环境变量](#三环境变量)
- [四、多副本架构说明](#四多副本架构说明)
- [五、升级、备份与排障](#五升级备份与排障)
- [六、安全清单](#六安全清单)

---

## 一、Docker Compose 单机版

### 1. 一键启动

前置条件：Docker 20.10+、Docker Compose v2（`docker compose` 插件或独立 `docker-compose` 二进制均可；宿主机只有独立二进制时，把下文命令中的 `docker compose` 替换为 `docker-compose`），能访问基础镜像与依赖源。

受限网络可在 `deploy/.env` 指定 `NODE_IMAGE`/`GO_IMAGE`/`RUNTIME_IMAGE`（如 `registry.example.com/library/node:22-alpine`）以及 `NPM_REGISTRY`、`GOPROXY`、`PIP_INDEX_URL`，compose 会自动作为 build-arg 传给 Dockerfile。

```bash
git clone <仓库地址> opshub && cd opshub

# 必填：复制环境变量示例，并把 POSTGRES_PASSWORD 改成强密码（例如 openssl rand -hex 16 生成）
cp deploy/.env.example deploy/.env
# 编辑 deploy/.env 后启动

# 构建并启动平台 + PostgreSQL
docker compose -f deploy/docker-compose.yml up -d --build

# 查看状态与启动日志
docker compose -f deploy/docker-compose.yml ps
docker compose -f deploy/docker-compose.yml logs -f opshub
```

启动完成后访问 `http://<服务器IP>:18080`。

- 管理员账号：`admin`，密码取 `deploy/.env` 中的 `OPSHUB_ADMIN_PASSWORD`。
- 若 `OPSHUB_ADMIN_PASSWORD` 留空：首次初始化时自动生成 **16 位随机密码**，只在第一次启动日志中打印一次，执行以下命令查看：

```bash
docker compose -f deploy/docker-compose.yml logs opshub | grep "初始管理员"
```

- 数据库密码：`deploy/.env` 的 `POSTGRES_PASSWORD` 为必填项（未设置时 compose 会直接报错拒绝启动），请使用强随机密码。修改后如果 `opshub_pgdata` 卷已初始化，需要同步在数据库里改密码或清空卷重建。
- 首次启动自动执行数据库迁移（`schema_migrations` 记录）并初始化内置角色 `admin / operator / viewer`；后续升级只需重新构建启动。

构建加速（可选，写入 `deploy/.env` 或命令行环境变量；默认使用官方源）：

| 变量 | 用途 | 示例 |
|---|---|---|
| `NODE_IMAGE` / `GO_IMAGE` / `RUNTIME_IMAGE` | 替换 Dockerfile 基础镜像为镜像加速地址或私有仓库 | `registry.example.com/library/node:22-alpine` |
| `NPM_REGISTRY` | 构建前端时的 npm 源 | `https://registry.npmjs.org` |
| `PIP_INDEX_URL` | 安装 Ansible 依赖时的 pip 源 | `https://pypi.org/simple` |
| `GOPROXY` | 构建后端时的 Go 模块代理 | `https://proxy.golang.org,direct` |

### 2. 数据与持久化

| 卷 | 容器路径 | 内容 |
|---|---|---|
| `opshub_pgdata` | postgres:/var/lib/postgresql/data | 全部业务数据（用户/角色/集群 kubeconfig 密文/告警/数据源/看板/Ansible/审计日志） |
| `opshub_data` | opshub:/app/data | 未显式配置 `OPSHUB_ENCRYPT_KEY / OPSHUB_JWT_SECRET` 时自动生成的密钥文件，以及可选的 SSH `known_hosts` |

- 单机版建议在 `deploy/.env` 显式写入 `OPSHUB_ENCRYPT_KEY` 与 `OPSHUB_JWT_SECRET`（`openssl rand -hex 32` 各生成一个），便于迁移/重建时只恢复数据库即可；**丢失 `OPSHUB_ENCRYPT_KEY` 后已入库的 kubeconfig、凭据、Grafana Token 无法解密**。
- 升级/重启容器不会丢数据；`docker compose down` 不会删卷，`docker compose down -v` 会删除卷（慎用）。
- 备份：

```bash
docker compose -f deploy/docker-compose.yml exec -T postgres \
  pg_dump -U opshub -Fc opshub > opshub-$(date +%F).dump
# 恢复
docker compose -f deploy/docker-compose.yml exec -T postgres \
  pg_restore -U opshub -d opshub --clean --if-exists < opshub-backup.dump
```

Ansible 主机公钥信任：把目标主机的 `known_hosts` 放到 `opshub_data` 卷（路径 `/app/data/known_hosts`）或挂载文件到 `/app/data/known_hosts`；也可以不维护全局文件，在平台主机配置里逐台填写 Host Key。

### 3. 本地开发（不构建镜像）

```bash
docker compose -f deploy/docker-compose.dev.yml up -d     # 仅 PostgreSQL，宿主 5432
(cd frontend && npm ci && npm run build)
cd backend && ./build.sh && ./bin/opshub                  # 默认 :18080，读取 backend/.data 本地密钥
```

开发时前端 `npm run dev` 访问 5173，API/WS 自动代理到 18080。本地数据库默认连接串见 `backend/.env.example`。

---

## 二、Kubernetes 部署

K8s 清单只部署平台（Namespace / ConfigMap / Deployment / Service / 可选 Ingress、PDB），**不包含数据库**；请准备外部 PostgreSQL 16+（云数据库或集群外实例），平台会重建连接并自动执行迁移。

清单位于 `deploy/k8s/`（Kustomize）：

```
deploy/k8s/
├── base/                     # 通用：namespace/configmap/deployment/service
├── overlays/single/          # 单副本（replicas: 1）
├── overlays/multi/           # 多副本（replicas: 2 + 反亲和/拓扑分布 + PDB minAvailable=1）
├── ingress.example.yaml      # 可选 Ingress 示例（含 WebSocket 超时注解）
└── gen-secret.sh             # 生成共享密钥 Secret（随机密钥/管理员密码）
```

### 1. 准备数据库与镜像

1. 创建外部数据库与账号（示例）：

```sql
CREATE USER opshub WITH PASSWORD '<强密码>';
CREATE DATABASE opshub OWNER opshub ENCODING 'UTF8';
```

2. 构建镜像并推送到集群可拉取的仓库（在仓库根目录）：

```bash
docker build -f deploy/Dockerfile -t registry.example.com/opshub:1.0.2 .
docker push registry.example.com/opshub:1.0.2
```

私有镜像仓库或国内网络可加 `--build-arg` 指定镜像源 / 代理，例如：

```bash
docker build -f deploy/Dockerfile \
  --build-arg NODE_IMAGE=registry.example.com/library/node:22-alpine \
  --build-arg GO_IMAGE=registry.example.com/library/golang:1.27.1-alpine \
  --build-arg RUNTIME_IMAGE=registry.example.com/library/python:3.12-alpine \
  --build-arg NPM_REGISTRY=https://registry.npmmirror.com \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  -t registry.example.com/opshub:1.0.2 .
```

3. 修改 overlays 中 `images` 的 `newName/newTag` 为你的镜像地址（`overlays/single/kustomization.yaml` 与 `overlays/multi/kustomization.yaml`）。使用私有仓库时按需创建 `imagePullSecret` 并在 Deployment 模板中添加 `imagePullSecrets`。

### 2. 创建命名空间与 Secret

```bash
kubectl apply -f deploy/k8s/base/namespace.yaml

OPSHUB_DB_URL='postgres://opshub:<强密码>@<数据库地址>:5432/opshub?sslmode=disable' \
  bash deploy/k8s/gen-secret.sh | kubectl apply -f -
```

`gen-secret.sh` 会生成并写入以下键（随机值只在首次生成，务必自行备份）：

| Secret 键 | 说明 |
|---|---|
| `OPSHUB_DB_URL` | 外部 PostgreSQL 连接串（必填，由你提供） |
| `OPSHUB_ENCRYPT_KEY` | AES-256 密钥（64 位 hex）；丢失后已存储凭据不可解密 |
| `OPSHUB_JWT_SECRET` | JWT 签名密钥；多副本共享，更换后所有登录态失效 |
| `OPSHUB_ADMIN_PASSWORD` | 首次初始化的管理员密码（仅库中无用户时生效） |
| `OPSHUB_WEBHOOK_TOKEN` | 可选，告警 Webhook 鉴权 token（设置了 `OPSHUB_WEBHOOK_TOKEN` 环境变量才写入） |

查看随机生成的管理员密码：

```bash
kubectl -n opshub get secret opshub-secrets -o jsonpath='{.data.OPSHUB_ADMIN_PASSWORD}' | base64 -d; echo
```

也可以自己指定 `OPSHUB_ENCRYPT_KEY`、`OPSHUB_JWT_SECRET`、`OPSHUB_ADMIN_PASSWORD` 环境变量后执行脚本。Secret 须包含以上全部必填键，否则 Pod 会处于 `CreateContainerConfigError`。

### 3. 部署单副本或多副本

```bash
# 单副本
kubectl apply -k deploy/k8s/overlays/single

# 多副本（默认 2 副本，带 Pod 反亲和、拓扑分布与 PDB）
kubectl apply -k deploy/k8s/overlays/multi
```

检查：

```bash
kubectl -n opshub rollout status deployment/opshub
kubectl -n opshub get pods -o wide
kubectl -n opshub get svc opshub
```

- 探针：`startupProbe` / `livenessProbe` 访问 `/healthz`；`readinessProbe` 访问 `/readyz`（校验数据库连通性）。
- 资源与安全：非 root（UID 10001）、只读根文件系统、`/tmp` 与 `/app/data` 为 `emptyDir`，K8s 下的 `emptyDir` 使 Pod 不依赖任何共享存储，可以任意扩缩容/漂移。
- 临时访问：`kubectl -n opshub port-forward svc/opshub 18080:80` 后打开 `http://127.0.0.1:18080`。
- 扩容/缩容：`kubectl -n opshub scale deployment/opshub --replicas=3`，或修改 overlay 的 `replicas.count` 后重新 `apply -k`。无状态，可随时调整。

### 4. 配置 Ingress（可选）

`deploy/k8s/ingress.example.yaml` 已包含 WebSocket 长连接超时注解（`proxy-read-timeout`/`proxy-send-timeout: 3600`）和 12m 请求体上限（支持批量导入主机）；按实际域名、TLS Secret 和 IngressClass 修改后应用：

```bash
kubectl apply -f deploy/k8s/ingress.example.yaml
```

- ConfigMap 默认 `OPSHUB_COOKIE_SECURE=true`（需通过 HTTPS 访问）。如仅做纯 HTTP 临时调试，可改为 `"false"`（重新 apply 后执行 `kubectl -n opshub rollout restart deployment/opshub`）。容器终端 WebSocket 依赖登录 Cookie，HTTPS 下保持 `"true"`。
- `OPSHUB_TRUSTED_PROXIES` 默认信任集群私网段（`10.0.0.0/8,172.16.0.0/12,192.168.0.0/16` 等），用于在审计日志中记录真实客户端 IP；如你的 Ingress/节点网段不同请调整。直连 NodePort/PortForward 时可清空该值以避免信任任何代理头。

### 5. Ansible 主机公钥信任（可选）

平台镜像按 `deploy/ansible-requirements.txt` 安装控制端依赖，内置 `Ansible 10.7.0`、`ansible-core 2.17.14`、`passlib 1.7.4`、`openssh-client` 与 `sshpass`。默认读取 `/etc/opshub/known_hosts`（ConfigMap `opshub-known-hosts` 可选挂载）：

```bash
kubectl -n opshub create configmap opshub-known-hosts \
  --from-file=known_hosts=$HOME/.ssh/known_hosts
```

也可以在平台「Ansible → 主机」中为单台主机填写 Host Key。Pod 需要能访问目标主机的 SSH 端口（默认 22）。

---

## 三、环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `OPSHUB_ADDR` | `:18080` | HTTP 监听地址 |
| `OPSHUB_DB_URL` | 本地开发库 | PostgreSQL 连接串（K8s 从 Secret 注入；支持 `sslmode=require` 等参数） |
| `OPSHUB_DATA_DIR` | `./.data`（镜像内 `/app/data`） | 本地密钥文件与可选 known_hosts 目录 |
| `OPSHUB_STATIC_DIR` | `../frontend/dist`（镜像内 `/app/web`） | 前端构建产物目录 |
| `OPSHUB_ENCRYPT_KEY` | 为空时生成到数据目录 | AES-256 密钥：64 位 hex，或任意口令（SHA-256 派生）；**多副本必须显式配置且一致** |
| `OPSHUB_JWT_SECRET` | 为空时生成到数据目录 | JWT 签名密钥：64 位 hex 或口令；**多副本必须显式配置且一致** |
| `OPSHUB_REQUIRE_SHARED_SECRETS` | `false` | 设为 `true` 时强制要求上面两个密钥来自环境变量（K8s 清单默认开启，防止多副本各生成一份密钥） |
| `OPSHUB_ADMIN_USERNAME` | `admin` | 初始管理员用户名（仅库中无用户时生效） |
| `OPSHUB_ADMIN_PASSWORD` | 空 | 初始管理员密码；为空时首次初始化随机生成 16 位并打印日志一次 |
| `OPSHUB_WEBHOOK_TOKEN` | 空 | 设置后告警 Webhook 需带 `X-Webhook-Token` 或 `?token=` |
| `OPSHUB_ANSIBLE_WORKERS` | `2` | 每个副本并发执行的 Ansible 任务数（1–16）；多副本总并发 = 副本数 × 该值 |
| `OPSHUB_ALERT_RETENTION_DAYS` | `30` | 告警与转发日志保留天数默认值（1–3650）。仅首次初始化写入数据库系统设置，之后以「用户与权限 → 系统设置」页面中的值为准；后台每 6 小时自动清理一次，多副本仅主副本执行，也可在页面手动立即清理 |
| `OPSHUB_ANSIBLE_PLAYBOOK` | 自动查找 | 指定 `ansible-playbook` 可执行文件路径（镜像内已安装） |
| `OPSHUB_ANSIBLE_KNOWN_HOSTS` | `$HOME/.ssh/known_hosts`（镜像 `/app/data/known_hosts`） | 默认 SSH 主机公钥信任文件 |
| `OPSHUB_COOKIE_SECURE` | `false`（K8s 清单中默认 `true`） | 设为 `true` 时登录 Cookie 带 `Secure`（必须通过 HTTPS 访问） |
| `OPSHUB_TRUSTED_PROXIES` | 空（不信任代理头） | 逗号分隔 CIDR，仅信任这些代理的 `X-Forwarded-For`；用于审计真实客户端 IP 与登录限速 |
| `OPSHUB_CORS_ORIGINS` | 空（仅允许 localhost） | 前后端分域部署时允许的前端来源，逗号分隔 |

> 单机 Docker Compose 不需要设置 `OPSHUB_REQUIRE_SHARED_SECRETS`：未显式配置密钥时会自动生成并保存在 `opshub_data` 卷中。K8s 清单通过 ConfigMap 强制其为 `true`，Secret 缺失或未注入时 Pod 会启动失败并给出明确原因，而不是静默生成不一致的密钥。

---

## 四、多副本架构说明

平台多副本无需共享存储，也不需要负载均衡会话粘滞；所有跨副本一致性依赖 PostgreSQL：

| 能力 | 多副本实现 |
|---|---|
| 迁移 | 启动时通过 PostgreSQL advisory lock 串行执行 `schema_migrations`，多副本同时启动不会重复迁移 |
| 初始管理员 | advisory lock 保护「无用户才创建」，只会创建一个 admin |
| 登录态 | JWT 使用共享 `OPSHUB_JWT_SECRET`；每次请求实时查库校验用户/角色/禁用状态，任意副本均可鉴权 |
| 审计日志 | 每个副本异步写入同一张 `audit_logs` 表；180 天清理任务通过 advisory lock 只由一个副本执行 |
| 集群探活 | 每 60 秒通过 advisory lock 选出一个副本执行全量探活，不重复打 K8s API |
| Ansible 任务队列 | `ansible_jobs` 表即队列：任意副本可提交任务；各副本 worker 用 `FOR UPDATE SKIP LOCKED` 领取，不会重复执行；执行期间每 2 秒续期租约（30 秒）并检查取消标记；**取消请求在任意副本发起都能生效**（本副本直接终止进程，其它副本通过 `cancel_requested` 标记在 2 秒内感知）；副本崩溃后租约过期由其它副本的 reaper 标记失败；优雅关闭时终止本副本任务并立即写回失败状态 |
| 集群控制台 / 终端 | 无状态，WebSocket 直连任意副本（副本需能访问目标集群 API） |
| 数据/告警/大盘/数据源 | 全部读写 PostgreSQL；Grafana 代理与 Prometheus 查询为无状态转发 |

注意事项：

- **共享密钥必须一致**：`OPSHUB_ENCRYPT_KEY` 不一致会导致「无法解密凭据」或 kubeconfig 解密失败；`OPSHUB_JWT_SECRET` 不一致会导致跨副本登录态随机 401。K8s 用同一个 Secret 注入即可；`OPSHUB_REQUIRE_SHARED_SECRETS=true` 会阻止漏配。
- **Ansible 并发**：总并发 = 副本数 × `OPSHUB_ANSIBLE_WORKERS`。默认每副本 2，多副本按需调小；排队上限 20（全局，软限制）。任务进程在领取它的副本本地执行，镜像内需要可写的 `/tmp`（清单已挂 `emptyDir`）。
- **登录失败限速**是副本内存状态，多副本时每个副本独立计数（不影响密码强度与审计）；如需严格全局限速请前置网关限速。
- **日志**：每个 Pod 输出自己的访问/审计写入/任务日志；使用 `kubectl logs -l app.kubernetes.io/name=opshub --prefix` 汇总查看。
- **数据库连接数**：每副本连接池上限 16，2–3 副本通常 30–50 连接，请按外部 PostgreSQL 规格预留 `max_connections`。

---

## 五、升级、备份与排障

### 升级

- Docker Compose：`git pull && docker compose -f deploy/docker-compose.yml up -d --build`。启动后自动执行新增迁移；健康检查通过即生效。未变更的副本无需手工操作。
- Kubernetes：构建并推送新 tag → 修改 overlay `images[].newTag` → `kubectl apply -k deploy/k8s/overlays/<single|multi>`；默认滚动策略 `maxUnavailable: 0, maxSurge: 1`，`/readyz` 通过后才接流量。回滚：`kubectl -n opshub rollout undo deployment/opshub`。
- 迁移只追加 `000N_*.sql`，当前版本迁移均为向后兼容的增量变更，新旧副本可短暂并存完成滚动升级；今后涉及删列/改类型需按 expand-contract 拆成两次发布。

### 备份

- 数据全部在 PostgreSQL：定时 `pg_dump`（或云数据库自动备份）即可。
- 同时备份 `OPSHUB_ENCRYPT_KEY` 与 `OPSHUB_JWT_SECRET`（`deploy/.env` / K8s Secret），否则恢复数据库后加密字段无法解密。
- 单机可选：卷 `opshub_data` 中的 `encrypt.key`、`jwt.key`、`known_hosts`。

### 排障

| 现象 | 排查 |
|---|---|
| 启动报「连接数据库失败」 | 检查 `OPSHUB_DB_URL`、网络/安全组、数据库是否就绪；Compose 中等待 `postgres` healthy 后再启动 |
| 启动报「必须同时通过环境变量提供 OPSHUB_ENCRYPT_KEY 与 OPSHUB_JWT_SECRET」 | K8s 开启了 `OPSHUB_REQUIRE_SHARED_SECRETS=true`，确认 Secret 已创建且包含这两个键 |
| 界面能开但所有接口 401 / 登录后频繁掉线 | 多副本的 `OPSHUB_JWT_SECRET` 不一致；或系统时间偏差过大 |
| 凭据/kubeconfig 解密失败 | `OPSHUB_ENCRYPT_KEY` 变化或副本间不一致；恢复原密钥 |
| Pod `CreateContainerConfigError` | 缺少 `opshub-secrets` Secret 或缺少必填键：`kubectl -n opshub describe pod` |
| Ansible 任务一直 queued | 检查 `OPSHUB_ANSIBLE_WORKERS`、Pod 日志中的「领取 Ansible 任务失败」、数据库连接 |
| Ansible 任务失败「执行节点异常中断」/「服务已停止」 | 执行副本重启/被驱逐/崩溃，核对目标主机状态后重新执行（服务端不会自动重放已开始的变更） |
| 容器终端连接失败（HTTPS 下） | Ingress 未放行 WebSocket 升级或超时过短（使用示例中的注解）；`OPSHUB_COOKIE_SECURE=true` 时确保页面也是 HTTPS |
| 审计日志里 IP 都是内网地址 | 配置 `OPSHUB_TRUSTED_PROXIES` 为实际 Ingress/节点网段 |
| 页面 404 或静态资源旧版本 | 确认构建时前端产物在镜像 `/app/web`（`OPSHUB_STATIC_DIR`），并重新构建镜像；入口 HTML 为 no-cache |

查看版本与健康：

```bash
curl -fsS http://127.0.0.1:18080/readyz
kubectl -n opshub logs deploy/opshub --tail=100
docker compose -f deploy/docker-compose.yml logs --tail=100 opshub
```

---

## 六、安全清单

- [ ] 设置强随机 `POSTGRES_PASSWORD`（Compose 已强制必填）；`OPSHUB_ADMIN_PASSWORD` 留空随机生成或设置强密码，首次登录后立即修改管理员密码。
- [ ] 显式配置并备份 `OPSHUB_ENCRYPT_KEY` / `OPSHUB_JWT_SECRET`；不要把真实 Secret 提交到 Git（`deploy/.env`、`deploy/k8s` 下不入库）。
- [ ] 通过 HTTPS（Ingress TLS 或前置反向代理）暴露平台，并保持 `OPSHUB_COOKIE_SECURE=true`。
- [ ] 仅在可信反向代理后设置 `OPSHUB_TRUSTED_PROXIES`；公网直连保持为空。
- [ ] 互联网暴露时配置 `OPSHUB_WEBHOOK_TOKEN`，并在网络层限制 `/api/v1/alerts/webhook/*` 来源。
- [ ] 数据库端口不对外暴露（Compose 默认不映射；K8s 使用集群内/专有网络可达的外部库）。
- [ ] 平台容器非 root、只读根文件系统（K8s 清单已配置）；不要以 `--privileged` 运行。
- [ ] 定期备份数据库与加密密钥；审计日志默认保留 180 天，导出归档按合规要求留存。
- [ ] 为 Ansible 登录使用独立低权限账号，优先使用 SSH Key 并维护 known_hosts。
