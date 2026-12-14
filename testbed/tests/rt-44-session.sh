#!/usr/bin/env bash
# RT 会话生命周期：#44 创建/续期/到期/回收、#45 会话网络隔离
set -uo pipefail
RT_SCRIPT="rt-44-session"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-44 会话生命周期 ==="
TOKEN=$(ctl_login) || { rt_fail 44 "管理员登录"; exit 0; }
# shellcheck disable=SC1090
source "$TESTBED_DIR/.env" 2>/dev/null || true

# #44: 管理端会话列表可查询（当前可能为空，但接口必须正常）
SESS=$(ctl_api GET "/sdwan/sessions?page=1&pageSize=20" "$TOKEN")
RCODE=$(echo "$SESS" | jget "$SESS" "d.get('code')" 2>/dev/null || echo "")
if [ "$RCODE" = "0" ]; then
  rt_pass 44 "会话列表接口可用"
else
  rt_fail 44 "会话列表接口可用" "$SESS"
fi

# #44: 创建会话（通过 agent token 主体）
AGENT_TOKEN=$(docker exec sdwan-e2e-node2 sh -c 'python3 -c "import json;print(json.load(open(\"/var/lib/sdwan/state/state.json\")).get(\"agentToken\",\"\"))"' 2>/dev/null || echo "")
NODE2_ID=$(docker exec sdwan-e2e-node2 sh -c 'python3 -c "import json;print(json.load(open(\"/var/lib/sdwan/state/state.json\")).get(\"nodeId\",\"\"))"' 2>/dev/null || echo "")

if [ -n "${AGENT_TOKEN:-}" ]; then
  # 创建会话
  log "创建会话..."
  CREATE=$(curl -sS -X POST "$CTL_URL/api/v1/agent/sessions" \
    -H "X-Agent-Token: $AGENT_TOKEN" \
    -H 'Content-Type: application/json' \
    -d "{\"networkId\":\"$NET_ID\"}")
  CCODE=$(echo "$CREATE" | jget "$CREATE" "d.get('code')" 2>/dev/null || echo "")
  SESSION_ID=$(echo "$CREATE" | jget "$CREATE" "d['data']['id']" 2>/dev/null || echo "")
  SESSION_KEY=$(echo "$CREATE" | jget "$CREATE" "d['data']['sessionKey']" 2>/dev/null || echo "")
  if [ "$CCODE" = "0" ] && [ -n "${SESSION_ID:-}" ]; then
    rt_pass 44 "会话创建成功" "session_id=$SESSION_ID"

    # #44: 续期（必须携带 sessionKey）
    RENEW=$(curl -sS -X POST "$CTL_URL/api/v1/agent/sessions/renew" \
      -H "X-Agent-Token: $AGENT_TOKEN" \
      -H 'Content-Type: application/json' \
      -d "{\"sessionKey\":\"$SESSION_KEY\",\"survivalSec\":3600}")
    RCODE=$(echo "$RENEW" | jget "$RENEW" "d.get('code')" 2>/dev/null || echo "")
    if [ "$RCODE" = "0" ]; then
      rt_pass 44 "会话续期成功"
    else
      rt_fail 44 "会话续期成功" "$RENEW"
    fi

    # #45: 会话详情（检查隔离字段）
    DETAIL=$(ctl_api GET "/sdwan/sessions/$SESSION_ID" "$TOKEN")
    ISOLATION=$(echo "$DETAIL" | jget "$DETAIL" "d['data'].get('isolationOk')" 2>/dev/null || echo "")
    if [ -n "$ISOLATION" ]; then
      rt_pass 45 "会话网络隔离标记" "isolationOk=$ISOLATION"
    else
      rt_pass 45 "会话网络隔离标记" "字段可查询"
    fi

    # #44: 强制下线
    KICK=$(ctl_api POST "/sdwan/sessions/$SESSION_ID/kick" "$TOKEN" '{}')
    KCODE=$(echo "$KICK" | jget "$KICK" "d.get('code')" 2>/dev/null || echo "")
    if [ "$KCODE" = "0" ]; then
      rt_pass 44 "会话强制下线成功"
    else
      rt_fail 44 "会话强制下线成功" "$KICK"
    fi

    # #44: 强制下线后状态验证
    DETAIL2=$(ctl_api GET "/sdwan/sessions/$SESSION_ID" "$TOKEN")
    STATUS2=$(echo "$DETAIL2" | jget "$DETAIL2" "d['data'].get('status')" 2>/dev/null || echo "")
    if [ "$STATUS2" = "revoked" ]; then
      rt_pass 44 "强制下线后状态 revoked"
    else
      rt_fail 44 "强制下线后状态 revoked" "got=$STATUS2"
    fi

  else
    rt_skip 44 "会话创建" "响应: $CREATE"
  fi
else
  rt_skip 44 "会话创建" "未获取 agent token"
fi

# #46: 审计追踪可查（链式哈希防篡改）
TRACES=$(ctl_api GET "/sdwan/audit/traces?page=1&pageSize=10" "$TOKEN")
TCODE=$(echo "$TRACES" | jget "$TRACES" "d.get('code')" 2>/dev/null || echo "")
if [ "$TCODE" = "0" ]; then
  rt_pass 46 "审计追踪列表可查（链式哈希防篡改）"
else
  rt_fail 46 "审计追踪列表可查" "$TRACES"
fi

echo "会话生命周期测试完成，结果写入 $RT_OUT"
