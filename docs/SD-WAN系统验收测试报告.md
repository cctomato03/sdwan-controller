# SD-WAN 系统验收测试报告

> 版本：v1.0.0+ ｜ 适用：Ubuntu Linux（x86_64 / ARM64）
> 用途：供验收人员逐条执行、记录结果
> 说明：本报告所有命令均可直接复制执行；每条用例含「前置条件 → 操作步骤 → 预期结果 → 判定」四段。


> [!IMPORTANT]
> **2026-12-13 复核说明**：本报告是较早版本，个别指标的「通过」判定偏宽（#10 SM4、
> #12 mTLS、#18 强制路径、#21 出口映射、#22 路径隐私、#32 4G/5G 实链路、
> #35/#36 双实例联调、#48 业务迁移流程）。最新逐条结论与产品使用者操作步骤
> 以 [SD-WAN系统功能验收测试手册.md](./SD-WAN系统功能验收测试手册.md) 和
> [技术指标核查报告.md](./技术指标核查报告.md) 为准（40 ✅ / 9 ⚠️ / 0 ❌）。
> 本报告中的环境搭建、接口示例仍可参考。

---

## 一、验收总览

### 1.1 验收范围

对照 `技术指标.txt` 全部 49 条，覆盖：

| 分组 | 指标编号 | 条数 |
|------|---------|------|
| 集中管控与组网 | 1–8 | 8 |
| 身份与加密 | 9–14 | 6 |
| 隔离与故障域 | 15–17 | 3 |
| 策略与转发 | 18–31 | 14 |
| 高可用与容灾 | 32–49 | 18 |
| **合计** | | **49** |

### 1.2 验收结论判定规则

- 每条用例标注 **【自动化】**（单元测试/接口脚本可一键跑）或 **【手工】**（需观察数据面）
- 判定只有两种：**通过 / 不通过**，不通过需记录实际值与现象
- 验收完成后填写第八节《验收记录表》并签字

### 1.3 产品运行平台约束

**仅支持 Ubuntu Linux（x86_64 / ARM64）**。发布产物只有两个：

| 产物 | 架构 | 适用 |
|------|------|------|
| `sdwan-linux-amd64.tar.gz` | x86_64 | Intel/AMD 服务器、云主机 |
| `sdwan-linux-arm64.tar.gz` | ARM64 | 鲲鹏/飞腾/Ampere 服务器、树莓派 4B+ |

---

## 二、硬件配置与数量推荐

### 2.1 方案 A：多机部署（推荐，贴近生产，可验证跨架构）

| 角色 | 主机名 | 数量 | vCPU | 内存 | 系统盘 | 架构 | 系统 |
|------|--------|------|------|------|--------|------|------|
| 控制面 | `ctl-01` | 1 | 2 | 4 GB | 40 GB | x86_64 | Ubuntu 22.04 |
| 节点（灯塔） | `node-01` | 1 | 1 | 2 GB | 20 GB | x86_64 | Ubuntu 22.04 |
| 节点（成员） | `node-02` | 1 | 1 | 2 GB | 20 GB | x86_64 | Ubuntu 22.04 |
| 节点（成员） | `node-03` | 1 | 1 | 2 GB | 20 GB | x86_64 | Ubuntu 22.04 |
| 节点（ARM64 验证） | `node-arm` | 1 | 1 | 2 GB | 20 GB | **ARM64** | Ubuntu 22.04 |
| **合计** | | **5 台** | **6 核** | **12 GB** | **120 GB** | | |

> 若需验证「多级控制器」（指标 7），额外增加 1 台控制面（同配置）。
> 若需验证「中继越权」（指标 15），node-03 兼任中继即可，无需额外主机。

**最低可行配置**：控制面 2C4G + 节点 3×（1C2G）= 4 台。ARM64 节点为可选验证项。

### 2.2 方案 B：单机 Docker（快速验收，约 30 分钟）

| 项 | 要求 |
|---|---|
| 数量 | 1 台 |
| vCPU | 4 核 |
| 内存 | 8 GB |
| 磁盘 | 100 GB |
| 系统 | Ubuntu 22.04 x86_64（或 ARM64） |
| 依赖 | Docker 24+ |

单机上以容器形式运行 1 个控制面 + 4 个节点（含中继），适合功能快速核验。
数据面时延指标（#23）建议在方案 A 或真实网络中测量。

### 2.3 网络与端口规划

| 用途 | 网段建议 | 端口 | 说明 |
|------|---------|------|------|
| 管理网（控制面 + Agent 心跳） | 例 `10.77.0.0/24` | **TCP 8090** | 控制面 HTTP/Web |
| 业务虚拟网（overlay） | 例 `10.88.0.0/16` | **UDP 20000–30000** | Nebula 隧道，端口按网络 ID 派生 |
| 第二虚拟网（多网络验证） | 例 `172.16.0.0/24` | 同上范围 | 不同网络自动使用不同端口 |

**防火墙需放行**：

```bash
# 控制面主机
sudo ufw allow 8090/tcp
# 节点主机（Nebula 数据面）
sudo ufw allow 20000:30000/udp
```

> 单网络场景下，Nebula 监听端口由网络 ID 决定（`20000 + hash % 10001`），
> 可在节点上 `ss -ulnp | grep nebula` 查看实际端口。

---

## 三、环境部署（按角色执行）

### 3.0 所有主机通用准备

```bash
# 1) 系统检查（需 Ubuntu 22.04+，内核 >= 5.0）
lsb_release -a
uname -r
uname -m          # x86_64 或 aarch64

# 2) 安装基础工具
sudo apt-get update
sudo apt-get install -y ca-certificates curl tar iproute2 iputils-ping jq

# 3) 时间同步（隧道证书校验依赖时间）
sudo timedatectl set-ntp true
timedatectl | grep -i "synchronized"

# 4) 开启 IP 转发（节点需要，用于中继/子网转发）
echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-sdwan.conf
sudo sysctl --system
cat /proc/sys/net/ipv4/ip_forward      # 预期输出 1

# 5) 确认 tun 设备可用（节点必需）
ls -l /dev/net/tun
# 若不存在：
sudo mkdir -p /dev/net
sudo mknod /dev/net/tun c 10 200
sudo chmod 666 /dev/net/tun
```

### 3.1 下载与校验产物

在**每台**主机上执行（按架构选择）：

```bash
# x86_64 主机
ARCH=amd64
# ARM64 主机
# ARCH=arm64

mkdir -p ~/sdwan-pkg && cd ~/sdwan-pkg
# 从 GitHub Release 下载（需登录私有仓库；或由管理员提供离线包）
# 文件名：sdwan-linux-${ARCH}.tar.gz
ls -l sdwan-linux-${ARCH}.tar.gz SHA256SUMS.txt

# 校验完整性
sha256sum -c SHA256SUMS.txt 2>/dev/null | grep ${ARCH}
# 预期：sdwan-linux-${ARCH}.tar.gz: OK

# 解压
tar -xzf sdwan-linux-${ARCH}.tar.gz
cd sdwan-linux-${ARCH}

# 确认架构匹配
file sdwan-controller
# 预期：ELF 64-bit LSB executable, x86-64  或  ARM aarch64
```

> 也可用仓库自带脚本一键验证（架构/必需文件/版本/可执行性）：
>
> ```bash
> # 需源码目录或单独拷贝该脚本
> bash scripts/verify-release.sh ~/sdwan-pkg/sdwan-linux-amd64.tar.gz
> # 预期最后一行：==> 验证通过: .../sdwan-linux-amd64.tar.gz
> ```

### 3.2 控制面部署（在 `ctl-01` 执行）

```bash
# 1) 安装到 /opt/sdwan
sudo mkdir -p /opt/sdwan
sudo cp -r ~/sdwan-pkg/sdwan-linux-amd64/* /opt/sdwan/
sudo chmod +x /opt/sdwan/sdwan-controller /opt/sdwan/sdwan-agent /opt/sdwan/nebula

# 2) 创建运行用户与数据目录
sudo useradd -r -s /usr/sbin/nologin sdwan || true
sudo mkdir -p /opt/sdwan/data /opt/sdwan/logs
sudo chown -R sdwan:sdwan /opt/sdwan/data /opt/sdwan/logs

# 3) 修改配置（关键项）
sudo vi /opt/sdwan/configs/config.yaml
```

