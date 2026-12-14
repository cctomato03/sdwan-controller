#!/usr/bin/env bash
# 构建测试床所需的二进制产物到 testbed/artifacts/
#
# 测试床镜像（testbed/Dockerfile）从 artifacts/ 拷贝 controller/agent/nebula。
# 这些二进制不入库（体积大），需在 Ubuntu 主机上按需构建。
#
# 产品仅支持 Ubuntu Linux（x86_64 / ARM64）。
#
# 用法：
#   bash testbed/build-artifacts.sh                    # 自动识别本机架构
#   ARCH=arm64 bash testbed/build-artifacts.sh         # 指定架构交叉编译
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

# 目标架构：显式指定优先，否则按本机架构
if [ -n "${ARCH:-}" ]; then
  TARGET_ARCH="$ARCH"
else
  case "$(uname -m)" in
    x86_64|amd64)  TARGET_ARCH=amd64 ;;
    aarch64|arm64) TARGET_ARCH=arm64 ;;
    *) echo "不支持的架构: $(uname -m)（仅支持 x86_64 / aarch64）" >&2; exit 1 ;;
  esac
fi

OUT="$ROOT/testbed/artifacts"
echo "==> 构建目标架构: linux/${TARGET_ARCH}"
mkdir -p "$OUT"

echo "==> 构建 controller"
CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" \
  go build -trimpath -o "$OUT/sdwan-controller" ./cmd/controller

# 数据面二进制来自 sdwan-agent 仓库（默认 ../sdwan-agent，可用 AGENT_REPO 覆盖）
AGENT_REPO="${AGENT_REPO:-$ROOT/../sdwan-agent}"
[ -d "$AGENT_REPO" ] || { echo "未找到数据面仓库 $AGENT_REPO（设置 AGENT_REPO 指向 sdwan-agent）" >&2; exit 1; }
echo "==> 构建 agent（$AGENT_REPO）"
(cd "$AGENT_REPO" && CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" \
  go build -trimpath -o "$OUT/sdwan-agent" ./cmd/agent)

echo "==> 构建 nebula 数据面（$AGENT_REPO）"
(cd "$AGENT_REPO" && CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" \
  go build -trimpath -o "$OUT/nebula" github.com/slackhq/nebula/cmd/nebula)

chmod +x "$OUT"/*

# 节点安装包（从数据面仓库导出，供测试床节点容器使用）
echo "==> 打包节点安装包 $OUT/agent-install"
rm -rf "$OUT/agent-install"
mkdir -p "$OUT/agent-install/configs"
cp "$OUT/sdwan-agent" "$OUT/nebula" "$OUT/agent-install/"
cp "$AGENT_REPO/scripts/node-install.sh" "$OUT/agent-install/"
cp "$AGENT_REPO/configs/agent.yaml" "$OUT/agent-install/configs/"
chmod +x "$OUT/agent-install/node-install.sh"

# 前端静态资源：控制器同端口托管 Web（可选，失败不阻断后端组网测试）
if [ "${SKIP_WEB:-0}" != "1" ]; then
  if command -v corepack >/dev/null 2>&1 && [ -f web/pnpm-lock.yaml ]; then
    echo "==> 构建前端 web/dist（同端口托管；SKIP_WEB=1 可跳过）"
    if (cd web && corepack pnpm install --frozen-lockfile --reporter=silent && corepack pnpm build >/dev/null); then
      rm -rf "$OUT/web-dist" && mkdir -p "$OUT/web-dist" && cp -r web/dist/* "$OUT/web-dist/"
      echo "==> 前端产物已复制到 $OUT/web-dist"
    else
      echo "==> [WARN] 前端构建失败，控制器将以纯 API 模式运行（不影响组网测试）" >&2
    fi
  else
    echo "==> [WARN] 未找到 corepack/pnpm，跳过前端构建（仅 API 模式）" >&2
  fi
fi

echo "==> 完成，产物位于 $OUT："
ls -lh "$OUT"
