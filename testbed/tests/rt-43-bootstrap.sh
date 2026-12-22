#!/usr/bin/env bash
# RT 引导不可达：#43 引导服务不可达时安全等待（不降级、不泄露），恢复后断点续传
set -uo pipefail
RT_SCRIPT="rt-43-bootstrap"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-43 引导不可达安全等待 ==="

vip2=$(node_vip node2)
[ -n "$vip2" ] || { rt_skip 43 "引导不可达" "VIP 未就绪"; exit 0; }
TOKEN=$(ctl_login) || { rt_fail 43 "管理员登录"; exit 0; }

node_last_seen() {
  ctl_api GET "/sdwan/nodes?keyword=SN-NODE2&page=1&pageSize=1" "$TOKEN" | python3 -c '
import json,sys
try:
    rows=(json.load(sys.stdin).get("data") or {}).get("list") or []
    print((rows[0].get("lastSeen") or "") if rows else "")
except Exception:
    print("")
'
}

LAST_SEEN_BEFORE=$(node_last_seen)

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
AGENT_TOKEN=$(docker exec sdwan-e2e-node2 sh -c 'python3 -c "import json;d=json.load(open(\"/opt/sdwan/state/state.json\"));print(d.get(\"agentToken\",\"\"))"' 2>/dev/null || echo "")
if [ -z "$AGENT_TOKEN" ]; then
  rt_fail 43 "读取 Agent 凭据用于日志检查" "state.json 中没有 agentToken，未能完成泄露检查"
elif printf '%s' "$LOG" | grep -q "$AGENT_TOKEN"; then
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

# 通过控制面节点台账检查 lastSeen 是否在恢复后更新。
RECOVERED=0
LAST_SEEN_AFTER=""
STATUS=""
for i in $(seq 1 60); do
  NODE=$(ctl_api GET "/sdwan/nodes?keyword=SN-NODE2&page=1&pageSize=1" "$TOKEN")
  STATUS=$(echo "$NODE" | python3 -c 'import json,sys; rows=(json.load(sys.stdin).get("data") or {}).get("list") or []; print(rows[0].get("status", "") if rows else "")' 2>/dev/null || echo "")
  LAST_SEEN_AFTER=$(echo "$NODE" | python3 -c 'import json,sys; rows=(json.load(sys.stdin).get("data") or {}).get("list") or []; print(rows[0].get("lastSeen", "") if rows else "")' 2>/dev/null || echo "")
  if [ "$STATUS" = "online" ] && [ -n "$LAST_SEEN_AFTER" ] && [ "$LAST_SEEN_AFTER" != "$LAST_SEEN_BEFORE" ]; then
    RECOVERED=1
    break
  fi
  sleep 1
done
if [ "$RECOVERED" = 1 ]; then
  rt_pass 43 "恢复后 Agent 心跳续传" "lastSeen=$LAST_SEEN_AFTER"
else
  rt_fail 43 "恢复后 Agent 心跳续传" "before=$LAST_SEEN_BEFORE after=$LAST_SEEN_AFTER status=${STATUS:-unknown}"
fi

echo "引导不可达测试完成，结果写入 $RT_OUT"
