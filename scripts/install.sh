#!/usr/bin/env bash
# SD-WAN 控制器一键安装（Ubuntu 22.04/24.04 + Docker Compose）
#
# 用法（在源码/发布目录执行）：
#   sudo bash scripts/install.sh                 # 交互式安装
#   sudo bash scripts/install.sh --yes           # 全部使用默认值/环境变量，不询问
#   sudo bash scripts/install.sh --dry-run       # 只生成配置并打印，不启动
#   sudo bash scripts/install.sh --no-build      # 使用已有镜像，不重新构建
#
# 常用可选项：
#   --port 8080                  Web 端口
#   --public-url http://IP:8080  节点入网使用的控制面地址（默认自动探测本机 IP）
#   --admin-password '...'       管理员密码（默认生成随机强密码）
#   --mtls                       启用管理通道 mTLS（需放通 8443）
#   --sm4                        私钥落库使用 SM4-GCM
#   --privacy                    开启审计/采集地址脱敏
#   --ha                         多实例共享 MySQL 时启用 HA 租约
#   --reset-secrets              重新生成 JWT/PKI/数据库密钥（会破坏既有加密数据，慎用）
#   --image sdwan-controller:x   指定镜像（离线环境先 docker load）
#   --compose-name NAME          多套实例共存时区分容器/卷前缀（默认 sdwan）
#
# 安装完成后会在 /opt/sdwan/agent-install 生成节点安装包，复制到节点执行
# node-install.sh 即可完成节点部署。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE_FILE="$ROOT/deploy/docker-compose.yml"
ENV_FILE="$ROOT/deploy/.env"
AGENT_PKG="${AGENT_BUNDLE_OUT:-/opt/sdwan/agent-install}"

APP_PORT="${APP_PORT:-8080}"
PUBLIC_URL="${SDWAN_PUBLIC_URL:-}"
ADMIN_PASSWORD="${ADMIN_PASSWORD:-}"
IMAGE="${SDWAN_IMAGE:-sdwan-controller:latest}"
MTLS_ENABLED="${MTLS_ENABLED:-false}"
CRYPTO_ALGORITHM="${CRYPTO_ALGORITHM:-aes}"
PRIVACY_MASK="${PRIVACY_MASK:-false}"
HA_ENABLED="${HA_ENABLED:-false}"
COMPOSE_NAME="${COMPOSE_NAME:-sdwan}"
NO_BUILD=0
DRY_RUN=0
ASSUME_YES=0
RESET_SECRETS=0
PORT_EXPLICIT=0
PUBLIC_URL_EXPLICIT=0
ADMIN_EXPLICIT=0
MTLS_EXPLICIT=0

log()  { printf '\033[32m[install]\033[0m %s\n' "$*"; }
warn() { printf '\033[33m[install]\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[31m[install]\033[0m %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,28p' "$0" | sed 's/^# \{0,1\}//'; exit 0; }

while [ $# -gt 0 ]; do
  case "$1" in
    --port)          APP_PORT="${2:-}"; PORT_EXPLICIT=1; shift ;;
    --public-url)    PUBLIC_URL="${2:-}"; PUBLIC_URL_EXPLICIT=1; shift ;;
    --admin-password) ADMIN_PASSWORD="${2:-}"; ADMIN_EXPLICIT=1; shift ;;
    --image)         IMAGE="${2:-}"; shift ;;
    --mtls)          MTLS_ENABLED=true; MTLS_EXPLICIT=1 ;;
    --reset-secrets) RESET_SECRETS=1 ;;
    --sm4)           CRYPTO_ALGORITHM=sm4 ;;
    --privacy)       PRIVACY_MASK=true ;;
    --ha)            HA_ENABLED=true ;;
    --compose-name)  COMPOSE_NAME="${2:-sdwan}"; shift ;;
    --no-build)      NO_BUILD=1 ;;
    --dry-run)       DRY_RUN=1 ;;
    --yes|-y)        ASSUME_YES=1 ;;
    -h|--help)       usage ;;
    *) die "未知参数: $1（--help 查看用法）" ;;
  esac
  shift
done

if [ "$(id -u)" -ne 0 ] && [ "${SDWAN_INSTALL_ALLOW_NONROOT:-0}" != "1" ]; then
  die "请使用 sudo 执行：sudo bash $0"
