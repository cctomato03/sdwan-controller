#!/usr/bin/env bash
# 一键测试床编排：保持 WSL 会话存活，串起 上电 → 入网 → 隧道建立
# 用法：bash testbed/scripts/run-all.sh
set -uo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"  # 进入 testbed 根目录

echo "===== [1/3] 上电与引导 ====="
bash scripts/up.sh || exit 1

echo "===== [2/3] 启动节点并审批 ====="
bash scripts/nodes.sh || exit 1

echo "===== [3/3] 等待隧道建立 ====="
source .env 2>/dev/null || true
# 等待三节点虚拟 IP（最长 120s）
for i in $(seq 1 60); do
  n1=$(docker exec sdwan-e2e-node1 sh -c 'ip -4 -o addr show 2>/dev/null | grep -c "10.88."' || true)
  n2=$(docker exec sdwan-e2e-node2 sh -c 'ip -4 -o addr show 2>/dev/null | grep -c "10.88."' || true)
  n3=$(docker exec sdwan-e2e-node3 sh -c 'ip -4 -o addr show 2>/dev/null | grep -c "10.88."' || true)
  if [ "${n1:-0}" -ge 1 ] && [ "${n2:-0}" -ge 1 ] && [ "${n3:-0}" -ge 1 ]; then
    echo "[OK] 三节点 tun 已就绪"
    TUN_READY=1
    break
  fi
  sleep 2
done

# 探测 node2→node3、node2→node1 的 overlay 连通性
echo "===== 隧道连通性探测 ====="
vip1=$(docker exec sdwan-e2e-node1 sh -c 'ip -4 -o addr show | grep -oE "10\.88\.[0-9]+\.[0-9]+" | head -1' 2>/dev/null || true)
vip2=$(docker exec sdwan-e2e-node2 sh -c 'ip -4 -o addr show | grep -oE "10\.88\.[0-9]+\.[0-9]+" | head -1' 2>/dev/null || true)
vip3=$(docker exec sdwan-e2e-node3 sh -c 'ip -4 -o addr show | grep -oE "10\.88\.[0-9]+\.[0-9]+" | head -1' 2>/dev/null || true)
echo "VIP: node1=${vip1:-none} node2=${vip2:-none} node3=${vip3:-none}"

if [ -n "${vip1:-}" ] && [ -n "${vip2:-}" ]; then
  echo "--- node2 -> node1 (${vip1}) ping 5 次 ---"
  docker exec sdwan-e2e-node2 sh -c "ping -c 5 -W 2 ${vip1}" 2>&1 | tail -3 || true
fi
if [ -n "${vip2:-}" ] && [ -n "${vip3:-}" ]; then
  echo "--- node2 -> node3 (${vip3}) ping 5 次 ---"
  docker exec sdwan-e2e-node2 sh -c "ping -c 5 -W 2 ${vip3}" 2>&1 | tail -3 || true
fi
