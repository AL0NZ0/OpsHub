# OpsHub Kubernetes 部署清单

这里只部署平台（无状态，不包含数据库），支持单副本与多副本；外部 PostgreSQL 16+ 需自行准备。

```bash
# 1. 构建并推送镜像（仓库根目录；使用私有仓库时修改 overlays 里的 images.newName）
docker build -f deploy/Dockerfile -t opshub:1.0.0 .
# docker tag opshub:1.0.0 registry.example.com/opshub:1.0.0 && docker push registry.example.com/opshub:1.0.0

# 2. 命名空间 + 外部数据库连接信息与共享密钥
kubectl apply -f deploy/k8s/base/namespace.yaml
OPSHUB_DB_URL='postgres://opshub:<密码>@<数据库地址>:5432/opshub?sslmode=disable' \
  bash deploy/k8s/gen-secret.sh | kubectl apply -f -

# 3. 单副本 或 多副本（2 副本 + 反亲和/拓扑分布 + PDB）
kubectl apply -k deploy/k8s/overlays/single
kubectl apply -k deploy/k8s/overlays/multi

# 4. 查看状态与初始管理员密码
kubectl -n opshub rollout status deployment/opshub
kubectl -n opshub get pods -o wide
kubectl -n opshub get secret opshub-secrets -o jsonpath='{.data.OPSHUB_ADMIN_PASSWORD}' | base64 -d; echo

# 5. 可选：Ingress（含 WebSocket 超时注解，按需修改域名/TLS）
kubectl apply -f deploy/k8s/ingress.example.yaml
```

- 详细说明（环境变量、多副本原理、升级回滚、备份、安全清单）见 [docs/DEPLOY.md](../../docs/DEPLOY.md)。
- 两个 overlay 的 `images[].newTag` 默认 `1.0.0`；升级改 tag 后重新 `apply -k` 即可滚动更新。
- 可选挂载 Ansible `known_hosts`：`kubectl -n opshub create configmap opshub-known-hosts --from-file=known_hosts=$HOME/.ssh/known_hosts`。
- 不要修改 `OPSHUB_ENCRYPT_KEY` / `OPSHUB_JWT_SECRET` 已有值；多副本必须使用同一个 Secret。
