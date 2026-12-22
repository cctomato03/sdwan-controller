#!/usr/bin/env bash
# 测试床上电：构建镜像 → 创建网络 → 启动控制器 → 引导虚拟网络/子网/入网令牌
set -uo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"  # 进入 testbed 根目录
source scripts/common.sh

# 1. 构建镜像
log "构建镜像 $IMG ..."
docker build -t "$IMG" -f Dockerfile . >/dev/null || die "镜像构建失败"

# 2. 清理旧容器（含可能残留的 node4/node5）
log "清理旧容器..."
docker rm -f "$CTL_CID" sdwan-e2e-node1 sdwan-e2e-node2 sdwan-e2e-node3 sdwan-e2e-node4 sdwan-e2e-node5 >/dev/null 2>&1 || true
docker network rm "$NET_CID" >/dev/null 2>&1 || true

# 3. 创建桥接网络（独立管理网段 10.77.0.0/24）
log "创建 docker 网络 $NET_CID ($SUBNET)..."
docker network create --driver bridge --subnet "$SUBNET" "$NET_CID" >/dev/null || die "创建网络失败"

# 4. 启动控制器
log "启动控制器 $CTL_CID ..."
docker run -d --restart unless-stopped --name "$CTL_CID" --network "$NET_CID" --ip "$CTL_IP" \
  --hostname controller \
  -e APP__APP__ADMIN_PASSWORD="$ADMIN_PASS" \
  -e APP__SDWAN__ENABLED=true \
  -e APP__SDWAN__PUBLIC_URL=http://controller:8090 \
  "$IMG" /app/sdwan-controller -c /app/configs/controller.yaml >/dev/null || die "启动控制器失败"

# 5. 等待 /healthz 就绪（最长 60s）
log "等待控制器 /healthz 就绪..."
okz=0
for i in $(seq 1 60); do
  if curl -fsS "$CTL_URL/healthz" >/dev/null 2>&1; then okz=1; break; fi
  sleep 1
done
[ "$okz" = 1 ] || { docker logs --tail 40 "$CTL_CID"; die "控制器未就绪"; }
ok "控制器就绪"

# 6. 引导：登录 + 建虚拟网络 + 建子网 + 建入网令牌
log "登录控制器..."
TOKEN=$(ctl_login)
ok "登录成功"

log "创建虚拟网络 10.88.0.0/16 ..."
NET=$(require_ok "$(ctl_api POST /sdwan/networks "$TOKEN" '{"name":"E2E测试网络","code":"e2e-net","kind":"business","cidr":"10.88.0.0/16","defaultAction":"allow","relayEnabled":true,"lighthouse":true,"mtu":1300}')" "创建网络")
NET_ID=$(echo "$NET" | jget "$NET" "d['data']['id']")
log "网络 ID=$NET_ID"

log "创建子网 10.88.1.0/24 ..."
SUB=$(require_ok "$(ctl_api POST /sdwan/networks/$NET_ID/subnets "$TOKEN" '{"name":"default","cidr":"10.88.1.0/24","gateway":"10.88.1.1","kind":"virtual","published":false}')" "创建子网")
SUB_ID=$(echo "$SUB" | jget "$SUB" "d['data']['id']")
ok "子网 ID=$SUB_ID"

log "创建入网令牌（1 灯塔 + 2 成员）..."
TOK_LH=$(require_ok "$(ctl_api POST /sdwan/enrollment/tokens "$TOKEN" "{\"name\":\"lh\",\"nodeHint\":\"node1\",\"networkIds\":[$NET_ID],\"role\":\"lighthouse\",\"maxUses\":1,\"expiresInHours\":24}")" "创建灯塔令牌")
TOK_LH_PLAIN=$(echo "$TOK_LH" | jget "$TOK_LH" "d['data']['plainToken']")

TOK_M2=$(require_ok "$(ctl_api POST /sdwan/enrollment/tokens "$TOKEN" "{\"name\":\"m2\",\"nodeHint\":\"node2\",\"networkIds\":[$NET_ID],\"role\":\"member\",\"maxUses\":1,\"expiresInHours\":24}")" "创建成员令牌2")
TOK_M2_PLAIN=$(echo "$TOK_M2" | jget "$TOK_M2" "d['data']['plainToken']")

TOK_M3=$(require_ok "$(ctl_api POST /sdwan/enrollment/tokens "$TOKEN" "{\"name\":\"m3\",\"nodeHint\":\"node3\",\"networkIds\":[$NET_ID],\"role\":\"member\",\"maxUses\":1,\"expiresInHours\":24}")" "创建成员令牌3")
TOK_M3_PLAIN=$(echo "$TOK_M3" | jget "$TOK_M3" "d['data']['plainToken']")

ok "入网令牌已签发"

# 7. 写入环境变量文件，供后续脚本使用
cat > "$ENV_FILE" <<EOF
NET_CID=$NET_CID
SUBNET=$SUBNET
CTL_IP=$CTL_IP
NODE1_IP=$NODE1_IP
NODE2_IP=$NODE2_IP
NODE3_IP=$NODE3_IP
TOKEN=$TOKEN
NET_ID=$NET_ID
SUB_ID=$SUB_ID
TOK_LH=$TOK_LH_PLAIN
TOK_M2=$TOK_M2_PLAIN
TOK_M3=$TOK_M3_PLAIN
EOF
ok "引导完成，环境变量已写入 .env"
