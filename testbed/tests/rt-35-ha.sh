#!/usr/bin/env bash
# RT 双活领导租约：#35 两个控制器共享同一数据库，主控故障后备控在 TTL 内接管。
# 说明：需要同一 SQLite 数据卷；两个控制器以不同端口/容器名运行，不进入默认套件。
set -uo pipefail
RT_SCRIPT="rt-35-ha"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

A=sdwan-ha-a
B=sdwan-ha-b
VOL=sdwan-ha-data
IP_A=10.77.0.40
IP_B=10.77.0.41
URL_A="http://${IP_A}:18090"
URL_B="http://${IP_B}:18091"

cleanup() {
  docker rm -f "$A" "$B" >/dev/null 2>&1 || true
  docker volume rm "$VOL" >/dev/null 2>&1 || true
}
cleanup
docker volume create "$VOL" >/dev/null

start_ctl() {
  local name="$1" ip="$2" port="$3" url="$4"
  docker run -d --name "$name" --network "$NET_CID" --ip "$ip" \
    -v "$VOL":/data \
    -e APP__APP__PORT="$port" \
    -e APP__APP__ADMIN_PASSWORD="$ADMIN_PASS" \
    -e APP__MYSQL__DRIVER=sqlite \
    -e APP__MYSQL__SQLITE_PATH=/data/sdwan.db \
    -e APP__SDWAN__ENABLED=true \
    -e APP__SDWAN__PUBLIC_URL="$url" \
    -e APP__SDWAN__CONTROLLER__ENABLE_NEBULA=false \
    -e APP__SDWAN__CONTROLLER__MTLS__ENABLED=false \
    -e APP__SDWAN__CONTROLLER__HA__ENABLED=true \
    -e APP__SDWAN__CONTROLLER__HA__TTL=10s \
    -e APP__REDIS__ENABLED=false \
    "$IMG" /app/sdwan-controller -c /app/configs/controller.yaml >/dev/null
}

wait_health() {
  local url="$1"
  for _ in $(seq 1 60); do
    curl -fsS "$url/healthz" >/dev/null 2>&1 && return 0
    sleep 1
  done
  return 1
}

start_ctl "$A" "$IP_A" 18090 "$URL_A"
wait_health "$URL_A" || { rt_skip 35 "双活租约" "控制器 A 未就绪"; cleanup; exit 0; }
TOKEN=$(curl -s -X POST "$URL_A/api/v1/auth/login" -H 'Content-Type: application/json' \
  -d "{\"username\":\"admin\",\"password\":\"$ADMIN_PASS\"}" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['accessToken'])" 2>/dev/null)
[ -n "${TOKEN:-}" ] || { rt_fail 35 "管理员登录" "A 登录失败"; cleanup; exit 0; }

# 创建 region-default（HA 守护按编码查找区域）
curl -s -X POST "$URL_A/api/v1/sdwan/regions" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"默认区域","code":"region-default","level":1,"status":1,"publicUrl":"http://10.77.0.40:18090"}' >/dev/null

start_ctl "$B" "$IP_B" 18091 "$URL_B"
wait_health "$URL_B" || { rt_fail 35 "控制器 B 启动" "未就绪"; cleanup; exit 0; }
sleep 5

lease_holder() {
  local url="$1"
  curl -s "$url/api/v1/sdwan/ha/leases?page=1&pageSize=10" -H "Authorization: Bearer $TOKEN" \
    | python3 -c "import sys,json;d=json.load(sys.stdin).get('data') or {};rows=d.get('list') or [];print(rows[0].get('holder','') if rows else '')" 2>/dev/null
}

H1=$(lease_holder "$URL_A")
H2=$(lease_holder "$URL_B")
if [ -z "$H1" ] || [ "$H1" != "$H2" ]; then
  rt_fail 35 "两实例看到同一租约持有者" "A=$H1 B=$H2"; cleanup; exit 0
fi
rt_pass 35 "双实例共享租约且仅一个主控" "holder=$H1"

# 找出持有者所在容器并停机；等待存活实例的主机名出现在 holder 中（租约到期后接管）
HOST_A=$(docker inspect -f '{{.Config.Hostname}}' "$A")
HOST_B=$(docker inspect -f '{{.Config.Hostname}}' "$B")
if echo "$H1" | grep -q "$HOST_A"; then VICTIM="$A"; SURVIVOR_URL="$URL_A"; SURVIVOR_HOST="$HOST_B"; else VICTIM="$B"; SURVIVOR_URL="$URL_B"; SURVIVOR_HOST="$HOST_A"; fi
# 若被停的是 A，则存活实例是 B；反之亦然
if [ "$VICTIM" = "$A" ]; then SURVIVOR_URL="$URL_B"; SURVIVOR_HOST="$HOST_B"; else SURVIVOR_URL="$URL_A"; SURVIVOR_HOST="$HOST_A"; fi
docker stop "$VICTIM" >/dev/null
TAKEN=""
for _ in $(seq 1 30); do
  H=$(lease_holder "$SURVIVOR_URL")
  if echo "$H" | grep -q "$SURVIVOR_HOST"; then TAKEN="$H"; break; fi
  sleep 1
done
if [ -n "$TAKEN" ]; then
  rt_pass 35 "主控停机后备控接管租约" "holder=$TAKEN"
else
  rt_fail 35 "主控停机后备控接管租约" "holder=$H"
fi

cleanup
echo "双活租约测试完成，结果写入 $RT_OUT"
