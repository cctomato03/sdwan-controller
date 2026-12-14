# SD-WAN 系统构建部署实施文档

> **这本手册写给谁**：负责服务器、网络和分支设备的 IT/网络管理员。
> **目标**：用最少的步骤把系统跑起来。标准流程是 **一个命令装控制面 + 一个命令装节点**，
> 其余由网页完成（网页操作见 [SD-WAN系统操作使用手册.md](./SD-WAN系统操作使用手册.md)）。
>
> 版本：v3.0　|　更新日期：2026-12-14
> 适用：Ubuntu 22.04 / 24.04，x86_64 或 ARM64

---

## 目录

- [1. 三分钟了解部署模型](#1-三分钟了解部署模型)
- [2. 环境要求](#2-环境要求)
- [3. 部署控制面（一键安装）](#3-部署控制面一键安装)
- [4. 接入节点（一条命令）](#4-接入节点一条命令)
- [5. 安装脚本的命令行参数](#5-安装脚本的命令行参数)
- [6. 常用运维操作](#6-常用运维操作)
- [7. 高级配置](#7-高级配置)
- [8. 多级控制器与高可用](#8-多级控制器与高可用)
- [9. 离线/内网部署](#9-离线内网部署)
- [10. 安全加固清单](#10-安全加固清单)
- [11. 故障排查](#11-故障排查)
- [12. 升级、备份与恢复](#12-升级备份与恢复)
- [13. 附录 A：目录与文件说明](#13-附录-a目录与文件说明)
- [14. 附录 B：配置项速查](#14-附录-b配置项速查)
- [15. 附录 C：从源码构建发布包](#15-附录-c从源码构建发布包)

---

## 1. 三分钟了解部署模型

```
┌──────────────────────────────────────────────┐
│ 控制面服务器（1 台，Ubuntu + Docker）            │
│  sdwan-app :8080  ← 浏览器访问的 Web 界面        │
│  sdwan-mysql     ← 数据（自动建表 + 初始化数据） │
│  sdwan-redis     ← 缓存/验证码                  │
│  可选 :8443      ← 管理通道 mTLS                │
└───────────────┬──────────────────────────────┘
                │ 节点主动连接控制面（出站 HTTPS/HTTP）
   ┌────────────┼────────────┬────────────┐
   ▼            ▼            ▼            ▼
 节点A(灯塔)   节点B(成员)   节点C(成员)   节点D(中继)
 sdwan-agent + nebula（systemd 托管）
```

要点：

- **控制面只需要 1 台服务器**；浏览器访问它即可完成全部管理。
- **节点只需要能出站访问控制面的 8080（或 443）**，不需要开放入站端口。
- **节点入网流程**：网页创建入网令牌 → 节点执行 `node-install.sh` → 网页审批 → 隧道建立。
- 数据面默认由节点上的 Nebula 承担；控制面容器不需要特权/网卡直通。

---

## 2. 环境要求

### 2.1 控制面服务器

| 项 | 最低 | 推荐 |
|---|---|---|
| CPU | 2 核 | 4 核 |
| 内存 | 4 GB | 8 GB |
| 磁盘 | 20 GB | 50 GB（含数据库与日志） |
| 系统 | Ubuntu 22.04 / 24.04（x86_64 / ARM64） | |
| 软件 | Docker 24+、Docker Compose v2 | |
| 端口 | 8080（Web/API），8443（可选 mTLS） | 外部通过防火墙/Nginx 映射 80/443 |
| 节点端口 | 8181（设备本地管理界面） | 现场调试网络内可达即可 |

### 2.2 节点设备

| 项 | 要求 |
|---|---|
| 系统 | Ubuntu 22.04 / 24.04（x86_64 / ARM64） |
| 权限 | sudo / root |
| 内核 | tun 模块可用（`lsmod | grep tun`） |
| 网络 | 能出站访问控制面 8080/8443 |
| 端口 | 节点之间 UDP 22229 起的端口（Nebula），或经中继/灯塔 |

### 2.3 准备检查（1 分钟）

在控制面服务器执行：

```bash
# 安装 Docker（如已安装可跳过）
sudo apt-get update
sudo apt-get install -y docker.io docker-compose-v2
sudo systemctl enable --now docker

# 检查
docker version --format 'Docker {{.Server.Version}}'
docker compose version
ss -ltn | grep -E ':8080|:8443' || echo "端口空闲"
free -h | head -2
```

---

## 3. 部署控制面（一键安装）

### 3.1 获取发布包

从发布页下载对应架构的包，解压后进入目录：

```bash
wget https://<发布地址>/sdwan-linux-amd64.tar.gz
wget https://<发布地址>/SHA256SUMS.txt
sha256sum -c SHA256SUMS.txt            # 校验完整性
tar -xzf sdwan-linux-amd64.tar.gz
cd sdwan-linux-amd64
```

> ARM 服务器换 `sdwan-linux-arm64.tar.gz`。发布包内已含控制器、节点安装包、脚本和文档。
>
> **发布包不含源码**：安装脚本默认使用镜像启动。有网环境可让脚本自动构建（需源码目录）；
> 发布包部署请先导入镜像（见 [第 9 章](#9-离线内网部署)）：
> `docker load -i deploy/sdwan-controller.tar.gz`，然后用 `--no-build` 安装。

### 3.2 执行一键安装

```bash
sudo bash scripts/install.sh
```

脚本会**交互式**询问 3 个问题（直接回车用默认值）：

| 问题 | 默认 | 说明 |
|---|---|---|
| 节点访问控制面的地址 | `http://<本机IP>:8080` | 节点必须能访问到；使用域名或公网 IP 时输入实际地址 |
| 管理员初始密码 | 自动生成 16 位强密码 | 安装结束会打印，登录后请立即修改 |
| 是否启用管理通道 mTLS | 否 | 启用后节点与管理面走 8443 双向证书 |

然后脚本自动完成：

1. 生成 `deploy/.env`（**600 权限**，含数据库/管理员/JWT/PKI 密钥）；
2. `docker compose build` 构建控制器镜像（首次约 3–8 分钟）；
3. 启动 `sdwan-app / sdwan-mysql / sdwan-redis`；
4. 等待 `/healthz` 就绪（最长 120 秒）；
5. 若设置 `AGENT_REPO`（指向 sdwan-agent 仓库），同时导出节点安装包到 `/opt/sdwan/agent-install`；
6. 打印访问地址、初始密码和下一步。

成功输出类似：

```
============================================================
 SD-WAN 控制器安装完成
 访问地址 : http://<本机IP>:8080
 管理员   : admin
 初始密码 : xxxxxxxxxxxxxxxx
 服务名   : sdwan-app / sdwan-mysql / sdwan-redis
 下一步：…（创建入网令牌、复制节点安装包）
============================================================
```

### 3.3 确认安装结果

```bash
# 容器状态：三个都应为 running/healthy
sudo docker compose --env-file deploy/.env -f deploy/docker-compose.yml ps

# 一键健康检查（会检查 Web、接口、管理端口，可选检查登录与节点数）
bash scripts/healthcheck.sh --url http://127.0.0.1:8080
```

期望输出：

```
[PASS] 健康检查 /healthz 200
[PASS] Web 首页可访问
[PASS] 公开配置接口正常
结果：PASS=3 FAIL=0
```

浏览器访问 `http://<服务器IP>:8080`，用安装时打印的密码登录。

### 3.4 不使用交互脚本时（等价的手动步骤）

```bash
# 1) 准备配置
cp deploy/.env.example deploy/.env
vi deploy/.env          # 至少修改 ADMIN_PASSWORD / JWT_SECRET / PKI_SECRET / MYSQL_ROOT_PASSWORD / SDWAN_PUBLIC_URL
chmod 600 deploy/.env

# 2) 启动
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d --build

# 3) 获取节点安装包（数据面仓库发布）
#    从 https://github.com/cctomato03/sdwan-agent/releases 下载对应架构的
#    sdwan-linux-<arch>.tar.gz，解压即得 node-install.sh + sdwan-agent + nebula
```

---

## 4. 接入节点（一条命令）

### 4.1 在网页创建入网令牌

登录 Web → **SDWAN → 节点管理 → 入网令牌 → 新增**：

| 字段 | 建议 |
|---|---|
| 网络 | 勾选该设备要加入的虚拟网络 |
| 角色 | 第一台设备选“灯塔”，其余“成员”，无法直连时用“中继” |
| 使用次数 | 1 |
| 有效期 | 24 小时 |

复制弹出的令牌（只显示一次）。

### 4.2 把安装包复制到节点

节点安装包由**数据面仓库** [cctomato03/sdwan-agent](https://github.com/cctomato03/sdwan-agent)
的 Releases 提供（`sdwan-linux-amd64.tar.gz` / `sdwan-linux-arm64.tar.gz`），
或由控制面源码构建时设置 `AGENT_REPO` 组合进控制面发布包的 `agent-install/`。

```bash
# 在控制面服务器执行（假设节点可用 SSH 登录）
scp -r agent-install root@<节点IP>:/tmp/
```

或把整个 `agent-install` 目录拷贝到 U 盘/内网共享。

### 4.3 在节点执行安装

```bash
ssh root@<节点IP>
cd /tmp/agent-install
sudo bash node-install.sh \
  --controller http://<控制面IP>:8080 \
  --token '<入网令牌>'
```

可选参数：

| 参数 | 用途 |
|---|---|
| `--sn NODE-SN-001` | 指定设备序列号（默认读取 `/etc/machine-id`） |
| `--ip 1.2.3.4` | 指定节点对控制面可见的地址（默认自动探测） |
| `--status` | 查看安装状态、节点 ID、已应用网络 |
| `--uninstall` | 卸载（保留数据；加 `--purge` 连数据一起删） |

脚本会：

1. 检查系统/架构/tun 设备；
2. 安装到 `/opt/sdwan`（`sdwan-agent`、`nebula`）；
3. 写入 `/etc/sdwan/agent.yaml`（0600，含控制器地址与令牌）；
4. 注册并启动 systemd 服务 `sdwan-agent`（带 `CAP_NET_ADMIN` 等最小权限）；
5. 生成不可变设备标识 `/etc/sdwan/device-id` 与本地管理 PIN `/etc/sdwan/web-pin`；
6. 节点自动向控制面报到，并在安装输出中打印本地管理地址与 PIN。

### 4.4 在网页审批

**SDWAN → 节点管理 → 待审批 → ⋮ → 审批入网**：选择网络、角色、证书有效期。

审批后节点获得虚拟 IP，状态变“在线”。

### 4.5 验证

```bash
# 节点侧
sudo bash /tmp/agent-install/node-install.sh --status
sudo systemctl status sdwan-agent --no-pager
journalctl -u sdwan-agent -n 30 --no-pager

# 连通性（用另一台在线设备的虚拟 IP）
ping -c 3 10.88.0.2

# 控制面侧
bash scripts/healthcheck.sh --url http://127.0.0.1:8080 --mtls-port 8443
```

> 批量部署：把 `node-install.sh --controller ... --token ...` 包进 Ansible/批量脚本即可；
> 每台设备使用各自的令牌。

### 4.6 出厂预装与现场配置（设备本地 Web）

> 设备本地管理界面属于数据面仓库（sdwan-agent）。新版界面地址为
> `http://<设备IP>:8181/app/`（旧版单页仍保留在 `http://<设备IP>:8181/`）。

设备出厂时已预装 `sdwan-agent + nebula`，安装脚本会生成：

| 文件 | 内容 |
|---|---|
| `/etc/sdwan/device-id` | 不可变设备唯一标识（UUID，只读） |
| `/etc/sdwan/web-pin` | 设备本地管理界面 PIN（600） |
| `/etc/sdwan/agent.yaml` | Agent 配置 |
| `/etc/sdwan/setup.json` | 现场页面保存的控制器/令牌（首次保存后生成） |

设备到项目现场后：

1. 设备接入现场网络，浏览器访问 `http://<设备IP>:8181/app/`；
2. 输入 PIN（安装时打印，或查看 `/etc/sdwan/web-pin`）；
3. 填写控制器地址和入网令牌，点“保存并重新连接”；
4. Agent 自动重启、报到；管理员在管理端审批后自动下发配置；
5. 页面显示设备唯一标识、库存状态、型号、项目、节点状态、虚拟 IP 与配置版本。

> 设备本地页面仅用于“连接控制面/查看状态”，库存与项目信息以管理端为准。
> 8181 只建议在受控现场网络开放；PIN 泄露时可在设备上重置 `web-pin` 并重启 Agent。

### 4.7 库存登记与出库（生产必做）

生产默认 `APP__SDWAN__INVENTORY_REQUIRED=true`：设备必须先在库存台账登记并出库，
才能入网。首次部署后按顺序操作：

1. **设备型号**：新增采购型号（编码、CPU/内存/存储、网口、系统）；
2. **仓库管理**：新增总仓/分仓；
3. **设备库存 → 设备入库**：逐台录入设备唯一标识（设备本地页面可复制）、SN、型号、仓库；
4. **设备库存 → 出库**：填写项目/客户；
5. 设备现场入网（第 4.6 节），状态自动变为“已部署”，节点 ID 回填；
6. 维修/退回/报废在库存页办理，所有动作写入“出入库流水”。

> 库存记录中的设备标识必须与设备上报的一致。设备标识以设备本地页/安装日志为准，
> 不要根据 SN 或 MAC 猜测；登记错误会导致设备入网时匹配不到库存或被拒绝。

> 批量采购建议用管理端 API `POST /api/v1/sdwan/inventory/devices` 循环导入，
> 或先用 Excel 整理设备标识/SN/型号/仓库后脚本化调用。设备标识必须与设备
> `/etc/sdwan/device-id` 完全一致，不能手工臆造。

---

## 5. 安装脚本的命令行参数

### 5.1 `scripts/install.sh`（控制面）

```bash
sudo bash scripts/install.sh [选项]
```

| 选项 | 说明 |
|---|---|
| `--port 8080` | Web 端口 |
| `--public-url http://10.0.0.5:8080` | 节点访问控制面的地址 |
| `--admin-password '...'` | 管理员初始密码（默认随机生成） |
| `--mtls` | 启用管理通道 mTLS（8443） |
| `--sm4` | 私钥落库使用 SM4-GCM（国密） |
| `--privacy` | 审计/采集地址自动脱敏 |
| `--ha` | 多实例共享 MySQL 时启用领导租约 |
| `--compose-name sdwan2` | 同机部署第二套环境时区分容器/卷 |
| `--image sdwan-controller:1.2.0` | 使用已有镜像，不重新构建 |
| `--reset-secrets` | 重新生成 JWT/PKI/数据库密钥（会破坏既有加密数据，仅全新环境使用） |
| `--no-build` | 不构建，直接用镜像启动 |
| `--dry-run` | 只生成 `deploy/.env` 并打印启动命令 |

> 重复执行安装脚本时，会**沿用已有的 JWT/PKI/数据库密钥**（只更新端口/地址等），
> 避免历史证书与数据无法解密；需要重置密钥时必须显式加 `--reset-secrets`。
| `--yes` / `-y` | 不询问，全部使用默认值/环境变量（适合自动化） |

自动化示例：

```bash
PUBLIC_URL=http://10.0.0.5:8080 ADMIN_PASSWORD='YourStr0ngPass1!' \
  sudo bash scripts/install.sh --yes --public-url "$PUBLIC_URL" --admin-password "$ADMIN_PASSWORD"
```

### 5.2 节点安装包（数据面仓库）

控制面仓库不再内置 Agent 二进制。节点安装包由数据面仓库发布：

```bash
# 方式一：从 Releases 下载（推荐）
# https://github.com/cctomato03/sdwan-agent/releases
tar xzf sdwan-linux-amd64.tar.gz

# 方式二：从源码构建（需要 Go 1.26）
git clone https://github.com/cctomato03/sdwan-agent
cd sdwan-agent && bash scripts/build.sh --all
```

镜像中已包含 Agent/Nebula/安装脚本，该命令无需联网。

### 5.3 `scripts/healthcheck.sh`（健康检查）

```bash
bash scripts/healthcheck.sh --url http://127.0.0.1:8080 \
  --user admin --password '***' --mtls-port 8443
```

| 选项 | 说明 |
|---|---|
| `--url` | 控制面地址 |
| `--user/--password` | 可选：同时检查登录与节点在线数 |
| `--mtls-port` | 管理通道端口（默认 8443） |

退出码：`0` 全部通过；`1` 存在失败项（可接监控/巡检脚本）。

---

## 6. 常用运维操作

以下命令在发布包目录执行；`deploy/.env` 保存了全部参数。

```bash
# 查看状态
docker compose --env-file deploy/.env -f deploy/docker-compose.yml ps

# 查看日志（控制器）
docker compose --env-file deploy/.env -f deploy/docker-compose.yml logs -f --tail 100 app

# 重启控制器
docker compose --env-file deploy/.env -f deploy/docker-compose.yml restart app

# 停止（保留数据）
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down

# 完全卸载（删除数据库/存储卷，谨慎）
docker compose --env-file deploy/.env -f deploy/docker-compose.yml down -v

# 节点侧
systemctl status sdwan-agent
journalctl -u sdwan-agent -f
sudo bash /tmp/agent-install/node-install.sh --status
```

### 6.1 日常巡检（建议写入 crontab）

```bash
# 每 10 分钟检查一次，失败时记录日志
*/10 * * * * bash /opt/sdwan/scripts/healthcheck.sh --url http://127.0.0.1:8080 >> /var/log/sdwan-health.log 2>&1
```

### 6.2 对外暴露（可选）

生产建议前置 Nginx/负载均衡，只暴露 443：

```nginx
server {
  listen 443 ssl;
  server_name sdwan.example.com;
  ssl_certificate     /etc/ssl/sdwan/fullchain.pem;
  ssl_certificate_key /etc/ssl/sdwan/privkey.pem;
  client_max_body_size 20m;

  location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-Proto https;
    proxy_read_timeout 300s;
  }
}
```

同时把 `SDWAN_PUBLIC_URL` 改为 `https://sdwan.example.com`。

---

## 7. 高级配置

所有配置都可以用环境变量覆盖（`APP__` 前缀，层级用 `__`），写在 `deploy/.env` 或 compose 的 `environment`。

### 7.1 管理通道 mTLS（指标 12）

```bash
# deploy/.env
MTLS_ENABLED=true
```

- 控制器额外监听 8443，要求客户端证书；
- 节点入网后自动从 HTTP 切到 `https://<控制面IP>:8443`（证书与 CA 落在 `/var/lib/sdwan/state/mgmt/`）；
- 防火墙需放通 8443；也可用 Nginx 转发时保留 TCP 透传（`stream` 模块），或直接暴露端口。

自定义证书：

```bash
# configs/config.yaml（或环境变量）
sdwan:
  controller:
    mtls:
      enabled: true
      listen: 0.0.0.0:8443
      cert_file: /etc/sdwan/tls/server.crt
      key_file:  /etc/sdwan/tls/server.key
      server_ca_file: /etc/sdwan/tls/ca.crt
      hosts: [sdwan.example.com]
```

### 7.2 国密 SM4 / 隐私脱敏

```bash
CRYPTO_ALGORITHM=sm4    # 新写入的 CA/节点私钥用 SM4-GCM 加密；历史 AES 密文仍可解密
PRIVACY_MASK=true       # 审计/采集详情中 IPv4 末段显示为 x
```

> 切换算法不影响已有数据；回滚同理。SM2 证书、SM3 审计摘要默认可用。

### 7.3 数据库与缓存

- 默认 MySQL 8 + Redis 7，随 compose 一起启动；
- 数据库/Redis 只绑定 `127.0.0.1`，使用非标准宿主端口（33307/36380），避免暴露；
- 使用外部数据库时修改 `APP__MYSQL__DSN`（必须带 `clientFoundRows=true`），并去掉 compose 中的 mysql 服务。

### 7.4 登录验证码与滑块

管理员可在 **系统设置 → 参数配置** 调整 `sys.login.captcha`、`sys.login.slider`，无需重启。

### 7.5 节点主备链路（有线 + 4G/5G，指标 32）

节点配置 `/etc/sdwan/agent.yaml`：

```yaml
sdwan:
  agent:
    interface: eth0          # 主链路
    backup_interface: eth1   # 4G/5G/WiFi 备用
    netwatch_interval: 10s
```

修改后 `systemctl restart sdwan-agent`。主链路断开自动切备用，恢复后回切；
日志见 `journalctl -u sdwan-agent | grep 链路状态`。

---

## 8. 多级控制器与高可用

### 8.1 二级分控（区域自治 + 同步）

1. 在二级分控服务器同样执行 `install.sh`；
2. 在一级控制器 **多级与高可用 → 区域** 创建区域；
3. **控制器对等体 → 新增**，填写二级地址与同步令牌（双方 `APP__SDWAN__CONTROLLER__SYNC_TOKEN` 一致）；
4. 二级控制器会在 10 秒周期内按版本拉取/推送策略、网络与状态。

### 8.2 双活（领导租约）

两台控制器共享同一个 MySQL：

```bash
# 两台都设置
HA_ENABLED=true
HA_TTL=15s
APP__MYSQL__DSN=root:<pwd>@tcp(<mysql主机>:3306)/web_basic?charset=utf8mb4&parseTime=True&loc=Local&timeout=10s&clientFoundRows=true
APP__SDWAN__REGION_ID=region-default
```

- 启动后自动抢占区域租约，只有主控执行跨控制器同步；
- 主控故障后，备控在租约到期（默认 15 秒）后接管；
- 控制台 **多级与高可用 → 领导租约** 可查看/强制释放。

---

## 9. 离线/内网部署

离线部署的关键是「镜像 + 发布包」两样一起带进去。

### 9.1 在有网的机器上准备产物

```bash
# 1) 构建控制器镜像（源码目录执行）
docker build -f deploy/Dockerfile -t sdwan-controller:latest .

# 2) 导出镜像（gzip 压缩，约 60 MB）
docker save sdwan-controller:latest | gzip > deploy/sdwan-controller.tar.gz
docker save mysql:8.0 redis:7-alpine | gzip > deploy/deps.tar.gz

# 3) 出发布包（控制面；设置 AGENT_REPO 可附带 agent-install）
bash scripts/build.sh --all
#    → dist/sdwan-linux-amd64.tar.gz、dist/sdwan-linux-arm64.tar.gz、SHA256SUMS.txt
```

把 `dist/*.tar.gz`、`SHA256SUMS.txt` 以及两个镜像 tar.gz 一起拷入内网。

### 9.2 内网服务器导入并安装

```bash
sha256sum -c SHA256SUMS.txt
tar -xzf sdwan-linux-amd64.tar.gz && cd sdwan-linux-amd64

docker load -i /path/to/deps.tar.gz
docker load -i /path/to/sdwan-controller.tar.gz

sudo bash scripts/install.sh --no-build      # 不再需要访问外网
```

### 9.3 只有发布包、没有镜像时

安装脚本检测到目录是发布包（无源码）时，会要求先导入镜像并给出提示，不会误构建。
导入后再执行 `--no-build` 即可。

### 9.4 镜像仓库受限需替换基础镜像

`deploy/docker-compose.yml` 支持通过构建参数替换：

```bash
NODE_IMAGE=<国内镜像>/node:22-alpine \
GO_IMAGE=<国内镜像>/golang:1.26-alpine \
RUNTIME_IMAGE=<国内镜像>/alpine:3.20 \
NPM_REGISTRY=https://registry.npmmirror.com \
GOPROXY=https://goproxy.cn,direct \
docker compose --env-file deploy/.env -f deploy/docker-compose.yml build app
```

## 10. 安全加固清单

- [ ] `deploy/.env` 权限 600，禁止入版本库；备份到密钥管理/保险柜。
- [ ] 修改 `ADMIN_PASSWORD`、`JWT_SECRET`、`PKI_SECRET`、`MYSQL_ROOT_PASSWORD`（安装脚本默认随机生成）。
- [ ] 生产前置 HTTPS（443），`SDWAN_PUBLIC_URL` 使用 https。
- [ ] 启用管理通道 mTLS（`--mtls`），节点与管理面双向证书。
- [ ] 服务器防火墙只放通 80/443（以及内部节点可达的 8080/8443）。
- [ ] 数据库/Redis 不对外暴露（默认已绑定 127.0.0.1）。
- [ ] 入网令牌一次一用、24 小时有效；审批时核对 SN。
- [ ] 节点 systemd 服务使用最小 capability（安装脚本已设置）。
- [ ] 定期 `scripts/healthcheck.sh` + 审计链校验；日志留存 ≥ 180 天。
- [ ] 管理员离岗：轮换 `PKI_SECRET` 前先评估（会改变新数据加密），轮换 JWT 可用 `JWT_SECRET_PREVIOUS` 过渡。

---

## 11. 故障排查

| 现象 | 排查顺序 |
|---|---|
| Web 打不开 | `docker compose ps` 看 app 是否 healthy → `logs app` → `ss -ltn` 看 8080 |
| app 反复重启 `SQLite ... out of memory` | `.env` 缺少 `APP__MYSQL__DRIVER=mysql`（安装脚本已写入）；检查 compose 里 `MYSQL_DRIVER` |
| 登录提示验证码错误 | 用 `scripts/healthcheck.sh` 的公开接口判断验证码开关；或管理员关闭 `sys.login.captcha` |
| 节点一直待审批 | 属正常：到 Web 审批；确认令牌网络与设备 SN |
| 节点离线 | `systemctl status sdwan-agent`；节点能否访问控制面 8080/8443；时间是否准确 |
| 节点安装报 `/dev/net/tun` 不可用 | `modprobe tun`；或宿主机未开放 tun |
| 节点领取失败 401 | 令牌过期/已用/吊销；重新发令牌或“重发入网领取” |
| 隧道建立但 ping 不通 | 网络默认动作是否拒绝；子网是否发布；两端是否同网络；UDP 22229 是否可达 |
| mTLS 启动失败 | 8443 被占用；证书文件路径/权限；`server_ca_file` 是否正确 |
| MySQL 未就绪 | 首次启动约 30–60 秒；`docker compose logs mysql`；磁盘空间 |
| 迁移后业务不通 | 校验是否通过；目标证书是否有效；让目标节点 ping 对端 VIP |

> 把 `docker compose logs --tail 200 app`、`journalctl -u sdwan-agent -n 100` 和
> 网页上的追踪 ID 一起提供，定位最快。

---

## 12. 升级、备份与恢复

### 12.1 升级

```bash
# 1) 备份（见下）
# 2) 替换发布包目录，保留原 deploy/.env
tar -xzf sdwan-linux-amd64-<新版本>.tar.gz
cp 旧目录/deploy/.env sdwan-linux-amd64/deploy/.env
cd sdwan-linux-amd64
sudo bash scripts/install.sh --no-build   # 或重新 build
```

- 数据库迁移在启动时自动执行（只前进不重复）；
- 节点无需升级；如需升级 Agent，重新执行 `node-install.sh --controller ...`（不带 `--token` 会保留配置）。

### 12.2 备份

```bash
# 数据库（MySQL 逻辑备份）
docker exec sdwan-mysql sh -c 'exec mysqldump -uroot -p"$MYSQL_ROOT_PASSWORD" --single-transaction web_basic' \
  | gzip > sdwan-db-$(date +%F).sql.gz

# 配置文件与卷
tar -czf sdwan-conf-$(date +%F).tgz deploy/.env docker-compose.yml
docker run --rm -v sdwan_app-data:/data -v "$PWD":/backup alpine \
  tar -czf /backup/sdwan-data-$(date +%F).tgz -C /data .
```

### 12.3 恢复

```bash
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d mysql
sleep 30
gunzip -c sdwan-db-2026-01-01.sql.gz | \
  docker exec -i sdwan-mysql sh -c 'exec mysql -uroot -p"$MYSQL_ROOT_PASSWORD" web_basic'
docker compose --env-file deploy/.env -f deploy/docker-compose.yml up -d
```

> 节点侧数据（证书/状态）在 `/var/lib/sdwan`，可用 `node-install.sh --uninstall` 后重新入网；
> 建议定期备份该目录。

---

## 13. 附录 A：目录与文件说明

### 13.1 发布包

```
sdwan-linux-amd64/
├── sdwan-controller            控制器（内嵌 Web）
├── nebula                      Nebula 数据面二进制（测试/离线场景）
├── agent-install/              节点安装包（仅设置 AGENT_REPO 时打包，复制到节点执行）
│   ├── sdwan-agent
│   ├── nebula
│   ├── node-install.sh
│   └── configs/agent.yaml
├── configs/config.yaml         默认配置（compose 中以环境变量覆盖）
├── deploy/
│   ├── Dockerfile
│   ├── docker-compose.yml
│   ├── .env.example
│   └── .env                    install.sh 生成（含密钥，勿外传）
├── scripts/
│   ├── install.sh              控制面一键安装
│   ├── healthcheck.sh          健康检查
│   ├── build.sh                从源码构建
│   └── verify-release.sh       发布产物校验
├── docs/                       操作手册、部署文档、验收手册
└── VERSION.txt
```

### 13.2 服务器上的路径

| 路径 | 内容 |
|---|---|
| `deploy/.env` | 部署参数与密钥（600） |
| `/opt/sdwan/agent-install` | 节点安装包 |
| Docker 卷 `sdwan_mysql-data` | 数据库 |
| Docker 卷 `sdwan_app-data` | SD-WAN 数据（CA、配置） |
| Docker 卷 `sdwan_app-logs` | 控制器日志 |
| 节点 `/opt/sdwan` | Agent 与 Nebula |
| 节点 `/etc/sdwan/agent.yaml` | Agent 配置（含令牌，600） |
| 节点 `/var/lib/sdwan` | 状态、证书、Nebula 实例目录 |

---

## 14. 附录 B：配置项速查

| 环境变量 | 默认 | 说明 |
|---|---|---|
| `APP__APP__PORT` | 8080 | 控制器端口 |
| `APP__APP__ADMIN_PASSWORD` | — | 首次启动创建的管理员密码 |
| `APP__JWT__SECRET` / `APP__JWT__SECRET_PREVIOUS` | — | JWT 密钥（轮换期保留旧值） |
| `APP__MYSQL__DRIVER` | mysql | 必须为 mysql（compose 已设置） |
| `APP__MYSQL__DSN` | — | 需带 `clientFoundRows=true` |
| `APP__REDIS__ADDR` | — | Redis 地址 |
| `APP__SDWAN__ENABLED` | true | 是否启用 SDWAN |
| `APP__SDWAN__PUBLIC_URL` | — | 节点访问控制面的地址 |
| `APP__SDWAN__PKI_SECRET` | — | CA/私钥落库加密密钥 |
| `APP__SDWAN__CRYPTO_ALGORITHM` | aes | aes / sm4 |
| `APP__SDWAN__PRIVACY_MASK` | false | 审计/采集 IP 脱敏 |
| `APP__SDWAN__INVENTORY_REQUIRED` | compose 中 true | 设备必须先在库存登记并出库才能入网 |
| `APP__SDWAN__REGION_ID` | region-default | 所属区域编码（HA/多级时对应区域） |
| `APP__SDWAN__CONTROLLER__ENABLE_NEBULA` | false | 控制面是否托管数据面（默认否） |
| `APP__SDWAN__CONTROLLER__MTLS__ENABLED` | false | 管理通道 mTLS |
| `APP__SDWAN__CONTROLLER__MTLS__LISTEN` | 0.0.0.0:8443 | mTLS 监听 |
| `APP__SDWAN__CONTROLLER__HA__ENABLED` | false | 双活领导租约 |
| `APP__SDWAN__CONTROLLER__HA__TTL` | 15s | 租约时长（5s–10min） |
| `APP__SDWAN__CONTROLLER__SYNC_TOKEN` | — | 控制器间同步令牌 |
| `APP__SDWAN__CONTROLLER__REQUIRE_ENROLL_SIGNATURE` | false | 入网接口强制 HMAC 签名 |
| `APP__SDWAN__ENROLLMENT_TTL` | 24h | 入网令牌默认有效期 |

节点配置（`/etc/sdwan/agent.yaml`）：

| 配置项 | 说明 |
|---|---|
| `sdwan.agent.controller_url` | 控制器地址 |
| `sdwan.agent.enroll_token` | 首次入网令牌（领取后仍保留，重装可复用） |
| `sdwan.agent.interface` / `backup_interface` | 主/备链路 |
| `sdwan.agent.netwatch_interval` | 链路探测周期（默认 10s） |
| `sdwan.agent.manage_nebula` | 是否托管 Nebula（默认 true） |
| `sdwan.agent.heartbeat_interval` | 心跳间隔（默认 5s，最小 5s） |
| `sdwan.agent.device_id_file` | 不可变设备标识文件（默认 `/etc/sdwan/device-id`） |
| `sdwan.agent.web_listen` | 本地管理界面监听（默认 `0.0.0.0:8181`） |
| `sdwan.agent.web_pin_file` | 本地管理 PIN 文件（默认 `/etc/sdwan/web-pin`） |
| `sdwan.agent.setup_path` | 现场页面保存的控制器/令牌（默认 `state/setup.json`） |

---

## 15. 附录 C：从源码构建发布包

仅在需要自行出包时使用（开发/定制）。工程已拆分为两个仓库：

| 仓库 | 内容 | 产物 |
|---|---|---|
| [sdwan-controller](https://github.com/cctomato03/sdwan-controller) | 控制面（Web + API + PKI/策略/审计/仓储） | `sdwan-linux-*.tar.gz`、`sdwan-controller` 镜像 |
| [sdwan-agent](https://github.com/cctomato03/sdwan-agent) | 数据面（Agent + lighthouse/relay 角色 + 本地管理平台） | `sdwan-linux-*.tar.gz`（含 `node-install.sh`） |

```bash
# 1) 数据面
git clone https://github.com/cctomato03/sdwan-agent
cd sdwan-agent
bash scripts/build.sh --all            # dist/sdwan-linux-{amd64,arm64}.tar.gz

# 2) 控制面（建议与本仓库放在同一级目录，便于组合打包与协议校验）
cd ..
git clone https://github.com/cctomato03/sdwan-controller
cd sdwan-controller
bash scripts/check-protocol.sh ../sdwan-agent   # 协议副本一致性
bash scripts/build.sh --all --skip-web          # 控制面发布包
AGENT_REPO=../sdwan-agent bash scripts/build.sh --all   # 组合打包（附带 agent-install/）
```

依赖：Go 1.26+、Node 20+、pnpm、Docker（可选，用于出镜像）。

控制面发布包包含：控制器/Nebula、`deploy/`（含 compose 与 .env.example）、
`scripts/`（安装/健康检查/构建）、`docs/`、`VERSION.txt`。

出镜像（可选，供离线部署）：

```bash
docker build -f deploy/Dockerfile -t sdwan-controller:latest .
docker save sdwan-controller:latest -o deploy/sdwan-controller.tar
```

> 镜像内 `/app/agent-install` 是否存在取决于构建时是否设置 `AGENT_REPO`；
> 未打入时节点安装包从 sdwan-agent 仓库 Releases 获取。
