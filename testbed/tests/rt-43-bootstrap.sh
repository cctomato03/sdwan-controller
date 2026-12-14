#!/usr/bin/env bash
# RT 引导不可达：#43 引导服务不可达时安全等待（不降级、不泄露），恢复后断点续传
set -uo pipefail
RT_SCRIPT="rt-43-bootstrap"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-43 引导不可达安全等待 ==="

vip2=$(node_vip node2)
[ -n "$vip2" ] || { rt_skip 43 "引导不可达" "VIP 未就绪"; exit 0; }

# 基线：node2 nebula 运行中
NB0=$(docker exec sdwan-e2e-node2 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
[ -n "$NB0" ] || { rt_skip 43 "引导不可达" "nebula 未运行"; exit 0; }
rt_pass 43 "基线 nebula 进程运行" "pid=$NB0"

# 停止控制器（模拟引导不可达）
log "停止控制器（模拟引导不可达）..."
docker stop sdwan-e2e-controller >/dev/null 2>&1 || true
sleep 3

# 安全等待：不降级、不泄露 — nebula 进程保持（Agent 不会因 70103 停止所有实例）
NB1=$(docker exec sdwan-e2e-node2 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
if [ -n "$NB1" ]; then
  rt_pass 43 "引导不可达时 nebula 进程保持（不降级）" "pid=$NB1"
else
  rt_fail 43 "引导不可达时 nebula 进程保持（不降级）" "nebula 已停止"
fi

# 不泄露：Agent 日志中不出现明文 token（检查最近 30 行日志）
LOG=$(docker logs --tail 30 sdwan-e2e-node2 2>&1)
AGENT_TOKEN=$(docker exec sdwan-e2e-node2 sh -c 'python3 -c "import json;d=json.load(open(\"/var/lib/sdwan/state/state.json\"));print(d.get(\"agentToken\",\"\"))"' 2>/dev/null || echo "")
if [ -n "$AGENT_TOKEN" ] && printf '%s' "$LOG" | grep -q "$AGENT_TOKEN"; then
  rt_fail 43 "引导不可达时 Agent 日志不泄露 token"
else
  rt_pass 43 "引导不可达时 Agent 日志不泄露 token"
fi

# 业务保持：node2->node3 互访不中断（存量互信）
vip3=$(node_vip node3)
loss=$(ping_loss node2 "$vip3" 5)
assert_le 43 "引导不可达期间节点互访保持" 20 "$loss"

# 恢复控制器：Agent 自动断点续传（心跳/配置同步恢复）
log "恢复控制器..."
docker start sdwan-e2e-controller >/dev/null 2>&1 || true
for i in $(seq 1 60); do
  curl -fsS http://10.77.0.10:8090/healthz >/dev/null 2>&1 && break
  sleep 1
done

# 等10s 让 Agent 重新心跳
sleep 10
# 检查 Agent 恢复心跳（最近日志无 connection refused）
LOG2=$(docker logs --tail 5 sdwan-e2e-node2 2>&1)
if printf '%s' "$LOG2" | grep -q "connection refused"; then
  rt_fail 43 "恢复后 Agent 心跳续传"
else
  rt_pass 43 "恢复后 Agent 心跳续传"
fi

echo "引导不可达测试完成，结果写入 $RT_OUT"