fi
[ -f "$COMPOSE_FILE" ] || die "未找到 $COMPOSE_FILE（请在项目根目录执行）"

ask() { # ask <提示> <默认值> <变量名>
  local prompt="$1" def="$2" __var="$3" val=""
  if [ "$ASSUME_YES" -eq 1 ]; then printf -v "$__var" '%s' "$def"; return; fi
  read -r -p "$prompt [$def]: " val </dev/tty || true
  printf -v "$__var" '%s' "${val:-$def}"
}

rand() { openssl rand -hex 32 2>/dev/null || tr -dc 'a-f0-9' </dev/urandom | head -c 64; }
rand_pwd() {
  # 16 位强密码（大小写+数字+符号），避免 shell 元字符
  openssl rand -base64 24 2>/dev/null | tr -dc 'A-Za-z0-9' | head -c 16 || true
}

check_docker() {
  command -v docker >/dev/null || die "未安装 Docker。请先执行：sudo apt-get update && sudo apt-get install -y docker.io docker-compose-v2"
  docker info >/dev/null 2>&1 || die "Docker 服务不可用：请执行 sudo systemctl enable --now docker"
  if docker compose version >/dev/null 2>&1; then
    COMPOSE=(docker compose)
  elif command -v docker-compose >/dev/null; then
    COMPOSE=(docker-compose)
  else
    die "未找到 Docker Compose。请安装 docker-compose-v2（Ubuntu：apt-get install docker-compose-v2）"
  fi
}

detect_ip() {
  local ip=""
  ip="$(hostname -I 2>/dev/null | awk '{print $1}')"
  [ -n "$ip" ] || ip="$(ip route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src"){print $(i+1);exit}}')"
  echo "${ip:-127.0.0.1}"
}

port_free() {
  ! ss -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]$1$"
}

