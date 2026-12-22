#!/usr/bin/env bash
# 为「面板验收」准备演示数据：安全域 / 访问策略 / 临时授权 / 多级控制器 / 会话与审计记录。
#
# 用途：验收人员在网页端逐页核对功能时，页面上需要有可看的真实数据。
# 本脚本只调用管理面 API：安全域/区域/对等体按唯一编码去重（重复执行不会重复建），
# 策略、临时授权、会话与审计记录每次执行会新增（演示数据，可随时重建环境清空）。
#
# 用法（测试床已在运行）：
#   bash testbed/seed-demo.sh
#   CTL_URL=http://10.77.0.10:8090 ADMIN_PASS=Admin@123456 bash testbed/seed-demo.sh
set -uo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source scripts/common.sh
[ -f "$ENV_FILE" ] && source "$ENV_FILE"

[ -n "${TOKEN:-}" ] || TOKEN=$(ctl_login) || die "登录失败，请确认测试床已启动（bash testbed/scripts/up.sh）"
[ -n "${NET_ID:-}" ] || NET_ID=$(ctl_api GET "/sdwan/networks?page=1&pageSize=10" "$TOKEN" | python3 -c "import sys,json;print(json.load(sys.stdin)['data']['list'][0]['id'])" 2>/dev/null)
[ -n "${NET_ID:-}" ] || die "未找到虚拟网络，请先执行 testbed/scripts/up.sh"

# api POST 路径 JSON -> 输出 code（失败打印原因）
api_post() {
  local resp code desc="${3:-$1}"
  resp=$(ctl_api POST "$1" "$TOKEN" "$2")
  code=$(echo "$resp" | jget "$resp" "d.get('code')" 2>/dev/null || echo "?")
  if [ "$code" = "0" ]; then
    echo "[ OK ] $desc"
  else
    echo "[SKIP] $desc: $(echo "$resp" | jget "$resp" "d.get('message')" 2>/dev/null)"
  fi
}

# api_id 路径 -> 列表项 id（按 code 精确匹配）
api_id_by_code() {
  ctl_api GET "$1" "$TOKEN" | python3 -c "
import sys, json
d = json.load(sys.stdin).get('data') or {}
rows = d.get('list') if isinstance(d, dict) else d
for r in rows or []:
    if r.get('code') == '$2':
        print(r['id']); break
"
}

echo "==> 安全域"
api_post /sdwan/security-domains '{"name":"生产安全域","code":"prod-zone","kind":"zero-trust","defaultAction":"deny","priority":10,"description":"生产业务默认拒绝"}'
api_post /sdwan/security-domains '{"name":"办公安全域","code":"office-zone","kind":"custom","defaultAction":"allow","priority":20,"description":"办公网络默认允许"}'
PROD_DOM=$(api_id_by_code "/sdwan/security-domains?page=1&pageSize=50" prod-zone)
OFFICE_DOM=$(api_id_by_code "/sdwan/security-domains?page=1&pageSize=50" office-zone)

echo "==> 访问策略（端口级 ACL / 域级 / ABAC）"
api_post /sdwan/policies "{\"name\":\"允许运维SSH\",\"kind\":\"acl\",\"networkIds\":\"$NET_ID\",\"srcCidr\":\"10.88.1.0/24\",\"dstCidr\":\"10.88.1.0/24\",\"protocol\":\"tcp\",\"ports\":\"22\",\"action\":\"allow\",\"priority\":10}"
api_post /sdwan/policies "{\"name\":\"允许业务HTTP\",\"kind\":\"acl\",\"networkIds\":\"$NET_ID\",\"srcCidr\":\"10.88.1.0/24\",\"dstCidr\":\"10.88.1.0/24\",\"protocol\":\"tcp\",\"ports\":\"80,443\",\"action\":\"allow\",\"priority\":20}"
if [ -n "${PROD_DOM:-}" ] && [ -n "${OFFICE_DOM:-}" ]; then
  api_post /sdwan/policies "{\"name\":\"生产域拒绝跨域\",\"kind\":\"domain\",\"networkIds\":\"$NET_ID\",\"srcDomain\":\"$PROD_DOM\",\"dstDomain\":\"$OFFICE_DOM\",\"action\":\"deny\",\"priority\":30}"
fi

# ABAC 条件里 tags 是键值对（map），用 python 生成合法 JSON
python3 - "$CTL_URL" "$TOKEN" "${NET_ID:-}" <<'PY'
import json, sys, urllib.request
base, tok, net = sys.argv[1], sys.argv[2], sys.argv[3]
body = {"name": "运维角色ABAC", "kind": "abac", "networkIds": net,
        "subject": json.dumps({"roles": ["ops"], "tags": {"env": "prod"}, "locations": ["sh"]}),
        "action": "allow", "priority": 40}
