#!/usr/bin/env bash
# RT 多级控制器同步：#7/#36 一级控制器把策略/网络/区域快照推送到二级控制器。
# 两个控制器使用独立数据库；同步令牌用于入站认证。不进入默认套件（需额外两个容器）。
set -uo pipefail
RT_SCRIPT="rt-36-controller-sync"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

A=sdwan-sync-a
B=sdwan-sync-b
IP_A=10.77.0.42
IP_B=10.77.0.43
URL_A="http://${IP_A}:18090"
URL_B="http://${IP_B}:18091"
SYNC_TOKEN="rt36-sync-token-0123456789"

cleanup() { docker rm -f "$A" "$B" >/dev/null 2>&1 || true; }
cleanup

start_ctl() {
  local name="$1" ip="$2" port="$3" url="$4" token="$5"
  docker run -d --name "$name" --network "$NET_CID" --ip "$ip" \
    -e APP__APP__PORT="$port" \
    -e APP__APP__ADMIN_PASSWORD="$ADMIN_PASS" \
    -e APP__MYSQL__DRIVER=sqlite \
    -e APP__MYSQL__SQLITE_PATH="/data/sdwan.db" \
    -e APP__SDWAN__ENABLED=true \
    -e APP__SDWAN__PUBLIC_URL="$url" \
    -e APP__SDWAN__CONTROLLER__ENABLE_NEBULA=false \
    -e APP__SDWAN__CONTROLLER__MTLS__ENABLED=false \
    -e APP__SDWAN__CONTROLLER__SYNC_TOKEN="$token" \
    -e APP__REDIS__ENABLED=false \
    "$IMG" /app/sdwan-controller -c /app/configs/controller.yaml >/dev/null
}
wait_health() { for _ in $(seq 1 60); do curl -fsS "$1/healthz" >/dev/null 2>&1 && return 0; sleep 1; done; return 1; }
login() { curl -s -X POST "$1/api/v1/auth/login" -H 'Content-Type: application/json' -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASS\"}" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['accessToken'])" 2>/dev/null; }

start_ctl "$A" "$IP_A" 18090 "$URL_A" ""
start_ctl "$B" "$IP_B" 18091 "$URL_B" "$SYNC_TOKEN"
wait_health "$URL_A" && wait_health "$URL_B" || { rt_skip 7 "控制器同步" "实例未就绪"; cleanup; exit 0; }
TA=$(login "$URL_A")
TB=$(login "$URL_B")
[ -n "${TA:-}" ] && [ -n "${TB:-}" ] || { rt_fail 7 "双控制器登录" "失败"; cleanup; exit 0; }

apiA() { curl -s -X "$1" "$URL_A/api/v1$2" -H "Authorization: Bearer $TA" -H 'Content-Type: application/json' ${3:+-d "$3"}; }
apiB() { curl -s "$URL_B/api/v1$1" -H "Authorization: Bearer $TB"; }

REGION=$(apiA POST /sdwan/regions '{"name":"华东区域","code":"sync-east","level":1,"status":1,"publicUrl":"http://10.77.0.42:18090"}')
RID=$(echo "$REGION" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['id'])" 2>/dev/null)
PEER=$(apiA POST /sdwan/controller-peers "{\"regionId\":\"$RID\",\"name\":\"二级分控\",\"url\":\"$URL_B\",\"role\":\"child\",\"status\":1,\"syncToken\":\"$SYNC_TOKEN\"}")
PID=$(echo "$PEER" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['id'])" 2>/dev/null)
[ -n "${PID:-}" ] || { rt_fail 7 "控制器对等体创建" "$PEER"; cleanup; exit 0; }

NET=$(apiA POST /sdwan/networks '{"name":"同步测试网络","code":"sync-net","kind":"business","cidr":"10.70.0.0/16","defaultAction":"allow","lighthouse":true,"relayEnabled":true,"mtu":1300}')
NID=$(echo "$NET" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['id'])" 2>/dev/null)
apiA POST /sdwan/policies "{\"name\":\"同步策略A\",\"kind\":\"acl\",\"networkIds\":\"$NID\",\"srcCidr\":\"10.70.1.0/24\",\"dstCidr\":\"10.70.1.0/24\",\"protocol\":\"tcp\",\"ports\":\"443\",\"action\":\"allow\",\"priority\":10}" >/dev/null

# 手动触发同步（版本落后即推送）
SYNC=$(apiA POST /sdwan/controller-peers/sync/run '{}')
SCODE=$(echo "$SYNC" | python3 -c "import sys,json;print(json.load(sys.stdin).get('code'))" 2>/dev/null)
[ "$SCODE" = "0" ] && rt_pass 7 "同步任务触发成功" || rt_fail 7 "同步任务触发" "$SYNC"
sleep 2

FOUND=$(apiB "/sdwan/policies?page=1&pageSize=50" | python3 -c "
import sys,json
d=json.load(sys.stdin).get('data') or {}
rows=d.get('list') if isinstance(d,dict) else d
print('1' if any(r.get('name')=='同步策略A' for r in rows or []) else '0')" 2>/dev/null)
if [ "$FOUND" = "1" ]; then
  rt_pass 7 "策略快照已同步到二级控制器"
  rt_pass 36 "二级控制器可独立查询同步后的策略"
else
  rt_fail 7 "策略快照已同步到二级控制器" "未找到"
fi
NETFOUND=$(apiB "/sdwan/networks?page=1&pageSize=50" | python3 -c "
import sys,json
d=json.load(sys.stdin).get('data') or {}
rows=d.get('list') if isinstance(d,dict) else d
print('1' if any(r.get('code')=='sync-net' for r in rows or []) else '0')" 2>/dev/null)
if [ "$NETFOUND" = "1" ]; then rt_pass 36 "网络/拓扑快照已同步"; else rt_fail 36 "网络/拓扑快照已同步" "未找到"; fi

cleanup
echo "跨控制器同步测试完成，结果写入 $RT_OUT"