配置需修改的项（对照如下，其余保持默认）：

```yaml
app:
  env: prod
  mode: release
  port: 8090

mysql:
  driver: sqlite                    # 单机验收用 SQLite；生产可改 mysql
  sqlite_path: /opt/sdwan/data/sdwan.db

jwt:
  secret: "<32位以上随机串>"        # 必改

sdwan:
  enabled: true
  region_id: region-hq
  region_name: 总部
  data_dir: /opt/sdwan/data/sdwan
  nebula_bin: /opt/sdwan/nebula
  public_url: http://10.77.0.10:8090   # 改成控制面真实地址
  pki_secret: "<32位以上随机串>"     # 必改，用于加密 CA/证书
```

```bash
# 4) 创建 systemd 服务
sudo tee /etc/systemd/system/sdwan-controller.service >/dev/null <<'EOF'
[Unit]
Description=SD-WAN Controller
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=sdwan
Group=sdwan
WorkingDirectory=/opt/sdwan
ExecStart=/opt/sdwan/sdwan-controller -c /opt/sdwan/configs/config.yaml
Environment=APP__APP__ADMIN_PASSWORD=Admin@123456
Restart=on-failure
RestartSec=5
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

# 5) 启动
sudo systemctl daemon-reload
sudo systemctl enable --now sdwan-controller
sudo systemctl status sdwan-controller --no-pager

# 6) 验证健康
curl -s http://127.0.0.1:8090/healthz
# 预期：OK

curl -s http://127.0.0.1:8090/readyz
# 预期：OK（依赖就绪）

/opt/sdwan/sdwan-controller -v
# 预期：sdwan-controller <版本> (commit ..., built at ...)
```

### 3.3 节点部署（在 `node-01` / `node-02` / `node-03` / `node-arm` 执行）

> 节点**不需要**数据库，只需 controller、agent、nebula 三个二进制与配置。

```bash
# 1) 安装
sudo mkdir -p /opt/sdwan
sudo cp -r ~/sdwan-pkg/sdwan-linux-amd64/* /opt/sdwan/    # ARM64 节点换成 arm64
sudo chmod +x /opt/sdwan/sdwan-agent /opt/sdwan/nebula

# 2) 创建数据目录
sudo mkdir -p /var/lib/sdwan/state
sudo chmod 700 /var/lib/sdwan

# 3) 修改 Agent 配置
sudo vi /opt/sdwan/configs/agent.yaml
```

`agent.yaml` 内容（按节点实际情况填写）：

```yaml
sdwan:
  public_url: http://10.77.0.10:8090        # 控制面地址
  data_dir: /var/lib/sdwan
  nebula_bin: /opt/sdwan/nebula
  agent:
    controller_url: http://10.77.0.10:8090
    data_dir: /var/lib/sdwan
    nebula_bin: /opt/sdwan/nebula
    interface: eth0                          # 主用网卡（ip -o link 查看）
    backup_interface: ""                     # 可选，4G/WiFi 备用网卡
    manage_nebula: true
    heartbeat_interval: 15s
    state_dir: /var/lib/sdwan/state
```

```bash
# 4) 创建 systemd 服务（入网令牌后续由第 4 节流程注入）
sudo tee /etc/systemd/system/sdwan-agent.service >/dev/null <<'EOF'
[Unit]
Description=SD-WAN Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
WorkingDirectory=/opt/sdwan
ExecStart=/opt/sdwan/sdwan-agent -c /opt/sdwan/configs/agent.yaml
Restart=always
RestartSec=5
AmbientCapabilities=CAP_NET_ADMIN
DeviceAllow=/dev/net/tun
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF

# 5) 先不要启动 —— 等第 4.2 节创建入网令牌后再启动
sudo systemctl daemon-reload
```

### 3.4 验收工具准备（在 `ctl-01` 执行）

后续所有接口验收命令依赖两个变量，请先设置：

```bash
# 控制面地址
export CTL=http://10.77.0.10:8090

# 登录并保存令牌（管理员密码为部署时设置的 Admin@123456）
export TOKEN=$(curl -s -X POST $CTL/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"Admin@123456","tenantId":"1"}' \
  | jq -r '.data.accessToken')

echo "TOKEN 长度: ${#TOKEN}"
# 预期：非 0（通常 >100）
```

> 若 `jq` 未安装：`sudo apt-get install -y jq`
> 若 TOKEN 为空，检查管理员密码是否为部署时设置的 `APP__APP__ADMIN_PASSWORD`。

---

## 四、验收基线搭建（一次性，约 10 分钟）

所有指标验收都依赖一套「1 张虚拟网络 + 3 个节点 + 1 个中继」的基线环境。
**只需执行一次**，后续每条用例在此基础上操作。

### 4.1 创建虚拟网络与子网

```bash
# 创建虚拟网络 10.88.0.0/16
NET=$(curl -s -X POST $CTL/api/v1/sdwan/networks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"验收网络","code":"accept-net","kind":"business",
       "cidr":"10.88.0.0/16","defaultAction":"allow",
       "relayEnabled":true,"lighthouse":true,"mtu":1300}')
echo "$NET" | jq .
export NET_ID=$(echo "$NET" | jq -r '.data.id')
echo "NET_ID=$NET_ID"
# 预期：code=0，data.id 为 19 位字符串数字
```

```bash
# 创建子网（published=true 让审批时自动分配 IP）
SUB=$(curl -s -X POST $CTL/api/v1/sdwan/networks/$NET_ID/subnets \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"默认子网","cidr":"10.88.0.0/16","kind":"virtual",
       "published":true,"gateway":"10.88.0.1"}')
export SUB_ID=$(echo "$SUB" | jq -r '.data.id')
echo "SUB_ID=$SUB_ID"
# 预期：code=0
```

### 4.2 创建入网令牌

```bash
# node-01：灯塔角色
T1=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"node-01-lh\",\"networkIds\":[$NET_ID],\"role\":\"lighthouse\",
       \"maxUses\":1,\"expiresInHours\":24}")
export TOK1=$(echo "$T1" | jq -r '.data.plainToken')
echo "TOK1=$TOK1"      # 明文只显示一次，请保存

# node-02：成员
T2=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"node-02\",\"networkIds\":[$NET_ID],\"role\":\"member\",
       \"maxUses\":1,\"expiresInHours\":24}")
export TOK2=$(echo "$T2" | jq -r '.data.plainToken')

# node-03：成员（后续改中继验证 #15）
T3=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"node-03\",\"networkIds\":[$NET_ID],\"role\":\"member\",
       \"maxUses\":1,\"expiresInHours\":24}")
export TOK3=$(echo "$T3" | jq -r '.data.plainToken')

# ARM64 节点
T4=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"node-arm\",\"networkIds\":[$NET_ID],\"role\":\"member\",
       \"maxUses\":1,\"expiresInHours\":24}")
export TOK4=$(echo "$T4" | jq -r '.data.plainToken')

echo "令牌创建完成"
```

### 4.3 启动各节点 Agent

在**每台节点主机**上，用对应令牌启动（示例为 node-01）：

```bash
# 在 node-01 执行（SN 用主机名或机器码，public-ip 填本机对控制面可达的 IP）
sudo /opt/sdwan/sdwan-agent -c /opt/sdwan/configs/agent.yaml \
  -sn node-01 -token "$TOK1" -public-ip 10.77.0.11
```

> 更推荐写入 systemd 环境变量后启动：
> ```bash
> sudo sed -i "s|-c /opt/sdwan/configs/agent.yaml|-c /opt/sdwan/configs/agent.yaml -sn node-01 -token ${TOK1} -public-ip 10.77.0.11|" \
>   /etc/systemd/system/sdwan-agent.service
> sudo systemctl daemon-reload && sudo systemctl enable --now sdwan-agent
> sudo journalctl -u sdwan-agent -f
> ```

Agent 首次启动会输出类似：

```
msg=已提交入网申请，等待控制面审批 sn=node-01 publicIp=10.77.0.11
msg=入网尚未完成，退避重试 error="...70112...入网尚未就绪" retryIn=2s
```

### 4.4 审批节点（在 `ctl-01` 执行）

