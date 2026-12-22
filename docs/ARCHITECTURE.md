# 架构说明（实现视角）

## 后端分层
```
cmd/server/main.go          启动：加载配置 → 连 PG → 迁移 → 种子管理员 → 起 HTTP
internal/config/            环境变量配置（全部 OPSHUB_* 前缀，见 .env.example）
internal/store/             pgxpool + 迁移执行 + 各表查询（users/clusters/alerts/grafana）
  migrations/0001_init.sql  全部建表 SQL（embed 进二进制）
internal/crypto/            AES-256-GCM 加解密（kubeconfig、token）、随机 key 生成
internal/kube/              client-go：KubeManager 按集群缓存 *kubernetes.Clientset + dynamic + metrics client
  manager.go                kubeconfig 解析、校验、客户端缓存、限并发探活
  overview.go               上下文超时、概览并行查询、Pod 申请量与可分配容量统计
  diagnose.go               分页只读巡检、逐类错误隔离、Warning 关联与结果汇总
  diagnose_rules.go         节点、Pod、工作负载和存储诊断规则
  resources.go              各资源 list/get/yaml/update/scale/restart/delete
  stream.go                 logs 流、exec WebSocket 桥接
  metrics.go                metrics.k8s.io 解析
internal/datasource/        Prometheus 指标查询及 Elasticsearch / Loki 日志检索客户端
internal/alerts/            统一告警解析、规则求值、路由匹配、分组聚合与通知队列
internal/api/               Gin 路由、中间件（JWT、CORS、请求日志、恢复）、handlers 分文件
  auth.go clusters.go k8s_*.go alerts.go grafana.go system.go
internal/version/           Version/BuildTime（ldflags 注入）
```
前端 `frontend/src`：
```
main.tsx / App.tsx       路由按页面拆包，终端在打开时加载
hooks.ts                 useRemote 按查询范围取消旧请求、静默轮询并在页面隐藏时暂停
api/          axios 实例（401 跳登录）+ 各模块 TS 类型与函数
layouts/      MainLayout（顶栏导航）、ClusterLayout（桌面侧栏、窄屏抽屉）
pages/        Login, Clusters, ClusterOverview, Nodes, Workloads/*, Network/*, Config/*, Storage/*, Events, Alerts, Dashboards, DashboardView, Query, DataSources
components/   YamlEditor, ResourceTable 通用列, DetailDrawer, PodLogDrawer, TerminalModal(xterm), ActionModal
              dash/ 大盘渲染：PanelRenderer 按面板类型分派，PieChart 环形图，时序图/表格/仪表子渲染
```
YAML 编辑统一走后端：`GET .../yaml` 返回 `{yaml, resourceVersion}`，`PUT .../yaml` 先解码为 unstructured，校验 `metadata.name/namespace` 与路径一致后 `dynamic.Update`（冲突 409）。

## 关键决策记录（ADR 摘要）
- **不用 kubectl 子进程**：全部走 client-go，避免依赖本机 kubectl、便于错误处理和高并发。
- **dynamic client 为主**：YAML 编辑/通用资源走 `dynamic.Interface` + `unstructured`，typed client 只用于 Deployment scale/restart 等少量操作（或直接 unstructured patch）。
- **exec 终端**：`remotecommand.NewSPDYExecutor` 拿 `Stream`，gorilla/websocket 双向拷贝；协议帧 JSON `{type:"input"|"resize"|"stdout"|"error", data: string, cols, rows}`；前端 xterm.js。
- **告警去重键**：`uniq(source, fingerprint)`，fingerprint 优先用上游字段，否则 sha1(source|alertname|labels 排序串)。
- **Grafana 反代**：`/api/v1/grafana/:id/proxy/*path` 用 `httputil.ReverseProxy` 改写 scheme/host + 注入 `Authorization: Bearer <token>`；用于从实例导入看板。面板由前端原生绘制。
- **列表缓存**：后端 `kube` 层不做缓存（client-go 已复用连接），先保证正确性；概览并发聚合，在一个必需请求失败时取消其余请求。仅需计数时使用 remainingItemCount 和分页回退。
- **静态资源缓存**使用 Vite 的文件哈希区分版本。Go 托管时 /assets/ 下文件缓存一年，入口 HTML 每次重新验证。
- Prometheus、Elasticsearch 和 Loki 按 TLS 策略复用连接池。认证信息及自定义请求头按数据源设置，取消请求会传递到上游。日志数据源地址不允许包含凭据、查询参数或片段；Loki 地址尾部 `/loki/api/v1` 会自动归一化去除。
- DB 使用 `timestamptz`。通用 API 时间采用 RFC3339，ES / Loki 日志接口使用 Unix 毫秒时间戳，前端按浏览器本地时间展示。
- **Secret 值不下发列表**：`GET .../k8s/secrets` 只返回元信息与 key 名（不解码 `Secret.Data`），绝不带 `dataPreview`/明文；明文只在用户点击「查看数据」时经 `GET .../k8s/secrets/:ns/:name/data` 按需返回，响应带 `Cache-Control: no-store`。读取 Secret 数据与原始 YAML 即使为 GET 也写审计（`k8s.secrets.data.read` / `k8s.secrets.yaml.read`）。ConfigMap 列表保留值预览不受影响。

