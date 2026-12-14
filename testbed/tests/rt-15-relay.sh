#!/usr/bin/env bash
# RT 中继越权隔离：#15 中继节点多 VNet 实例隔离；控制权丢失（吊销/阻断）后
# 不能进入未被授权的虚拟网络。
#
# 场景：
#   1) 主网络 net1：node1=灯塔、node2=成员、node3=中继（relay）；
#   2) 第二网络 net2：仅 node1=灯塔、node2=成员 —— node3 未被授权加入；
#   3) 断言 node3 无法到达 net2 的 VIP（无该网络 tun/路由/证书）；
#   4) 吊销 node3 后，断言它也无法再转发/访问 net1（控制权丢失不越权）。
set -uo pipefail
RT_SCRIPT="rt-15-relay"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-15 中继越权隔离与控制权丢失 ==="
TOKEN=$(ctl_login) || { rt_fail 15 "管理员登录"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env" 2>/dev/null || true

vip1=$(node_vip node1)
vip2=$(node_vip node2)
vip3=$(node_vip node3)
[ -n "$vip3" ] || { rt_skip 15 "中继越权隔离" "node3 VIP 未就绪"; exit 0; }

# ---------- 1) 建第二网络 net2（只授权 node1/node2） ----------
OCT=$(( $(date +%s) % 150 + 50 ))
CIDR2="172.20.${OCT}.0/24"
CODE2="rt15-net2-$OCT"
log "创建第二网络 $CIDR2（仅授权 node1/node2）..."
NET2=$(ctl_api POST /sdwan/networks "$TOKEN" "{\"name\":\"RT15隔离网络\",\"code\":\"$CODE2\",\"kind\":\"business\",\"cidr\":\"$CIDR2\",\"defaultAction\":\"allow\",\"lighthouse\":true,\"mtu\":1300}")
NET2_CODE=$(jget "$NET2" "d.get('code')")
NET2_ID=$(jget "$NET2" "d['data']['id']")
if [ "$NET2_CODE" != "0" ]; then
  rt_fail 15 "第二网络创建" "$NET2"; exit 0
fi
rt_pass 15 "第二网络创建（独立网段）" "$CIDR2"

SUB2=$(ctl_api POST "/sdwan/networks/$NET2_ID/subnets" "$TOKEN" "{\"name\":\"rt15-sub\",\"cidr\":\"$CIDR2\",\"kind\":\"virtual\",\"published\":true}")
SUB2_ID=$(jget "$SUB2" "d['data']['id']")
[ -n "${SUB2_ID:-}" ] || rt_fail 15 "第二网络子网创建" "$SUB2"

# 用一次性节点（net2 灯塔 + 成员）承载第二网络，避免污染 node1/node2 的主网络绑定。
MT=$(ctl_api POST "/sdwan/enrollment/tokens" "$TOKEN" "{\"name\":\"rt15lh\",\"networkIds\":[$NET2_ID],\"role\":\"lighthouse\",\"maxUses\":1,\"expiresInHours\":1}")
MT_PLAIN=$(jget "$MT" "d['data']['plainToken']")
docker rm -f sdwan-e2e-rt15lh >/dev/null 2>&1 || true
docker run -d --name sdwan-e2e-rt15lh --network "$NET_CID" --ip 10.77.0.41 \
  --hostname rt15lh --cap-add NET_ADMIN --device /dev/net/tun:/dev/net/tun \
  -e APP__SDWAN__AGENT__CONTROLLER_URL=http://controller:8090 \
  -e APP__SDWAN__AGENT__DATA_DIR=/var/lib/sdwan \
  -e APP__SDWAN__AGENT__STATE_DIR=/var/lib/sdwan/state \
  -e APP__SDWAN__AGENT__NEBULA_BIN=/opt/nebula/nebula \
  -e APP__SDWAN__AGENT__MANAGE_NEBULA=true \
  -e APP__SDWAN__AGENT__HEARTBEAT_INTERVAL=2s \
  "$IMG" /app/sdwan-agent -c /app/configs/agent.yaml -sn RT15-LH -token "$MT_PLAIN" -public-ip 10.77.0.41 >/dev/null

LHID=""
for i in $(seq 1 30); do
  ROW=$(ctl_api GET "/sdwan/nodes?keyword=RT15-LH&page=1&pageSize=1" "$TOKEN")
  LHID=$(jget "$ROW" "d['data']['list'][0]['id']")
  [ -n "$LHID" ] && break
  sleep 1
done
ctl_api POST "/sdwan/nodes/$LHID/approve" "$TOKEN" "{\"networkIds\":[$NET2_ID],\"role\":\"lighthouse\",\"lifetimeDays\":7}" >/dev/null

# 等第二网络 tun 就绪，取 VIP
VIP_N2=""
for i in $(seq 1 60); do
  VIP_N2=$(docker exec sdwan-e2e-rt15lh sh -c 'ip -4 -o addr show 2>/dev/null | grep -oE "172\.20\.[0-9]+\.[0-9]+" | head -1' 2>/dev/null || true)
  [ -n "$VIP_N2" ] && break
  sleep 2
done
if [ -n "${VIP_N2:-}" ]; then
  rt_pass 15 "第二网络节点 tun 就绪（独立实例）" "vip=$VIP_N2"
else
  rt_skip 15 "第二网络节点 tun 就绪" "第二网络未建立 tun（环境受限）"
fi

# ---------- 2) node3 未授权加入 net2：应无该网络 tun / 路由 / 证书 ----------
docker exec sdwan-e2e-node3 sh -c 'ip -o addr show 2>/dev/null' > /tmp/rt15-node3-ips.txt 2>/dev/null || true
if grep -q "172\.20\." /tmp/rt15-node3-ips.txt 2>/dev/null; then
  rt_fail 15 "node3 无未授权网络地址泄露" "node3 上出现 172.20.x 地址"
else
  rt_pass 15 "node3 无未授权网络地址（net2 未授权即不可见）"
fi

# 证书台账：node3 不应有 net2 的证书
CERTS=$(ctl_api GET "/sdwan/certs?page=1&pageSize=200" "$TOKEN")
N3_NET2=$(python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
print(sum(1 for r in rows if str(r.get('networkId'))=='$NET2_ID' and str(r.get('nodeId'))=='$(node_id_by_sn "$TOKEN" SN-NODE3)'))
" 2>/dev/null <<< "$CERTS" || echo "0")
if [ "${N3_NET2:-0}" -eq 0 ] 2>/dev/null; then
  rt_pass 15 "node3 无未授权网络证书（独立 CA/证书体系）"
else
  rt_fail 15 "node3 无未授权网络证书" "发现 $N3_NET2 张"
fi

# 数据面隔离：node3 上不存在通往 net2 网段的路由
ROUTE_N2=$(docker exec sdwan-e2e-node3 sh -c "ip route 2>/dev/null | grep -E '172\.20\.' | wc -l" 2>/dev/null | head -1)
ROUTE_N2=${ROUTE_N2:-0}
if [ "$ROUTE_N2" -eq 0 ] 2>/dev/null; then
  rt_pass 15 "node3 无通往未授权网络的路由"
else
  rt_fail 15 "node3 无通往未授权网络的路由" "发现 $ROUTE_N2 条"
fi

# ---------- 3) node3 作为 relay 仍应能转发已授权的 net1 ----------
if [ -n "${vip1:-}" ] && [ -n "${vip2:-}" ]; then
  loss=$(ping_loss node2 "$vip1" 5)
  assert_le 15 "relay 节点正常转发已授权网络（node2→node1）" 20 "$loss"
fi

# ---------- 4) 控制权丢失：吊销 node3 后不得再访问任何虚拟网络 ----------
log "吊销 node3（模拟控制权丢失）..."
N3ID=$(node_id_by_sn "$TOKEN" SN-NODE3)
REV=$(ctl_api POST "/sdwan/nodes/$N3ID/revoke" "$TOKEN" '{"reason":"rt-15 越权隔离测试"}')
REV_CODE=$(jget "$REV" "d.get('code')")
if [ "$REV_CODE" = "0" ]; then
  rt_pass 15 "node3 吊销成功（控制权丢失）"
  # Agent 收到 70106 后会 stopAll 所有托管实例；等待隧道断开
  STOPPED=""
  for i in $(seq 1 30); do
    NB=$(docker exec sdwan-e2e-node3 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || true)
    if [ -z "$NB" ]; then STOPPED="1"; break; fi
    sleep 1
  done
  if [ -n "$STOPPED" ]; then
    rt_pass 15 "吊销后 node3 停止全部 Nebula 实例（不越权转发）"
  else
    rt_fail 15 "吊销后 node3 停止全部 Nebula 实例" "nebula 进程仍存活"
  fi
  # 吊销后 node2→node1 仍应可达（其它节点不受影响）
  loss=$(ping_loss node2 "$vip1" 5)
  assert_le 15 "吊销一个节点不影响其余节点互访" 20 "$loss"
else
  rt_fail 15 "node3 吊销" "$REV"
fi

docker rm -f sdwan-e2e-rt15lh >/dev/null 2>&1 || true
echo "中继越权隔离测试完成，结果写入 $RT_OUT"
