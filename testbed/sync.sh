#!/usr/bin/env bash
# 同步 Windows testbed 到 WSL（排除 artifacts，artifacts 单独从 bin 同步）
set -e
SRC=/mnt/c/Users/Apple/Desktop/sdwan/sdwan/testbed
DST=/root/sdwan-testbed
cp -r "$SRC/scripts/." "$DST/scripts/"
cp -r "$SRC/tests/." "$DST/tests/"
mkdir -p "$DST/results"
chmod +x "$DST"/scripts/*.sh "$DST"/tests/*.sh
echo "synced"
ls -1 "$DST/tests"
