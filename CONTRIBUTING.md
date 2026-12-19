# 参与贡献

感谢你考虑为 OpsHub 做出贡献！无论是报告问题、改进文档还是提交代码，都欢迎。

## 开发环境

- Go 1.27+（后端）
- Node.js 22+（前端）
- PostgreSQL 16（或 Docker，用于本地开发与集成测试）

```bash
# 启动本地 PostgreSQL
docker compose -f deploy/docker-compose.dev.yml up -d

# 后端
cd backend && go vet ./... && go test ./...

# 前端
cd frontend && npm ci && npm run build && npm run test:ui
```

前端 UI 测试默认使用系统已安装的 Chromium 内核浏览器（`OPSHUB_BROWSER=chrome` 可切换），不需要真实集群或数据库。

## 提交前检查

- 后端：`gofmt`、`go vet ./...`、`go test ./...` 通过；涉及并发逻辑时建议追加 `go test -race ./...`。
- 前端：`npm run build`（含 TypeScript 类型检查）与 `npm run test:ui` 通过；新增或调整界面时同步补充 `frontend/tests/` 中的回归测试。
- 修改数据库结构时新增迁移文件，不要修改已有迁移。
- 不要提交任何真实环境信息：内网 IP、主机名、域名、kubeconfig、密码、Token、私钥、真实截图或日志。
- 保持改动聚焦，一个 Pull Request 解决一个问题，并在描述中说明背景与验证方式。

## 提交 Pull Request

1. Fork 仓库并从默认分支创建特性分支。
2. 完成改动与测试，确认工作区只包含本次相关文件。
3. 使用清晰的标题与描述，关联相关 Issue。
4. 维护者会尽快评审；较大的功能建议先开 Issue 讨论方案。

## 行为规范

参与本项目即表示你同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。

## 许可证

提交贡献即表示你同意以 [MIT License](LICENSE) 授权你的贡献。
