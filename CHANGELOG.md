# 更新日志

本项目遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [1.0.2] - 2026-12-22

### 新增

- **Elasticsearch 搜索字段可选**：日志查询栏新增「搜索字段」下拉，可搜索数据源消息字段、当前结果中实际出现的任一字段（含嵌套字段），或「全部字段（多字段）」。
- **多字段日志检索**：选择全部字段时使用 `multi_match` 同时检索索引全部映射字段，短语/全部词/任意词分别对应 `type: phrase` 与 `operator: and`/`or`，并启用 `lenient` 忽略数值、日期等字段的类型解析错误。接口 `POST /datasources/:id/elasticsearch/search` 新增可选 `field` 参数（空为消息字段，`*` 为全部字段，其他须为合法字段名）。

### 修复

- 结构化日志索引（如网关访问日志，只有 `path`、`status`、`host` 等字段而没有 `message`）在关键词查询时不再因默认消息字段不存在而始终返回空结果，可直接在查询栏切换搜索字段或选「全部字段（多字段）」。

## [1.0.1] - 2026-12-21

### 新增

- **查看版本号**：登录页页脚、顶栏账户菜单与「用户与权限 → 系统设置 → 系统信息」均展示当前版本、构建时间与提交；新增免鉴权 `GET /api/v1/version`（仅版本、构建时间、提交），`GET /api/v1/system/info` 继续返回完整运行信息。
- **版本号注入**：构建镜像时通过 `--build-arg VERSION`（以及 `COMMIT`、`BUILD_TIME`）写入二进制与镜像标签，升级部署后平台内展示会同步更新。

### 变更

- 登录页文案更新为「云原生运维平台」。
- 部署配置与文档统一以 `1.0.1` 作为默认镜像版本号。

## [1.0.0] - 2026-12-19

首个公开版本。

### 新增

- **Kubernetes 多集群管控**：kubeconfig 接入与连通性校验、多 context、集群巡检诊断；节点、工作负载（Deployment / StatefulSet / DaemonSet / Pod / Job / CronJob / ReplicaSet / HPA）、网络、配置、存储、CRD 自定义资源管理；YAML 编辑（resourceVersion 乐观锁）；Pod 实时日志与 Web 终端；事件中心；镜像创建与 YAML 创建。
- **告警中心**：图形化与 YAML 告警规则、单条规则独立开关、告警静默；Alertmanager / Nightingale / 通用 Webhook 接入与去重；通知路由、转发目标、HMAC 签名、转发日志；站内收件箱与告警列表隐藏开关。
- **监控大盘**：兼容 Grafana JSON 的可视化大盘导入、导出与渲染，支持模板变量、常用面板类型（时序、统计、仪表盘、柱状、表格、饼图、文本）与转换管线。
- **数据查询**：Prometheus 兼容数据源（Prometheus / VictoriaMetrics / Mimir / Thanos）指标查询工作台（输入补全、图表缩放、历史记录、CSV 导出）；Elasticsearch 与 Loki 日志查询、上下文查看与 JSONL 导出。
- **服务拓扑**：按集群与命名空间展示服务调用与依赖关系。
- **Ansible 自动化与主机运维**：主机清单、凭据管理、剧本编辑与校验、批量执行、日志与主机结果；跳板机链路；SSH 终端与双栏 SFTP 文件管理。
- **平台能力**：RBAC（内置 admin / operator / viewer 角色、自定义角色、集群可见范围）、操作审计日志、凭据 AES-256-GCM 加密、系统设置、多副本部署支持。

### 安全

- Secret 列表接口与页面不返回、不展示解密后的值，仅展示键名；Secret 数据查看接口使用 `Cache-Control: no-store` 并记录审计日志。
- 部署配置默认值加固：Compose 强制必填数据库密码、本地开发数据库仅绑定回环地址、Kubernetes 清单默认启用 `OPSHUB_COOKIE_SECURE`。
- 文档与示例统一使用脱敏的占位地址与凭据。
