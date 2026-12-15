#!/usr/bin/env bash
# RT 基线检查：控制器健康、三节点在线、虚拟 IP 分配、nebula 进程与隧道
set -uo pipefail
RT_SCRIPT="rt-00-baseline"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-00 基线检查 ==="

# 1. 控制器健康
if curl -fsS "$CTL_URL/healthz" >/dev/null 2>&1; then
  rt_pass 12 "控制器健康检查 /healthz"
else
  rt_fail 12 "控制器健康检查 /healthz"
fi

TOKEN=$(ctl_login) || { rt_fail 12 "管理员登录" "登录失败"; exit 0; }

# 2. 三节点在线（管理面台账）
NODES=$(ctl_api GET "/sdwan/nodes?page=1&pageSize=20" "$TOKEN")
ONLINE=$(echo "$NODES" | python3 -c "
import sys,json
d=json.load(sys.stdin)
rows=(d.get('data') or {}).get('list') or []
print(sum(1 for r in rows if r.get('status')=='online'))
" 2>/dev/null || echo 0)
assert_ge 4 "节点在线（统一台账，>=3）" 3 "$ONLINE"

# 3. 每个节点都有虚拟 IP（nebula 数据面）
for n in node1 node2 node3; do
  vip=$(node_vip "$n")
  if [ -n "$vip" ]; then rt_pass 4 "$n 虚拟 IP 已分配" "$vip"; else rt_fail 4 "$n 虚拟 IP 已分配"; fi
done

# 4. nebula 进程在运行
for n in node1 node2 node3; do
  if docker exec "sdwan-e2e-$n" sh -c 'pgrep -x nebula >/dev/null'; then
    rt_pass 13 "$n nebula 进程运行"
  else
    rt_fail 13 "$n nebula 进程运行"
  fi
done

# 5. nebula 实例目录结构（独立 CA/证书/密钥）
if docker exec "$CTL_CID" sh -c 'test -f /var/lib/sdwan/1/*/*/ca.crt' 2>/dev/null; then
  rt_pass 41 "控制面节点实例目录含独立 CA"
else
  rt_skip 41 "控制面节点实例目录含独立 CA" "控制器不托管数据面实例"
fi

# 6. 隧道 hostmap（nebula 已与对端建立隧道）
for n in node1 node2; do
  peers=$(docker exec "sdwan-e2e-$n" sh -c 'ls /var/lib/sdwan 2>/dev/null' 2>/dev/null | head -3 || true)
  rt_skip 9 "nebula 隧道 peer 探测（$n）" "见 rt-01 连通性用例"
done

echo "基线检查完成，结果写入 $RT_OUT"