## Elasticsearch 日志查询

- 沿用 `data_sources` 的 `extra` 和加密凭据，不增加表或日志副本。`internal/api/elasticsearch.go` 校验数据源配置和查询参数。平台按 `query:view` 授予全部已接入日志源的查询能力，索引访问范围由服务端配置和 ES 账号共同限制。看板选择器只列 Prometheus 数据源。
- `internal/datasource/elasticsearch.go` 只向配置的单个索引模式发送 `POST /<indexPattern>/_search`，禁用重定向。连接测试使用 `size=0`、时间范围和消息字段存在性检查。查询 API 仅接收结构化参数，禁止透传 URL、索引选择器和原始 DSL。
- 时间过滤采用 `[start,end)`。关键词默认搜索数据源消息字段（`match_phrase` 或 `match` 的 AND/OR），也可按请求的 `field` 指定单个合法字段；`field=*` 时使用 `multi_match` 搜索全部字段（短语/全部词/任意词映射为 `type: phrase` 或 `operator: and/or`，`lenient: true`）。字段过滤使用 `match_phrase`。多个包含条件取交集，排除条件放入 `must_not`。同一请求用 `date_histogram` 聚合时间分布，并以 `from/size` 返回明细。部分分片失败会告警。超出 JavaScript 安全整数范围的日志整数字段按字符串返回。
- `Query.tsx` 按数据源类型挂载工作台。`EsWorkbench` 按 ID 和更新时间隔离状态，翻页固定已查询的绝对时间范围。详情查看、编辑筛选或离开首页时暂停自动刷新。日志和检索关键词不写入 URL 或本地查询历史，JSONL 导出由浏览器根据当前页生成。
- `EsLogs` 展开同主机上下文时，优先选取可用的 `host_ip`、`host.name`、`host`，仅携带主机条件，分别向前倒序、向后正序检索 1 分钟。客户端复核原始主机字段值，按 `index + id` 去重，保留前后各至多 25 条，并标记当前记录。

## Loki 日志查询

- 复用 `data_sources` 的 `extra` 和加密凭据，无新增表或日志副本。`internal/api/loki.go` 校验配置与查询参数；路由位于 `/api/v1/datasources/:id/loki/*`，查询要求 `query:view`，配置与测试沿用数据源管理权限。
- `internal/datasource/loki.go` 仅调用 `/loki/api/v1` 下的 `query_range`、`query`、`labels` 和 `label/<name>/values`，禁用重定向并限制响应体大小。请求只接受结构化时间范围、关键词模式、标签过滤、排序和分页，由服务端校验标签名/值并拼接 LogQL：标签过滤转为 `{label="value"}` / `{label!="value"}`，关键词转为 `|=` / `|~` 行过滤；无标签时默认 `{job=~".+"}`。
- 每次查询并发拉取明细、时间桶（`count_over_time`）和精确总数；时间范围最长 7 天，每页最多 200 条，仅支持前 1,000 条。标签名以 `__` 开头、含控制字符或超长输入均拒绝。上游错误按连接、认证、权限、超时、限流等分类返回中文提示。
- `Query.tsx` 按数据源类型挂载 `LokiWorkbench`，`LokiLogs` 负责标签过滤表单、日志行、详情抽屉和同数据流上下文；默认 15 分钟，分页复用已查询的绝对时间范围，日志内容与关键词不写入 URL 或本地存储。

## 集群巡检与复检

