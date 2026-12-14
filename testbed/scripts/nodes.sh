#!/usr/bin/env bash
# 启动 3 个节点容器 → 等待入网申请 → 管理员审批 → 等待隧道建立
set -uo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
source scripts/common.sh

[ -f "$ENV_FILE" ] || die "缺少 .env，请先执行 scripts/up.sh"
# shellcheck disable=SC1090
source "$ENV_FILE"

# 启动节点容器（NET_ADMIN + tun 设备，Agent 托管 Nebula）
start_node() {
  local name="$1" ip="$2" sn="$3" tok="$4"
  docker rm -f "sdwan-e2e-$name" >/dev/null 2>&1 || true
  log "启动 $name ($ip, $sn)..."
  docker run -d --restart unless-stopped --name "sdwan-e2e-$name" --network "$NET_CID" --ip "$ip" \
    --hostname "$name" \
    --cap-add NET_ADMIN \
    --device /dev/net/tun:/dev/net/tun \
    -e APP__SDWAN__AGENT__CONTROLLER_URL=http://controller:8090 \
    -e APP__SDWAN__AGENT__DATA_DIR=/var/lib/sdwan \
    -e APP__SDWAN__AGENT__STATE_DIR=/var/lib/sdwan/state \
    -e APP__SDWAN__AGENT__NEBULA_BIN=/opt/nebula/nebula \
    -e APP__SDWAN__AGENT__MANAGE_NEBULA=true \
    -e APP__SDWAN__AGENT__INTERFACE=eth0 \
    -e APP__SDWAN__AGENT__HEARTBEAT_INTERVAL=5s \
    "$IMG" /app/sdwan-agent -c /app/configs/agent.yaml -sn "$sn" -token "$tok" -public-ip "$ip" \
    >/dev/null || die "启动 $name 失败"
}

start_node node1 "$NODE1_IP" "SN-NODE1" "$TOK_LH"
start_node node2 "$NODE2_IP" "SN-NODE2" "$TOK_M2"
start_node node3 "$NODE3_IP" "SN-NODE3" "$TOK_M3"

# 等待 3 个节点提交入网申请（pending）
log "等待节点提交入网申请..."
TOKEN="$TOKEN" NODE_CNT=3
found=0
for i in $(seq 1 60); do
  RESP=$(ctl_api GET "/sdwan/nodes?status=pending&page=1&pageSize=20" "$TOKEN")
  found=$(echo "$RESP" | jget "$RESP" "len(d.get('data',{}).get('list') or [])" 2>/dev/null || echo 0)
  [ "$found" -ge 3 ] && break
  sleep 1
done
[ "$found" -ge 3 ] || { docker logs --tail 20 sdwan-e2e-node1; die "节点未全部提交入网（pending=$found）"; }
ok "3 个节点已提交入网申请"

# 审批：node1=lighthouse，node2/3=member
approve_node() {
  local sn="$1" role="$2"
  local resp id
  resp=$(ctl_api GET "/sdwan/nodes?keyword=$sn&page=1&pageSize=20" "$TOKEN")
  id=$(echo "$resp" | python3 -c "
import sys,json
d=json.load(sys.stdin)
for row in (d.get('data') or {}).get('list') or []:
    if row.get('sn')=='$sn':
        print(row.get('id')); break
")
  [ -n "$id" ] || die "未找到节点 $sn"
  log "审批 $sn (id=$id, role=$role)..."
  require_ok "$(ctl_api POST "/sdwan/nodes/$id/approve" "$TOKEN" "{\"networkIds\":[$NET_ID],\"role\":\"$role\",\"lifetimeDays\":30}")" "审批 $sn" >/dev/null
  ok "已审批 $sn"
}

approve_node SN-NODE1 lighthouse
approve_node SN-NODE2 member
approve_node SN-NODE3 member

# 等待 Agent 领取凭据并建立隧道（最长 120s）
log "等待 Agent 入网领取与隧道建立..."
sleep 5
for i in $(seq 1 60); do
  n1=$(docker exec sdwan-e2e-node1 ip -o addr show 2>/dev/null | grep -c "10.88." || true)
  n2=$(docker exec sdwan-e2e-node2 ip -o addr show 2>/dev/null | grep -c "10.88." || true)
  n3=$(docker exec sdwan-e2e-node3 ip -o addr show 2>/dev/null | grep -c "10.88." || true)
  if [ "${n1:-0}" -ge 1 ] && [ "${n2:-0}" -ge 1 ] && [ "${n3:-0}" -ge 1 ]; then
    ok "三节点虚拟 IP 已分配（tun 就绪）"
    break
  fi
  sleep 2
done

# 显示各节点虚拟 IP
for name in node1 node2 node3; do
  vip=$(docker exec "sdwan-e2e-$name" sh -c 'ip -4 -o addr show 2>/dev/null | grep "10.88." | head -1' 2>/dev/null || true)
  log "$name: ${vip:-<未分配>}"
done

docker exec "$CTL_CID" sh -c 'ls -l /var/lib/sdwan 2>/dev/null | head -5' || true