req = urllib.request.Request(base + "/api/v1/sdwan/policies", data=json.dumps(body).encode(),
                             headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"}, method="POST")
try:
    code = json.load(urllib.request.urlopen(req)).get("code")
    print("[ OK ] ABAC 策略" if code == 0 else "[SKIP] ABAC 策略")
except urllib.error.HTTPError as e:
    msg = json.loads(e.read() or b"{}").get("message", "")
    print("[SKIP] ABAC 策略: " + msg[:80])
PY

echo "==> 临时授权（有效期 2 小时）"
python3 - "$CTL_URL" "$TOKEN" <<'PY'
import datetime, json, sys, urllib.request
base, tok = sys.argv[1], sys.argv[2]
now = datetime.datetime.now(); later = now + datetime.timedelta(hours=2)
fmt = lambda d: d.strftime("%Y-%m-%dT%H:%M:%S+08:00")
body = {"name": "临时放通运维", "srcCidr": "10.88.1.0/24", "dstCidr": "10.88.1.0/24",
        "protocol": "tcp", "ports": "22", "reason": "紧急排障", "validFrom": fmt(now), "validTo": fmt(later)}
req = urllib.request.Request(base + "/api/v1/sdwan/temp-grants", data=json.dumps(body).encode(),
                             headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"}, method="POST")
try:
    code = json.load(urllib.request.urlopen(req)).get("code")
    print("[ OK ] 临时授权" if code == 0 else "[SKIP] 临时授权")
except urllib.error.HTTPError as e:
    msg = json.loads(e.read() or b"{}").get("message", "")
    print("[SKIP] 临时授权: " + msg[:80])
PY

echo "==> 多级控制器（区域 + 对等体）"
api_post /sdwan/regions '{"name":"华东区域","code":"east","level":1,"status":1,"publicUrl":"http://10.77.0.10:8090","controller":"controller-1"}'
EAST=$(api_id_by_code "/sdwan/regions?page=1&pageSize=50" east)
if [ -n "${EAST:-}" ]; then
  api_post /sdwan/regions "{\"name\":\"华东二级分控\",\"code\":\"east-l2\",\"level\":2,\"parentId\":\"$EAST\",\"status\":1,\"publicUrl\":\"http://10.77.0.20:8090\",\"controller\":\"controller-2\"}"
  api_post /sdwan/controller-peers "{\"regionId\":\"$EAST\",\"name\":\"上级控制中心\",\"url\":\"http://10.77.0.30:8090\",\"role\":\"parent\",\"status\":1,\"syncToken\":\"sync-token-demo-0123456789\"}"
fi

echo "==> 会话与审计记录（模拟节点 node2 上报）"
AT=$(docker exec sdwan-e2e-node2 sh -c 'python3 -c "import json;print(json.load(open(\"/opt/sdwan/state/state.json\"))[\"agentToken\"])"' 2>/dev/null)
if [ -z "${AT:-}" ]; then
  echo "[SKIP] node2 尚未领取凭据（请先完成审批与入网）"
else
  python3 - "$CTL_URL" "$AT" "$NET_ID" <<'PY'
import json, sys, urllib.request
base, at, net = sys.argv[1], sys.argv[2], sys.argv[3]
def call(path, body):
    req = urllib.request.Request(base + "/api/v1" + path, data=json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + at, "Content-Type": "application/json"}, method="POST")
    try:
        return json.load(urllib.request.urlopen(req))
    except urllib.error.HTTPError as e:
        return json.loads(e.read() or b"{}")
s = call("/agent/sessions", {"networkId": net, "ttlSec": 3600, "isolationOk": True})
if s.get("code") == 0:
    key = s["data"]["sessionKey"]
    call("/agent/sessions/renew", {"sessionKey": key, "ttlSec": 7200})
    print("[ OK ] 会话创建并续期")
else:
    print("[SKIP] 会话:", str(s.get("message"))[:80])
for i in range(3):
    r = call("/agent/data-records", {"networkId": net, "kind": "flow",
              "payload": json.dumps({"src": "10.88.0.3", "dst": "10.88.0.4", "dstPort": 80, "seq": i})})
    print("[ OK ] 数据记录" if r.get("code") == 0 else "[SKIP] 数据记录: " + str(r.get("message"))[:80])
PY
fi
echo "==> 流量采集任务与记录（按网络维度）"
python3 - "$CTL_URL" "$TOKEN" "${NET_ID:-}" <<'PY'
import json, sys, urllib.request, datetime
base, tok, net = sys.argv[1], sys.argv[2], sys.argv[3]
def call(path, body=None, method="GET"):
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(base + "/api/v1" + path, data=data,
                                 headers={"Authorization": "Bearer " + tok, "Content-Type": "application/json"}, method=method)
    try:
        return json.load(urllib.request.urlopen(req))
    except urllib.error.HTTPError as e:
        return json.loads(e.read() or b"{}")
existing = call("/sdwan/traffic/tasks?page=1&pageSize=10").get("data") or []
if existing:
    print("[SKIP] 流量采集任务：已存在 %d 个，跳过创建" % len(existing))
    tasks = existing
else:
    specs = [
        {"name": "分支出口流量采集", "networkId": net, "type": "conntrack", "interval": 60,
         "target": "wan0", "status": "running", "remark": "分支出口连接跟踪，按会话统计"},
        {"name": "核心隧道 NetFlow 统计", "networkId": net, "type": "netflow", "interval": 30,
         "target": "nebula0", "status": "stopped", "remark": "核心节点间隧道流量抽样"},
    ]
    tasks = []
    for sp in specs:
        r = call("/sdwan/traffic/tasks", sp, "POST")
        if r.get("code") == 0:
            print("[ OK ] 采集任务：" + sp["name"])
            tasks.append(r["data"])
        else:
            print("[SKIP] 采集任务 %s: %s" % (sp["name"], str(r.get("message"))[:80]))
    if not tasks:
        tasks = call("/sdwan/traffic/tasks?page=1&pageSize=10").get("data") or []
if tasks:
    now = datetime.datetime.now(datetime.timezone.utc)
    recs = []
    flows = [
        ("10.88.0.3", "10.88.0.4", "tcp", 51422, 443, 184320, 132, "https", 60),
        ("10.88.0.3", "10.88.0.2", "tcp", 40018, 22, 9216, 74, "ssh", 45),
        ("10.88.0.4", "10.88.0.2", "udp", 5353, 53, 2048, 16, "dns", 30),
    ]
    for i, (src, dst, proto, sp_, dp, by, pk, app, dur) in enumerate(flows):
        tid = str(tasks[i % len(tasks)]["id"])
        recs.append({"taskId": tid, "networkId": net, "src": src, "dst": dst, "protocol": proto,
                     "srcPort": sp_, "dstPort": dp, "bytes": by, "packets": pk, "app": app,
                     "startedAt": (now - datetime.timedelta(seconds=dur)).strftime("%Y-%m-%dT%H:%M:%SZ"),
                     "endedAt": now.strftime("%Y-%m-%dT%H:%M:%SZ")})
    r = call("/sdwan/traffic/records", {"records": recs}, "POST")
    print("[ OK ] 流量记录上报 %s 条" % r.get("data", {}).get("accepted", "?") if r.get("code") == 0 else "[SKIP] 流量记录: " + str(r.get("message"))[:80])
PY

echo "==> 设备仓储演示数据"
MODEL_COUNT=$(ctl_api GET "/sdwan/inventory/models" "$TOKEN" | python3 -c "import sys,json;print(len(json.load(sys.stdin).get('data') or []))" 2>/dev/null || echo 0)
if [ "${MODEL_COUNT:-0}" = "0" ]; then
  api_post /sdwan/inventory/models '{"code":"box-x86-8g","name":"分支终端 8G","vendor":"示例厂商","cpu":"4C","memoryGb":8,"storageGb":64,"ports":"2xGE","os":"Ubuntu 22.04"}'
fi
WH_COUNT=$(ctl_api GET "/sdwan/inventory/warehouses" "$TOKEN" | python3 -c "import sys,json;print(len(json.load(sys.stdin).get('data') or []))" 2>/dev/null || echo 0)
if [ "${WH_COUNT:-0}" = "0" ]; then
  api_post /sdwan/inventory/warehouses '{"code":"sh-main","name":"上海总仓","location":"上海张江","contact":"仓储管理员"}'
fi
MODEL_ID=$(ctl_api GET "/sdwan/inventory/models" "$TOKEN" | python3 -c "import sys,json;print((json.load(sys.stdin).get('data') or [{}])[0].get('id',''))" 2>/dev/null)
WH_ID=$(ctl_api GET "/sdwan/inventory/warehouses" "$TOKEN" | python3 -c "import sys,json;print((json.load(sys.stdin).get('data') or [{}])[0].get('id',''))" 2>/dev/null)
DEV_EXISTS=$(ctl_api GET "/sdwan/inventory/devices?keyword=demo-device-0001&page=1&pageSize=5" "$TOKEN" | python3 -c "import sys,json;print(len((json.load(sys.stdin).get('data') or {}).get('list') or []))" 2>/dev/null || echo 0)
if [ "${DEV_EXISTS:-0}" = "0" ] && [ -n "$MODEL_ID" ] && [ -n "$WH_ID" ]; then
  DEV=$(ctl_api POST /sdwan/inventory/devices "$TOKEN" "{\"deviceId\":\"demo-device-0001\",\"sn\":\"DEMO-SN-0001\",\"modelId\":\"$MODEL_ID\",\"warehouseId\":\"$WH_ID\",\"batchNo\":\"DEMO-B1\"}")
  DEV_ID=$(echo "$DEV" | jget "$DEV" "d['data']['id']" 2>/dev/null || echo "")
  if [ -n "${DEV_ID:-}" ]; then
    ctl_api POST "/sdwan/inventory/devices/$DEV_ID/action" "$TOKEN" '{"action":"outbound","project":"演示项目","customer":"演示客户"}' >/dev/null
    echo "[ OK ] 演示库存设备 demo-device-0001 已出库到「演示项目」"
  else
    echo "[SKIP] 演示库存设备: $DEV"
  fi
fi

echo "==> 完成。打开 http://<控制器地址>/ 登录后进入 SDWAN 菜单查看。"