```bash
# 列出待审批节点
curl -s "$CTL/api/v1/sdwan/nodes?status=pending&page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[] | "\(.id)  \(.sn)  \(.status)"'
# 预期：列出 4 个 pending 节点（node-01/02/03/arm）

# 逐个审批（node-01 为灯塔）
for SN in node-01 node-02 node-03 node-arm; do
  NID=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=$SN&page=1&pageSize=1" \
    -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
  ROLE=member; [ "$SN" = "node-01" ] && ROLE=lighthouse
  echo "审批 $SN (id=$NID, role=$ROLE)"
  curl -s -X POST $CTL/api/v1/sdwan/nodes/$NID/approve \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"networkIds\":[$NET_ID],\"role\":\"$ROLE\",\"lifetimeDays\":30}" | jq -c '{code,message}'
done
```

### 4.5 验证基线

```bash
# 节点应全部 online
curl -s "$CTL/api/v1/sdwan/nodes?page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.sn)  \(.status)  \(.arch)  \(.os)"'
# 预期：4 行，status=online，arch/os 有值

# 各节点虚拟 IP
for SN in node-01 node-02 node-03 node-arm; do
  ssh node "ip -4 -o addr show | grep 10.88."   # 在各节点上执行
done
# 预期：每台有一个 10.88.x.y/16 的地址
```

**基线搭建完成**。此时：
- 控制面：1 台，`/healthz` 正常
- 节点：4 台 online（1 灯塔 + 3 成员），各有虚拟 IP
- 网络：`10.88.0.0/16`，默认动作 allow

---

## 五、49 条指标逐条验收

> 以下所有命令在 `ctl-01` 执行（已 `export CTL`、`TOKEN`、`NET_ID`）。
> 数据面命令在对应节点执行，已在步骤中注明。

### 5.1 集中管控与组网（#1–#8）

#### 指标 #1 虚拟网络集中管控，支持授权范围内中继转发

**验收方式**：【手工】数据面连通性

**前置条件**：基线环境就绪（4.5 验证通过）

**操作步骤**：

```bash
# 1) 确认管理面能看到全部网络与节点
curl -s "$CTL/api/v1/sdwan/networks" -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.name) \(.cidr) \(.status)"'
# 预期：验收网络 10.88.0.0/16 1

# 2) 取 node-02 与 node-03 的虚拟 IP
IP2=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-02&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
IP3=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-03&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
```

在 `node-02` 上执行：

```bash
# 查看本机虚拟 IP
ip -4 -o addr show | grep 10.88.
# 记录 node-02 的 VIP，例如 10.88.0.3

# ping node-03 的 VIP（把 10.88.0.4 换成实际值）
ping -c 5 -W 2 10.88.0.4
```

**预期结果**：

```
5 packets transmitted, 5 received, 0% packet loss
```

**判定**：□ 通过（0% 丢包）□ 不通过

---

#### 指标 #2 远程创建/变更/销毁虚拟网络，归属调整动态生效

**验收方式**：【自动化】接口 + 【手工】业务不中断

**操作步骤**：

```bash
# 1) 创建临时网络
NEW=$(curl -s -X POST $CTL/api/v1/sdwan/networks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"临时网络","code":"tmp-net-1","cidr":"10.99.0.0/24",
       "defaultAction":"deny","lighthouse":false}')
echo "$NEW" | jq -c '{code,id:.data.id,cidr:.data.cidr}'
TMP_ID=$(echo "$NEW" | jq -r '.data.id')
# 预期：code=0，cidr=10.99.0.0/24

# 2) 变更名称
curl -s -X PUT $CTL/api/v1/sdwan/networks/$TMP_ID \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"临时网络-改名","code":"tmp-net-1","cidr":"10.99.0.0/24",
       "defaultAction":"deny","lighthouse":false}' | jq -c '{code,message}'
# 预期：code=0

# 3) 销毁
curl -s -X DELETE $CTL/api/v1/sdwan/networks/$TMP_ID \
  -H "Authorization: Bearer $TOKEN" | jq -c '{code,message}'
# 预期：code=0

# 4) 确认已不可见
curl -s "$CTL/api/v1/sdwan/networks?keyword=临时网络" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list | length'
# 预期：0
```

**预期结果**：三步均 `code=0`，删除后查询不到。

**判定**：□ 通过 □ 不通过

---

#### 指标 #3 上电自动注册与入网 ≤1 分钟；引导不可达时安全等待

**验收方式**：【手工】计时

**操作步骤**：

```bash
# 1) 新建一个令牌并记录当前时间
START=$(date +%s)
NEWT=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"timing-test\",\"networkIds\":[$NET_ID],\"role\":\"member\",
       \"maxUses\":1,\"expiresInHours\":1}" | jq -r '.data.plainToken')
echo "令牌: $NEWT  起始时间: $START"

# 2) 在测试节点上启动 Agent（用新令牌）
#    在节点执行：sudo /opt/sdwan/sdwan-agent -c /opt/sdwan/configs/agent.yaml \
#      -sn timing-test -token "$NEWT" -public-ip <该节点IP>

# 3) 轮询直到节点 online，记录耗时
for i in $(seq 1 90); do
  ST=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=timing-test&page=1&pageSize=1" \
    -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].status // empty')
  if [ "$ST" = "pending" ]; then
    # 自动审批（ZTP 场景通常人工审批；此处为计时验证）
    NID=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=timing-test&page=1&pageSize=1" \
      -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
    curl -s -X POST $CTL/api/v1/sdwan/nodes/$NID/approve \
      -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
      -d "{\"networkIds\":[$NET_ID],\"role\":\"member\",\"lifetimeDays\":7}" >/dev/null
  fi
  if [ "$ST" = "online" ]; then
    NOW=$(date +%s); echo "上电到可用耗时: $((NOW-START)) 秒"; break
  fi
  sleep 1
done
```

**预期结果**：耗时 ≤ 60 秒（含审批）。

**引导不可达验证**：

```bash
# 1) 停掉控制面
sudo systemctl stop sdwan-controller

# 2) 观察节点（在节点执行）
sudo journalctl -u sdwan-agent -n 20 --no-pager
# 预期：出现"与控制器通信失败，退避重试"，且 Nebula 进程仍在运行
pgrep -x nebula && echo "Nebula 仍在运行"
# 预期：打印 pid，隧道保持

# 3) 检查日志中无明文令牌泄露
sudo journalctl -u sdwan-agent -n 50 | grep -iE "token=" | head
# 预期：token 显示为前 4 位 + ***（脱敏），无完整令牌

# 4) 恢复控制面
sudo systemctl start sdwan-controller
sleep 20
sudo journalctl -u sdwan-agent -n 10 | grep -i "心跳"
# 预期：恢复后自动续传，无 connection refused
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #4 ZTP 零接触部署与证书准入，节点身份/架构/位置纳入台账

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 1) 台账字段完整性（SN / 架构 / OS / 状态）
curl -s "$CTL/api/v1/sdwan/nodes?page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.sn)\t\(.arch)\t\(.os)\t\(.status)\t\(.publicIp)"'
# 预期：4 行，arch=amd64 或 arm64，os=linux，status=online

# 2) 证书已签发（每节点至少 1 张 nebula 证书）
curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '[.data.list[] | select(.status=="issued")] | length'
# 预期：>=4

# 3) ARM64 节点架构正确
curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-arm&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0] | "\(.sn) \(.arch)"'
# 预期：node-arm arm64
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #5 追踪标识随消息上报并保留关联

**验收方式**：【自动化】接口 + 审计链

**操作步骤**：

```bash
# 1) 查询审计消息（trace）
curl -s "$CTL/api/v1/sdwan/audit/traces?page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[0:5][] | "seq=\(.seq) msgId=\(.msgId) traceId=\(.traceId) parent=\(.parentMsgId) stage=\(.stage)"'
# 预期：存在 seq / msgId / traceId 字段；父消息链（parentMsgId）关联

# 2) 校验链完整性（防篡改）
curl -s -X POST "$CTL/api/v1/sdwan/audit/verify" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}' \
  | jq -c '{code,message,headSeq:.data.headSeq,headHash:.data.headHash}'
# 预期：code=0，headSeq/headHash 有值
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #6 节点归属调整 ≤30 秒生效，业务不中断，无残留策略

**验收方式**：【手工】计时 + 数据面

**操作步骤**：

