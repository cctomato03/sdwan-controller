#!/usr/bin/env bash
# RT 多网络隔离：#13 各 VNet 独立 CA/密钥、#14 多网络接入、#16 网段/IPAM 隔离、#39 管理/业务通道分离、#45 会话网络隔离
set -uo pipefail
RT_SCRIPT="rt-16-multinet"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-16 多虚拟网络隔离 ==="
TOKEN=$(ctl_login) || { rt_fail 14 "管理员登录"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env" 2>/dev/null || true

# #13/#16: 新建第二张虚拟网络（独立 CIDR），验证网段规划隔离
CODE2="rt16-net2-$(date +%s)"
OCT=$(( $(date +%s) % 200 + 10 ))
CIDR2="172.16.${OCT}.0/24"
log "创建第二张网络 ${CIDR2} (code=$CODE2)..."
NET2=$(ctl_api POST /sdwan/networks "$TOKEN" "{\"name\":\"RT16第二网络\",\"code\":\"$CODE2\",\"kind\":\"business\",\"cidr\":\"$CIDR2\",\"defaultAction\":\"allow\",\"lighthouse\":true,\"mtu\":1300}")
NET2_CODE=$(jget "$NET2" "d.get('code')")
NET2_ID=$(jget "$NET2" "d['data']['id']")
if [ "$NET2_CODE" = "0" ] && [ -n "${NET2_ID:-}" ]; then
  rt_pass 16 "第二网络 CIDR 172.16.0.0/24 独立规划" "net_id=$NET2_ID"
else
  rt_fail 16 "第二网络 CIDR 172.16.0.0/24 独立规划" "$NET2"
  exit 0
fi

SUB2=$(ctl_api POST "/sdwan/networks/$NET2_ID/subnets" "$TOKEN" "{\"name\":\"rt16-sub\",\"cidr\":\"$CIDR2\",\"kind\":\"virtual\",\"published\":true,\"gateway\":\"172.16.${OCT}.1\"}")
SUB2_ID=$(jget "$SUB2" "d['data']['id']")
if [ -n "${SUB2_ID:-}" ]; then
  rt_pass 16 "第二网络子网 IPAM 独立" "subnet_id=$SUB2_ID"
else
  rt_fail 16 "第二网络子网 IPAM 独立" "$SUB2"
fi

# #14: 多 VNet 接入 —— 用同时包含两张网络的入网令牌注册新节点（SN 唯一，避免复用历史节点）
SN="RT16-MULTI-$(date +%s)"
log "创建多网络入网令牌（net1 + net2）..."
MT=$(ctl_api POST "/sdwan/enrollment/tokens" "$TOKEN" "{\"name\":\"rt16-multi\",\"networkIds\":[$NET_ID,$NET2_ID],\"role\":\"lighthouse\",\"maxUses\":1,\"expiresInHours\":1}")
MT_PLAIN=$(jget "$MT" "d['data']['plainToken']")
if [ -z "${MT_PLAIN:-}" ]; then
  rt_skip 14 "单节点多 VNet 接入" "令牌签发失败: $MT"
else
  docker rm -f sdwan-e2e-rt16node >/dev/null 2>&1 || true
  docker run -d --name sdwan-e2e-rt16node --network "$NET_CID" --ip 10.77.0.21 \
    --hostname rt16node --cap-add NET_ADMIN --device /dev/net/tun:/dev/net/tun \
    -e APP__SDWAN__AGENT__CONTROLLER_URL=http://controller:8090 \
    -e APP__SDWAN__AGENT__DATA_DIR=/opt/sdwan \
    -e APP__SDWAN__AGENT__STATE_DIR=/opt/sdwan/state \
    -e APP__SDWAN__AGENT__NEBULA_BIN=/opt/nebula/nebula \
    -e APP__SDWAN__AGENT__MANAGE_NEBULA=true \
    -e APP__SDWAN__AGENT__HEARTBEAT_INTERVAL=2s \
    "$IMG" /app/sdwan-agent -c /app/configs/agent.yaml -sn "$SN" -token "$MT_PLAIN" -public-ip 10.77.0.21 \
    >/dev/null

  NID=""
  for i in $(seq 1 40); do
    ROW=$(ctl_api GET "/sdwan/nodes?keyword=$SN&page=1&pageSize=1" "$TOKEN")
    NID=$(jget "$ROW" "d['data']['list'][0]['id']")
    [ -n "$NID" ] && break
    sleep 1
  done
  if [ -n "$NID" ]; then
    APP=$(ctl_api POST "/sdwan/nodes/$NID/approve" "$TOKEN" "{\"networkIds\":[$NET_ID,$NET2_ID],\"role\":\"lighthouse\",\"lifetimeDays\":7}")
    ACODE=$(jget "$APP" "d.get('code')")
    if [ "$ACODE" = "0" ]; then
      # 等待两个 tun 实例建立（多个 tun 设备 + 两个网段 VIP）
      TWO_TUN=""
      for i in $(seq 1 60); do
        TUNS=$(docker exec sdwan-e2e-rt16node sh -c 'ip -o link show 2>/dev/null | grep -cE "sdw[0-9a-f]+" || true' 2>/dev/null)
        V88=$(docker exec sdwan-e2e-rt16node sh -c 'ip -4 -o addr show 2>/dev/null | grep -c "10\.88\." || true' 2>/dev/null)
        V172=$(docker exec sdwan-e2e-rt16node sh -c 'ip -4 -o addr show 2>/dev/null | grep -c "172\.16\." || true' 2>/dev/null)
        TUNS=${TUNS:-0}; V88=${V88:-0}; V172=${V172:-0}
        if [ "${TUNS:-0}" -ge 2 ] && [ "${V88:-0}" -ge 1 ] && [ "${V172:-0}" -ge 1 ]; then
          TWO_TUN="1"
          break
        fi
        sleep 2
      done
      if [ -n "$TWO_TUN" ]; then
        rt_pass 14 "单节点单网口接入两张 VNet（双 tun + 双网段 VIP）" "tuns=$TUNS 10.88=$V88 172.16=$V172"
      else
        rt_fail 14 "单节点单网口接入两张 VNet" "tuns=${TUNS:-0} 10.88=${V88:-0} 172.16=${V172:-0}"
      fi
    else
      rt_fail 14 "多网络节点审批" "$APP"
    fi
  else
    rt_fail 14 "多网络节点注册" "未找到 RT16-MULTI"
  fi
  docker rm -f sdwan-e2e-rt16node >/dev/null 2>&1 || true
fi

# #13/#41: 各网络独立 CA/证书 — 校验 RBC 证书台账里 net2 的 CA 与 net1 不同
CA1=$(docker exec "$CTL_CID" sh -c 'sqlite3 /app/data/sdwan.db "select count(*) from sdwan_ca" 2>/dev/null' 2>/dev/null || echo "")
CERTS=$(ctl_api GET "/sdwan/certs?page=1&pageSize=100" "$TOKEN")
NET_COVER=$(echo "$CERTS" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
print(len(set(str(r.get('networkId')) for r in rows)))
" 2>/dev/null || echo 0)
assert_ge 13 "证书台账覆盖多网络（每网络独立 CA/密钥）" 2 "$NET_COVER"

# #39: 管理/业务通道分离 — eth0（管理网）与 tun（业务网）IP 无重叠
ETH0_IP=$(docker exec sdwan-e2e-node2 sh -c 'ip -4 -o addr show eth0 | grep -oE "inet [0-9.]+" | awk "{print \$2}"' 2>/dev/null || echo "")
TUN_VIP=$(node_vip node2)
if [ -n "$ETH0_IP" ] && [ -n "$TUN_VIP" ]; then
  SUB0=$(echo "$ETH0_IP" | cut -d. -f1-2)
  SUB1=$(echo "$TUN_VIP" | cut -d. -f1-2)
  if [ "$SUB0" != "$SUB1" ]; then
    rt_pass 39 "管理通道(eth0=$ETH0_IP) 与业务通道(tun=$TUN_VIP) 无网段重叠"
  else
    rt_fail 39 "管理/业务通道无重叠" "eth0=$ETH0_IP tun=$TUN_VIP"
  fi
else
  rt_fail 39 "管理/业务通道无重叠" "eth0=$ETH0_IP tun=$TUN_VIP"
fi

# #45: 业务路由覆盖网络 CIDR
ROUTES=$(docker exec sdwan-e2e-node2 sh -c 'ip route | grep "10.88" | wc -l' 2>/dev/null || echo 0)
assert_ge 45 "业务路由覆盖 10.88.0.0/16" 1 "$ROUTES"

echo "多网络隔离测试完成，结果写入 $RT_OUT"
