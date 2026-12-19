#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

# 只在本机回环地址发布随机端口，使用内存卷和一次性密码。
POSTGRES_PASSWORD="$(openssl rand -hex 16)"
export POSTGRES_PASSWORD
cid="$(docker run --pull=never -d --rm --tmpfs /var/lib/postgresql/data -p 127.0.0.1::5432 -e POSTGRES_PASSWORD postgres:16-alpine)"
trap 'docker stop -t 2 "$cid" >/dev/null' EXIT
port="$(docker port "$cid" 5432/tcp | cut -d: -f2)"
for _ in {1..30}; do
  if docker exec "$cid" pg_isready -h 127.0.0.1 -U postgres >/dev/null; then break; fi
  sleep 1
done
export OPSHUB_TEST_DB_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:$port/postgres?sslmode=disable"
go test -v -count=1 -run 'TestPostgres(ClusterAndAlerts|AnsibleLease|AlertRetention)' ./internal/store
if [[ -x "$PWD/.venv/bin/ansible-playbook" ]]; then
  export OPSHUB_TEST_ANSIBLE="$PWD/.venv/bin/ansible-playbook"
fi
go test -v -count=1 -run TestPostgresAnsible ./internal/api
# 规则状态、路由和通知队列各用独立数据库，避免残留的分发设置影响其他用例。
for suite in AlertRules AlertRouting AlertPipeline; do
  docker exec "$cid" createdb -U postgres "test_$suite"
  pkg=api
  if [[ "$suite" == AlertRouting ]]; then pkg=alerts; fi
  OPSHUB_TEST_DB_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:$port/test_$suite?sslmode=disable" \
    go test -race -v -count=1 -run "^TestPostgres${suite}$" "./internal/$pkg"
done