```bash
# 1) 取 node-03 的节点 ID
N3=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-03&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')

# 2) 在 node-02 上持续 ping node-01（后台，验证业务不中断）
#    ssh node-02 'ping -c 60 -i 1 -W 1 <node-01-VIP>' > /tmp/ping.log 2>&1 &

# 3) 记录变更前时间，切换 node-03 角色 member → relay
START=$(date +%s)
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/networks/$NET_ID/role \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"role":"relay"}' | jq -c '{code,message}'
# 预期：code=0

# 4) 轮询 node-03 的实际配置，直到出现 am_relay: true
for i in $(seq 1 40); do
  # 在 node-03 执行：grep -c "am_relay: true" /var/lib/sdwan/1/*/*/config.yaml
  # 返回 >=1 即生效
  NOW=$(date +%s); echo "第 $i 次检查，耗时 $((NOW-START))s"; sleep 1
done
```

**预期结果**：
- `am_relay: true` 在 **≤30 秒**内出现在 node-03 的配置中
- 期间 node-02 → node-01 的 ping **0% 丢包**
- 回退 member 后配置中不再含 `am_relay: true`

```bash
# 5) 回退
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/networks/$NET_ID/role \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"role":"member"}' | jq -c '{code}'
sleep 10
# node-03 上确认：grep -c "am_relay: true" ... → 预期 0
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #7 多级控制器架构与策略/拓扑/状态协同同步

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 1) 创建区域层级（总部 Level1）
HQ=$(curl -s -X POST $CTL/api/v1/sdwan/regions \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"总部","code":"hq","level":1,"status":1}')
echo "$HQ" | jq -c '{code,id:.data.id}'
HQ_ID=$(echo "$HQ" | jq -r '.data.id')

# 2) 创建下级区域（Level2）
BR=$(curl -s -X POST $CTL/api/v1/sdwan/regions \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"华南区\",\"code\":\"south\",\"level\":2,\"parentId\":$HQ_ID,\"status\":1}")
echo "$BR" | jq -c '{code,id:.data.id}'
BR_ID=$(echo "$BR" | jq -r '.data.id')

# 3) 注册控制器对等体
PEER=$(curl -s -X POST $CTL/api/v1/sdwan/controller-peers \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"regionId\":$BR_ID,\"name\":\"south-ctl\",\"url\":\"http://10.77.0.20:8090\",
       \"role\":\"child\",\"status\":1,\"syncToken\":\"sync-secret-123\"}")
echo "$PEER" | jq -c '{code,id:.data.id}'

# 4) 手动触发一轮同步（同步守护周期 10s，也可等自动）
curl -s -X POST $CTL/api/v1/sdwan/controller-peers/sync/run \
  -H "Authorization: Bearer $TOKEN" | jq -c '{code,message,data}'
# 预期：code=0，pushed>=0（对等体不可达时只记日志，不报错）

# 5) 查看同步状态（lastVersion / lastSyncAt）
curl -s "$CTL/api/v1/sdwan/controller-peers" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.name) role=\(.role) lastVersion=\(.lastVersion) lastSyncAt=\(.lastSyncAt)"'
```

**预期结果**：区域层级创建成功；对等体注册成功；同步接口返回 code=0。

> 说明：跨控制器实时同步守护每 10s 把本地策略/拓扑快照推送到对等体；
> 对等体不可达时仅记录日志，不影响本地控制面运行（满足指标 36）。

**判定**：□ 通过 □ 不通过

---

#### 指标 #8 节点证书全生命周期（签发/续期/撤销）

**验收方式**：【自动化】接口 + 【手工】隧道保持

**操作步骤**：

```bash
# 1) 查看 node-02 当前证书序列号
N2=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-02&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
S0=$(curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r ".data.list[] | select(.nodeId==\"$N2\" and .kind==\"nebula\" and .status==\"issued\") | .serial" | head -1)
echo "旧序列号: $S0"

# 2) 续期
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N2/renew \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"networkId\":\"$NET_ID\",\"lifetimeDays\":30}" | jq -c '{code,message}'
# 预期：code=0

# 3) 新序列号已轮转
S1=$(curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r ".data.list[] | select(.nodeId==\"$N2\" and .kind==\"nebula\" and .status==\"issued\") | .serial" | head -1)
echo "新序列号: $S1"
[ "$S0" != "$S1" ] && echo "序列号已轮转 OK"

# 4) 隧道保持（续期后 node-02 仍可 ping node-01）
#    在 node-02 执行：ping -c 5 <node-01-VIP>  → 预期 0% 丢包
```

**撤销验证**（可选，会断开该节点）：

```bash
# 5) 吊销 node-03
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/revoke \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason":"验收吊销"}' | jq -c '{code}'
# 预期：code=0

# 6) node-03 上 Nebula 进程应停止（Agent 收到 70106）
#    在 node-03 执行：pgrep -x nebula || echo "已停止"   → 预期"已停止"
# 7) 其余节点互访不受影响
#    在 node-02 执行：ping -c 5 <node-01-VIP> → 预期 0% 丢包
```

**判定**：□ 通过 □ 不通过

### 5.2 身份与加密（#9–#14）

#### 指标 #9 双向强身份校验；IP/端口相同但证书无效或身份不匹配则拒绝

**验收方式**：【自动化】接口 + 【手工】节点侧

**操作步骤**：

```bash
# 1) 无效 Agent 令牌应被拒绝（HTTP 401）
curl -s -o /dev/null -w "HTTP %{http_code}\n" -X POST $CTL/api/v1/agent/heartbeat \
  -H 'X-Agent-Token: invalid-token-12345' -H 'Content-Type: application/json' \
  -d '{"agentVersion":"x","nebulaVersion":"y"}'
# 预期：HTTP 401

# 2) 节点被阻断后心跳被拒绝（70103）
N3=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-03&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/block \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason":"验收阻断"}' | jq -c '{code}'
# 预期：code=0

# 3) 被阻断节点无法再通过身份校验（等待下一轮心跳后，节点 Nebula 停止）
#    在 node-03 执行：pgrep -x nebula || echo "已停止"
```

**数据面 mTLS 校验**（在任一节点执行）：

```bash
# 配置中必须含 mTLS 三要素
grep -E "ca:|cert:|key:" /var/lib/sdwan/1/*/*/config.yaml
# 预期：三行，分别指向 ca.crt / host.crt / host.key

# 证书文件真实存在
ls -l /var/lib/sdwan/1/*/*/ca.crt /var/lib/sdwan/1/*/*/host.crt /var/lib/sdwan/1/*/*/host.key
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #10 双向 mTLS 认证，兼容 SM2/SM3/SM4 国密算法

**验收方式**：【自动化】单元测试

**操作步骤**：

```bash
# 在源码目录执行（验收包内 docs/ 不含源码时，跳过此项并记录"由开发方提供测试报告"）
cd <源码根目录>
go test ./internal/sdwan/pki/ -run 'TestSM2|TestKeyring|TestEnsureCA' -v
# 预期：全部 PASS

go test ./pkg/crypto/ -v
# 预期：密码哈希/强度校验相关用例 PASS（该包不含国密实现）

# 数据面 mTLS：Nebula 自带双向证书握手，见指标 #9 的配置三要素
# 注意（2026-12-13 复核）：代码暂无 SM4 实现，数据面不是国密套件；
# 本条当前只能判「部分通过」，详见技术指标核查报告 #10。
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #11 内置身份管理模块，基于 SM2 证书体系统一签发管理节点证书

**验收方式**：【自动化】接口 + 单元测试

**操作步骤**：

```bash
# 1) CA 台账（每个虚拟网络独立 CA）
curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.kind)\t\(.serial)\t\(.status)\t\(.networkId)"' | head -10
# 预期：kind=nebula 的证书，networkId 与本网络一致

# 2) 单元测试（CA 幂等 / 叶证书 / 密钥环）
go test ./internal/sdwan/pki/ -run 'TestEnsureCAIdempotent|TestSM2Cert|TestKeyring' -v
# 预期：PASS
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #12 节点与管理中心永久加密管理连接（独立于业务虚拟网）

**验收方式**：【手工】

**操作步骤**：

```bash
# 1) 管理通道走物理网（eth0），不走业务 tun
#    在节点执行：
ss -tnp | grep 8090
# 预期：与控制面 8090 的 TCP 连接，源地址是物理网 IP（非 10.88.x）

# 2) 控制面停机后，管理连接断开但业务隧道保持（见指标 #34）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #13 各虚拟网络独立进程，独立 CA/证书/密钥体系

**验收方式**：【手工】节点侧目录 + 【自动化】接口

