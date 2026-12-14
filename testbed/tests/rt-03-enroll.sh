#!/usr/bin/env bash
# RT 入网延迟与 ZTP：#3 上电到可用 ≤1 分钟、#4 ZTP 自动注册/统一台账
set -uo pipefail
RT_SCRIPT="rt-03-enroll"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-03 入网延迟与 ZTP ==="

[ -f "$TESTBED_DIR/.env" ] || { rt_skip 3 "入网延迟" "缺 .env"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env"

TOKEN=$(ctl_login) || { rt_fail 3 "管理员登录"; exit 0; }

# #4: 统一台账 — 节点身份/架构/部署位置纳入台账
NODES=$(ctl_api GET "/sdwan/nodes?page=1&pageSize=20" "$TOKEN")
ARCH_OK=$(echo "$NODES" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
ok=sum(1 for r in rows if r.get('sn') and (r.get('arch') or '').strip()!='' and (r.get('os') or '').strip()!='')
print(ok)
" 2>/dev/null || echo 0)
assert_ge 4 "节点架构/OS 纳入统一台账" 3 "$ARCH_OK"

# #3: 入网延迟（从节点容器启动到 tun 就绪，≤60s）
# 用一次性新节点 rt03-node 测量
NET_ID="${NET_ID}"
TOK=$(require_ok 2>/dev/null || true)
NEWTOK=$(ctl_api POST "/sdwan/enrollment/tokens" "$TOKEN" "{\"name\":\"rt03\",\"networkIds\":[$NET_ID],\"role\":\"member\",\"maxUses\":1,\"expiresInHours\":1}")
NEWTOK_PLAIN=$(echo "$NEWTOK" | jget "$NEWTOK" "d['data']['plainToken']" 2>/dev/null)
[ -n "${NEWTOK_PLAIN:-}" ] || { rt_skip 3 "入网延迟（新建令牌失败）"; exit 0; }

SN="RT03-$(date +%s)"
docker rm -f sdwan-e2e-rt03node >/dev/null 2>&1 || true
T0=$(date +%s.%N)
docker run -d --name sdwan-e2e-rt03node --network "$NET_CID" --ip 10.77.0.21 \
  --hostname rt03node --cap-add NET_ADMIN --device /dev/net/tun:/dev/net/tun \
  -e APP__SDWAN__AGENT__CONTROLLER_URL=http://controller:8090 \
  -e APP__SDWAN__AGENT__DATA_DIR=/var/lib/sdwan \
  -e APP__SDWAN__AGENT__STATE_DIR=/var/lib/sdwan/state \
  -e APP__SDWAN__AGENT__NEBULA_BIN=/opt/nebula/nebula \
  -e APP__SDWAN__AGENT__MANAGE_NEBULA=true \
  -e APP__SDWAN__AGENT__HEARTBEAT_INTERVAL=2s \
  "$IMG" /app/sdwan-agent -c /app/configs/agent.yaml -sn "$SN" -token "$NEWTOK_PLAIN" -public-ip 10.77.0.21 \
  >/dev/null

# 轮询管理面直到该节点出现（pending 阶段）
SN_ROW=""
for i in $(seq 1 60); do
  ROW=$(ctl_api GET "/sdwan/nodes?keyword=$SN&page=1&pageSize=1" "$TOKEN")
  STATUS=$(echo "$ROW" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
print(rows[0].get('status') if rows else '')
" 2>/dev/null || echo "")
  if [ -n "$STATUS" ]; then SN_ROW="$ROW"; break; fi
  sleep 1
done
T_SUBMIT=$(python3 -c "print(f'{__import__(\"time\").time()-$T0:.1f}')")
if [ -n "$SN_ROW" ]; then
  rt_pass 3 "节点自动上电注册（ZTP）" "提交耗时 ${T_SUBMIT}s"
else
  rt_fail 3 "节点自动上电注册（ZTP）" "60s 内未注册"
fi

# 审批（ZTP 流程：管理员审批后签发证书）
NID=$(jget "$SN_ROW" "d['data']['list'][0]['id']")
APPROVE=$(ctl_api POST "/sdwan/nodes/$NID/approve" "$TOKEN" "{\"networkIds\":[$NET_ID],\"role\":\"member\",\"lifetimeDays\":7}")
ACODE=$(jget "$APPROVE" "d.get('code')")
if [ "$ACODE" = "0" ]; then
  rt_pass 4 "节点审批签发证书（证书准入）"
else
  rt_fail 4 "节点审批签发证书（准入）" "$APPROVE"
fi

# 轮询直到 online（审批后 Agent 领取凭据 + 应用配置）
ELAPSED=""
for i in $(seq 1 60); do
  ROW=$(ctl_api GET "/sdwan/nodes?keyword=$SN&page=1&pageSize=1" "$TOKEN")
  STATUS=$(jget "$ROW" "d['data']['list'][0]['status']")
  if [ "$STATUS" = "online" ]; then
    ELAPSED=$(python3 -c "print(f'{__import__(\"time\").time()-$T0:.1f}')")
    break
  fi
  sleep 1
done

if [ -n "$ELAPSED" ]; then
  assert_le 3 "上电到入网可用 ≤60s" 60 "$ELAPSED"
else
  rt_fail 3 "上电到入网可用 ≤60s" "90s 内未入网"
fi
docker rm -f sdwan-e2e-rt03node >/dev/null 2>&1 || true

echo "入网测试完成，结果写入 $RT_OUT"
