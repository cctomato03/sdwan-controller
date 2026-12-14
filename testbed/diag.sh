#!/usr/bin/env bash
cd /root/sdwan-testbed
echo "=== results ==="
for f in results/rt-*.txt; do
  [ -f "$f" ] || continue
  n=$(grep -c . "$f" 2>/dev/null || echo 0)
  echo "$(basename "$f"): $n cases"
done
if [ -f results/summary.json ]; then
  echo "=== SUMMARY ==="
  python3 - <<'PY'
import json
d = json.load(open('/root/sdwan-testbed/results/summary.json'))
print("total=%d pass=%d fail=%d skip=%d" % (d['total'], d['pass'], d['fail'], d['skip']))
for r in d['cases']:
    if r['status'] != 'PASS':
        print("  %s #%s %s (%s)" % (r['status'], r['metric'], r['case'], r['detail']))
PY
else
  echo "(summary not ready)"
fi