- 每次巡检使用 25 秒超时，同时最多执行 4 个资源类型的 LIST，每页最多 500 个对象。仅在全集群模式读取 Node、PV。各类结果独立收集，分页失败时保留已分析项。前端按集群和命名空间隔离数据，缺项时明确显示未完成。
- 事件中心与巡检共用 `eventObservation`，从 LastTimestamp、EventTime、Series.LastObservedTime 中取最近值，缺失时用创建时间。巡检按 Kind、命名空间、名称和 UID 关联近 1 小时的 Warning。巡检报告只收录结构化事件字段，不包含原始事件正文、日志或资源 YAML。
- 调度失败、镜像拉取失败、容器创建异常及反复崩溃即时提示。普通 Pending、Running 但未就绪满 5 分钟再提示。上次 OOM 只在 1 小时内单独告警，累计重启达到 5 次仅作提示。删除期限过后超过 10 分钟仍存在的 Pod 列为警告。
- 复检对比使用当前页面内存，按资源路径、UID、容器、级别及问题标题匹配，切换范围时清空。仅比较两次完整且未截断的严重和警告项。对象重建时将旧项标记为本次未见，避免直接推断恢复。报告导出在浏览器本地生成，无新增数据库表或后台任务。

## Ansible 单实例执行

- `internal/api/ansible.go` 复用受保护路由和响应协议。`internal/store/ansible.go` 管理凭据元数据与密文、主机、剧本、任务快照/结果以及多副本任务队列。主机批量导入通过单次 PostgreSQL COPY 保持原子性。
- `internal/ansible/manager.go` 使用 `ansible_jobs` 表作为任务队列：每个副本启动 `OPSHUB_ANSIBLE_WORKERS`（默认 2）个 worker，以 `FOR UPDATE SKIP LOCKED` 原子领取排队任务（全局排队上限 20）；提交时核对版本并快照配置，执行前重新确认主机和凭据可用。执行期间每 2 秒续期 30 秒租约并读取 `cancel_requested`，取消可在任意副本发起（本副本直接终止进程，其它副本在 2 秒内感知）；副本优雅关闭会终止本副本任务并写回失败，异常退出后由其它副本 reaper 回收过期租约任务，不自动重复变更。
- `internal/store/store.go` 提供 PostgreSQL advisory lock：迁移与初始管理员串行化、集群探活与审计清理选主；会话级锁持有专用连接，进程退出自动释放。
- `internal/ansible/runner.go` 使用独立任务目录、受限环境和进程组直接启动 `ansible-playbook`。密码走标准输入，私钥写入 0600 临时文件，正常结束、取消或超时后清理目录。连接使用严格主机公钥校验。支持单机指定公钥或共享 known_hosts。
- `opshub.py` 随 Go 二进制嵌入，向 stdout 输出指定字段的 JSON 事件。后端每次执行最多保留最近 500 条事件并使用 Ansible 最终 recap 纠正实时计数。历史存在数据库中，执行器中止不会撤销已发生的变更。
- `frontend/src/pages/ansible` 按路由加载，沿用主布局、`useRemote` 和统一请求处理。详情页按秒轮询，结束后停止，任务列表每 5 秒刷新，后台标签页暂停刷新。
- 受信任管理员边界及安装步骤见 [Ansible 使用说明](ANSIBLE.md)。运行剧本能调用控制端插件，单独工作目录仅用于文件管理。部署时需隔离服务账号、文件系统与可访问的目标范围。

## SSH 主机运维

- `internal/api/ssh.go` 校验会话、权限、主机与凭据版本，优先校验主机公钥或全局 known_hosts。仅未知的普通主机公钥会在 SSH 登录认证前原子写入 host_key。冲突、公钥撤销或文件解析错误均中止连接。自动登记不改变主机配置版本，编辑时比对原公钥避免旧表单覆盖。SSH 终端和 SFTP 仅观察 SSH 客户端认证阶段，不切换或重试其他方式。连接失败时按固定原因码审计，不记录密钥指纹或服务器原始报文。终端通过同源 WebSocket 桥接 SSH PTY。终端每 25 秒复核账号权限和资源版本，20 分钟无键盘输入或连接达 2 小时后断开。
- `internal/api/files.go` 为每次操作建立独立 SFTP 连接，上传采用同目录临时文件写入和改名，下载流式返回。中断后服务会尝试清理临时文件，连接丢失时可能遗留 .opshub-*.part。SSH、SFTP 不依赖 ansible-playbook 可执行文件。
- `Remote.tsx` 按需加载 xterm.js。切换终端、文件和分屏时保留已启动的终端。文件浏览、上传、下载、目录操作分别审计，终端结束时记录会话及耗时，不采集交互内容。负载均衡器需支持 WebSocket、保留 Host 和 Origin，集群各副本需共享加密密钥及信任配置。

