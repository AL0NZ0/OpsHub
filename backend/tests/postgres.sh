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
if [[ -x "$PWD/.venv/bin/ansible-playbook" ]]; then
  export OPSHUB_TEST_ANSIBLE="$PWD/.venv/bin/ansible-playbook"
fi

# 每条集成测试独享一个空库，避免默认管理员、规则、通知和主机状态相互污染。
# 通过 go test 发现新增套件，避免手写白名单漏掉新功能。可选 UI 端到端用例仍按开关执行。
for pkg in store alerts api; do
  suites="$(go test -race -list '^Test(Postgres|RuleSwitchNameWithPercent$)' "./internal/$pkg" | grep '^Test')"
  while IFS= read -r suite; do
    if [[ "$suite" == TestPostgresAnsibleUI && "${OPSHUB_TEST_UI:-}" != 1 ]]; then continue; fi
    db="test_$suite"
    docker exec "$cid" createdb -U postgres "$db"
    OPSHUB_TEST_DB_URL="postgres://postgres:$POSTGRES_PASSWORD@127.0.0.1:$port/$db?sslmode=disable" \
      go test -race -v -count=1 -run "^${suite}$" "./internal/$pkg"
  done <<< "$suites"
done
