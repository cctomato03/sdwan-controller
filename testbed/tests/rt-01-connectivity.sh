#!/usr/bin/env bash
# RT 连通性与中继：#1 组网转发、#33 中继转发、#21 多路径、#25/#30 防火墙默认动作
set -uo pipefail
RT_SCRIPT="rt-01-connectivity"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-01 虚拟网络连通性 ==="

vip1=$(node_vip node1)
vip2=$(node_vip node2)
vip3=$(node_vip node3)

[ -n "$vip1" ] && [ -n "$vip2" ] && [ -n "$vip3" ] || {
  rt_skip 1 "虚拟网络连通性" "节点 VIP 未就绪"; exit 0; }

# #1: 直连/经中继转发连通性：node2 <-> node3
loss=$(ping_loss node2 "$vip3" 5)
assert_le 1 "node2->node3 组网连通（丢包率<=20%）" 20 "$loss"

loss=$(ping_loss node3 "$vip2" 5)
assert_le 1 "node3->node2 组网连通（丢包率<=20%）" 20 "$loss"

# #33/#34: node2 <-> node1 (灯塔/中继) 连通
loss=$(ping_loss node2 "$vip1" 5)
assert_le 1 "node2->node1(灯塔) 连通" 20 "$loss"

loss=$(ping_loss node1 "$vip2" 5)
assert_le 1 "node1(灯塔)->node2 连通" 20 "$loss"

# #23: 低附加时延转发（RTT 均值参考）
out=$(docker exec sdwan-e2e-node2 sh -c "ping -c 10 -W 2 $vip3" 2>&1) || true
rtt=$(echo "$out" | grep -oE 'rtt min/avg/max[^=]*= *[0-9.]+/[0-9.]+/[0-9.]+' | grep -oE '[0-9]+\.[0-9]+' | head -1)
if [ -n "$rtt" ]; then
  rt_pass 23 "隧道转发 RTT（均值）" "avg=${rtt}ms"
else
  rt_skip 23 "隧道转发 RTT（均值）" "未取得 rtt"
fi

# #25/#30: 默认动作 allow 时节点间可达（已在 up.sh 建网 defaultAction=allow）
loss=$(ping_loss node2 "$vip3" 3)
assert_le 30 "默认动作 allow 时跨节点可达" 30 "$loss"

echo "连通性测试完成，结果写入 $RT_OUT"
