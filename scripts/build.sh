#!/usr/bin/env bash
# SD-WAN 构建脚本（面向 Ubuntu Linux：x86_64 / ARM64）
#
# 用法：
#   bash scripts/build.sh                      # 构建本机架构（bin/）
#   bash scripts/build.sh --all                # 构建 amd64 + arm64 两个架构的发布包（dist/）
#   bash scripts/build.sh --arch arm64         # 交叉编译 arm64 到 bin/
#   bash scripts/build.sh --skip-web           # 复用已有 web/dist
#   bash scripts/build.sh [--all] [out-dir]
#
# 产物：
#   bin/  —— sdwan-controller / nebula（当前架构）
#   dist/ —— sdwan-linux-{amd64,arm64}.tar.gz（--all 时，含配置与文档）
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

SKIP_WEB=0
BUILD_ALL=0
ARCH=""
OUT_DIR="bin"
while [ $# -gt 0 ]; do
  case "$1" in
    --skip-web) SKIP_WEB=1 ;;
    --all)      BUILD_ALL=1 ;;
    --arch)     ARCH="${2:-}"; shift ;;
    --arch=*)   ARCH="${1#--arch=}" ;;
    -h|--help)
      sed -n '2,14p' "$0"; exit 0 ;;
    *)          OUT_DIR="$1" ;;
  esac
  shift
done

# 版本号去掉 git tag 的 v 前缀（注入二进制的是 1.0.0 而非 v1.0.0）
VERSION="$(git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)"
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LDFLAGS="-s -w -X main.Version=${VERSION} -X main.Commit=${COMMIT} -X main.BuildTime=${BUILD_TIME}"

# 本机架构（仅支持 x86_64 / aarch64）
host_arch() {
  case "$(uname -m)" in
    x86_64|amd64)  echo amd64 ;;
    aarch64|arm64) echo arm64 ;;
    *) echo "不支持的架构: $(uname -m)（仅支持 x86_64 / aarch64）" >&2; exit 1 ;;
  esac
}

# 1) 前端
if [ "$SKIP_WEB" -eq 0 ]; then
  echo "==> 构建前端"
  # 兼容 corepack（未全局安装 pnpm）与本机已装 pnpm
  PNPM=(pnpm)
  if ! command -v pnpm >/dev/null 2>&1; then
    if command -v corepack >/dev/null 2>&1; then
      PNPM=(corepack pnpm)
    else
      echo "未找到 pnpm/corepack：请先安装 Node 20+ 与 pnpm（npm i -g pnpm），或使用 --skip-web 复用已有 web/dist" >&2
      exit 1
    fi
  fi
  ( cd web && { [ -d node_modules ] || "${PNPM[@]}" install --frozen-lockfile; } && "${PNPM[@]}" build )
else
  echo "==> 跳过前端构建（--skip-web）"
fi
[ -f web/dist/index.html ] || { echo "web/dist/index.html 不存在：请先构建前端"; exit 1; }

echo "==> 同步前端产物到 embed 目录"
rm -rf internal/webui/dist
mkdir -p internal/webui/dist
cp -r web/dist/. internal/webui/dist/

# 2) 构建单个架构的二进制到指定目录
build_arch() {
  local goarch="$1" outdir="$2"
  echo "==> 编译 linux/${goarch} → ${outdir}"
  mkdir -p "$outdir"
  CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" \
    go build -tags embed -trimpath -ldflags "$LDFLAGS" -o "$outdir/sdwan-controller" ./cmd/controller
  CGO_ENABLED=0 GOOS=linux GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w" -o "$outdir/nebula" github.com/slackhq/nebula/cmd/nebula
  chmod +x "$outdir"/sdwan-controller "$outdir"/nebula
}

