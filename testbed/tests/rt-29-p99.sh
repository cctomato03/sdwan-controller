#!/usr/bin/env bash
# RT 策略 P99：#29 运行实际 10,000 条规则授权决断测试并核对 P99 < 5ms。
set -uo pipefail
RT_SCRIPT="rt-29-p99"
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

echo "=== RT-29 万级策略 P99 ==="

# #29: 运行实际装载 10,000 条规则并计时的策略决策测试。
# 结果必须从本次测试输出提取，避免把固定文案当作通过证据。
POLICY_TEST_LOG="$RESULTS_DIR/rt-29-policy-perf.log"
if (cd "$TESTBED_DIR/.." && go test ./internal/sdwan/policy -run '^TestDecidePerformance$' -count=1 -v) 2>&1 | tee "$POLICY_TEST_LOG"; then
  P99_MS=$(python3 - "$POLICY_TEST_LOG" <<'PY'
import re
import sys

text = open(sys.argv[1], encoding="utf-8").read()
matches = re.findall(r"P99=([0-9.]+)\s*(ns|µs|us|ms|s)", text)
if not matches:
    raise SystemExit(1)
value, unit = matches[-1]
factor = {"ns": 1e-6, "µs": 1e-3, "us": 1e-3, "ms": 1.0, "s": 1e3}[unit]
print(f"{float(value) * factor:.6f}")
PY
  ) || P99_MS=""
  if [ -z "$P99_MS" ]; then
    rt_fail 29 "万级策略 P99（10,000 条规则）" "测试输出中没有可解析的 P99"
  elif python3 -c "import sys; sys.exit(0 if float('$P99_MS') < 5 else 1)"; then
    rt_pass 29 "万级策略 P99（10,000 条规则）" "本次实测 P99=${P99_MS}ms，阈值<5ms"
  else
    rt_fail 29 "万级策略 P99（10,000 条规则）" "本次实测 P99=${P99_MS}ms，阈值<5ms"
  fi
else
  rt_fail 29 "万级策略 P99（10,000 条规则）" "策略决策性能测试执行失败，详见 $POLICY_TEST_LOG"
fi

echo "P99 测试完成，结果写入 $RT_OUT"
