# OpsHub

开源自托管的轻量运维平台：Go 后端 + React 前端打包为单个镜像，内置 Kubernetes 多集群管理、告警中心、监控大盘、指标与日志查询、服务拓扑、Ansible 自动化与 SSH 终端。

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

## 界面预览

[打开界面预览（模拟数据）](docs/screenshots/console/index.html)

![集群概览](docs/screenshots/console/overview.png)

## 主要功能

- **Kubernetes 多集群管控**：粘贴或上传 kubeconfig 接入集群，支持多 context、集群巡检诊断、节点/工作负载/网络/配置/存储资源管理、YAML 编辑（resourceVersion 乐观锁）、Pod 实时日志与 Web 终端、事件中心。可经跳板机访问集群。
- **告警中心**：图形化与 YAML 告警规则、单条规则独立开关；支持 Alertmanager、Nightingale、通用 Webhook 接入与去重；通知路由、转发目标、HMAC 签名、收件箱与静默管理。
- **监控大盘与查询**：兼容 Grafana JSON 的可视化大盘（导入即渲染，支持模板变量、常用面板与变换）；Prometheus 兼容后端（Prometheus / VictoriaMetrics / Mimir / Thanos）的 PromQL 查询工作台（输入补全、图表缩放、导出 CSV）；Elasticsearch 与 Loki 日志查询。
- **服务拓扑**：按集群与命名空间展示服务调用和依赖关系，辅助定位异常。
- **Ansible 自动化与主机运维**：主机清单、凭据管理、剧本编辑与语法检查、批量执行、执行日志与主机结果、跳板机转发、SSH 终端与双栏 SFTP 文件管理。
- **平台能力**：RBAC 角色与集群可见范围、操作审计日志、凭据 AES-256-GCM 加密存储、多副本高可用（外部 PostgreSQL）、数据源管理与全局搜索。

## 快速开始

### Docker Compose 一键部署（推荐）

需要 Docker 与 Docker Compose v2。镜像包含前端、后端与 Ansible 执行器，数据库使用同 Compose 内的 PostgreSQL 16。

```bash
cp deploy/.env.example deploy/.env
# 编辑 deploy/.env：必填 POSTGRES_PASSWORD（建议 openssl rand -hex 16 生成）
docker compose -f deploy/docker-compose.yml up -d --build

# 首次启动若未设置 OPSHUB_ADMIN_PASSWORD，会在日志中打印一次随机管理员密码
docker compose -f deploy/docker-compose.yml logs -f opshub
```

访问 <http://127.0.0.1:18080>，默认管理员账号 `admin`，密码为 `deploy/.env` 中的 `OPSHUB_ADMIN_PASSWORD`，或启动日志中打印的初始密码。升级、备份、构建加速与完整参数见 [docs/DEPLOY.md](docs/DEPLOY.md)。

### Kubernetes 部署（单副本 / 多副本）

`deploy/k8s/` 提供 Kustomize 清单（`base` + `overlays/single` + `overlays/multi`），平台本身无状态，需准备外部 PostgreSQL 16+：

```bash
kubectl apply -f deploy/k8s/base/namespace.yaml
OPSHUB_DB_URL='postgres://opshub:<密码>@<数据库地址>:5432/opshub?sslmode=disable' \
  bash deploy/k8s/gen-secret.sh | kubectl apply -f -

kubectl apply -k deploy/k8s/overlays/single   # 或 overlays/multi（2 副本 + 反亲和 + PDB）
```

多副本必须通过同一个 Secret 提供 `OPSHUB_ENCRYPT_KEY` / `OPSHUB_JWT_SECRET`；Ingress、TLS 与升级说明见 [deploy/k8s/README.md](deploy/k8s/README.md) 和 [docs/DEPLOY.md](docs/DEPLOY.md)。

### 本地开发

需要 Go 1.27+、Node.js 22+、PostgreSQL 16（或 Docker）。

```bash
# 1. 只启动 PostgreSQL（容器名 opshub-pg，127.0.0.1:5432，数据卷持久化）
docker compose -f deploy/docker-compose.dev.yml up -d

# 2. 构建前端
cd frontend && npm ci && npm run build && cd ..

# 3. 构建并启动后端（默认 :18080 托管前端）
cd backend && ./build.sh && ./bin/opshub
```