## 运行
```
# 单机一键部署（平台 + PostgreSQL）
docker compose -f deploy/docker-compose.yml up -d --build

# 本地开发：仅 PostgreSQL + Go 后端 + Vite
docker compose -f deploy/docker-compose.dev.yml up -d   # PostgreSQL 16 (5432)
(cd backend && go run ./cmd/server)                     # :18080
(cd frontend && npm ci && npm run dev)                  # 另一终端 :5173 代理 /api -> 18080
```
完整部署（Kubernetes 单副本/多副本、环境变量、备份升级）见 [DEPLOY.md](DEPLOY.md)。
单二进制生产：`cd backend && ./build.sh` 产出 `bin/opshub`（前端 dist 可嵌入或由 nginx 托管，v1 用 `OPSHUB_STATIC_DIR` 托管 `frontend/dist`，实现前后端合一单端口）。

### SSH 登录身份
迁移 `0011_ssh_user.sql` 将登录用户放到主机。历史凭据只有一个不同的有效用户名时自动回填，否则需逐台确认。凭据表保留旧列用于兼容旧数据。SSH 和 SFTP 读取主机用户，Ansible 写入每台主机的 inventory，额外变量通过 JSON 文件传入。


## 告警调度与通知

- 规则配置和实例状态分开持久化。求值和事件投递分别通过 PostgreSQL advisory lock 选主。按规则检查配置版本，过期查询结果直接丢弃。触发和恢复事件与实例状态同事务入库，消费时在告警入库事务中删除该事件。
- 路由配置由平台 AES-GCM 加密，版本号控制并发写入。接收时以共享锁固定策略版本，匹配器按版本复用。直转和策略发送二选一。策略发送与告警去重写入同事务，按接收者、标签和分组参数存储下一次通知时间。
- 聚合任务按到期时间领取，使用行锁及 SKIP LOCKED 隔离并发。收件箱、Webhook 待发记录和下一次分组时间在同一事务更新。网络请求在事务外执行，超时租约允许崩溃恢复，外部接收方可根据投递 ID 去重。直转保持原有异步模型。
- 编辑策略时重新匹配尚在追踪的告警并清理已移除渠道的待发记录。收件箱按用户 ID 和通知 ID 分页，使用告警保留周期清理。规则、路由修改和真实测试发送进入审计，规则内容和地址不写审计详情。

## 服务拓扑

