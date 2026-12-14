#!/usr/bin/env bash
# 校验控制面与数据面的 internal/protocol 副本完全一致。
#
# 用法：
#   bash scripts/check-protocol.sh [另一仓库路径]
# 默认按同级目录查找：../sdwan-agent 或 ../sdwan-controller。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
NAME="$(basename "$ROOT")"
OTHER="${1:-}"

if [ -z "$OTHER" ]; then
  case "$NAME" in
    sdwan-controller) OTHER="$ROOT/../sdwan-agent" ;;
    sdwan-agent)      OTHER="$ROOT/../sdwan-controller" ;;
    *)                OTHER="$ROOT/../sdwan-agent" ;;
  esac
fi

[ -d "$OTHER/internal/protocol" ] || {
  echo "未找到另一侧协议目录：$OTHER/internal/protocol" >&2
  echo "用法：bash scripts/check-protocol.sh /path/to/other-repo" >&2
  exit 2
}

if diff -ru "$ROOT/internal/protocol" "$OTHER/internal/protocol"; then
  echo "协议一致：$ROOT/internal/protocol == $OTHER/internal/protocol"
else
  echo "协议不一致：请同步两侧 internal/protocol（字段/JSON 标签/错误码）" >&2
  exit 1
fi
