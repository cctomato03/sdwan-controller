#!/usr/bin/env bash
# 单会话 RT 测试编排器：确保测试床上电 → 串行运行全部 RT 用例 → 汇总
# 用法：bash testbed/run-tests.sh（在任意目录执行均可）
set -uo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

export RESULTS_DIR="$PWD/results"
mkdir -p "$RESULTS_DIR"
[ -f .env ] && . ./.env

log() { echo "[run-tests $(date +%H:%M:%S)] $*"; }

# 0) 确保测试床上电（幂等：已有容器且控制器健康则跳过重建）
need_up=1
if [ -f .env ] && curl -fsS "http://${CTL_IP:-10.77.0.10}:8090/healthz" >/dev/null 2>&1; then
  n_online=$(docker exec sdwan-e2e-node1 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
  n2=$(docker exec sdwan-e2e-node2 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
  # 还必须存在真实的数据面配置（防止容器虽在但数据目录已被清空的陈旧状态）
  cfg=$(docker exec sdwan-e2e-node2 sh -c 'ls /opt/sdwan/1/*/*/config.yaml 2>/dev/null | head -1' 2>/dev/null || echo "")
  if [ -n "$n_online" ] && [ -n "$n2" ] && [ -n "$cfg" ]; then
    need_up=0
    log "测试床已在运行，跳过重建"
  else
    log "检测到陈旧测试床（缺数据面配置），将重建"
  fi
fi
if [ "$need_up" = 1 ]; then
  log "上电测试床..."
  bash scripts/run-all.sh 2>&1 | tail -15 || { log "上电失败"; exit 1; }
fi

# 1) 等待三节点 tun 就绪（最长 90s）
for i in $(seq 1 45); do
  n1=$(docker exec sdwan-e2e-node1 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
  n2=$(docker exec sdwan-e2e-node2 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
  n3=$(docker exec sdwan-e2e-node3 sh -c 'pgrep -x nebula | head -1' 2>/dev/null || echo "")
  [ -n "$n1" ] && [ -n "$n2" ] && [ -n "$n3" ] && break
  sleep 2
done

# 2) 串行运行 RT 用例（每个脚本单进程，结果写入 results/<name>.txt）
# rt-15 会吊销 node3（模拟控制权丢失），必须放在最后，避免影响其它用例的连通性断言。
TESTS=(
  rt-00-baseline
  rt-01-connectivity
  rt-03-enroll
  rt-06-rolechange
  rt-08-cert
  rt-16-multinet
  rt-23-handshake
  rt-29-p99
  rt-32-dual-link
  rt-34-partition
  rt-43-bootstrap
  rt-44-session
  rt-15-relay
)
for t in "${TESTS[@]}"; do
  f="tests/$t.sh"
  log "运行 $t ..."
  if [ -f "$f" ]; then
    bash "$f" 2>&1 | tail -40 || log "$t 执行异常（已记录用例结果）"
  else
    log "跳过缺失脚本 $f"
  fi
done

# 3) 汇总
python3 - "$RESULTS_DIR" <<'PY'
import glob, json, os, sys
rd = sys.argv[1]
rows = []
for f in sorted(glob.glob(os.path.join(rd, "rt-*.txt"))):
    for line in open(f, encoding="utf-8"):
        parts = line.rstrip("\n").split("|")
        if len(parts) == 5:
            rows.append({"test": parts[0], "metric": parts[1], "case": parts[2],
                         "status": parts[3], "detail": parts[4]})
summary = {
    "total": len(rows),
    "pass": sum(1 for r in rows if r["status"] == "PASS"),
    "fail": sum(1 for r in rows if r["status"] == "FAIL"),
    "skip": sum(1 for r in rows if r["status"] == "SKIP"),
    "cases": rows,
}
with open(os.path.join(rd, "summary.json"), "w", encoding="utf-8") as fh:
    json.dump(summary, fh, ensure_ascii=False, indent=2)
print(f"\n===== 汇总 =====")
print(f"total={summary['total']} pass={summary['pass']} fail={summary['fail']} skip={summary['skip']}")
sys.exit(1 if summary["fail"] else 0)
PY