# 3) 打包单个架构的发布包
package_arch() {
  local goarch="$1" bindir="$2"
  local pkg="sdwan-linux-${goarch}"
  echo "==> 打包 ${pkg}.tar.gz"
  rm -rf "dist/${pkg}" && mkdir -p "dist/${pkg}/configs" "dist/${pkg}/deploy" "dist/${pkg}/docs" \
    "dist/${pkg}/images" "dist/${pkg}/scripts" "dist/${pkg}/agent-install/configs"
  cp "$bindir"/sdwan-controller "$bindir"/nebula "dist/${pkg}/"
  cp configs/config.yaml "dist/${pkg}/configs/"
  cp deploy/Dockerfile deploy/docker-compose.yml deploy/.env.example "dist/${pkg}/deploy/" 2>/dev/null || true
  # 离线镜像（可选：先 docker save sdwan-controller:latest -o sdwan-controller.tar）
  [ -f deploy/sdwan-controller.tar ] && cp deploy/sdwan-controller.tar "dist/${pkg}/images/" || true
  # 运维脚本：一键安装 / 健康检查 / 构建
  cp scripts/install.sh scripts/healthcheck.sh scripts/build.sh scripts/verify-release.sh "dist/${pkg}/scripts/" 2>/dev/null || true
  chmod +x "dist/${pkg}/scripts/"*.sh 2>/dev/null || true
  # 节点安装包：Agent 二进制来自数据面仓库 sdwan-agent（git clone 到本机后设 AGENT_REPO）
  #   AGENT_REPO=/path/to/sdwan-agent bash scripts/build.sh --all
  # 未提供时跳过 agent-install，仅包含控制面（Agent 由数据面仓库独立发布）。
  if [ -n "${AGENT_REPO:-}" ] && [ -d "$AGENT_REPO" ]; then
    AGENT_BIN="$AGENT_REPO/bin/sdwan-agent"
    [ -f "$AGENT_BIN" ] || AGENT_BIN="$AGENT_REPO/dist/sdwan-linux-${goarch}/sdwan-agent"
    [ -f "$AGENT_BIN" ] || AGENT_BIN="$AGENT_REPO/dist/sdwan-agent"
    if [ -f "$AGENT_BIN" ]; then
      mkdir -p "dist/${pkg}/agent-install/configs"
      cp "$AGENT_BIN" "$bindir"/nebula "$AGENT_REPO/scripts/node-install.sh" "dist/${pkg}/agent-install/"
      cp "$AGENT_REPO/configs/agent.yaml" "dist/${pkg}/agent-install/configs/"
      chmod +x "dist/${pkg}/agent-install/node-install.sh"
    else
      echo "==> 未找到 Agent 二进制（$AGENT_REPO），跳过 agent-install" >&2
    fi
  else
    echo "==> 未设置 AGENT_REPO，跳过 agent-install（数据面由独立仓库发布）" >&2
  fi
  cp README.md RELEASE.md "dist/${pkg}/" 2>/dev/null || true
  cp docs/*.md "dist/${pkg}/docs/" 2>/dev/null || true
  {
    echo "version=${VERSION}"
    echo "commit=${COMMIT}"
    echo "build_time=${BUILD_TIME}"
    echo "platform=linux-${goarch}"
  } > "dist/${pkg}/VERSION.txt"
  ( cd dist && tar -czf "${pkg}.tar.gz" "$pkg" && rm -rf "$pkg" )
}

if [ "$BUILD_ALL" -eq 1 ]; then
  mkdir -p dist
  for A in amd64 arm64; do
    build_arch "$A" "bin/linux-${A}"
    package_arch "$A" "bin/linux-${A}"
  done
  ( cd dist && sha256sum ./*.tar.gz > SHA256SUMS.txt && cat SHA256SUMS.txt )
  echo "==> 完成：dist/sdwan-linux-{amd64,arm64}.tar.gz  version=$VERSION"
else
  TARGET_ARCH="${ARCH:-$(host_arch)}"
  build_arch "$TARGET_ARCH" "$OUT_DIR"
  echo "==> 完成：$OUT_DIR/{sdwan-controller,nebula}  linux/$TARGET_ARCH  version=$VERSION"
fi
