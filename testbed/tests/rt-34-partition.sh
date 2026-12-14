#!/usr/bin/env bash
# RT 中心失联：#34 与控制中心失联时节点互访（存量互信与访问控制）
set -uo pipefail
RT_SCRIPT="rt-34-partition"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-34 控制器失联场景 ==="

vip2=$(node_vip node2)
vip3=$(node_vip node3)
[ -n "$vip2" ] && [ -n "$vip3" ] || { rt_skip 34 "控制器失联" "VIP 未就绪"; exit 0; }

# 基线：控制器在线时 node2 <-> node3 可达
loss0=$(ping_loss node2 "$vip3" 5)
assert_le 34 "控制器在线时节点互访正常" 20 "$loss0"

# 停止控制器
log "停止控制器（模拟中心失联）..."
docker stop sdwan-e2e-controller >/dev/null 2>&1 || true
sleep 3

# 失联期间持续 ping
loss1=$(ping_loss node2 "$vip3" 10)
assert_le 34 "控制器失联期间 node2->node3 保持连通" 20 "$loss1"
loss2=$(ping_loss node3 "$vip2" 10)
assert_le 34 "控制器失联期间 node3->node2 保持连通" 20 "$loss2"

# 存量互信：nebula 隧道不断（进程仍在）
NB=$(docker exec sdwan-e2e-node2 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
if [ -n "$NB" ]; then rt_pass 34 "失联期间 nebula 隧道进程保持"; else rt_fail 34 "失联期间 nebula 隧道进程保持"; fi

# 恢复控制器
log "恢复控制器..."
docker start sdwan-e2e-controller >/dev/null 2>&1 || true
for i in $(seq 1 60); do
  curl -fsS http://10.77.0.10:8090/healthz >/dev/null 2>&1 && break
  sleep 1
done
sleep 5
loss3=$(ping_loss node2 "$vip3" 5)
assert_le 34 "控制器恢复后节点互访正常" 20 "$loss3"

echo "分区测试完成，结果写入 $RT_OUT"
