# OpsHub Ansible 使用说明

进入顶栏 **主机 · Ansible**，可以查看[执行中心预览](screenshots/console/index.html#ansible)。账号菜单中的 **凭据管理** 与 Ansible 内共用凭据库。

## SSH 与 SFTP

1. 在 **凭据管理** 导入密码或私钥，在 **主机清单** 添加主机、登录用户、SSH 端口、分组。点击分组框可选择已有组，输入新组名可直接创建。主机公钥可留空。首次打开 SSH 或文件时优先核对 known_hosts，未知主机在认证前自动登记公钥，随后 Ansible 可直接复用。首次登记无法独立证明主机身份，敏感环境请预填经可信渠道核实的服务器公钥。公钥不符会中止连接，重装机器后请核实新公钥并编辑主机更新。未启用的主机不能连接。
2. 点击主机行的 **SSH 终端** 或 **文件**，选择凭据并确认连接。桌面可在终端、文件、分屏之间切换。登录失败后可以点 **更换凭据**。公钥被拒时，页面会显示本次登录公钥的 SHA256 指纹，便于管理员核对该账号的 authorized_keys。该指纹与服务器身份公钥用途不同。SSH 与 SFTP 使用主机上的账号权限，终端所在目录与文件浏览器的目录独立。
3. 可输入远端绝对路径后回车、返回上一级、筛选文件，或拖入多个文件按顺序上传。单文件上限 2 GiB，同名时拒绝覆盖。上传中断、空间不足或重名会停止后续任务。支持直接写入磁盘的浏览器可流式下载，其他浏览器的下载上限为 512 MiB。仅允许下载普通文件，删除操作需要确认且不递归。
4. 管理员默认拥有所有权限。其他角色需分别授予 `ssh:terminal`、`ssh:read`、`ssh:write`。写入包含读取，三项权限都包含 `ansible:view`。授权覆盖平台中所有已启用主机和可选凭据，未按主机或凭据进一步分组授权。终端可执行所选远端账号有权执行的操作，文件按钮权限不能限制 Shell 能力。请仅向受信任人员授予相应权限。
5. 生产环境使用 HTTPS 和同源 WebSocket。代理保留 Host 和 Origin，允许 WebSocket 升级。参考 `deploy/k8s/ingress.example.yaml`，其中 SSH 路径单独配置请求体上限和超时。若使用其它网关，请同时核对其限制。审计记录账号、主机、凭据 ID、文件路径和操作结果，不记录终端命令或文件正文。

## 启用执行器

控制端使用 Linux 或 macOS、OpenSSH 客户端和 ansible-core。镜像使用 Python 3.12 和 ansible-core 2.17.14，以兼容 Python 3.7–3.12 的目标机。2.17 已停止维护，只运行可信剧本。镜像使用 Ansible 10.7.0 发行包提供常用集合，系统集合路径优先使用 ansible.posix 2.1.0。直接运行 Go 服务时，在仓库根目录执行以下命令即可安装项目独立环境。

```bash
cd backend
uv venv --python 3.12 .venv
uv pip install -r ../deploy/ansible-requirements.txt
.venv/bin/ansible-playbook -i localhost, ../deploy/ansible-smoke.yml
```

`password_hash` 在控制端渲染。自定义执行器也需要在运行 `ansible-playbook` 的同一 Python 环境安装 `passlib`，无需修改目标机 Python。生成、使用或保存密码的任务请设置 `no_log: true`。

常用集合包括 community.general、community.crypto、community.docker、community.mysql、community.postgresql 和 kubernetes.core。控制端包含 JSON 查询、IP 计算、DNS 查询和 HTTP 请求所需的 Python 库。镜像构建时以非 root 用户运行离线自检，实际执行前三项过滤器测试（密码哈希、JSON 查询、IP 计算），其余模块只验证能解析，跳过实际操作。数据库驱动、Kubernetes SDK 和 Docker 等运行时依赖需按模块要求在执行该模块的主机另行提供。

已有兼容的执行器时，可用 `OPSHUB_ANSIBLE_PLAYBOOK` 指定其绝对路径。未指定时优先使用后端工作目录下的 `.venv/bin/ansible-playbook`，其次搜索 PATH。程序启动时解析路径，没有执行器时仍可管理主机、凭据和剧本。前端与后端需同步升级，启动新版后端时自动应用迁移（`0007_ansible.sql`、`0009_ha_queue.sql`、`0011_ssh_user.sql`）。平台支持多副本：任务写入数据库队列，各副本按 `OPSHUB_ANSIBLE_WORKERS`（默认 2）领取执行，任意副本均可提交、查询与取消；滚动升级/副本异常退出时未完成任务会标记失败（关闭副本会立即写回，「执行节点异常中断」由其它副本在租约过期后回收），需核实主机状态后再决定是否重试。

**信任范围**　平台按角色分别授予 `ansible:view`（查看）、`ansible:manage`（管理主机、凭据和剧本）与 `ansible:run`（执行和取消）。查看权限包含执行日志和任务快照。请限制访问范围、修改默认密码，使用 HTTPS 并备份平台加密密钥。剧本、模板和插件能在控制端运行代码。只允许可信管理员导入经过审核的内容，使用隔离的低权限服务环境，并限制可访问的目标网段和文件。独立任务目录不提供不可信代码沙箱。不要向不可信用户开放服务。

## 第一次使用

1. 在 **凭据管理** 中导入 SSH 私钥或登录密码，在主机上设置 SSH 用户名。支持 OpenSSH 或 PEM 格式的 RSA、ECDSA、Ed25519 私钥。私钥有口令时一并输入，导入后平台只保存加密后的密钥材料。编辑时留空保留当前内容，更新密钥或密码后版本递增。
2. 在 **主机清单** 添加有权管理的主机。别名是剧本里的 `inventory_hostname`，同组主机可在执行时一次选中。SSH 连接要求校验服务端身份。可粘贴通过可信途径核实的服务器公钥（形如 `ssh-ed25519 AAAA…`），也可使用服务账号的 `~/.ssh/known_hosts`，或设置 `OPSHUB_ANSIBLE_KNOWN_HOSTS` 指向文件。容器部署可只读挂载该文件。逐台指定的公钥优先，非默认端口需在共享文件中使用 `[主机地址]:端口`。主机公钥与凭据库的登录私钥用途不同。
3. 有 `ansible:manage` 权限时，在 **主机清单** 点 **批量导入** 下载模板，选择 UTF-8 CSV 或粘贴表格。每批 1–1000 台，请求上限 12 MiB。同批或已有清单的别名、地址和端口组合重复时整批拒绝，不覆盖原记录。**批量导出** 可导出已选、筛选结果或全部主机，包含停用状态和服务器公钥，不含私钥、密码或平台凭据。导出文件可在其他清单中导入，超过单批限制时请拆分。
   - 表头为 `name,address,port,group,username,enabled,hostKey`。无表头按相同顺序填写，兼容原四列或五列格式。端口默认 22，分组和登录用户为空时取表单默认值，登录用户必填。启用状态默认为 true，可用 false 停用。导入公钥前请核实文件来源。
   - 示例行 `web-01,192.0.2.10,22,web,deploy,true,`。
4. 在 **剧本库** 新建剧本，保留默认的「清单预览」模板，填写名称，点击 **语法校验** 并保存。此模板仅在控制端显示所选主机别名和分组，不连接远端。需要验证 SSH 时，选择「连接检查」模板，目标应具备可用的 Python 环境。
5. 点 **新建执行**，选择剧本、凭据和目标主机，可跨组勾选单台或多台，也可按组添加。一次任务使用一份凭据，每台主机可使用不同的登录用户。额外变量支持 `-e "ansible_user=kylin ansible_become_user=root"`、空格分隔的 key=value 或 JSON 对象。复杂值用 JSON。ansible_user 覆盖本次所有目标的登录用户。提权须由剧本启用或指定 ansible_become=true。`hosts: all` 指当前选中的目标，剧本的 hosts 模式可能进一步缩小范围。
6. 默认选择 **预演**。使用 [Ansible 检查模式](https://docs.ansible.com/projects/ansible/latest/playbook_guide/playbooks_checkmode.html) 时，部分模块可能被跳过，任务也可覆盖检查模式。预演无法保证零变更。确认可信且符合预期后，可再次发起任务并选择 **正式执行**。
7. 在 **执行中心** 打开任务，查看分主机日志、按任务统计的结果、主机汇总与执行快照。可以取消、重新执行或只选异常主机重试。重试会按现有主机、剧本和凭据重新填写，需再次确认。停止或超时会终止本地进程组，已经发生的变更不会撤销，远端已启动的进程可能仍在运行。

## 数据与范围

- AES-256-GCM 加密凭据复用 `OPSHUB_ENCRYPT_KEY` 或数据目录内的 `encrypt.key`。私钥口令只用于导入。凭据原文不通过读取接口返回，密码通过标准输入交给 Ansible，登录私钥在独立临时目录以 0600 权限提供。正常结束、取消及超时都会清理工作目录。
- 任务保存当时的主机清单、剧本正文、参数、发起人及凭据元数据。不要将敏感内容写在剧本、任务名、普通变量或调试输出中。处理敏感数据的任务请使用 `no_log: true`。任务日志只记录选定字段，单次保留最近 500 条事件。任务视图按这些事件汇总，最终主机统计来自 Ansible recap，成功数包含发生变更的任务。
- 支持单文件 YAML，每个文档可以有多个 Play。需要的第三方 collection 须预装到执行器可访问的位置。平台不提供交互式输入、跨文件项目上传或调度服务。请使用平台主机和凭据，不在剧本内覆盖 SSH 连接设置或委托到其他主机。
- 默认每个副本最多同时执行 2 个任务（`OPSHUB_ANSIBLE_WORKERS` 可调，多副本总并发 = 副本数 × 该值）、全局排队最多 20 个任务。每个任务最多 200 台目标主机，并发 1–20，超时 10–7200 秒。服务异常中断后未完成的任务会标记失败，需核实主机状态再决定是否重试。

## 回归验证

先构建前端。下列命令从仓库根目录执行，使用项目虚拟环境、已安装的 Chromium/Chrome/Edge 和 Docker 中已缓存的 `postgres:16-alpine`。测试使用一次性数据库和临时凭据。

```bash
(cd frontend && npm run build && npm run test:ui)
(cd backend && OPSHUB_TEST_ANSIBLE="$PWD/.venv/bin/ansible-playbook" go test -count=1 ./internal/ansible)
OPSHUB_TEST_UI=1 bash backend/tests/postgres.sh
```

第二项使用真实 CLI 与仅监听回环地址的 SSH 测试端验证密码和私钥认证。测试端仅返回固定模块结果。第三项通过浏览器登录临时服务，走完导入凭据与主机、建剧本、校验、分组选择和预演，刷新后核对数据库中的结果。若不设置 `OPSHUB_TEST_UI`，只运行接口和数据库集成测试。

采集 Facts 失败时，平台从 failed_modules 提取 Python 版本、解释器、提权和权限相关的诊断信息。不会回显嵌套的原始 stdout、stderr 或 traceback，标记 no_log 的结果保持隐藏。历史任务无法补录。
