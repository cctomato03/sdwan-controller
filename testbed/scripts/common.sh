#!/usr/bin/env bash
# 测试床公共函数库
set -uo pipefail

TESTBED_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENV_FILE="$TESTBED_DIR/.env"
# 先加载上次上电写入的配置（网络名/网段/地址由 up.sh 持久化），再套默认值
if [ -f "$ENV_FILE" ]; then
  # shellcheck disable=SC1090
  . "$ENV_FILE"
fi

CTL_CID="sdwan-e2e-controller"
CTL_IP="${CTL_IP:-10.77.0.10}"
CTL_URL="http://${CTL_IP}:8090"
NET_CID="${NET_CID:-sdwan-net}"
SUBNET="${SUBNET:-10.77.0.0/24}"
IMG="sdwan-e2e:latest"
NODE1_IP="${NODE1_IP:-10.77.0.11}"
NODE2_IP="${NODE2_IP:-10.77.0.12}"
NODE3_IP="${NODE3_IP:-10.77.0.13}"
ADMIN_PASS="Admin@123456"

log()  { echo "[setup $(date +%H:%M:%S)] $*"; }
ok()   { echo "[  OK  $(date +%H:%M:%S)] $*"; }
err()  { echo "[ ERR  $(date +%H:%M:%S)] $*" >&2; }
die()  { err "$*"; exit 1; }

# 从 JSON 提取字段：jget '<json>' "d['data']['accessToken']"
jget() {
  python3 -c "import sys,json; d=json.load(sys.stdin); print($2)" <<< "$1"
}

# 统一登录，返回 accessToken
ctl_login() {
  local body resp token
  body=$(printf '{"username":"admin","password":"%s","tenantId":"1"}' "$ADMIN_PASS")
  resp=$(curl -fsS -X POST "$CTL_URL/api/v1/auth/login" \
    -H 'Content-Type: application/json' -d "$body") || die "登录失败"
  token=$(jget "$resp" "d['data']['accessToken']" 2>/dev/null) || true
  [ -n "${token:-}" ] || die "未获取到 accessToken: $resp"
  echo "$token"
}

# 管理面请求：ctl_api <METHOD> <PATH> <TOKEN> [BODY]
ctl_api() {
  local method="$1" path="$2" token="$3" body="${4:-}"
  if [ -n "$body" ]; then
    curl -sS -X "$method" "$CTL_URL/api/v1$path" \
      -H "Authorization: Bearer $token" \
      -H 'Content-Type: application/json' -d "$body"
  else
    curl -sS -X "$method" "$CTL_URL/api/v1$path" \
      -H "Authorization: Bearer $token"
  fi
}

# 断言响应 code == 0，否则打印并失败
require_ok() {
  local resp="$1" what="$2"
  local code
  code=$(jget "$resp" "d.get('code')" 2>/dev/null) || die "$what: 非法 JSON 响应: $resp"
  [ "$code" = "0" ] || die "$what 失败: $resp"
  echo "$resp"
}