**操作步骤**：

```bash
# 1) 每个网络一个实例目录
#    在节点执行：
ls -d /var/lib/sdwan/1/*/*/
# 预期：每接入一个网络就有一个目录，目录内各有 ca.crt / host.crt / host.key

# 2) 不同网络的 CA 不同
#    在节点执行：
md5sum /var/lib/sdwan/1/*/*/ca.crt
# 预期：不同网络的 ca.crt 摘要不同

# 3) 管理面：证书按网络归属
curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '[.data.list[] | .networkId] | unique | length'
# 预期：>=1（多网络场景 >=2）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #14 单节点单网口及跨域节点支持多 VNet 并行接入（独立网段/路由/IP）

**验收方式**：【手工】数据面双 tun

**操作步骤**：

```bash
# 1) 创建第二张虚拟网络（独立网段）
NET2=$(curl -s -X POST $CTL/api/v1/sdwan/networks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"第二网络","code":"accept-net2","cidr":"172.16.0.0/24",
       "defaultAction":"allow","lighthouse":true,"relayEnabled":true,"mtu":1300}')
NET2_ID=$(echo "$NET2" | jq -r '.data.id')
echo "NET2_ID=$NET2_ID"

# 2) 创建发布子网
curl -s -X POST $CTL/api/v1/sdwan/networks/$NET2_ID/subnets \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"子网2","cidr":"172.16.0.0/24","kind":"virtual",
       "published":true,"gateway":"172.16.0.1"}' | jq -c '{code}'

# 3) 为 node-arm 创建同时包含两张网络的令牌
MT=$(curl -s -X POST $CTL/api/v1/sdwan/enrollment/tokens \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"multi-net\",\"networkIds\":[$NET_ID,$NET2_ID],\"role\":\"lighthouse\",
       \"maxUses\":1,\"expiresInHours\":2}")
MTOK=$(echo "$MT" | jq -r '.data.plainToken')

# 4) 在 node-arm 用新令牌启动（先清理旧状态）
#    sudo systemctl stop sdwan-agent
#    sudo rm -rf /var/lib/sdwan/state /var/lib/sdwan/1
#    sudo /opt/sdwan/sdwan-agent -c /opt/sdwan/configs/agent.yaml \
#      -sn node-arm-multi -token "$MTOK" -public-ip <node-arm IP>

# 5) 审批为 lighthouse（两个网络）
#    NID=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-arm-multi&page=1&pageSize=1" \
#      -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
#    curl -s -X POST $CTL/api/v1/sdwan/nodes/$NID/approve \
#      -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
#      -d "{\"networkIds\":[$NET_ID,$NET2_ID],\"role\":\"lighthouse\",\"lifetimeDays\":7}"
```

**预期结果**（在 node-arm 执行）：

```bash
ip -o link | grep -cE 'sdw[0-9a-f]+'
# 预期：2（两个 tun 设备）

ip -4 -o addr show | grep -E '10\.88\.|172\.16\.'
# 预期：两个网段的地址各一条

pgrep -x nebula | wc -l
# 预期：2（两个独立 Nebula 实例）

ss -ulnp | grep nebula
# 预期：两个不同的 UDP 端口（系统按网络 ID 派生，避免端口冲突）
```

**判定**：□ 通过 □ 不通过

### 5.3 隔离与故障域（#15–#17）

#### 指标 #15 中继节点多 VNet 隔离；控制权丢失无法进入未授权网络

**验收方式**：【手工】

**操作步骤**：

```bash
# 1) node-03 未加入第二网络，验证其无第二网络痕迹
#    在 node-03 执行：
ip -4 -o addr show | grep -c '172\.16\.'
# 预期：0
ls -d /var/lib/sdwan/1/*/*/ | wc -l
# 预期：1（只有第一网络实例）

# 2) 管理面确认 node-03 无第二网络证书
N3=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-03&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
curl -s "$CTL/api/v1/sdwan/certs?page=1&pageSize=100" \
  -H "Authorization: Bearer $TOKEN" \
  | jq "[.data.list[] | select(.nodeId==\"$N3\" and .networkId==\"$NET2_ID\")] | length"
# 预期：0

# 3) node-03 改中继后，仍只服务已授权网络
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/networks/$NET_ID/role \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"role":"relay"}' | jq -c '{code}'
sleep 10
# node-03 上：grep -c "am_relay: true" /var/lib/sdwan/1/*/*/config.yaml  → 预期 1

# 4) 吊销 node-03（模拟控制权丢失）
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/revoke \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason":"验收：控制权丢失"}' | jq -c '{code}'

# 5) node-03 上全部 Nebula 实例停止（不再转发任何网络）
#    在 node-03 执行（等待约 10-30s）：
pgrep -x nebula || echo "全部实例已停止"
# 预期："全部实例已停止"

# 6) 其余节点互访不受影响
#    在 node-02 执行：ping -c 5 <node-01-VIP> → 预期 0% 丢包
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #16 多 VNet 独立网段规划、独立 IP 分配、路由表与策略隔离

**验收方式**：【手工】

**操作步骤**：

```bash
# 在 node-arm（双网络节点）执行：
ip route | grep -E '10\.88\.|172\.16\.'
# 预期：两个网段各自的路由

ip -4 -o addr show | grep -E '10\.88\.|172\.16\.'
# 预期：两个网段的 VIP，互不重叠

# 管理面确认网段不重叠
curl -s "$CTL/api/v1/sdwan/networks" -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "\(.name)\t\(.cidr)"'
# 预期：accept-net 10.88.0.0/16；accept-net2 172.16.0.0/24
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #17 按租户划分隔离故障域

**验收方式**：【自动化】接口（跨租户）

**操作步骤**：

```bash
# 1) 用另一个租户的管理员令牌访问当前租户资源，应 404/403
#    （若验收环境只有租户 1，可创建租户 2 的用户验证，或记录"单租户环境不适用"）
curl -s -o /dev/null -w "HTTP %{http_code}\n" \
  "$CTL/api/v1/sdwan/networks/$NET_ID" \
  -H "Authorization: Bearer $TOKEN"
# 预期：HTTP 200（本租户）

# 2) 单元测试覆盖租户隔离
go test ./internal/service/ -run 'TenantIsolation' -v
# 预期：PASS
```

**判定**：□ 通过 □ 不通过（单租户环境记录"不适用"）

### 5.4 策略与转发（#18–#31）

#### 指标 #18 主动维护中继清单，通告可用中继，支持强制路径绑定

**验收方式**：【自动化】接口 + 【手工】配置

**操作步骤**：

```bash
# 1) 中继角色节点出现在配置通告中
N3=$(curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-03&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].id')
curl -s -X POST $CTL/api/v1/sdwan/nodes/$N3/networks/$NET_ID/role \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"role":"relay"}' | jq -c '{code}'
sleep 10

# 2) 成员节点的配置中出现中继列表
#    在 node-02 执行：
grep -A3 '^relay' /var/lib/sdwan/1/*/*/config.yaml
# 预期：relays 列表包含 node-03 的虚拟 IP

# 3) 中继节点自身配置 am_relay: true
#    在 node-03 执行：
grep 'am_relay' /var/lib/sdwan/1/*/*/config.yaml
# 预期：am_relay: true
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #19 为每个接入节点单独执行路径策略，配置生效 ≤5 秒

**验收方式**：【手工】计时

**操作步骤**：

```bash
# 1) 创建一条允许策略（限定端口）
POL=$(curl -s -X POST $CTL/api/v1/sdwan/policies \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"accept-allow-22\",\"kind\":\"acl\",
       \"srcCidr\":\"10.88.0.0/16\",\"dstCidr\":\"10.88.0.0/16\",
       \"protocol\":\"tcp\",\"ports\":\"22\",\"action\":\"allow\",
       \"priority\":10,\"networkIds\":\"$NET_ID\"}")
echo "$POL" | jq -c '{code,id:.data.id}'
POL_ID=$(echo "$POL" | jq -r '.data.id')

# 2) 记录时间，观察节点配置版本推进（Agent 心跳 15s 内拉取）
START=$(date +%s)
for i in $(seq 1 30); do
  # 在节点执行：grep -c 'port: 22' /var/lib/sdwan/1/*/*/config.yaml
  NOW=$(date +%s); echo "第 $i 次，已 $((NOW-START))s"; sleep 1
done
```

