#!/usr/bin/env bash
# 发布产物验证脚本（验收人员用）
#
# 校验下载的发布包：架构、文件完整性、版本信息、可执行性。
#
# 用法：
#   bash scripts/verify-release.sh sdwan-linux-amd64.tar.gz
#   bash scripts/verify-release.sh sdwan-linux-arm64.tar.gz
set -euo pipefail

PKG="${1:-}"
if [ -z "$PKG" ] || [ ! -f "$PKG" ]; then
  echo "用法: bash scripts/verify-release.sh <sdwan-linux-{amd64,arm64}.tar.gz>" >&2
  exit 1
fi

echo "==> 校验包: $PKG"
SHA256=$(sha256sum "$PKG" | awk '{print $1}')
echo "    sha256: $SHA256"

WORKDIR="$(mktemp -d)"
trap 'rm -rf "$WORKDIR"' EXIT

echo "==> 解压"
tar -xzf "$PKG" -C "$WORKDIR"
PKGDIR=$(find "$WORKDIR" -maxdepth 1 -mindepth 1 -type d | head -1)
[ -n "$PKGDIR" ] || { echo "解压后未找到目录" >&2; exit 1; }
echo "    目录: $(basename "$PKGDIR")"

echo "==> 必需文件检查"
MISSING=0
for f in sdwan-controller sdwan-agent nebula configs/config.yaml VERSION.txt; do
  if [ -e "$PKGDIR/$f" ]; then
    echo "    [OK]   $f"
  else
    echo "    [缺失] $f"
    MISSING=1
  fi
done
[ "$MISSING" -eq 0 ] || { echo "包内缺少必需文件" >&2; exit 1; }

echo "==> 版本信息"
cat "$PKGDIR/VERSION.txt"

echo "==> 架构检查"
EXPECT_ARCH=""
case "$PKG" in
  *amd64*) EXPECT_ARCH="x86-64" ;;
  *arm64*) EXPECT_ARCH="ARM aarch64" ;;
  *) echo "    无法从文件名判断架构，跳过比对" ;;
esac
for bin in sdwan-controller sdwan-agent nebula; do
  DESC=$(file -b "$PKGDIR/$bin" 2>/dev/null || echo "unknown")
  echo "    $bin: $DESC"
  if [ -n "$EXPECT_ARCH" ]; then
    case "$DESC" in
      *"$EXPECT_ARCH"*) ;;
      *) echo "    [错误] 架构不符，期望 $EXPECT_ARCH" >&2; exit 1 ;;
    esac
  fi
done

echo "==> 可执行性检查（仅同架构可运行）"
HOST_ARCH=$(uname -m)
PKG_ARCH=$(case "$PKG" in *amd64*) echo x86_64 ;; *arm64*) echo aarch64 ;; esac)
if [ "$HOST_ARCH" = "$PKG_ARCH" ]; then
  "$PKGDIR/sdwan-controller" -v
else
  echo "    跳过（宿主 $HOST_ARCH 与包 $PKG_ARCH 不一致）"
fi

echo "==> 验证通过: $PKG"
