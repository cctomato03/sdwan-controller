#!/usr/bin/env bash
# RT 角色变更：#2 远程变更归属动态生效、#6 节点归属调整 ≤30s 生效且业务不中断
set -uo pipefail
RT_SCRIPT="rt-06-rolechange"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-06 节点角色变更 ==="
TOKEN=$(ctl_login) || { rt_fail 2 "管理员登录"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env" 2>/dev/null || true

vip1=$(node_vip node1)
vip3=$(node_vip node3)
[ -n "$vip3" ] || { rt_skip 6 "角色变更" "node3 VIP 未就绪"; exit 0; }

# 基线：变更前 node3→node1 可达
loss0=$(ping_loss node3 "$vip1" 5)
assert_le 6 "变更前 node3->node1 可达" 20 "$loss0"

# 找到 node3 的 node id
NLIST=$(ctl_api GET "/sdwan/nodes?keyword=SN-NODE3&page=1&pageSize=1" "$TOKEN")
NODE_ID=$(jget "$NLIST" "d['data']['list'][0]['id']")
[ -n "${NODE_ID:-}" ] || { rt_fail 2 "未找到 node3"; exit 0; }

# 变更前 node3 的 nebula 配置不应含 am_relay: true
PRE=$(docker exec sdwan-e2e-node3 sh -c "grep -rh 'am_relay: true' ${AGENT_HOME}/1/*/*/config.yaml 2>/dev/null | wc -l" 2>/dev/null | tr -d ' ' || echo 0)
PRE=${PRE:-0}
log "变更前 am_relay count=$PRE"

# 变更 role: member -> relay
log "node3 role member -> relay"
T0=$(date +%s.%N)
CHG=$(ctl_api POST "/sdwan/nodes/$NODE_ID/networks/${NET_ID}/role" "$TOKEN" '{"role":"relay"}')
CCODE=$(jget "$CHG" "d.get('code')")
if [ "$CCODE" != "0" ]; then
  rt_fail 6 "角色变更接口调用" "$CHG"
  exit 0
fi

# 轮询 node3 实际配置出现 am_relay: true（数据面生效证据）
EFFECT=""
for i in $(seq 1 35); do
  CUR=$(docker exec sdwan-e2e-node3 sh -c "grep -rh 'am_relay: true' ${AGENT_HOME}/1/*/*/config.yaml 2>/dev/null | wc -l" 2>/dev/null || echo 0)
  if [ "${CUR:-0}" -ge 1 ]; then
    EFFECT=$(python3 -c "print(f'{__import__(\"time\").time()-$T0:.1f}')")
    break
  fi
  sleep 1
done

if [ -n "$EFFECT" ]; then
  assert_le 6 "节点归属调整 ≤30s 生效（am_relay 下发）" 30 "$EFFECT"
else
  rt_fail 6 "节点归属调整 ≤30s 生效（am_relay 下发）" "35s 内未在数据面生效"
fi

# 业务不中断：变更期间 node3->node1 仍可达
loss1=$(ping_loss node3 "$vip1" 10)
assert_le 6 "角色变更期间业务不中断" 20 "$loss1"

# 确认控制器可访问（避免前面测试遗留的 EOF 干扰）
wait_until 60 "控制器恢复" bash -c 'curl -fsS http://10.77.0.10:8090/healthz >/dev/null 2>&1'
sleep 5

# 变更回 member，并确认 am_relay 被移除（无残留失效策略）
CHG2=$(ctl_api POST "/sdwan/nodes/$NODE_ID/networks/${NET_ID}/role" "$TOKEN" '{"role":"member"}')
CHG2_CODE=$(jget "$CHG2" "d.get('code')")
if [ "$CHG2_CODE" = "0" ]; then
  REV=""
  for i in $(seq 1 60); do
    CUR=$(docker exec sdwan-e2e-node3 sh -c "grep -rh 'am_relay: true' ${AGENT_HOME}/1/*/*/config.yaml 2>/dev/null | wc -l" 2>/dev/null || echo 0)
    if [ "${CUR:-0}" -eq 0 ]; then REV="1"; break; fi
    sleep 1
  done
  if [ -n "$REV" ]; then
    rt_pass 6 "回退 member 后无残留 relay 配置"
  else
    rt_fail 6 "回退 member 后无残留 relay 配置" "60s 内 am_relay 仍未移除"
  fi
else
  rt_fail 6 "回退 member 后无残留 relay 配置" "$CHG2"
fi
loss2=$(ping_loss node3 "$vip1" 5)
assert_le 2 "回退后业务仍可达" 20 "$loss2"

echo "角色变更测试完成，结果写入 $RT_OUT"
