# SD-WAN 测试床

Docker 多容器组网测试环境：控制器 + 灯塔 + 成员节点 + 中继，验证 Nebula 数据面、
ZTP 入网、证书生命周期、策略、容灾与多虚拟网络隔离。

- **产品使用者验收**：[../../docs/SD-WAN系统功能验收测试手册.md](../../docs/SD-WAN系统功能验收测试手册.md)（含界面截图与 49 条逐条步骤）
- **技术复核结论**：[../../docs/技术指标核查报告.md](../../docs/技术指标核查报告.md)
- 控制器内置前端，起好后浏览器访问 `http://10.77.0.10:8090`（admin / Admin@123456）

## 一、前置条件

- Docker（Desktop 或 Engine），Linux 容器模式
- 可用的 `--cap-add NET_ADMIN` 与 `/dev/net/tun`
- Go 1.26+（构建二进制）

## 二、构建二进制产物

镜像从 `artifacts/` 拷贝二进制与前端产物，这些文件不入库（体积大，`testbed/artifacts/` 已在 .gitignore 中）。

测试床需要两个仓库（本仓库为控制面，Agent/Nebula 来自数据面仓库）：

```bash
git clone https://github.com/cctomato03/sdwan-controller
git clone https://github.com/cctomato03/sdwan-agent   # 与上一行同级
```

```bash
# Linux amd64（默认；同时构建前端 web/dist）
bash testbed/build-artifacts.sh

# 数据面仓库不在 ../sdwan-agent 时指定
AGENT_REPO=/path/to/sdwan-agent bash testbed/build-artifacts.sh

# 仅后端（机器没有 Node/pnpm 时）
SKIP_WEB=1 bash testbed/build-artifacts.sh

# 指定架构
ARCH=arm64 bash testbed/build-artifacts.sh
```

产物：`testbed/artifacts/{sdwan-controller,sdwan-agent,nebula,web-dist/}`。

> `web-dist/` 存在时，控制器在 `:8090` 同端口托管 Web 界面；不存在则只提供 API，
> 不影响组网与 RT 用例。

控制器默认同时监听 `:8443` 作为管理通道 mTLS（要求节点 mgmt 客户端证书），
Agent 在领取凭据后自动从 HTTP 切换到 `https://controller:8443`。

