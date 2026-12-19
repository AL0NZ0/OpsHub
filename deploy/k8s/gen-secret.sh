#!/usr/bin/env bash
# 生成 OpsHub 所需的 Kubernetes Secret（YAML 输出到 stdout）。
#
# 用法（仓库根目录）：
#   OPSHUB_DB_URL='postgres://opshub:<密码>@<数据库地址>:5432/opshub?sslmode=disable' \
#     bash deploy/k8s/gen-secret.sh | kubectl apply -f -
#
# 可选环境变量：
#   OPSHUB_ENCRYPT_KEY      AES-256 密钥（openssl rand -hex 32），不传则随机生成
#   OPSHUB_JWT_SECRET       JWT 签名密钥（openssl rand -hex 32），不传则随机生成
#   OPSHUB_ADMIN_PASSWORD   初始管理员密码，不传则随机生成（可用 kubectl 从 Secret 中读取）
#   OPSHUB_WEBHOOK_TOKEN    告警 Webhook 鉴权 token（可选）
#   NAMESPACE               命名空间，默认 opshub
#   SECRET_NAME             Secret 名称，默认 opshub-secrets
#
# 注意：生成的密钥请妥善备份；丢失 OPSHUB_ENCRYPT_KEY 后已接入集群凭据/密码无法解密。
set -euo pipefail

: "${OPSHUB_DB_URL:?请通过环境变量 OPSHUB_DB_URL 提供外部 PostgreSQL 连接串}"

namespace="${NAMESPACE:-opshub}"
secret_name="${SECRET_NAME:-opshub-secrets}"

encrypt_key="${OPSHUB_ENCRYPT_KEY:-$(openssl rand -hex 32)}"
jwt_secret="${OPSHUB_JWT_SECRET:-$(openssl rand -hex 32)}"
admin_password="${OPSHUB_ADMIN_PASSWORD:-$(openssl rand -hex 12)}"

args=(
  --from-literal="OPSHUB_DB_URL=${OPSHUB_DB_URL}"
  --from-literal="OPSHUB_ENCRYPT_KEY=${encrypt_key}"
  --from-literal="OPSHUB_JWT_SECRET=${jwt_secret}"
  --from-literal="OPSHUB_ADMIN_PASSWORD=${admin_password}"
)
if [[ -n "${OPSHUB_WEBHOOK_TOKEN:-}" ]]; then
  args+=(--from-literal="OPSHUB_WEBHOOK_TOKEN=${OPSHUB_WEBHOOK_TOKEN}")
fi

kubectl create secret generic "${secret_name}" --namespace "${namespace}" "${args[@]}" \
  --dry-run=client -o yaml
