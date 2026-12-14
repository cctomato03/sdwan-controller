#!/usr/bin/env bash
# SD-WAN 部署健康检查（面向运维/网络管理员）
#
# 用法：
#   bash scripts/healthcheck.sh                              # 默认 http://127.0.0.1:8080
#   bash scripts/healthcheck.sh --url http://10.0.0.5:8080
#   bash scripts/healthcheck.sh --url ... --user admin --password '***'   # 同时检查登录与节点
#
# 退出码：0 全部通过；1 存在失败项。
set -uo pipefail

BASE="http://127.0.0.1:8080"
USER=""
PASSWORD=""
MTLS_PORT="${MTLS_PORT:-8443}"

while [ $# -gt 0 ]; do
  case "$1" in
    --url)      BASE="${2:-}"; shift ;;
    --user)     USER="${2:-}"; shift ;;
    --password) PASSWORD="${2:-}"; shift ;;
    --mtls-port) MTLS_PORT="${2:-}"; shift ;;
    -h|--help)
      sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
  shift
done
BASE="${BASE%/}"
HOST="${BASE#*://}"; HOST="${HOST%%/*}"; HOST="${HOST%%:*}"
[ -n "$HOST" ] || HOST=127.0.0.1

PASS=0; FAIL=0; WARN=0
ok()   { PASS=$((PASS+1)); printf '  \033[32m[PASS]\033[0m %s\n' "$*"; }
bad()  { FAIL=$((FAIL+1)); printf '  \033[31m[FAIL]\033[0m %s\n' "$*"; }
warn() { WARN=$((WARN+1)); printf '  \033[33m[WARN]\033[0m %s\n' "$*"; }

echo "== SD-WAN 健康检查：$BASE =="

code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$BASE/healthz" 2>/dev/null || true)"
[ "$code" = "200" ] && ok "健康检查 /healthz 200" || bad "健康检查 /healthz 返回 ${code:-无响应}"

ui="$(curl -s --max-time 5 "$BASE/" 2>/dev/null | head -c 200 || true)"
case "$ui" in
  *"<!doctype html"*|*"<!DOCTYPE html"*) ok "Web 首页可访问" ;;
  *) bad "Web 首页未返回 HTML（检查端口/反向代理）" ;;
esac

pub="$(curl -s --max-time 5 "$BASE/api/v1/system/configs/public" 2>/dev/null || true)"
echo "$pub" | grep -q '"code":0' && ok "公开配置接口正常" || bad "公开配置接口异常：$(echo "$pub" | head -c 120)"

# 管理通道 mTLS：用健康检查探测端口是否开放（--http1.1 避免 HTTP/2 打印多余告警）
health_out="$(curl -sk --http1.1 --max-time 3 -o /dev/null -w '%{http_code} %{errormsg}' "https://${HOST}:${MTLS_PORT}/healthz" 2>/dev/null || true)"
code="${health_out%% *}"; err="${health_out#* }"
case "${err:-}" in
  "") ok "管理通道 ${MTLS_PORT} 已监听且无客户端证书仍可访问（未强制 mTLS）" ;;
  *alert*|*certificate*)
    # 服务端要求客户端证书：TLS 层拒绝握手即说明 mTLS 已启用
    ok "管理通道 ${MTLS_PORT} 已启用 mTLS（无证书握手被拒绝）" ;;
  *)
    warn "管理通道 ${MTLS_PORT} 未响应（未启用 mTLS 属正常）: ${err:-http ${code}}" ;;
esac

if [ -n "$USER" ] && [ -n "$PASSWORD" ]; then
  cap="$(curl -s --max-time 5 "$BASE/api/v1/auth/captcha" 2>/dev/null || true)"
  if echo "$cap" | grep -q '"enabled":true'; then
    warn "登录页已开启图形验证码，跳过自动登录校验（请在浏览器完成登录）"
    USER=""; PASSWORD=""
  fi
fi

if [ -n "$USER" ] && [ -n "$PASSWORD" ]; then
  login="$(curl -s --max-time 5 -X POST "$BASE/api/v1/auth/login" \
    -H 'Content-Type: application/json' \
    -d "{\"username\":\"$USER\",\"password\":\"$PASSWORD\"}" 2>/dev/null || true)"
  token="$(echo "$login" | python3 -c 'import sys,json;print(json.load(sys.stdin).get("data",{}).get("accessToken",""))' 2>/dev/null || true)"
  if [ -n "$token" ]; then
    ok "管理员登录成功"
    nodes="$(curl -s --max-time 5 "$BASE/api/v1/sdwan/nodes?page=1&pageSize=100" \
      -H "Authorization: Bearer $token" 2>/dev/null || true)"
    summary="$(echo "$nodes" | python3 -c '
import sys, json
d = json.load(sys.stdin).get("data") or {}
rows = d.get("list") or []
total = d.get("total", len(rows))
online = sum(1 for r in rows if r.get("status") == "online")
pending = sum(1 for r in rows if r.get("status") == "pending")
print(f"{total} {online} {pending}")
' 2>/dev/null || echo "")"
    if [ -n "$summary" ]; then
      total=${summary%% *}; rest=${summary#* }; online=${rest%% *}; pending=${rest##* }
      ok "节点台账：总数 $total，在线 $online，待审批 $pending"
      [ "$pending" -gt 0 ] && warn "有 $pending 个节点待审批（Web → 节点管理 → 审批入网）"
    else
      bad "节点列表接口异常"
    fi
  else
    bad "登录失败（检查账号密码/验证码开关）"
  fi
fi

echo
echo "结果：PASS=$PASS FAIL=$FAIL WARN=$WARN"
[ "$FAIL" -eq 0 ] || exit 1