main() {
  check_docker
  log "安装目录：$ROOT"

  # 已存在的部署：默认沿用密钥与非 CLI 覆盖项，避免重装后密钥变化导致历史数据无法解密
  if [ -f "$ENV_FILE" ]; then
    env_get() { sed -n "s/^$1=//p" "$ENV_FILE" | tail -1; }
    [ "$PORT_EXPLICIT" -eq 0 ]   && [ -n "$(env_get APP_PORT)" ] && APP_PORT="$(env_get APP_PORT)"
    [ "$PUBLIC_URL_EXPLICIT" -eq 0 ] && [ -n "$(env_get SDWAN_PUBLIC_URL)" ] && PUBLIC_URL="$(env_get SDWAN_PUBLIC_URL)"
    [ "$ADMIN_EXPLICIT" -eq 0 ]  && [ -n "$(env_get ADMIN_PASSWORD)" ] && ADMIN_PASSWORD="$(env_get ADMIN_PASSWORD)"
    [ "$MTLS_EXPLICIT" -eq 0 ]   && [ -n "$(env_get MTLS_ENABLED)" ] && MTLS_ENABLED="$(env_get MTLS_ENABLED)"
    [ -n "$(env_get CRYPTO_ALGORITHM)" ] && CRYPTO_ALGORITHM="$(env_get CRYPTO_ALGORITHM)"
    [ -n "$(env_get PRIVACY_MASK)" ] && PRIVACY_MASK="$(env_get PRIVACY_MASK)"
    [ -n "$(env_get HA_ENABLED)" ] && HA_ENABLED="$(env_get HA_ENABLED)"
  fi

  if [ -f "$ENV_FILE" ] && [ "$ASSUME_YES" -eq 0 ] && [ "$DRY_RUN" -eq 0 ]; then
    read -r -p "检测到已有 deploy/.env，是否覆盖（保留原密钥）？[y/N]: " ow </dev/tty || true
    case "${ow:-N}" in y|Y) ;; *) die "已取消（未修改现有配置）" ;; esac
  fi

  if [ -z "$PUBLIC_URL" ]; then
    ask "节点访问控制面的地址（公网 IP/域名 + 端口）" "http://$(detect_ip):${APP_PORT}" PUBLIC_URL
  fi
  PUBLIC_URL="${PUBLIC_URL%/}"

  if [ -z "$ADMIN_PASSWORD" ]; then
    if [ "$ASSUME_YES" -eq 1 ]; then
      ADMIN_PASSWORD="$(rand_pwd)"
    else
      local input=""
      read -r -s -p "管理员初始密码（至少 8 位，回车自动生成）: " input </dev/tty || true
      echo
      ADMIN_PASSWORD="${input:-$(rand_pwd)}"
    fi
  fi
  [ ${#ADMIN_PASSWORD} -ge 8 ] || die "管理员密码至少 8 位"
  if printf '%s' "$ADMIN_PASSWORD" | grep -q '[[:space:]#$]'; then
    die "管理员密码不能包含空格、# 或 \$（避免 .env 解析问题），请换一个"
  fi

  if [ "$ASSUME_YES" -eq 0 ] && [ "$DRY_RUN" -eq 0 ]; then
    read -r -p "是否启用管理通道 mTLS（需放通 8443）？[y/N]: " m </dev/tty || true
    case "${m:-N}" in y|Y) MTLS_ENABLED=true ;; esac
  fi

  local jwt pki mysql
  if [ "$RESET_SECRETS" -eq 0 ] && [ -f "$ENV_FILE" ]; then
    jwt="$(env_get JWT_SECRET)"; pki="$(env_get PKI_SECRET)"; mysql="$(env_get MYSQL_ROOT_PASSWORD)"
  fi
  [ -n "${jwt:-}" ] || jwt="$(rand)"
  [ -n "${pki:-}" ] || pki="$(rand)"
  [ -n "${mysql:-}" ] || mysql="$(rand)"

  log "生成 $ENV_FILE（权限 600，请妥善备份）"
  umask 077
  cat > "$ENV_FILE" <<EOF
COMPOSE_PROJECT_NAME=${COMPOSE_NAME}
APP_PORT=${APP_PORT}
MTLS_PORT=8443
SDWAN_PUBLIC_URL=${PUBLIC_URL}
TZ=Asia/Shanghai
ADMIN_PASSWORD=${ADMIN_PASSWORD}
JWT_SECRET=${jwt}
PKI_SECRET=${pki}
MYSQL_DRIVER=mysql
MYSQL_ROOT_PASSWORD=${mysql}
MYSQL_BIND=127.0.0.1
MYSQL_HOST_PORT=33307
REDIS_BIND=127.0.0.1
REDIS_HOST_PORT=36380
CRYPTO_ALGORITHM=${CRYPTO_ALGORITHM}
PRIVACY_MASK=${PRIVACY_MASK}
INVENTORY_REQUIRED=${INVENTORY_REQUIRED:-true}
MTLS_ENABLED=${MTLS_ENABLED}
HA_ENABLED=${HA_ENABLED}
HA_TTL=15s
SDWAN_IMAGE=${IMAGE}
EOF
  chmod 600 "$ENV_FILE"

  export COMPOSE_PROJECT_NAME="$COMPOSE_NAME"
export SDWAN_IMAGE="$IMAGE"

  if [ "$DRY_RUN" -eq 1 ]; then
    log "dry-run 完成。配置已写入 $ENV_FILE；未构建/未启动。"
    echo
    echo "启动命令："
    echo "  ${COMPOSE[*]} --env-file $ENV_FILE -f $COMPOSE_FILE up -d --build"
    return 0
  fi

  if ! port_free "$APP_PORT"; then warn "端口 $APP_PORT 已被占用，若启动失败请修改 --port"; fi
  if ! port_free 8443; then
    if [ "$MTLS_ENABLED" = true ]; then
      warn "端口 8443 已被占用（mTLS 无法启动）：请释放端口，或修改 deploy/.env 的 MTLS_PORT 后重新启动"
    else
      warn "端口 8443 已被其它程序占用：compose 默认会映射该端口，如启动失败请释放端口或修改 MTLS_PORT"
    fi
  fi

  if [ "$NO_BUILD" -eq 0 ]; then
    if [ ! -f "$ROOT/go.mod" ] || [ ! -f "$ROOT/deploy/Dockerfile" ] || [ ! -d "$ROOT/web" ]; then
      # 发布包不含源码：必须使用已导入的镜像
      if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
        die "当前目录是发布包（无源码），且未找到镜像 $IMAGE。请先导入镜像：docker load -i deploy/sdwan-controller.tar.gz，再执行 sudo bash scripts/install.sh --no-build"
      fi
      log "检测到发布包且镜像已存在，跳过构建"
    else
      log "构建镜像（首次约 3-8 分钟，可 Ctrl+C 后重试）"
      ( cd "$ROOT" && "${COMPOSE[@]}" --env-file "$ENV_FILE" -f "$COMPOSE_FILE" build app )
    fi
  fi

  log "启动服务"
  ( cd "$ROOT" && "${COMPOSE[@]}" --env-file "$ENV_FILE" -f "$COMPOSE_FILE" up -d )

  log "等待控制器就绪（最长 120 秒）"
  local ok=0
  for _ in $(seq 1 120); do
    if curl -fsS "http://127.0.0.1:${APP_PORT}/healthz" >/dev/null 2>&1; then ok=1; break; fi
    sleep 1
  done
  if [ "$ok" -ne 1 ]; then
    warn "控制器未在 120 秒内就绪。最近日志："
    ( cd "$ROOT" && "${COMPOSE[@]}" -f "$COMPOSE_FILE" logs --tail 60 app ) || true
    die "安装未完成，请根据日志排查（常见原因：端口占用、镜像拉取失败、MySQL 未就绪）"
  fi

  # 导出节点安装包（镜像内 /app/agent-install；未打入时从数据面仓库取）
  if docker cp "${COMPOSE_NAME}-app:/app/agent-install" "$AGENT_PKG" >/dev/null 2>&1; then
    chmod -R 0755 "$AGENT_PKG"
    log "节点安装包已导出：$AGENT_PKG"
  elif [ -n "${AGENT_REPO:-}" ] && [ -d "$AGENT_REPO" ]; then
    mkdir -p "$AGENT_PKG/configs"
    cp "$AGENT_REPO"/bin/sdwan-agent "$AGENT_PKG/" 2>/dev/null \
      || cp "$AGENT_REPO"/dist/sdwan-linux-*/sdwan-agent "$AGENT_PKG/" 2>/dev/null || true
    cp "$AGENT_REPO"/bin/nebula "$AGENT_PKG/" 2>/dev/null \
      || cp "$AGENT_REPO"/dist/sdwan-linux-*/nebula "$AGENT_PKG/" 2>/dev/null || true
    cp "$AGENT_REPO"/scripts/node-install.sh "$AGENT_PKG/"
    cp "$AGENT_REPO"/configs/agent.yaml "$AGENT_PKG/configs/"
    chmod -R 0755 "$AGENT_PKG"
    log "节点安装包已导出（来自 $AGENT_REPO）：$AGENT_PKG"
  else
    warn "镜像中无节点安装包，且未设置 AGENT_REPO；节点安装包请从 sdwan-agent 仓库 Releases 下载"
  fi

  cat <<EOF

============================================================
 SD-WAN 控制器安装完成
------------------------------------------------------------
 访问地址 : http://<本机IP>:${APP_PORT}  （或 ${PUBLIC_URL}）
 管理员   : admin
 初始密码 : ${ADMIN_PASSWORD}
 配置文件 : ${ENV_FILE}（含密钥，请备份并限制访问）
 服务名   : sdwan-app / sdwan-mysql / sdwan-redis
 管理通道 : $([ "$MTLS_ENABLED" = true ] && echo "mTLS 已启用（8443）" || echo "HTTP + Agent 令牌（未启用 mTLS）")
------------------------------------------------------------
 下一步：
 1) 浏览器登录并立即修改密码（右上角头像 → 个人中心）
 2) 在「节点管理 → 入网令牌」创建令牌
 3) 把 $AGENT_PKG 复制到节点，执行：
    sudo bash node-install.sh --controller ${PUBLIC_URL} --token <令牌>
 4) 回到「节点管理」审批节点，状态变为在线即接入完成
------------------------------------------------------------
 常用命令：
  cd ${ROOT} && ${COMPOSE[*]} -f ${COMPOSE_FILE} ps
  cd ${ROOT} && ${COMPOSE[*]} -f ${COMPOSE_FILE} logs -f app
  cd ${ROOT} && ${COMPOSE[*]} -f ${COMPOSE_FILE} down
============================================================
EOF
}

main
