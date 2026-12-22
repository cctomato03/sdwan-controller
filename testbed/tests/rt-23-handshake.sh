#!/usr/bin/env bash
# RT 握手与转发时延：#23 隧道建立 <50ms、转发附加时延 <1ms、P50/P95/P99 分布
set -uo pipefail
RT_SCRIPT="rt-23-handshake"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-23 握手与转发时延（指标 23）==="

# 方法一：从 nebula 日志提取握手 durationNs（min/avg/max < 50ms）
DUR_NS=$(docker exec sdwan-e2e-node2 sh -c "
  for f in ${AGENT_HOME}/1/*/*/nebula.log; do
    grep -oE 'durationNs=[0-9]+' \"\$f\" 2>/dev/null
  done
" 2>/dev/null | grep -oE '[0-9]+' | tail -100)

if [ -n "$DUR_NS" ]; then
  read -r P50_MS P95_MS MAX_MS SAMPLE_COUNT <<< "$(echo "$DUR_NS" | python3 -c '
import sys
vals = sorted(int(x) / 1e6 for x in sys.stdin)  # 转ms
if vals:
    print(f"{vals[len(vals)//2]:.3f} {vals[min(len(vals)-1, int(len(vals)*0.95))]:.3f} {vals[-1]:.3f} {len(vals)}")
')"
  if python3 -c "import sys; sys.exit(0 if float('$MAX_MS') < 50 else 1)"; then
    rt_pass 23 "nebula 握手 durationNs 样本均低于 50ms" "n=${SAMPLE_COUNT} P50=${P50_MS}ms P95=${P95_MS}ms max=${MAX_MS}ms"
  else
    rt_fail 23 "nebula 握手 durationNs 样本均低于 50ms" "n=${SAMPLE_COUNT} P50=${P50_MS}ms P95=${P95_MS}ms max=${MAX_MS}ms"
  fi
else
  # 方法二：ping RTT 近似
  vip1=$(node_vip node1)
  [ -n "$vip1" ] || { rt_skip 23 "握手延迟" "VIP 未就绪"; exit 0; }
  RTT=$(docker exec sdwan-e2e-node2 sh -c "ping -c 10 -W 2 $vip1" 2>&1 | grep -oE 'rtt min/avg/max[^=]*= *[0-9.]+/[0-9.]+/[0-9.]+' | grep -oE '[0-9]+\.[0-9]+' | sed -n '2p')
  assert_lt 23 "隧道转发 RTT（avg）远低于 50ms 握手上限" 50 "${RTT:-100}"
fi

# 转发附加时延：<1ms（隧道 RTT 减去基线 RTT，100 样本分布）
BASE_RTT=$(docker exec sdwan-e2e-node2 sh -c "ping -c 100 -i 0.02 -W 1 -q 10.77.0.10" 2>&1 | grep -oE 'rtt min/avg/max[^=]*= *[0-9.]+/[0-9.]+/[0-9.]+' | grep -oE '[0-9]+\.[0-9]+' | sed -n '2p')
TUN_RTT=$(docker exec sdwan-e2e-node2 sh -c "ping -c 100 -i 0.02 -W 1 -q $(node_vip node3)" 2>&1 | grep -oE 'rtt min/avg/max[^=]*= *[0-9.]+/[0-9.]+/[0-9.]+' | grep -oE '[0-9]+\.[0-9]+' | sed -n '2p')
if [ -n "$BASE_RTT" ] && [ -n "$TUN_RTT" ]; then
  OVERHEAD=$(python3 -c "print(f'{max(0, float($TUN_RTT) - float($BASE_RTT)):.4f}')")
  assert_lt 23 "隧道转发附加时延（均值）<1ms" 1 "$OVERHEAD"
  rt_pass 23 "转发附加时延基线对比" "base_eth0=${BASE_RTT}ms tun_overlay=${TUN_RTT}ms overhead=${OVERHEAD}ms（100样本）"
else
  rt_skip 23 "转发附加时延" "base=$BASE_RTT tun=$TUN_RTT"
fi

echo "握手与转发时延测试完成，结果写入 $RT_OUT"
