#!/usr/bin/env bash
# RT 测试公共库：断言、结果记录、管理面 API 封装
# 每个测试脚本 source 本文件后调用 rt_pass / rt_fail / rt_skip 记录用例结果。
set -uo pipefail

TESTBED_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
if [ -f "$TESTBED_DIR/.env" ]; then
  # shellcheck disable=SC1090
  . "$TESTBED_DIR/.env"
fi
RESULTS_DIR="$TESTBED_DIR/results"
mkdir -p "$RESULTS_DIR"

CTL_CID="sdwan-e2e-controller"
CTL_IP="${CTL_IP:-10.77.0.10}"
CTL_URL="http://${CTL_IP}:8090"
NET_CID="${NET_CID:-sdwan-net}"
IMG="sdwan-e2e:latest"
NODE1_IP="${NODE1_IP:-10.77.0.11}"
NODE2_IP="${NODE2_IP:-10.77.0.12}"
NODE3_IP="${NODE3_IP:-10.77.0.13}"
ADMIN_PASS="Admin@123456"
# 节点 Agent 程序目录（单目录布局，程序/配置/数据/状态都在此目录下）。
# 默认 /opt/sdwan；如测试床用了别的目录可通过 AGENT_HOME 覆盖。
AGENT_HOME="${AGENT_HOME:-/opt/sdwan}"

# 当前测试脚本名（用于结果前缀）
RT_SCRIPT="${RT_SCRIPT:-$(basename "$0" .sh)}"
RT_OUT="${RT_OUT:-$RESULTS_DIR/${RT_SCRIPT}.txt}"
: > "$RT_OUT"

jget() {
  python3 -c "import sys,json; d=json.load(sys.stdin); print($2)" <<< "$1" 2>/dev/null || true
}

# 断言响应 code == 0，成功回显响应体，失败直接抛错（供 require_ok 包装）
require_ok() {
  local resp="$1" what="$2"
  local code
  code=$(jget "$resp" "d.get('code')")
  if [ "${code:-}" != "0" ]; then
    echo "  [FAIL] $what: $resp" >&2
    return 1
  fi
  echo "$resp"
}

log() { echo "[$RT_SCRIPT] $*"; }

# 记录一条用例结果： rt_case <指标号> <用例名> <PASS|FAIL|SKIP> <说明>
rt_case() {
  local metric="$1" name="$2" status="$3" detail="${4:-}"
  # 用 | 分隔写入文件，detail 中的 | 替换为 /
  detail="${detail//|//}"
  printf '%s|%s|%s|%s|%s\n' "$RT_SCRIPT" "$metric" "$name" "$status" "$detail" >> "$RT_OUT"
  case "$status" in
    PASS) echo "  [PASS] #$metric $name ${detail:+（$detail）}" ;;
    FAIL) echo "  [FAIL] #$metric $name ${detail:+（$detail）}" ;;
    SKIP) echo "  [SKIP] #$metric $name ${detail:+（$detail）}" ;;
  esac
}

rt_pass() { rt_case "$1" "$2" PASS "${3:-}"; }
rt_fail() { rt_case "$1" "$2" FAIL "${3:-}"; }
rt_skip() { rt_case "$1" "$2" SKIP "${3:-}"; }

# 断言辅助；失败时自动记录
assert_eq() {
  local metric="$1" name="$2" want="$3" got="$4"
  if [ "$want" = "$got" ]; then rt_pass "$metric" "$name" "want=$want"; else rt_fail "$metric" "$name" "want=$want got=$got"; fi
}

assert_contains() {
  local metric="$1" name="$2" haystack="$3" needle="$4"
  if printf '%s' "$haystack" | grep -q -- "$needle"; then rt_pass "$metric" "$name"; else rt_fail "$metric" "$name" "未找到 '$needle'"; fi
}

assert_le() {
  local metric="$1" name="$2" limit="$3" got="$4"
  if python3 -c "import sys; sys.exit(0 if float('$got') <= float('$limit') else 1)"; then
    rt_pass "$metric" "$name" "got=$got limit<=$limit"
  else
    rt_fail "$metric" "$name" "got=$got limit<=$limit"
  fi
}

assert_lt() {
  local metric="$1" name="$2" limit="$3" got="$4"
  if python3 -c "import sys; sys.exit(0 if float('$got') < float('$limit') else 1)"; then
    rt_pass "$metric" "$name" "got=$got limit<$limit"
  else
    rt_fail "$metric" "$name" "got=$got limit<$limit"
  fi
}

assert_ge() {
  local metric="$1" name="$2" limit="$3" got="$4"
  if python3 -c "import sys; sys.exit(0 if float('$got') >= float('$limit') else 1)"; then
    rt_pass "$metric" "$name" "got=$got limit>=$limit"
  else
    rt_fail "$metric" "$name" "got=$got limit>=$limit"
  fi
}

# 登录并返回 accessToken
ctl_login() {
  local body resp token
  body=$(printf '{"username":"admin","password":"%s","tenantId":"1"}' "$ADMIN_PASS")
  resp=$(curl -fsS -X POST "$CTL_URL/api/v1/auth/login" -H 'Content-Type: application/json' -d "$body") || return 1
  token=$(jget "$resp" "d['data']['accessToken']" 2>/dev/null) || return 1
  echo "$token"
}

# 管理面请求
ctl_api() {
  local method="$1" path="$2" token="$3" body="${4:-}"
  if [ -n "$body" ]; then
    curl -sS -X "$method" "$CTL_URL/api/v1$path" -H "Authorization: Bearer $token" -H 'Content-Type: application/json' -d "$body"
  else
    curl -sS -X "$method" "$CTL_URL/api/v1$path" -H "Authorization: Bearer $token"
  fi
}

# 容器内命令
# node_exec 容器内执行命令
node_exec() {
  local node="$1"; shift
  docker exec "sdwan-e2e-$node" sh -c "$*" 2>/dev/null
}

# node_id_by_sn 通过 SN 查询节点 ID（管理面）。ctl_api 与 TOKEN 必须已就绪。
node_id_by_sn() {
  local token="$1" sn="$2"
  local resp
  resp=$(curl -sS "$CTL_URL/api/v1/sdwan/nodes?keyword=$sn&page=1&pageSize=1" \
    -H "Authorization: Bearer $token" 2>/dev/null)
  echo "$resp" | python3 -c "import sys,json; d=json.load(sys.stdin); rows=(d.get('data') or {}).get('list') or []; print(rows[0]['id'] if rows else '')" 2>/dev/null
}

node_vip() {
  node_exec "$1" 'ip -4 -o addr show | grep -oE "10\.88\.[0-9]+\.[0-9]+" | head -1'
}

# ping 丢包率（%）；失败返回 100
ping_loss() {
  local from="$1" to="$2" count="${3:-5}"
  local out loss
  out=$(docker exec "sdwan-e2e-$from" sh -c "ping -c $count -W 2 -q $to" 2>&1) || true
  loss=$(echo "$out" | grep -oE '[0-9]+(\.[0-9]+)?% packet loss' | grep -oE '^[0-9]+(\.[0-9]+)?' | head -1)
  echo "${loss:-100}"
}

# 等待条件：wait_until <超时秒> <描述> <命令...>
wait_until() {
  local timeout="$1" desc="$2"; shift 2
  local i
  for i in $(seq 1 "$timeout"); do
    if "$@" >/dev/null 2>&1; then return 0; fi
    sleep 1
  done
  return 1
}