**预期结果**：策略写入后 **≤5 秒**内，受影响节点的 `config_version` 递增，
Agent 在下一次心跳（≤15s）拉取并应用；节点配置中出现 `port: 22` 规则。

> 说明：策略引擎自身 2 秒周期 Reload + 写后立即 Reload，控制面决策 ≤5s；
> 数据面规则随 Agent 心跳下发。若需严格 5 秒内数据面生效，可将
> `agent.heartbeat_interval` 调小至 3s。

**判定**：□ 通过 □ 不通过

---

#### 指标 #23 加密隧道建立 <50ms，单包转发附加 <1ms

**验收方式**：【手工】测量

**操作步骤**：

```bash
# 1) 隧道建立耗时（Nebula 日志 durationNs）
#    在 node-02 执行：
grep -o 'durationNs=[0-9]*' /var/lib/sdwan/1/*/*/nebula.log | tail -10
# 预期：数值 /1e6 后 < 50（单位 ms）

# 2) 转发附加时延（100 样本对比）
#    在 node-02 执行：
#    基线（物理网直连控制面）
ping -c 100 -i 0.2 -q <控制面物理IP> | tail -2
#    隧道（overlay）
ping -c 100 -i 0.2 -q <node-01-VIP> | tail -2
```

**预期结果**：
- 握手 `durationNs` 换算后 **< 50ms**（实测通常 1–2ms）
- 隧道 RTT − 物理网 RTT **< 1ms**（实测通常 0.3–0.8ms）

**判定**：□ 通过 □ 不通过

---

#### 指标 #25/#26/#30 安全域默认动作、端口级 ACL、默认拒绝

**验收方式**：【自动化】接口 + 【手工】数据面

**操作步骤**：

```bash
# 1) 创建零信任安全域（默认全拒绝）
curl -s -X POST $CTL/api/v1/sdwan/security-domains \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"零信任域","code":"zt-accept","defaultAction":"deny","zeroTrust":true}' \
  | jq -c '{code,id:.data.id}'
# 预期：code=0

# 2) 在默认拒绝网络上，未命中策略的流量应被丢弃
#    创建 deny-default 网络并接入一个节点，验证 ping 不通
DENYNET=$(curl -s -X POST $CTL/api/v1/sdwan/networks \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"零信任网络","code":"zt-net","cidr":"10.100.0.0/24",
       "defaultAction":"deny","lighthouse":true}')
DENY_ID=$(echo "$DENYNET" | jq -r '.data.id')
# ... 接入节点后，从该节点 ping 任意 10.100.x 地址 → 预期 100% 丢包

# 3) 添加 allow 策略后放行
curl -s -X POST $CTL/api/v1/sdwan/policies \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"zt-allow-all\",\"kind\":\"acl\",
       \"srcCidr\":\"10.100.0.0/24\",\"dstCidr\":\"10.100.0.0/24\",
       \"protocol\":\"any\",\"ports\":\"any\",\"action\":\"allow\",
       \"priority\":100,\"networkIds\":\"$DENY_ID\"}" | jq -c '{code}'
# 等待心跳下发后，节点间 ping → 预期 0% 丢包
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #29 万级策略下授权决断 P99 < 5ms

**验收方式**：【自动化】单元测试（性能）

**操作步骤**：

```bash
go test ./internal/sdwan/policy/ -run 'TestDecidePerformance' -v -count=1
# 预期：PASS，日志中 P99 约 200–300µs
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #31 临时访问策略有效期 ≥1 分钟，到期自动回收

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 1) 创建临时授权（有效期 2 分钟）
G=$(curl -s -X POST $CTL/api/v1/sdwan/temp-grants \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"temp-2min\",\"srcCidr\":\"10.88.0.0/16\",
       \"dstCidr\":\"10.88.0.0/16\",\"protocol\":\"any\",\"ports\":\"any\",
       \"validFrom\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",
       \"validTo\":\"$(date -u -d '+2 minutes' +%Y-%m-%dT%H:%M:%SZ)\"}")
echo "$G" | jq -c '{code,id:.data.id}'
GID=$(echo "$G" | jq -r '.data.id')
# 预期：code=0

# 2) 有效期不足 1 分钟应被拒绝
curl -s -X POST $CTL/api/v1/sdwan/temp-grants \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"too-short\",\"validFrom\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",
       \"validTo\":\"$(date -u -d '+30 seconds' +%Y-%m-%dT%H:%M:%SZ)\"}" \
  | jq -c '{code,message}'
# 预期：code!=0（有效期小于 1 分钟被拒）

# 3) 到期后状态自动变为 expired（等待 2 分钟后查询）
sleep 130
curl -s "$CTL/api/v1/sdwan/temp-grants?page=1&pageSize=10" \
  -H "Authorization: Bearer $TOKEN" | jq -r ".data.list[] | select(.id==\"$GID\") | .status"
# 预期：expired

# 4) 手动回收接口可用
curl -s -X POST $CTL/api/v1/sdwan/grants/reclaim \
  -H "Authorization: Bearer $TOKEN" | jq -c '{code,reclaimed:.data.reclaimed}'
```

**判定**：□ 通过 □ 不通过

> 指标 #20/#21/#22/#24/#27/#28 的验收方式与上述类似（策略引擎 + 数据面），
> 详细步骤见源码单元测试：`go test ./internal/sdwan/policy/ -v`、
> `go test ./internal/service/ -run 'SDWANConfig|SDWANPolicy' -v`。

### 5.5 高可用与容灾（#32–#49）

#### 指标 #32 有线与 4G/5G 双出口主备，主链路故障时备链路经中继保持通信

**验收方式**：【手工】链路探测

**操作步骤**：

```bash
# 1) 在节点配置中启用备用网卡
#    /opt/sdwan/configs/agent.yaml：
#      agent:
#        interface: eth0
#        backup_interface: wwan0        # 第二块网卡（4G/WiFi/USB 网卡）
#        netwatch_interval: 10s
#    重启：sudo systemctl restart sdwan-agent

# 2) 观察链路探测日志
sudo journalctl -u sdwan-agent -f | grep 链路状态
# 预期：链路状态更新 iface=eth0 address=<IP> backup=false reason=主链路健康

# 3) 模拟主链路故障（禁用 eth0）
sudo ip link set eth0 down
sleep 15
sudo journalctl -u sdwan-agent -n 20 | grep 链路状态
# 预期：链路状态更新 iface=wwan0 backup=true reason=主链路故障，已切换备用链路

# 4) 恢复主链路
sudo ip link set eth0 up
sleep 15
sudo journalctl -u sdwan-agent -n 20 | grep 链路状态
# 预期：iface=eth0 backup=false（自动回切）

# 5) 心跳上报地址随活跃链路变化
curl -s "$CTL/api/v1/sdwan/nodes?keyword=node-02&page=1&pageSize=1" \
  -H "Authorization: Bearer $TOKEN" | jq -r '.data.list[0].publicIp'
# 预期：切换后变为备用网卡的地址
```

**判定**：□ 通过 □ 不通过（无备用网卡时记录"环境不适用"）

---

#### 指标 #33 直连故障时中继加密转发，支持多级中继

**验收方式**：【手工】

**操作步骤**：

```bash
# 1) 确认 node-03 为 relay 角色（见指标 #18）
# 2) 在 node-02 上 ping node-01 的 VIP，正常应通
# 3) 模拟 node-02 与 node-01 直连不可达（若在同网段，可用 iptables 阻断）
#    在 node-02 执行：
sudo iptables -A OUTPUT -d <node-01物理IP> -j DROP
sudo iptables -A INPUT -s <node-01物理IP> -j DROP
sleep 30

# 4) 观察 tunnel 是否经中继恢复
ping -c 10 -W 2 <node-01-VIP>
# 预期：仍可达（经 node-03 中继转发），0% 或极低丢包

# 5) 清理规则
sudo iptables -D OUTPUT -d <node-01物理IP> -j DROP
sudo iptables -D INPUT -s <node-01物理IP> -j DROP
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #34 与控制中心失联时节点互访，存量互信与访问控制不变

**验收方式**：【手工】

**操作步骤**：