也可以从数据面仓库 [Releases](https://github.com/cctomato03/sdwan-agent/releases) 下载
`sdwan-linux-amd64.tar.gz` 解压后，把 `sdwan-agent`、`nebula` 拷入 `testbed/artifacts/`。

## 三、运行测试

```bash
# 1) 构建镜像（testbed/Dockerfile）
docker build -t sdwan-e2e:latest -f testbed/Dockerfile testbed

# 2) 上电 + 节点入网审批
bash testbed/scripts/up.sh
bash testbed/scripts/nodes.sh

# 3) 写入界面演示数据（安全域/策略/临时授权/区域/会话/审计）
bash testbed/seed-demo.sh

# 4) 打开界面（控制器同端口托管）
#    http://10.77.0.10:8090   admin / Admin@123456

# 5) 一键跑全部运行时用例
bash testbed/run-tests.sh

# 6) 查看结果
cat testbed/results/summary.json
```

脚本按自身所在位置定位，**可在任意目录执行**，不再依赖 `/root/sdwan-testbed`。

单个用例也可单独执行，例如：

```bash
bash testbed/tests/rt-16-multinet.sh   # 多虚拟网络双 tun
```

## 四、测试用例清单

| 脚本 | 覆盖指标 |
|------|---------|
| `rt-00-baseline.sh` | 基线：健康检查、节点台账、VIP、Nebula 进程 |
| `rt-01-connectivity.sh` | 1/23/30 组网连通、转发时延、默认放行 |
| `rt-03-enroll.sh` | 3/4 ZTP 入网延迟、证书准入 |
| `rt-06-rolechange.sh` | 2/6 角色变更 ≤30s、业务不中断、无残留 |
| `rt-08-cert.sh` | 8/9 证书续期轮转、身份校验 |
| `rt-15-relay.sh` | 15 中继越权隔离、控制权丢失 |
| `rt-32-dual-link.sh` | 32 主备双链路切换/回切（dummy 接口） |
| `rt-16-multinet.sh` | 14/16/39/45 多 VNet 双 tun、网段隔离 |
| `rt-23-handshake.sh` | 23 握手 <50ms、转发附加 <1ms |
| `rt-29-p99.sh` | 29 策略规模与 P99 |
| `rt-34-partition.sh` | 34 控制器失联互访保持 |
| `rt-43-bootstrap.sh` | 43 引导不可达安全等待 |
| `rt-44-session.sh` | 44/45/46 会话生命周期、隔离、审计 |

> `rt-15-relay.sh` 会吊销 node3，套件中放在最后执行，避免影响其它用例的连通性断言。

**扩展演练**（默认套件不包含，需要额外容器/数据卷，运行后会自行清理）：

```bash
bash testbed/tests/rt-35-ha.sh              # 双控制器共享库：租约唯一 + 停机接管
bash testbed/tests/rt-36-controller-sync.sh # 跨控制器策略/网络快照同步
```

## 五、目录说明

```
testbed/
├── Dockerfile              # ubuntu:22.04 基础镜像
├── build-artifacts.sh      # 构建 artifacts/ 下三个二进制
├── run-tests.sh            # 一键编排：上电 → 全部用例 → 汇总
├── controller-config.yaml  # 控制器配置
├── agent-config.yaml       # Agent 配置模板
├── scripts/                # 上电、节点、公共函数
│   ├── common.sh
│   ├── up.sh
│   ├── nodes.sh
│   └── run-all.sh
├── tests/                  # RT 用例
│   ├── lib.sh
│   └── rt-*.sh
└── artifacts/              # 构建产物（gitignore）
```

## 六、环境变量

| 变量 | 默认 | 说明 |
|------|------|------|
| `NET_CID` | `sdwan-net` | Docker 网络名 |
| `SUBNET` | `10.77.0.0/24` | 管理网段 |
| `CTL_IP` | `10.77.0.10` | 控制器地址 |
| `ADMIN_PASS` | `Admin@123456` | 管理员密码 |
| `IMG` | `sdwan-e2e:latest` | 测试镜像 |
| `NODE1_IP` / `NODE2_IP` / `NODE3_IP` | `10.77.0.11/12/13` | 节点管理地址 |
| `SKIP_WEB` | `0` | 设为 `1` 跳过前端构建 |

> 所有变量都支持在命令前覆盖，例如：
> `NET_CID=sdwan-lab SUBNET=10.99.0.0/24 CTL_IP=10.99.0.10 bash testbed/scripts/up.sh`

## 七、常见问题

**Q：管理通道 mTLS 启动失败？**
确认 `testbed/controller-config.yaml` 的 `sdwan.controller.mtls` 配置与容器端口 8443 未被占用；
自定义证书时同时提供 `cert_file`、`key_file` 与 `server_ca_file`。

**Q：界面打不开或只有 404？**
确认 `testbed/artifacts/web-dist/` 存在且镜像重新构建过；若构建时跳过了前端，
重新执行 `bash testbed/build-artifacts.sh` 并 `docker build` 即可。

**Q：想在界面里看到策略/会话数据？**
执行 `bash testbed/seed-demo.sh`，会通过管理面 API 写入演示数据（安全域/区域按编码去重，策略/授权会追加）。

**Q：容器启动后 tun 设备没出现？**
确认容器有 `--cap-add NET_ADMIN --device /dev/net/tun`，宿主内核 ≥5.0。

**Q：多网络节点第二个网络不通？**
系统已按网络 ID 派生独立 UDP 端口（`sdwanNebulaPortForNetwork`），不同网络在同一节点上
使用不同端口，不应冲突。若仍不通，检查 `ip route` 与证书网段覆盖。

**Q：测试机内存不足？**
单套测试床约需 1.5GB；并发跑多套建议 ≥4GB。