前端开发可在另一终端执行 `cd frontend && npm run dev`（5173 端口，API 与 WebSocket 代理至 18080）。后端配置见 `backend/.env.example`，默认连接串为 `postgres://opshub:opshub_dev_pwd@127.0.0.1:5432/opshub?sslmode=disable`，可用 `OPSHUB_DB_URL` 覆盖。首次连接空库时，若未设置 `OPSHUB_ADMIN_PASSWORD`，会在启动日志中打印一次随机管理员密码。

## 运行测试

```bash
# 后端
cd backend && go vet ./... && go test ./... && go test -race ./...

# 前端（需系统已安装 Chromium 内核浏览器，默认使用 msedge，可设 OPSHUB_BROWSER=chrome）
cd frontend && npm run build && npm run test:ui

# 数据库集成测试（需本机 Docker，使用一次性容器，仅用于空测试库）
bash backend/tests/postgres.sh
```

前端 UI 测试从 `dist` 加载页面并拦截 API 请求，不需要真实集群或数据库。指定 `OPSHUB_SCREENSHOTS=<目录>` 可输出页面截图。

## 配置要点

| 环境变量 | 说明 |
|---|---|
| `OPSHUB_DB_URL` | PostgreSQL 连接串，多副本使用外部数据库 |
| `OPSHUB_ENCRYPT_KEY` | AES-256-GCM 主密钥（32 字节 hex）。未设置时首次启动生成并保存到数据目录；**多副本必须显式提供同一值**，丢失后已存 kubeconfig / 凭据 / Token 无法解密 |
| `OPSHUB_JWT_SECRET` | 登录会话签名密钥。未设置时自动生成并持久化；多副本必须共享 |
| `OPSHUB_ADMIN_USERNAME` / `OPSHUB_ADMIN_PASSWORD` | 首次初始化管理员；密码留空则随机生成并打印一次到日志 |
| `OPSHUB_WEBHOOK_TOKEN` | 告警 Webhook 鉴权 token（可选，公网部署建议设置） |
| `OPSHUB_COOKIE_SECURE` | `true` 时登录 Cookie 带 `Secure`，需通过 HTTPS 访问（K8s 清单默认 `true`） |
| `OPSHUB_TRUSTED_PROXIES` | 可信反向代理网段（逗号分隔 CIDR），用于记录真实客户端 IP |
| `OPSHUB_ALERT_RETENTION_DAYS` | 告警保留天数默认值（默认 30，首次启动写入系统设置后可在线修改） |
| `OPSHUB_ANSIBLE_WORKERS` | 每个副本并发执行的 Ansible 任务数（默认 2） |

数据持久化：Compose 使用 `opshub_pgdata`（数据库）与 `opshub_data`（运行期密钥、known_hosts）；使用外部数据库时请同时备份密钥。

## 安全提示

- 首次登录后立即修改管理员密码；不要在生产环境保留默认凭据。
- 通过 HTTPS（Ingress TLS 或反向代理）对外提供服务，并保持 `OPSHUB_COOKIE_SECURE=true`。
- 公网或不可信网络建议设置 `OPSHUB_WEBHOOK_TOKEN`，Webhook 接入 URL 需携带 token。
- 按最小权限分配角色与集群可见范围；定期检查审计日志。
- 妥善备份数据库与 `OPSHUB_ENCRYPT_KEY` / `OPSHUB_JWT_SECRET`；它们决定已存凭据能否恢复。
- 漏洞报告方式见 [SECURITY.md](SECURITY.md)，请勿通过公开 Issue 披露安全问题。

## 文档

- [部署指南](docs/DEPLOY.md)：Compose / Kubernetes 单副本与多副本、环境变量、备份升级、安全清单
- [架构说明](docs/ARCHITECTURE.md)：模块划分、多副本协调、数据模型
- [告警配置](docs/ALERTING.md)：告警规则、通知策略与 Webhook 接入
- [主机运维与 Ansible](docs/ANSIBLE.md)：主机清单、凭据、跳板机、终端与文件管理
- [更新日志](CHANGELOG.md)

## 贡献

欢迎提交 Issue 和 Pull Request，参与前请阅读 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