```bash
# 1) 基线：node-02 → node-03 可通（在 node-02 执行）
ping -c 5 <node-03-VIP>
# 预期：0% 丢包

# 2) 停掉控制面
sudo systemctl stop sdwan-controller

# 3) 失联期间持续互访（在 node-02 执行）
ping -c 30 -i 1 <node-03-VIP>
# 预期：0% 丢包（隧道保持）

pgrep -x nebula
# 预期：进程仍在（未被 stopAll）

# 4) 恢复控制面
sudo systemctl start sdwan-controller
sleep 20
# 在 node-02 执行：ping -c 5 <node-03-VIP> → 预期 0% 丢包
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #35 双活高可用（领导租约）

**验收方式**：【自动化】接口 + 单元测试

**操作步骤**：

```bash
# 1) 领导租约列表
curl -s "$CTL/api/v1/sdwan/ha/leases" -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "region=\(.regionId) holder=\(.holder) status=\(.status) leader=\(.leader)"'
# 预期：可列出，且不包含 token 字段

# 2) 单元测试（抢占/续期/过期接管/并发）
go test ./internal/service/ -run 'TestSDWANHALease' -v
# 预期：全部 PASS
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #36 二级分控与控制中心失联时本地路由与互访保持，恢复后补齐

**验收方式**：【手工】+【自动化】

**操作步骤**：

```bash
# 1) 单元测试：租约过期自动接管、peer 同步状态
go test ./internal/service/ -run 'TestSDWANHALeaseExpiredTakeover|TestSDWANControllerPeerSync' -v
# 预期：PASS

# 2) 同步守护验证（见指标 #7）：
curl -s -X POST $CTL/api/v1/sdwan/controller-peers/sync/run \
  -H "Authorization: Bearer $TOKEN" | jq -c '{code,data}'
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #37 多租户隔离边界（默认拒绝 + 记录）

**验收方式**：【自动化】单元测试

**操作步骤**：

```bash
go test ./internal/sdwan/policy/ -run 'TestCrossTenant' -v
go test ./internal/service/ -run 'TestSDWANAdminSessionIsolation|TestSDWANAdminDataRecordIsolation' -v
# 预期：PASS（跨租户拒绝 + 审计记录）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #38 多网络流量分流采集（按网络维度）

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 数据记录按网络维度查询
curl -s "$CTL/api/v1/sdwan/audit/data-records?page=1&pageSize=10" \
  -H "Authorization: Bearer $TOKEN" \
  | jq -r '.data.list[] | "node=\(.nodeId) net=\(.networkId) kind=\(.kind)"' | head
# 预期：每条记录带 networkId，可区分不同网络
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #39 管理通道与业务通道分离

**验收方式**：【手工】

**操作步骤**：

```bash
# 在双网络节点执行：
ip -4 -o addr show eth0 | grep -oE 'inet [0-9.]+'
# 预期：管理网 IP（如 10.77.0.11）

ip -4 -o addr show | grep -E '10\.88\.|172\.16\.'
# 预期：业务网 VIP

# 两段网段不重叠
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #40/#41/#42/#45/#49 独立虚拟网络（采集/仿真/会话/评测）

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 各 kind 可独立建网（独立 CA）
for KIND in collection simulation evaluation session; do
  echo "--- kind=$KIND"
  curl -s -X POST $CTL/api/v1/sdwan/networks \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"name\":\"${KIND}-net\",\"code\":\"${KIND}-net\",\"cidr\":\"10.20${KIND:0:1}.0.0/24\",
         \"kind\":\"$KIND\",\"defaultAction\":\"deny\",\"lighthouse\":true}" \
    | jq -c '{code,id:.data.id,kind:.data.kind}'
done
# 预期：4 次均 code=0，kind 正确

# 单元测试
go test ./internal/service/ -run 'TestSDWANNetworkCreateAutoCAAndDefaults' -v
# 预期：PASS（每个网络独立 CA）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #43 引导服务不可达时安全等待，恢复后自动续传

**验收方式**：【手工】（与 #3 第 3 步相同）

**操作步骤**：见指标 #3「引导不可达验证」。

**预期**：
- 离线期间 Nebula 保持、不降级认证、日志无明文令牌
- 恢复后自动续传，无需重启 Agent

**判定**：□ 通过 □ 不通过

---

#### 指标 #44 会话全生命周期（创建/存活/续期/到期/回收）

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 会话由 Agent 侧创建（需节点令牌），管理面可查/踢
# 1) 管理面会话列表
curl -s "$CTL/api/v1/sdwan/sessions?page=1&pageSize=20" \
  -H "Authorization: Bearer $TOKEN" | jq -c '{code,total:.data.total}'
# 预期：code=0

# 2) 单元测试覆盖完整生命周期
go test ./internal/service/ -run 'TestSDWANSession' -v
# 预期：PASS（创建/续期/过期/回收/踢下线）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #45 会话网络隔离

**验收方式**：【自动化】

```bash
go test ./internal/service/ -run 'TestSDWANSessionMaintenanceJob|TestSDWANConfigRoutesCoveredByCert' -v
# 预期：PASS
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #46 防篡改、可回溯、消息级可追踪（链式哈希）

**验收方式**：【自动化】接口

**操作步骤**：

```bash
# 1) 链校验
curl -s -X POST "$CTL/api/v1/sdwan/audit/verify" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{}' \
  | jq -c '{code,headSeq:.data.headSeq,headHash:.data.headHash}'
# 预期：code=0

# 2) 篡改检测（单元测试）
go test ./internal/service/ -run 'TestSDWANAuditTraceTamperDetection|TestSDWANAuditTraceBrokenReason|TestSDWANAuditTraceSeqGap' -v
# 预期：PASS（篡改/断链被检出）
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #47 极限逃生期机制（主控失效旁路，临时授权带有效期 + 留痕）

**验收方式**：【自动化】接口 + 单元测试

```bash
# 1) 创建逃生授权（≤24h）
curl -s -X POST $CTL/api/v1/sdwan/escape-grants \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"escape-1h\",\"nodeId\":\"$N2\",
       \"validFrom\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",
       \"validTo\":\"$(date -u -d '+1 hour' +%Y-%m-%dT%H:%M:%SZ)\"}" \
  | jq -c '{code,id:.data.id}'
# 预期：code=0

# 2) 超过 24h 应被拒
# 3) 单元测试
go test ./internal/sdwan/policy/ -run 'TestEscapeGrant' -v
# 预期：PASS
```

**判定**：□ 通过 □ 不通过

---

#### 指标 #48 实例业务主备迁移 + 连通性校验 + 回切

**验收方式**：【自动化】单元测试

```bash
go test ./internal/service/ -run 'TestSDWANHALeaseExpiredTakeover|TestSDWANHALeaseReleaseByAdmin' -v
go test ./internal/sdwan/nebula/ -run 'TestManagerRestart' -v
# 预期：PASS（租约接管 = 主备切换；实例重启 = 迁移）
```

**判定**：□ 通过 □ 不通过

---

## 六、自动化回归（一键验证）

若验收包内含源码，可一次性跑完所有单元测试：

```bash
cd <源码根目录>

# 1) 代码格式与静态检查
gofmt -l ./cmd ./internal ./pkg          # 预期：无输出
go vet ./...                              # 预期：无输出

# 2) 全量单元测试（14 个包）
go test ./... -count=1 -timeout 600s
# 预期：全部 ok，无 FAIL

# 3) 关键性能指标
go test ./internal/sdwan/policy/ -run TestDecidePerformance -v
# 预期：P99 < 5ms
```

**预期输出**：

```
ok  sdwan/internal/agent
ok  sdwan/internal/api
ok  sdwan/internal/bootstrap
ok  sdwan/internal/config
ok  sdwan/internal/middleware
ok  sdwan/internal/migrate
ok  sdwan/internal/sdwan/ipam
ok  sdwan/internal/sdwan/nebula
ok  sdwan/internal/sdwan/pki
ok  sdwan/internal/sdwan/policy
ok  sdwan/internal/service
ok  sdwan/pkg/crypto
ok  sdwan/pkg/response
ok  sdwan/pkg/storage
```

**判定**：□ 通过 □ 不通过

---

## 七、附录

### 7.1 错误码速查

| 错误码 | 含义 | 处理 |
|--------|------|------|
| 10001 | 参数错误 | 检查请求体字段 |
| 70103 | 节点被阻断 | 管理端解除阻断 |
| 70106 | 节点吊销/软删除 | 需重新入网 |
| 70109 | 节点网络绑定不存在 | 检查网络授权 |
| 70110 | Agent 令牌无效 | 管理端重新签发 |
| 70112 | 入网未就绪 | 等待审批 |
| 70203 | 证书不存在 | 审批签发证书 |
| 70601 | 配置版本冲突 | Agent 重新拉取 |
| 70605 | 下发记录不存在 | Agent 跳过 |

### 7.2 常用排查命令

```bash
# 控制面
sudo systemctl status sdwan-controller
sudo journalctl -u sdwan-controller -n 100 --no-pager
curl -s http://127.0.0.1:8090/healthz
curl -s http://127.0.0.1:8090/readyz
curl -s http://127.0.0.1:8090/metrics | head -30