- 每集群一张拓扑，配置整份存在 `cluster_topologies`（迁移 `0018_cluster_topology.sql`）的一个 JSONB 文档里：手工节点、手工连线、自动发现范围（命名空间）和节点坐标。`version` 做乐观锁，保存时版本不匹配返回 409，避免两个标签页互相覆盖。
- 接口挂在 `/api/v1/clusters/:id/topology`：`GET` 返回文档 + 可选命名空间 + Prometheus 数据源列表 + `canEdit`，`PUT` 整份保存（写 `k8s.topology.update` 审计），`GET .../snapshot` 返回实时快照。权限沿用集群控制台：查看需 `k8s:view`，编辑需 `k8s:operate`，且受集群范围限制；保存后清掉该集群的 5s 快照缓存与滞回计数。
- 自动发现（`internal/topology/k8s.go`）每次快照实时读取所选命名空间的 Ingress / Service / Endpoints / Pod / Deployment / StatefulSet / DaemonSet / ReplicaSet：**按命名空间逐个 LIST**（不再集群级 LIST 后本地过滤，权限只给个别命名空间的 kubeconfig 也能用，返回数据量更少），并发上限 8，单类失败只留告警不拖垮整张图。关系推导：Ingress → Service 取 backend service 引用；Service → 工作负载取就绪端点所在 Pod 的 owner 链（Pod → ReplicaSet → Deployment）并与选择器匹配模板标签的并集；节点超过 120 个截断并告警。自动节点不落库，只在 `positions` 里按节点 ID 记住被拖动后的坐标。
- 异常原因（`k8s.go`）：工作负载节点把未就绪 Pod 按原因聚合写明——容器 `CrashLoopBackOff` / `ImagePullBackOff` / `OOMKilled`、Pod `Pending` 调度失败（含调度器原始 message）、Running 但探针未过等——并带上累计重启次数与样例 Pod；Deployment 的 `Available=False` / `Progressing=False` condition 原因排最前，其 `lastTransitionTime` 作为异常开始时间（`since`），没有再取未就绪 Pod 的 Ready/PodScheduled 条件时间。Service 节点把未就绪端点对应 Pod 的原因与最早时间带入。卡片指标改为 副本 / 未就绪 / 重启；每个工作负载节点另带最多 20 个 Pod 摘要（状态、原因、重启、容器名），供详情抽屉列 Pod 并跳转日志/事件。
- 手工节点（业务组件、网关、知识库、实例、外部依赖等）绑定 `datasourceId` + 标签选择器，按标准指标名自动生成四项查询（`http_requests_total`、错误率 `status=~"5.."`、`http_request_duration_seconds_bucket` 的 p95、`up`），四项均可单独用自定义 PromQL 覆盖；全部留空则不绑定指标、状态为未知。判定规则固定：`up=0` 异常；错误率 >20% 异常、>5% 降级；其余有数据的节点正常。全部无数据为未知（不参与滞回）。
- 状态翻转带滞回：同一评估结果连续 3 次一致才生效（10s 轮询约 30s），确认期间保持原状态并标注「状态确认中」。滞回计数按副本独立，多副本部署时各副本最终一致，是已知简化。
- 缓存与并发收敛：快照缓存 5s；缓存过期时并发请求用 `singleflight` 合并成一次构建（构建不跟随首个请求取消，统一 30s 超时），配置保存后 `Invalidate` 递增代际号并清缓存，防止失效前开始的构建把旧结果写回。
- 状态翻转历史（迁移 `0019_topology_events.sql`，表 `topology_events`）：每次快照把生效状态为 ok/degraded/bad 的节点与库里最后一次记录对比，状态不同才写一条 `from_status → to_status`（`RecordTopologyState` 用一条 CTE 完成幂等写入；`from_status=''` 为首次观测基线，不算翻转；unknown 不记录）。读取最近 7 天事件，回填每个节点的 `history`（最多 5 条）、`flips24h`（近 24h 翻转次数），节点无 K8s `since` 时用最近一次进入当前状态的翻转时间兜底——回答「什么时候开始坏的」「最近抖了几次」。
- 活跃告警关联：快照构建时取告警中心 `status='firing'` 最近 200 条（超出时在 `warnings` 提示只关联了最近 200 条），**被当前生效静默命中的告警不参与关联**（与告警列表默认隐藏静默同一口径，`Silences` 未注入时不过滤），按标签关联节点：K8s 工作负载匹配同命名空间的 `pod`（与节点 Pod 列表精确匹配或前缀匹配节点名）或 `deployment`/`workload`/`app`；同一告警只归给名字最长、最具体的工作负载节点（节点 `api` 与 `api-v2` 同时存在时不会重复计入）；Service 匹配 `service`；Ingress 匹配 `ingress`；手工节点按除 cluster/namespace 外任一标签值与节点名归一化（忽略大小写、空格、连字符、下划线、点）相等匹配；告警带 `cluster`/`k8s_cluster`/`cluster_name` 时先与集群名做匹配过滤（完全相等，或 `-`/`_` 分隔的后缀如 `env-dev02` 对 `dev02`；不用双向包含，避免 `dev` 吃掉 `dev01`/`dev02`），避免同命名空间跨集群串扰。节点带 `alertCount` 与最多 5 条摘要（id、标题、级别、开始时间）。
- 前端 `pages/cluster/Topology.tsx` 自绘画布：HTML 卡片 + SVG 贝塞尔边，不引入图形库；10s 静默轮询快照（后台标签暂停、失败保留上次数据并提示、显示「数据更新于 N 秒前」），首次拿到节点自动适应画布；编辑模式下拖动节点（手工与自动节点均可）、增删改手工节点、点「从此节点连线」再点目标建边，600ms 防抖自动保存；指标绑定里的数据源选择只列 Prometheus 兼容数据源。
- 画布可读性：K8s 节点按命名空间画虚线分组框，标题显示节点数与异常数，点击标题可折叠成小标签（折叠后隐藏该命名空间节点及相连边，手动节点不受影响）；工具条提供关键字搜索（名称/命名空间/类型）与「只看异常」（保留异常+降级），筛选时图例显示当前显示/总数。卡片头部在有关联告警时显示「告警 N」角标，角色行右侧在异常/降级时显示已持续时长，底部显示首条原因（完整原因在 tooltip 与抽屉）。详情抽屉展示持续时间、24h 翻转次数、全部判定依据、Pod 状态列表（每个 Pod 可打开既有 `PodLogDrawer` 看日志，或跳转事件中心按 `namespace`+`object` 过滤）、关联告警列表、最近状态变化，以及原有指标、指标绑定与关联关系。

