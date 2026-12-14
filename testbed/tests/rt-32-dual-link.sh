#!/usr/bin/env bash
# RT 主备双链路：#32 主链路故障切备用、恢复回切（dummy 接口模拟 4G/5G 备链路）
set -uo pipefail
RT_SCRIPT="rt-32-dual-link"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-32 主备双链路切换 ==="

docker exec sdwan-e2e-node2 sh -c '
  ip link del swl0 2>/dev/null; ip link del swl1 2>/dev/null
  ip link add swl0 type dummy && ip addr add 192.0.2.10/24 dev swl0 && ip link set swl0 up
  ip link add swl1 type dummy && ip addr add 192.0.2.11/24 dev swl1 && ip link set swl1 up
' >/dev/null 2>&1 || true

if ! docker exec sdwan-e2e-node2 sh -c 'ip link show swl0 >/dev/null 2>&1'; then
  rt_skip 32 "主备链路探测" "容器内核不支持 dummy 接口"
  exit 0
fi
rt_pass 32 "dummy 主备接口创建" "swl0=192.0.2.10 swl1=192.0.2.11"

# 独立运行探测 10s：3s 后断开主链路，7s 后恢复
docker exec -d sdwan-e2e-node2 sh -c '/app/sdwan-agent -netwatch-watch 10s -primary swl0 -backup swl1 > /tmp/netwatch.log 2>&1'
sleep 3
docker exec sdwan-e2e-node2 sh -c 'ip link set swl0 down'
sleep 3
docker exec sdwan-e2e-node2 sh -c 'ip link set swl0 up'
sleep 4
LOG=$(docker exec sdwan-e2e-node2 sh -c 'cat /tmp/netwatch.log' 2>/dev/null || true)
docker exec sdwan-e2e-node2 sh -c 'ip link del swl0 2>/dev/null; ip link del swl1 2>/dev/null' || true

if echo "$LOG" | grep -q '"interface":"swl1"'; then
  rt_pass 32 "主链路故障自动切备用" "iface=swl1"
else
  rt_fail 32 "主链路故障自动切备用" "$LOG"
fi
if echo "$LOG" | grep -q '"interface":"swl0"'; then
  rt_pass 32 "主链路恢复自动回切" "iface=swl0"
else
  rt_fail 32 "主链路恢复自动回切" "$LOG"
fi
if echo "$LOG" | grep -q '"healthy":true'; then
  rt_pass 32 "探测输出包含可用链路状态"
else
  rt_fail 32 "探测输出包含可用链路状态" "$LOG"
fi

echo "主备链路测试完成，结果写入 $RT_OUT"