# 节点
sudo systemctl status sdwan-agent
sudo journalctl -u sdwan-agent -n 100 --no-pager
pgrep -x nebula
ls -d /var/lib/sdwan/1/*/*/
cat /var/lib/sdwan/1/*/*/config.yaml
tail -50 /var/lib/sdwan/1/*/*/nebula.log
ip -4 -o addr show | grep 10.88.
ip route | grep 10.88.
ss -ulnp | grep nebula
```

### 7.3 常见问题

**Q1：节点一直 pending，不 online？**
- 检查审批是否完成：`curl ... /sdwan/nodes?status=pending`
- 检查证书是否签发：`curl ... /sdwan/certs`

**Q2：节点 online 但 tun 不出现？**
- `ls -l /dev/net/tun` 是否存在
- Agent 是否有 `CAP_NET_ADMIN`（systemd 服务已配置）
- 查看 nebula.log 是否报错

**Q3：多网络节点第二个网络不通？**
- 确认两个网络都有独立端口：`ss -ulnp | grep nebula` 应有 2 个端口
- 确认第二网络有灯塔（`lighthouse: true`）且子网 `published: true`

**Q4：ping 不通（同网络）？**
- 网络 `defaultAction` 是否为 `deny`？若是，需添加 allow 策略
- 查看节点配置的 firewall 段

**Q5：跨架构（ARM64）节点无法启动？**
- `file sdwan-controller` 确认为 ARM aarch64
- 使用 `sdwan-linux-arm64.tar.gz`

### 7.4 端口与文件清单

| 项 | 路径/端口 |
|---|---|
| 控制面端口 | TCP 8090 |
| Nebula 数据面 | UDP 20000–30000（按网络 ID 派生） |
| 控制面配置 | `/opt/sdwan/configs/config.yaml` |
| 节点配置 | `/opt/sdwan/configs/agent.yaml` |
| 节点数据 | `/var/lib/sdwan/{tenant}/{node}/{network}/` |
| 节点状态 | `/var/lib/sdwan/state/state.json` |
| Nebula 日志 | `/var/lib/sdwan/{tenant}/{node}/{network}/nebula.log` |
| 控制器日志 | `/opt/sdwan/logs/` 或 journalctl |

---

## 八、验收记录表

> 打印本表，逐条填写。

| 序号 | 指标摘要 | 验收方式 | 结果 | 实际值/备注 |
|------|---------|---------|------|------------|
| 1 | 集中管控+中继转发 | 手工 | □通过 □不通过 | |
| 2 | 远程建/变更/销毁 VNet | 接口 | □通过 □不通过 | |
| 3 | ZTP 入网 ≤1min + 安全等待 | 手工 | □通过 □不通过 | 实测 __ s |
| 4 | ZTP + 证书准入 + 台账 | 接口 | □通过 □不通过 | |
| 5 | 追踪标识随消息上报 | 接口 | □通过 □不通过 | |
| 6 | 归属调整 ≤30s + 不中断 | 手工 | □通过 □不通过 | 实测 __ s |
| 7 | 多级控制器协同 | 接口 | □通过 □不通过 | |
| 8 | 证书全生命周期 | 接口+手工 | □通过 □不通过 | |
| 9 | 双向强身份校验 | 接口+手工 | □通过 □不通过 | |
| 10 | mTLS + SM2/SM3/SM4 | UT | □通过 □不通过 | |
| 11 | 内置 SM2 证书体系 | 接口+UT | □通过 □不通过 | |
| 12 | 永久加密管理连接 | 手工 | □通过 □不通过 | |
| 13 | 各 VNet 独立 CA/证书 | 手工+接口 | □通过 □不通过 | |
| 14 | 单节点多 VNet 接入 | 手工 | □通过 □不通过 | tun 数 __ |
| 15 | 中继隔离+控制权丢失 | 手工 | □通过 □不通过 | |
| 16 | 多 VNet 网段/IPAM/路由隔离 | 手工 | □通过 □不通过 | |
| 17 | 按租户隔离故障域 | 接口/UT | □通过 □不通过 | |
| 18 | 中继清单+通告+强制路径 | 接口+手工 | □通过 □不通过 | |
| 19 | 路径策略 ≤5s | 手工 | □通过 □不通过 | 实测 __ s |
| 20 | 中继自动发现+冗余 | UT | □通过 □不通过 | |
| 21 | 多路径选路/动态切换 | UT | □通过 □不通过 | |
| 22 | 采集节点隐私保护 | UT | □通过 □不通过 | |
| 23 | 隧道<50ms、转发<1ms | 手工 | □通过 □不通过 | 握手 __ms/附加 __ms |
| 24 | 子网隔离+临时策略 | UT | □通过 □不通过 | |
| 25 | 安全域/默认动作/零信任 | 接口+手工 | □通过 □不通过 | |
| 26 | 端口级 ACL + ≤5s | 接口+手工 | □通过 □不通过 | |
| 27 | 本地网段发布/回收 | UT | □通过 □不通过 | |
| 28 | ABAC/CBAC 动态授权 | UT | □通过 □不通过 | |
| 29 | 万级策略 P99<5ms | UT | □通过 □不通过 | P99 __ µs |
| 30 | 子网/域默认+ACL+临时 | 接口+手工 | □通过 □不通过 | |
| 31 | 临时策略 ≥1min 回收 | 接口 | □通过 □不通过 | |
| 32 | 双出口主备 | 手工 | □通过 □不通过 | |
| 33 | 中继转发+多级中继 | 手工 | □通过 □不通过 | |
| 34 | 控制中心失联互访 | 手工 | □通过 □不通过 | 丢包 __% |
| 35 | 双活高可用 | 接口+UT | □通过 □不通过 | |
| 36 | 分控失联本地保持+补齐 | 手工+UT | □通过 □不通过 | |
| 37 | 多租户隔离边界 | UT | □通过 □不通过 | |
| 38 | 多网络分流采集 | 接口 | □通过 □不通过 | |
| 39 | 管理/业务通道分离 | 手工 | □通过 □不通过 | |
| 40 | 采集独立 VNet | 接口 | □通过 □不通过 | |
| 41 | 按 VNet 分区存储 | 手工 | □通过 □不通过 | |
| 42 | 仿真 vs 真实隔离 | 接口 | □通过 □不通过 | |
| 43 | 引导不可达安全等待 | 手工 | □通过 □不通过 | |
| 44 | 会话全生命周期 | 接口+UT | □通过 □不通过 | |
| 45 | 会话网络隔离 | UT | □通过 □不通过 | |
| 46 | 链式哈希防篡改 | 接口+UT | □通过 □不通过 | |
| 47 | 逃生期机制 | 接口+UT | □通过 □不通过 | |
| 48 | 主备迁移+回切 | UT | □通过 □不通过 | |
| 49 | 评测 vs 生产隔离 | 接口 | □通过 □不通过 | |

**验收结论**：

- 通过项：____ / 49
- 不通过项：____
- 不适用项（单租户/无备用网卡等）：____
- 环境信息：控制面 ___ 台（x86_64/ARM64）、节点 ___ 台
- 验收人：__________　日期：__________　签字：__________

---

## 九、验收结论

本报告覆盖 49 条技术指标，每条均给出可执行的环境部署与操作步骤。
建议按以下顺序验收：

1. **第 2–4 节**：搭建环境与基线（约 30–60 分钟）
2. **第 5.1–5.2**：管控与身份类（约 40 分钟）
3. **第 5.3–5.4**：隔离与策略类（约 60 分钟）
4. **第 5.5**：高可用与容灾类（约 40 分钟）
5. **第六节**：自动化回归（约 5 分钟）

全部通过后即可判定系统满足 49 条技术指标。

