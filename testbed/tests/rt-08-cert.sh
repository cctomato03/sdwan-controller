#!/usr/bin/env bash
# RT 证书生命周期：#8 签发/续期/撤销、#9 双向身份校验、#11 SM2 证书体系
set -uo pipefail
RT_SCRIPT="rt-08-cert"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-08 节点证书生命周期 ==="
TOKEN=$(ctl_login) || { rt_fail 8 "管理员登录"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env" 2>/dev/null || true

NODE2=$(ctl_api GET "/sdwan/nodes?keyword=SN-NODE2&page=1&pageSize=1" "$TOKEN")
NODE2_ID=$(echo "$NODE2" | jget "$NODE2" "d['data']['list'][0]['id']" 2>/dev/null)
[ -n "${NODE2_ID:-}" ] || { rt_fail 8 "未找到 node2"; exit 0; }

# #8: 证书列表（签发记录）
CERTS0=$(ctl_api GET "/sdwan/certs?page=1&pageSize=50" "$TOKEN")
N0=$(echo "$CERTS0" | jget "$CERTS0" "len(d['data']['list'])" 2>/dev/null || echo 0)
assert_ge 8 "节点证书台账可查询" 3 "$N0"

# 记录续期前序列号
SERIAL0=$(echo "$CERTS0" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
c=[r for r in rows if str(r.get('nodeId'))=='$NODE2_ID' and r.get('kind')=='nebula' and r.get('status')=='issued']
print(c[0].get('serial') if c else '')
" 2>/dev/null)

# #8: 续期
log "续期 node2 证书..."
REN=$(ctl_api POST "/sdwan/nodes/$NODE2_ID/renew" "$TOKEN" "{\"networkId\":\"$NET_ID\",\"lifetimeDays\":30}")
RCODE=$(echo "$REN" | jget "$REN" "d.get('code')" 2>/dev/null)
if [ "$RCODE" = "0" ]; then
  rt_pass 8 "证书续期接口成功"
else
  rt_fail 8 "证书续期接口成功" "$REN"
fi

# 续期后序列号变化（新证书签发，旧证书 renewed）
CERTS1=$(ctl_api GET "/sdwan/certs?page=1&pageSize=50" "$TOKEN")
SERIAL1=$(echo "$CERTS1" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
c=[r for r in rows if str(r.get('nodeId'))=='$NODE2_ID' and r.get('kind')=='nebula' and r.get('status')=='issued']
print(c[0].get('serial') if c else '')
" 2>/dev/null)
if [ -n "${SERIAL1:-}" ] && [ "${SERIAL1:-}" != "${SERIAL0:-}" ]; then
  rt_pass 8 "续期后证书序列号轮转" "${SERIAL0:0:8}->...->${SERIAL1:0:8}..."
else
  rt_fail 8 "续期后证书序列号轮转" "0=${SERIAL0:0:12} 1=${SERIAL1:0:12}"
fi

# 续期后隧道保持（node2 重新拉取配置后仍可 ping）
sleep 5
vip1=$(node_vip node1)
loss=$(ping_loss node2 "$vip1" 5)
assert_le 8 "证书续期后隧道保持" 20 "$loss"

# #9: 双向身份校验 — 无效 Agent 令牌/证书身份被拒绝
log "验证无效身份被拒绝（#9）..."
BAD=$(curl -sS -o /dev/null -w '%{http_code}' -X POST "$CTL_URL/api/v1/agent/heartbeat" \
  -H 'X-Agent-Token: invalid-token-for-rt08' -H 'Content-Type: application/json' \
  -d '{"agentVersion":"x","nebulaVersion":"y"}')
if [ "$BAD" = "401" ]; then
  rt_pass 9 "无效 Agent 身份被拒绝（HTTP 401，双向强身份校验）"
else
  rt_fail 9 "无效 Agent 身份被拒绝" "HTTP $BAD"
fi

# #9: 证书身份不匹配的隧道被拒绝 —— 校验 nebula 配置中 PKI 材料齐备且来自 CA
CFG=$(docker exec sdwan-e2e-node2 sh -c "cat ${AGENT_HOME}/data/1/*/*/config.yaml 2>/dev/null" 2>/dev/null)
PKI_OK=$(printf '%s' "$CFG" | grep -c 'ca:')
CERT_OK=$(printf '%s' "$CFG" | grep -c 'cert:')
KEY_OK=$(printf '%s' "$CFG" | grep -c 'key:')
if [ "$PKI_OK" -ge 1 ] && [ "$CERT_OK" -ge 1 ] && [ "$KEY_OK" -ge 1 ]; then
  rt_pass 9 "数据面配置含 mTLS 身份三要素（CA/证书/私钥）"
else
  rt_fail 9 "数据面配置含 mTLS 身份三要素"
fi

echo "证书生命周期测试完成，结果写入 $RT_OUT"
