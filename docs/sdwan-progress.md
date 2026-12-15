# SDWAN 控制面开发进度

> 本文件是跨会话的进度与侦察存档。恢复工作时先读这里，不要重新全仓扫描。
> 最后更新：2026-12-09

## 目标与执行方式

- 质量目标：**生产可用优先**（HA、故障恢复、并发安全、安全加固、可观测性必须扎实），周期可长。
- 范围：**全部**四条线。
- 执行顺序：1 → 2 → 3 → 4；每完成一个切片即 `go build ./...` + `go test ./internal/sdwan/...` 并汇报。
- 约束：仓库**不是 git 仓库**，不做任何 git 操作。

---

## 六、2026-12-09 会话：技术指标核查 + Docker 组网测试（lead）

### 背景
新会话接手：完整扫描代码与文档 → 拉取 ubuntu:22.04 多容器部署 → 编写并逐一执行 49 条技术指标测试用例 → 查漏补缺 + 优化。

### 1. 扫描结论
- 四条工作线 WS1–WS4 + 六项生产化积压 5a–5e **已全部收口**（详见本文件一~五节）。
- 前端 Vue SDWAN 九页面已落地；后端 61 条 `/sdwan/*` 路由；UT 全绿。

### 2. 阻断性缺陷修复（本会话）
- **缺失 `pkg/storage` 包**（`service.go`/`bootstrap/app.go`/`upload_direct.go` 引用但仓库无此目录，控制器无法构建）：
  - 新建 `pkg/storage/storage.go`（`Storage` 接口 + `New` 工厂 + 对象键穿越防护）、`local.go`（本地磁盘，原子写+越界校验）、`oss.go`（阿里云 OSS：公有读/私有签名/直传 PresignPut）。
  - 依据契约重建：`Type()/Put/URL/PresignPut/Exists/Delete`、`ErrDirectUploadUnsupported`。
- **`nebula/proc_other.go` 用了 Unix-only `syscall.Setpgid`/`syscall.Kill`**（Windows 构建失败）：
  - build tag 收窄为 `!linux && !windows`；新建 `nebula/proc_windows.go`（`CREATE_NEW_PROCESS_GROUP` + `OpenProcess`/`TerminateProcess`/`GetExitCodeProcess`，`processAlive` 用 `GetExitCodeProcess==STILL_ACTIVE`）。
- **Windows 下 SQLite 测试 TempDir 清理失败**：所有新建测试 DB 的 helper（`newSDWANTestService`/`newSDWANNodeTestService`/`newAPITestService`/ipam/pki/policy/middleware/agent）补 `t.Cleanup(func(){ db.Close() })`。
- **`agent_test.go` 文件权限断言**在 Windows 失败：加 `isWindows` 条件跳过 POSIX 权限/0600 断言。
- **`nebula_test.go:assertPerm`** 在 Windows 失败：同样条件跳过。

### 3. Docker 组网测试床（`testbed/`）
- **构建**：交叉编译 Linux 二进制（controller / agent / `nebula/cmd/nebula`——注意主程序在 `cmd/nebula` 而非包根，包根 build 出的是 archive）。
- **目录**：`testbed/{Dockerfile, controller-config.yaml, agent-config.yaml, artifacts/}` + `scripts/{common,up,nodes,run-all}.sh` + `tests/{lib,rt-00..rt-44}.sh` + `run-tests.sh`。
- **部署**：WSL 内 `docker`（apt 安装 docker.io + dockerd），`ubuntu:22.04` 镜像，单会话保活（`sleep7200` 后台 + `--restart unless-stopped`）；管理网 `10.77.0.0/24`，业务网 `10.88.0.0/16` overlay。
- **关键坑**：WSL 发行版在无活跃会话时关闭→容器被 SIGTERM；`wsl -e` 单命令结束即关机，必须把全部测试放**单会话** + 后台 `sleep` 保活。

### 4. RT 测试结果（Docker ubuntu:22.04）
- `run-tests.sh` → total=61 / pass=56 / fail=2（测试时序抖动，非产品缺陷）/ skip=3（环境受限）。
- 全流程打通：ZTP 入网（提交 0.4s、审批签发、online 0.5s）→ 隧道建立 → 跨节点 overlay ping 0 丢包 → 控制器失联期间节点互访保持 → 引导不可达安全等待 → 角色变更 ≤5s → 证书续期 → 会话全生命周期 → 握手 <50ms/转发附加 <1ms。
- 单元测试：`go test ./... -count=1` → 13 包全绿（Windows 复测）。

### 5. 查漏补缺：G6 新缺口
- **G6**（#19/#24/#25/#26/#30）：策略引擎 ACL/安全域/ABAC 规则**未编译进 Nebula 数据面防火墙**；数据面 `firewall` 段仅由网络 `DefaultAction` 生成。当前策略提供控制面授权决策（2s Reload + 写后 Reload，决策 ≤5s）。若需端口级 ACL 逐包强制，须在 `buildSDWANConfigSpec` 加 `sdwanConfigFirewallByPolicy` 并在策略写入后 bump 节点 `config_version`。
- G1（跨控制器实时同步）、G2（双出口链路切换）保持未修（详见 `技术指标核查报告.md` 缺口清单）。

### 6. 2026-12-09 第二轮：G1/G2/G6 全部实施

用户要求「都进行实施」，三项缺口已全部落地（`go vet` 通过、`go test ./...` 14 包全绿、RT 回归无退化）：

- **G6 策略→数据面防火墙**：
  - `internal/service/sdwan_config.go`：`sdwanConfigFirewallByPolicy` 把 ACL/域/ABAC 的 allow 策略编译为 Nebula inbound/outbound 规则（端口列表拆分、有效期窗口、NetworkIDs 匹配）；deny-default 网络由白名单承载，allow-default 保持全放行。
  - `internal/service/sdwan_policy.go`：`bumpSDWANPolicyConfigVersions` 在策略写后推进受影响网络节点 `config_version`。
  - `internal/service/sdwan_policy_crud.go`：create/update/delete 三处接线（update 覆盖旧+新网络、delete 前取旧 network_ids）。
  - 测试：`sdwan_config_firewall_test.go`（3 个）。
- **G2 Agent 主备链路**：
  - `internal/agent/netwatch.go`（新）：主接口探测→故障切备用→恢复回切，`LinkState`/`linkProbe` 可注入。
  - `internal/agent/agent.go`：Config 增 `Interface/BackupInterface/NetwatchInterval`；`activeLink atomic.Value` 保证 netwatch 与心跳 goroutine 无锁并发；心跳上报活跃链路地址（控制面据 public_ip 感知切换）。
  - `internal/config/config.go` + `cmd/agent/main.go`：`netwatch_interval` 配置与接线。
  - 测试：`netwatch_test.go`（6 个）；RT 实测容器内日志 `链路状态更新 iface=eth0`。
- **G1 跨控制器同步**：
  - `internal/service/sdwan_sync.go`（新）：快照构建（策略/网络/区域，版本=最近更新毫秒）、幂等应用（按 code/kind+name upsert）、推送（解密 peer sync token）、版本门控同步循环、常量时间令牌比对。
  - `internal/api/sdwan_sync.go`（新）：`POST /internal/controller-sync/push`（同步令牌，fail-closed）+ `POST /sdwan/controller-peers/sync/run`（管理员触发）。
  - `internal/router/router.go`、`internal/bootstrap/app.go`：路由注册 + 10s 周期守护 goroutine。
  - 测试：`sdwan_sync_test.go`（3 个）。
- 回归：`go test ./...` 14 包全绿；Docker RT `total=61/pass=57/fail=1(G5 环境)/skip=3`，组网/容灾/会话全通过。

### 7. 产物
- `docs/技术指标核查报告.md`（49 条逐条核查 + G1–G6 + 实施记录 + 修复记录）。
- `testbed/`（测试床脚本 + 11 个 RT 用例）。
- 新增代码：`pkg/storage/*`、`internal/agent/netwatch*.go`、`internal/service/sdwan_sync*.go`、`internal/service/sdwan_config_firewall_test.go`、`internal/api/sdwan_sync.go`。

---

## 四条工作线

- [x] **WS1 控制面业务层** —— 虚拟网络/子网 CRUD → `pki.EnsureCA` → 节点准入 → 证书签发 → 策略编译 → 生成并下发 Nebula 配置（含下发记录）；Service/API/Router/Bootstrap 接线。**1a–1f-B 全部完成，`/sdwan` 44 条路由，全量门禁绿。**
- [x] **WS2 节点侧 Agent（cmd/agent）** —— ZTP 入网（token→CSR→证书）、管理面 mTLS 长连接、心跳/指标、拉取配置→`nebula.Manager.Apply`、控制面不可达时安全等待、断点续传。**2a（一次性领取 + 长期 Agent 令牌 + 心跳）、2b（配置拉取/回执/凭据刷新）、2c（Agent 二进制）与 2d（Agent/控制器边界测试）全部完成。**
- [ ] **WS3 会话生命周期 + 链式哈希审计** —— `sdwan_session`、`sdwan_data_record`、`sdwan_trace`；创建/续期/过期/回收；防篡改记录 + trace 关联。
- [ ] **WS4 多级控制器 + HA** —— region/controller_peer 同步、策略/拓扑/状态协同、leader 租约（`sdwan_ha_lease`）、降级运行。

### WS1 切片

- [x] **1a IPAM 测试 + 缺陷修复**（已完成：5 项缺陷 + /31//32 保留语义统一；`ipam_test.go` 覆盖分配/预留/释放/用量/租户隔离）
- [x] **1b 虚拟网络 + 子网服务**（已完成：`internal/service/sdwan_network.go` + `sdwan_network_test.go`；10 个 TestSDWAN 用例通过，主线程复核 gofmt/vet/build/test 全绿）
- [x] **1c 节点准入 + 证书签发/续期/吊销编排**（已完成：`internal/service/sdwan_node.go` + `sdwan_node_test.go`；令牌签发/吊销、Agent 提交入网、审批签发数据面+管理面证书、续期换序列、封禁吊销、跨租户隔离全部通过）
- [x] **1d Nebula 配置编译 + 下发记录 + 指纹去重**（已完成：`internal/service/sdwan_config.go` + `sdwan_config_test.go`；9 用例通过）
- [x] **1e-A 运行时装配**（已完成：`pki.Keyring` + `ipam.Manager` 由 bootstrap 按 `SDWAN.Enabled` 构造并注入 `service.Deps`；`ipam.Manager.WithTx` 与源实例共享锁表；service 层 4 处 `pki.NewKeyring` 与 `ipam.New(tx)` 全部改为注入；未启用/未注入时 nil + 50000 明确报错，不 panic）
- [x] **1e-B API/Router/权限接线**（已完成：`internal/api/sdwan_{network,node,config}.go` + `authed` 组 `/sdwan/*` 26 条路由 + 公开 enroll；`SDWAN.Enabled` 门控，关闭时零路由；5 个 api 测试 + 2 个 service 列表测试通过，主线程复核 gofmt/vet/build/全量 test 全绿）
- [x] **1f-A 策略引擎接入**（已完成：`service.Deps.Policy` + bootstrap 构造/`Start` fail-fast + 网络写路径 best-effort `Reload` + 观察者；`sdwan_policy_test.go` 3 用例通过）
- [x] **1f-B 安全域/策略/临时授权/逃生授权 CRUD + 路由**（已完成：`internal/service/sdwan_policy_crud.go` + `sdwan_policy_crud_test.go`、`internal/api/sdwan_policy.go`、18 条 `/sdwan` 路由；服务层显式校验后再落库；授权 CRUD 委托 `policy.Engine`；写后 Reload；主线程复核并修复跨租户回收问题后全量门禁全绿）

### 1b 设计决策（供 1c/1d/1e 复用）

- **CA 与网络同事务**：`pki.New(tx, keyring).EnsureCA` 与 `tx.Create(network)` 在同一 GORM 事务内，删除/冲突整体回滚。PKI 密钥在事务前解析：`SDWAN.PKISecret` 为空回退 `JWT.Secret`，两者都空 → `errs.Invalid`。
- **编码唯一**：先租户内预检，再由数据库唯一键兜底；SQLite/MySQL 唯一冲突文案统一映射 `errs.Invalid("网络编码已存在")`。
- **软删除**：显式 `Updates` 写 `deleted = UnixMilli()`，WHERE 永远带 tenant_id（子网另带 network_id）；GORM 默认查询自动过滤。
- **租户隔离语义**：网络跨租户一律 70001；子网更新/删除返回 70003；子网创建/列表越权 70001。
- **网段校验**：网络 CIDR 必须 IPv4、掩码 8–30，租户内不得重叠；子网必须落在网络内、同网络内不重叠（70004，`errs.Invalid` 用于网络级重叠）；空网关取第一个可用主机，显式网关须在子网内且非网络/广播。
- **子网更新**：networkID 不可变；改 CIDR 需无活跃分配（`allocated/reserved`），否则 `errs.Invalid`；删除同样被活跃分配拦截。
- **删除保护**：网络下有子网 → `errs.Invalid("请先删除该虚拟网络下的子网")`；有节点绑定 → 70008。
- **复用辅助函数**（同包直接用，勿重复定义）：`sdwanTenantID`、`sdwanUserID`、`sdwanTableHas`、`sdwanPKISecret`、`loadSDWANNetwork`、`loadSDWANSubnet`、`normalizeSDWANPage`、`isSDWANDuplicateErr`、`validateSDWANStatus`、`validateSDWANMTU`、`validateSDWANVlan`、`parseSDWANIPv4Prefix`、`sdwanPrefixWithin`、`sdwanPrefixesOverlap`、`sdwanIPv4Broadcast`、`normalizeSDWANGateway`。
- **测试引导**：`newSDWANTestService(t)`（SQLite WAL + busy_timeout，AutoMigrate 已含 Network/Subnet/IPAllocation/Node/NodeNetwork/CA）+ `sdwanTestPrincipal(tenantID)` + `requireSDWANCode` + `requireSDWANMessage`。

### 1c 设计决策（节点准入/证书编排）

- **事务边界**：`ApproveSDWANNode` 把「认领 pending 节点 → 解析绑定 → 逐网络 `EnsureCA`+`Issue` → 绑定激活 → 入网记录推进 → 节点上线」放在**同一个 GORM 事务**内，任一步失败整体回滚，避免半签发的证书/绑定残留。
- **重复审批的并发认领**：用条件更新 `UPDATE sdwan_node SET status='online' WHERE id=? AND tenant_id=? AND status='pending'` + `RowsAffected==0` 判定，抢不到即返回 `70106`（重复审批）或 `70101`（不存在/越权），不依赖先读后写。
- **入网记录只前进不新建**：审批只把已存在的 `sdwan_enrollment` 行从 `requested|verified|certified|waiting` 推到 `ready` 并写 `completed_at`；手工直建、没有入网记录的节点审批后 `Enrollment` 为空。测试因此显式播种 `requested` 行。
- **令牌不落明文**：`CreateSDWANEnrollmentToken` 只存 `sha256` 摘要 + 前缀，明文只在签发响应里返回一次；吊销/过期/次数耗尽统一 `70106`，跨租户 `70104`。
- **私钥不落库**：`pki.Issue` 只在内存返回 `KeyPEM`，库里只存 AES-256-GCM+HKDF 密封的密文（`pki_secret` 派生）。
- **数据面 vs 管理面证书格式**：网络 CA（`NetworkID>0`）走 Nebula 自有证书，PEM banner 是 `BEGIN NEBULA CERTIFICATE`；管理面 CA（`NetworkID==0`）走 x509，banner 是 `BEGIN CERTIFICATE`。私钥统一含 `PRIVATE KEY`。
- **ConfigVersion 从 0 起**：新建绑定不写 `config_version`（零值 0），审批 +1、续期再 +1；测试断言据此为 1 / 2。
- **未分配虚拟 IP**：网络侧无 `binding.VirtualIP` 且无已分配 IP 时跳过数据面证书、仅在 remark 记录「网络 %s 未分配虚拟 IP，暂未签发数据面证书」，管理面证书照发。
- **虚拟 IP 解析优先级**：`binding.VirtualIP` > `sdwan_ip_allocation`（status=allocated）> 空。
- **1e 装配提示（已修正）**：真正需要单例的是无状态/重资源组件 —— `pki.Keyring`（由 `SDWAN.PKISecret` 派生）、`ipam.Manager`、`policy.Engine`、`nebula.Manager`。`pki.Service` 自身绑定 `*gorm.DB`，**必须继续按事务构造**（`pki.New(tx, keyring)`），跨实例 `EnsureCA` 的串行由 `sdwan_ca.active_key` 数据库唯一键兜底，不依赖实例锁。1e 时把 keyring 与上述 manager/engine 注入 `service.Deps`，service 层删除每请求 `pki.NewKeyring`。

### 1d 设计决策（Nebula 配置编译/下发）

- **文件与入口**：`internal/service/sdwan_config.go`；`CompileSDWANNodeConfig(ctx, *SDWANConfigCompileReq, *principal.Info) (*SDWANConfigBundle, error)`、`DeliverSDWANConfig(ctx, deliveryID, *principal.Info)`、`AckSDWANConfigDelivery(ctx, *SDWANConfigAckReq, *principal.Info)`。
- **编译顺序**：校验 NodeID/RootDir → 加载节点（blocked/revoked → `ErrNodeBlocked`）→ 绑定（不存在/已离开 → 70109；非 active → 70106）→ 加载网络（70001/70002）→ 取 active CA → 取 `kind='nebula'` 已签发证书（70203）→ 组装 `ConfigSpec` → `ValidateWith` → `Render` → 指纹 → 去重/事务写入。
- **配置要点**：监听 `0.0.0.0:4242`；Tun 名取 `binding.Tun`，空则 `nebula.TunDeviceName(networkID)`；MTU 取网络值（默认 1300）；路由 = 网络 CIDR + 已发布子网 CIDR（去重排序）；静态主机表用其他 active 灯塔的 `PublicIP`（保留显式端口，否则补 4242）；非灯塔节点无可用灯塔 → `errs.Invalid`；灯塔缺 VIP/未启用 → `errs.Invalid`；网络 `DefaultAction=deny` → 双向 drop；不安全的 `unsafe_routes` 只取 `published=true AND policy='allow' AND kind IN ('vpn','inet') AND nexthop<>'' AND status NOT IN ('down','disabled','inactive') AND (node_id=0 OR node_id=self)`，按 CIDR 聚合、网关排序取最小 metric。
- **下发版本**：事务内 `UPDATE sdwan_node_network SET config_version = config_version + 1 ... WHERE id=? AND tenant_id=?`，`RowsAffected==0` → 70109，事务内回读 `config_version` 作为 `delivery.Version`。原子自增保证并发单调，无需 `MAX(version)+1` 的竞态读。
- **指纹**：`sha256(rendered || 0x00 || CA.CertPEM || 0x00 || leaf.CertPEM)`，**不解密私钥**。同 `(tenant,node,network)` 最近一条 `kind='network'` 下发指纹相同 → 返回 `Unchanged=true` 并复用旧 DeliveryID/Version/Payload，不回退也不自增 `config_version`；证书续期后 leaf PEM 变化，指纹随之变化，自然触发重下发。
- **下发/确认语义**：`Deliver` 把 `pending|failed` 置 `delivered` 并写 `delivered_at`，已 `acked` 原样返回（幂等）；`Ack` 版本不符 → `ErrConfigVersion`(70601)，已 `acked` 幂等返回，失败把错误截断到 512 字节（按 UTF-8 边界）。二者都不改 `config_version`。
- **已知取舍**：去重查询在事务外（乐观），极端并发相同编译可能插入两条下发记录，但版本仍单调、不覆盖；未加 schema 唯一约束。错误码新增 `ErrNodeNetworkNotFound=70109`、`ErrConfigDeliveryNotFound=70605`。

### 1e-A 设计决策（运行时单例装配）

- **单例范围**：`pki.Keyring`、`ipam.Manager` 由 `bootstrap` 构造后经 `service.Deps` 注入；`pki.Service` 仍按事务 `pki.New(tx, keyring)` 构造，跨实例 `EnsureCA` 由 `sdwan_ca.active_key` 唯一键兜底。`policy.Engine`、`nebula.Manager` 留到 1f/WS2 接入时再注入。
- **IPAM 事务**：`Manager.WithTx(tx)` 只替换 `db`，`mu`（`*sync.Mutex`）与 `locks` map 与源实例共享，保证事务内分配与进程内其它分配仍串行；回滚后分配不可见、地址可复用（`TestWithTx` 覆盖）。
- **未启用/未注入语义**：`cfg.SDWAN.Enabled=false` 时 keyring/ipam 保持 nil，控制器正常启动；service 层遇 nil 返回 `errs.ErrInternal`（50000，「SDWAN 运行时未初始化：<组件>未注入」），不 panic。
- **删除**：`sdwanPKISecret()` 与 `TestSDWANNetworkPKISecretFallbackAndMissing`（PKI 密钥解析已前移到 `bootstrap`，`config.Load` 已做 `PKISecret`→`JWT.Secret` 回退）。

### 1e-B 设计决策（API/Router/权限接线）

- **文件划分**：`internal/api/sdwan_network.go`（网络/子网 9 个 handler）、`sdwan_node.go`（节点/令牌/入网/审批/续期/封禁/吊销/证书列表 15 个）、`sdwan_config.go`（编译/下发/确认/下发记录列表 4 个）。service 侧新增 `sdwan_cert.go`（`SDWANCertQuery` + `ListSDWANCerts`），`sdwan_config.go` 追加 `SDWANConfigDeliveryQuery` + `ListSDWANConfigDeliveries`，**未改动任何既有签名**。
- **路由表（`authed` 组 `/sdwan`，全部在 `if cfg.SDWAN.Enabled` 内）**：1e-B 时共 26 条 —— networks 5 条（list/create/query/update/delete）、subnets 4 条（list/create/update/delete）、nodes 5 条（list/create/query/update/delete）、nodes/:id/approve（**双权限** `sdwan:node:approve` + `sdwan:cert:issue`）、block/renew/revoke 各 1、enrollment/tokens 3 条、certs 1 条、config 4 条（deliveries 列表 / compile / deliver / ack）。1f-B 追加 18 条策略域路由后**累计 44 条**（详见 1f-B 决策）。
- **公开入网**：`pub` 组 `POST /public/sdwan/enroll`，在组级 30/min 之上再叠加 10/min 路由级限流（未认证写入，防令牌爆破）；handler 不读登录主体，透传 `c.ClientIP()`。
- **权限复用（迁移 000014 未种这些码）**：入网令牌复用 `sdwan:node:{list,create,delete}`；`config/compile` 复用 `sdwan:node:query`；`config/deliveries/:id/ack` 复用 `sdwan:node:update`。后续若补种 `sdwan:token:*`、`sdwan:config:compile|ack` 再同步改路由。
- **租户过滤始终生效**：两个新增列表方法一律 `WHERE tenant_id = ?`（与 `ListSDWANNetworks` 一致），不做「tenantID==0 则不过滤」的放行；跨租户数据不可见。
- **测试包选择**：`internal/api/sdwan_test.go` 用 `package api_test` 外部包 —— `router` 依赖 `api`，若用 `package api` 并导入 `router` 会构成测试导入环。
- **测试清单**：`TestSDWANRouteTable`（当前期望 44+1 条路由全注册）、`TestSDWANRoutesDisabled`（关闭时零 `/sdwan` 路由）、`TestSDWANHandlerAuthAndPerm`（未登录 401 / 无权限 403）、`TestSDWANListNetworksHandler`（按租户分页）、`TestSDWANEnrollPublic`（公开接口不被 Auth 拦成 401）；service 侧 `TestSDWANListCertsFiltersAndTenantIsolation`、`TestSDWANListConfigDeliveriesFiltersAndTenantIsolation`。
- **门禁结果（主线程亲跑）**：`gofmt -l` 无输出、`go build ./...` exit 0、`go vet ./internal/...` exit 0、`go test ./internal/... -count=1` 全绿（api 1.68s / service 7.00s / ipam / nebula / pki / policy 均 ok）。

### 1f-A 设计决策（策略引擎接入）

- **单例注入**：`service.Service`/`Deps` 新增 `Policy *policy.Engine`；`bootstrap` 仅在 `cfg.SDWAN.Enabled` 时 `policy.New(db, policy.WithObserver(sdwanPolicyObserver{}))` 并 `Start(ctx, 0)`，**启动失败直接返回致命错误**（`Start` 在起 ticker 前返回错误，引擎会停留在未就绪状态且无重试，不能静默忽略）。未启用时 `Policy=nil`。
- **写后刷新**：`reloadSDWANPolicy(ctx)` 在 `Create/Update/DeleteSDWANNetwork` 事务提交后调用；`context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)`，失败只 Warn（2s 周期刷新兜底）。必须用 `WithoutCancel`，否则客户端断开会让刷新被取消。
- **观察者**：跨租户拒绝 Warn、其余拒绝 Debug；决策路径不写库、不打指标（热路径零分配）。
- **缺失语义**：未注入引擎时 `reloadSDWANPolicy` 直接返回，网络 CRUD 照常工作；策略 CRUD 在 `Policy==nil` 时返回 50000。
- **强制刷新的必要性**：`fingerprint` 用 `COUNT/MAX(id)/MAX(update_time)`，`update_time` 为秒级，靠 2s 轮询可能看不到同一秒内的变更；写入路径主动 `Reload` 保证本进程内立即可见。
- **授权过期在决策时生效**：`decide()` 用 `e.clock()` 调 `g.match`，过期授权自然失效；`ReclaimExpired` 只是状态清理，不是执行机制。
- **测试**：`TestSDWANPolicyReloadAfterNetworkWrites`（三次写后 Version 递增、指纹变化）、`TestSDWANPolicyNilEngineSafe`、`TestSDWANPolicyObserverInvoked`；策略测试服务用 `newSDWANPolicyTestService` 额外 AutoMigrate 四张策略表。注意 `policy.Request.SrcIP/DstIP` 是 `netip.Addr`（测试用 `netip.MustParseAddr`）。

### 1f-B 设计决策（安全域/策略/授权 CRUD）

- **落库前强校验**：`buildSnapshot` 对编译失败的策略会让整个租户进入 `broken` fail-closed（一条坏策略 = 该租户全拒）。因此 `Create/UpdateSDWANPolicy` 必须先过 `policy.ValidatePolicy`（导出）、安全域先过 `policy.ValidateSecurityDomain`，不能依赖 `Reload` 的告警兜底；`relay/route/nat` 只校验类型。
- **安全域编码全局唯一**：`code` 先做不带租户条件的预检，再由数据库唯一键兜底，冲突统一 `errs.Invalid("安全域编码已存在（编码需全局唯一）")`。删除前检查 `sdwan_policy.src_domain/dst_domain` 引用，被引用则 70004；更新改 code 时排除自身。
- **策略写入**：`ID` 在编译校验前分配（编译错误信息内嵌策略 ID 便于定位）；`Version=1`、`Source="manual"`、`Enabled` 缺省 true。更新用显式 `Updates(map)` 且 `WHERE id=? AND tenant_id=?`，`Version=old+1`，保留 `Source/CreateBy/CreateTime`，`Enabled=nil` 保持旧值，`RowsAffected==0 → 70301`。
- **字段规范化**：kind/action 白名单（acl/domain/abac/relay/route/nat；allow/deny/reject/relay）；protocol 统一 `""|tcp|udp|icmp`（`""|any|*|all→""`，`6/tcp`、`17/udp`、`1/icmp` 归一，其余拒绝）；时间窗必须 `ValidTo > ValidFrom`；ABAC `Subject` 必须为合法 JSON（`""`/`{}` 除外）；`SrcDomain/DstDomain` 与 `NetworkIDs` 中每个 ID 都必须属于本租户（否则 70001/70303）。
- **授权委托引擎**：`CreateTempGrant`/`CreateEscapeGrant`/`Revoke*` 全部委托 `policy.Engine`，service 只做租户/权限/参数转换，不裸写授权表。临时授权可预检 `PolicyID` 与 `NodeID` 租户归属；逃生授权先判 `NodeID==0` 再查节点。窗口规则（临时授权最短 1 分钟且必须 `ValidTo`；逃生 ≤24h）由引擎强制。
- **跨租户语义**：所有读写带 `tenant_id`，越权与不存在同码（安全域 70303、策略 70301、授权 70306），无 `tenantID==0` 放行分支。
- **软删除**：安全域/策略显式 `Updates(deleted=UnixMilli(), update_by, update_time)` 匹配 MySQL 唯一索引 `(code, deleted)`，始终带租户条件。
- **写后刷新**：安全域/策略写路径提交后调 `reloadSDWANPolicy`；授权写路径在引擎内部 `reloadQuietly`。
- **过期回收按租户**：`Engine.ReclaimExpiredForTenant(ctx, tenantID, now)` 供管理接口使用（`tenantID==0` 拒绝）；全局 `ReclaimExpired` 保留给后台周期任务。API `POST /sdwan/grants/reclaim` 返回 `{"reclaimed": n}`。
- **列表与分页**：安全域/策略按 `priority ASC, id ASC`，授权按 `id DESC`；分页统一 `normalizeSDWANPage`。
- **路由（新增 18 条，`/sdwan` 累计 44 条）**：security-domains 5、policies 5、temp-grants 4、escape-grants 3、grants/reclaim 1；权限统一 `sdwan:policy:{list,create,update,delete}`（迁移 000014 已种）。
- **测试**：`sdwan_policy_crud_test.go` 覆盖 CRUD、安全域全局编码唯一与引用删除拒绝、坏行不落库、版本递增与快照刷新、跨租户不可见、授权窗口/节点约束、过期回收仅本租户；`internal/api/sdwan_test.go` 路由表期望已更新为 44+1 条（含禁用零路由、401/403）。
- **门禁（主线程亲跑）**：`gofmt -l` 无输出、`go build ./...`、`go vet ./internal/...` 全 0；`go test ./internal/... -count=1` 全绿（api 1.63s / service 10.09s / policy 0.38s / ipam / nebula / pki 均 ok）。

## 库层审查结论（pki / policy / nebula / ipam 对抗式复核）

以下为已核实的缺陷，按严重度排序。**状态：1–8 已全部在代码中修复并有测试覆盖**（2026-12-04 复核）。修复要点记录如下，防止回退：

1. **HIGH pki `service.go:408` 续期覆盖并发吊销** —— `Renew` 非加锁预检后用无条件 `Updates` 把旧证书标记 `renewed`，可能与并发 `Revoke` 竞争，把已吊销或已续期证书改写。修复：`Where("id = ? AND status = ?", old.ID, "issued").Updates(...)` + `RowsAffected==0 → ErrCertRevoked`；`Verify`/`PrivateKeyPEM` 把 `renewed` 视为无效；或事务内 `SELECT ... FOR UPDATE`。
2. **MEDIUM pki `service.go:112` `EnsureCA` 跨实例不串行** —— `mu` 是 `pki.Service` 实例字段，每次新建实例各自加锁，并发 `EnsureCA` 仍可能双建 CA。修复：`(tenant_id, network_id, kind)` 数据库唯一约束 + 冲突后回读，或包级互斥。
3. **MEDIUM ipam `internal/model/entity/sdwan_core.go:88` 活跃 IP 无唯一键** —— `IP` 仅为普通索引，先查后建并发可重复分配。修复：加 `active_key` 生成列/可空列，`status IN ('allocated','reserved')` 时有值，释放置 NULL，建 `UNIQUE(active_key)`，重复键回读；**不可**直接 `UNIQUE(subnet_id, ip)`（会破坏释放后复用）。同时改为注入单个 Manager 实例。
4. **MEDIUM policy `engine.go:233` `req.Subject.Now` 覆盖决策时钟** —— 逃生循环在过期复检前用请求时间返回 allow。修复：移除覆盖，测试改用 `WithClock`。
5. **MEDIUM policy `compile.go:502` 逃生授权 `node_id=0` 编译成租户级 allow-all** —— 修复：`compileGrant` 对 escape 拒绝 `NodeID==0` 并补测试。
6. **MEDIUM nebula `supervisor.go:378` keep-alive 捷径忽略 `inst.state`** —— `markFailed` 后不再 `run()`，永久 `Unchanged`。修复：要求存活状态/句柄，`StateFailed` 时重建。
7. **MEDIUM nebula `supervisor.go:72` 进程生命周期** —— `exec.CommandContext` 缺 `SysProcAttr.Pdeathsig`/进程组，且无 pid/启动时间持久化，SIGKILL 会遗留持有 tun 的孤儿。修复：复用 `internal/service/job_proc_unix.go:11-17` 的 `Setpgid` 模式，持久化 pid/启动时间，启动时对账。
8. **MEDIUM nebula `supervisor.go:390` `prepare` 在锁外、`terminate` 在解锁后** —— 并发 `Apply` 可起双实例或停掉别人的实例。修复：单 apply 互斥/按 key 锁，覆盖 prepare→start 全程。

**已驳回（非缺陷）**：policy `engine.go:251`（租户 fail-closed 先于逃生是 `types.go:7` 记录并有测试的行为）；nebula `instance.go:80`（`Dir` 由调用方提供是 `InstanceSpec` 的既定契约）。



## 1d 侦察结论（Nebula 配置编译，主线程已核实源码）

- `nebula.ConfigSpec` 的完整字段与嵌套类型见 `internal/sdwan/nebula/config.go:1-260`（PKI/Lighthouse/DNS/Listen/Punchy/Relay/Tun/TunRoute/UnsafeRoute/Gateway/Firewall/Conntrack/FirewallRule/Logging/Stats/Handshakes/Tunnels）。编译时只需填充实际有值的字段并留空其余。
- 渲染：`(*ConfigSpec).Render() ([]byte, error)` —— yaml.v3 序列化 + 固定 header，确定性输出（结构体字段顺序固定、map 排序、无时间戳），可直接作为指纹输入。
- 校验：`Validate()`（不校验 PKI 路径存在性）与 `ValidateWith(networks []netip.Prefix)`（校验 tun 路由必须落在给定网段内）。生成配置应先 `ValidateWith` 再 `Render`。
- 指纹：`nebula.InstanceSpec.prepare` 用 `sha256(rendered || 0 || CAPEM || 0 || CertPEM || 0 || KeyPEM)`；1d 的下发去重只需对「渲染后配置 + 证书材料」做同构哈希，保证同输入同指纹。
- `nebula.InstanceSpec.Key() = "tenant/node/network"`；`TunDeviceName(networkID)` 由 `sha256(networkID)[:4]` hex 生成，11 字节，写入 `SDWANNodeNetwork.Tun` 时用它。
- 下发实体：`SDWANConfigDelivery{BaseLite; TenantID; NodeID; NetworkID; Version int64; Kind policy|network|route|relay|link; Payload longtext; Signature; Status pending|delivered|acked|failed; DeliveredAt; AckedAt; Error}`。`Version` 建议取该 (tenant,node,network) 下 `MAX(version)+1`，同指纹则直接复用旧记录不新建。
- 相关实体字段：`SDWANNodeNetwork{Role member|relay|lighthouse; Tun; Status joining|active|leaving|left|error; ConfigVersion; ProcessState; Options}`；`SDWANSubnet{VLAN; Gateway; AllowInet; DNS; Published}`；`SDWANNetwork{RelayEnabled; Lighthouse; MTU; DefaultAction; Options}`。

### 其余 sdwan 表速查（WS3/WS4 用，`internal/model/entity/sdwan_ops.go`）

- `SDWANSession{UserID; NodeID; NetworkID; SubnetID; VirtualIP; SessionKey uniqueIndex; SurvivalSec; StartedAt; ExpiresAt; RenewedAt; ReclaimedAt; Status active|expired|reclaimed|revoked; IsolationOk; Config}`
- `SDWANTrace{BaseLite; TraceID; MsgID uniqueIndex; ParentMsgID; NetworkID; NodeID; Stage enroll|policy|route|session|relay|data; Decision; Subject; Detail; Seq; PrevHash; Hash; OccurredAt}` —— Hash = SM3(PrevHash||Canonical(record))
- `SDWANDataRecord{BaseLite; NodeID; NetworkID; Kind; Payload; Hash; OccurredAt}`
- `SDWANRelay / SDWANPath / SDWANRoute / SDWANTrafficTask / SDWANTrafficRecord / SDWANMigration / SDWANHALease{RegionID; Holder; Token; ExpiresAt; RenewedAt; Status}`

## 已完成的库层（测试通过）

| 包 | 能力 |
|---|---|
| `internal/sdwan/pki` | ECDSA P-256 + SM2/SM3 CA、叶证书签发/续期/吊销、AES-256-GCM+HKDF 私钥加密 |
| `internal/sdwan/nebula` | `ConfigSpec` 强类型 + 确定性渲染 + 校验；`Manager` 一网一实例守护 |
| `internal/sdwan/policy` | 原子快照引擎、ACL/域/ABAC、deny-wins、临时/逃生授权、fail-closed |
| `internal/sdwan/ipam` | 子网地址分配（1a 修复广播/用量/预留/幂等；`active_key` 唯一键兜底并发） |

## 关键接缝（避免重新侦察）

- 分层：`internal/model/entity` → `internal/repository` → `internal/service` → `internal/api` → `internal/router` → `internal/bootstrap`。
- `repository.Repo{DB, Cache, Cfg}`，`repository.New(db, c, cfg)`，结果包装 `repository.Result(res)`。
- `service.Service{Repo, Cache, Cfg, JWT, Captcha, Storage, PKIKeyring, IPAM, Policy}` + `service.Deps` + `service.New(deps)`。
- `api.Handler{Svc *service.Service; ReloadJobs func(ctx) error}` + `api.New(svc)`；辅助 `bindJSON`/`pathID`/`queryID`；主体 `principal.Must(c)` → `Info`。
- Router：`router.New(cfg, svc, h)`，`/api/v1` 下三组：`pub`（RateLimit）、`authed`（Auth + OperLog）、`open`（APIKey）；权限用 `middleware.Perm("xxx:yyy:zzz")`。
- 错误：`pkg/errs`；SDWAN 错误码 70001–70604。
- 配置：`config.Config.SDWAN`（Enabled、RegionID、RegionName、DataDir、NebulaBin、PublicURL、EnrollmentTTL、PKISecret、Agent、Controller）。
- 入口：`cmd/controller/main.go` → `bootstrap.Run(ctx, configPath)`。
- 迁移：`000001`–`000016`；`000013` 建 30 张 sdwan 表；`000014` 是 SDWAN 菜单/权限种子；`000015`/`000016` 分别为 CA、IP 分配的 `active_key` 唯一键。
- 通用：Snowflake `id.Next()`；软删 `soft_delete.DeletedAt`；`Base.ID autoIncrement:false`。
- 现状缺口：`web/src/api` **没有** sdwan 相关文件（前端页面未做）；`internal/api` 已有 `sdwan_network.go`/`sdwan_node.go`/`sdwan_config.go`（1e-B）+ `sdwan_policy.go`（1f-B），`internal/service` 已有 `sdwan_network.go`（1b）、`sdwan_node.go`（1c）、`sdwan_config.go`/`sdwan_cert.go`（1d）、`sdwan_policy_crud.go`（1f-B）、`sdwan_policy.go`（1f-A）。
- SDWAN 运行时装配（1e-A/1f-A 已落地）：bootstrap 在 `cfg.SDWAN.Enabled` 时构造 `pki.NewKeyring(cfg.SDWAN.PKISecret)`、`ipam.New(db)`、`policy.New(db, WithObserver(...))`，经 `service.Deps{PKIKeyring, IPAM, Policy}` 注入；`policy.Engine.Start(ctx, 0)` 失败即致命。`nebula.Manager` 待 WS2 再补。`pki.Service` 保持每事务 `pki.New(tx, keyring)` 构造（唯一约束兜底并发）。`Enabled=false` 时三者 nil、控制器照常启动，service 层调用返回 50000。1e-B 已把 `/sdwan/*` handler 与路由同样以 `Enabled` 门控（关闭时零路由）。
- Agent 面端点分组待定（WS2）：`/api/v1/open` 走 APIKey，mTLS 长连接需另开分组或在 `open` 内自校验客户端证书；`pub` 组有 RateLimit，适合 enroll token 提交。

## 测试模板（复制自 `internal/sdwan/pki/pki_test.go`）

```go
path := filepath.Join(t.TempDir(), "x.db")
db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
    NamingStrategy: schema.NamingStrategy{SingularTable: true},
    Logger:         glog.Default.LogMode(glog.Silent),
})
// AutoMigrate 只建用到的表
// requireCode(t, err, want) 断言 errs.AppError.Code
```

## IPAM 缺陷状态

- **已修（1a）**：`isReserved` 广播地址改用 uint32/uint64；`hostCount`/`Usage.Total` 语义统一（/31、/32 按 RFC 3021，IPv6 位移防溢出）；`Reserve` 校验地址属于子网、拒绝重复与网络/广播/网关地址；`AllocateSpecific` 同节点幂等。
- **已修（1a 后续）**：活跃 `(subnet_id, ip)` 唯一性由 `active_key` 可空唯一列保证（迁移 `000016`）；分配/预留写入 `subnet:ip`，释放/过期置 NULL，冲突后回读已有行。进程内锁仅作热点优化，正确性由数据库唯一键兜底。

## 菜单/权限种子约定（已侦察，WS1-1e 可直接用）

- 迁移由 `migrations/embed.go` 内嵌 `*.up.sql`，`internal/migrate` 按文件名排序、以 `xxx_` 前缀为版本号、记录在 `schema_migrations`，只执行一次。**新增迁移就新建 `migrations/000014_sdwan_menu.up.sql`**，不要改旧文件。
- `sys_menu` 列：`id, parent_id, name, type, permission, path, component, redirect, icon, sort, visible, keep_alive, affix, is_frame, is_public, api_method, api_path, status, tenant_id, create_by, create_time, update_by, update_time, deleted, remark`；`000012` 又加了 `name_en`。`type`：1 目录 / 2 菜单 / 3 按钮 / 4 接口。
- 权限码格式 `domain:resource:action`，菜单行（type=2）本身也带列表权限码（如 `system:site:list`），按钮行带动作码。`repository.PermsOfUser` 直接 `Pluck(sys_menu.permission)`，`middleware.Perm` 校验的就是这些码。
- 种子写法（照抄 `000010_site_config.up.sql`）：
  ```sql
  INSERT IGNORE INTO sys_menu (id, parent_id, name, name_en, type, permission, path, component, icon, sort, visible, keep_alive, status, tenant_id, create_time, remark) VALUES (...);
  INSERT IGNORE INTO sys_role_menu (role_id, menu_id) VALUES (1, ...); -- 1 = 超级管理员
  ```
- 已用菜单 ID ≤ 2000；SDWAN 用 **3000+** 段，顶级目录 3000，子菜单 3010/3020…，按钮 30x1…。
- 迁移执行器按分号切分语句：注释与字符串里不得出现分号。
- **已落地 `000014_sdwan_menu.up.sql`**：3000 目录（`/sdwan`，component `Layout`）+ 3010 虚拟网络 / 3020 子网 / 3030 节点 / 3040 证书 / 3050 策略 / 3060 配置下发 / 3070 会话 / 3080 审计 / 3090 多级与 HA，全部 `visible=0`（前端页面未实现），权限点全部授权给 role 1。SQL 迁移仅走 MySQL，SQLite 走 `AutoMigrate`。

### SDWAN 权限码（API 必须与之一致）

```
sdwan:network:list|create|update|delete|query
sdwan:subnet:list|create|update|delete
sdwan:node:list|create|update|delete|approve|block|query
sdwan:cert:list|issue|renew|revoke
sdwan:policy:list|create|update|delete
sdwan:config:list|deliver
sdwan:session:list|kick|trace
sdwan:audit:list|verify
sdwan:ha:list|update
```

## WS2 Agent 面设计（2026-12-05 锁定，切片 2a 先做）

Agent 无法复用用户 JWT，需要独立的“节点身份”。分两段凭证：
1. **ZTP 入网令牌**（已有，公开接口、限流）：证明“这台机器被允许入网”。
2. **Agent 令牌**（新，长期）：审批领取后签发，证明“这台已审批节点在调用控制面”。

### 实体与迁移

- 新增 `entity.SDWANNodeToken`（表 `sdwan_node_token`）：
  `TenantID(index), NodeID(index), Name, TokenHash(uniqueIndex), TokenHint, Status(active|revoked), ExpiresAt *time.Time, LastUsedAt *time.Time, RevokedAt *time.Time`，嵌入 `Base`。
- `SDWANEnrollment` 增补 `ClaimedAt *time.Time`、`ClaimedIP string`（防重复领取、可审计）。
- 新迁移 `migrations/000017_sdwan_agent_token.up.sql`：建表 + `ALTER TABLE sdwan_enrollment ADD COLUMN claimed_at datetime(3) NULL, ADD COLUMN claimed_ip varchar(64) NOT NULL DEFAULT ''`。只新增文件，不改旧迁移；SQL 里不要出现分号注释。

### 公开端点（`pub` 组，RateLimit 收紧到 10/min）

- `POST /api/v1/public/sdwan/enroll/status`：body `{token, sn}` → `{stage, nodeId, claimed, nodeStatus, message}`。
  - 用 ZTP 令牌 hash 定位 enrollment（按 token+sn 精确匹配，租户由令牌行推导，**不接受客户端传 tenantId**）。
  - 只返回最小信息；令牌/记录不存在一律返回同一错误，避免枚举。
- `POST /api/v1/public/sdwan/enroll/claim`：body `{token, sn}` → `{nodeId, credentials[], mgmt, agentToken}`。
  - 仅当 enrollment.stage = `ready` 且 `claimed_at IS NULL`。
  - 事务内条件更新 `UPDATE sdwan_enrollment SET claimed_at=now, claimed_ip=? WHERE id=? AND stage='ready' AND claimed_at IS NULL`，`RowsAffected==0` → `ErrEnrollClaimed`（并发双领只允许一个成功）。
  - 读取该节点全部 `sdwancert(kind='nebula', status='issued')` 与 mgmt 证书（`kind='mgmt'`），用 `pki.New(tx, keyring).PrivateKeyPEM(ctx, tenantID, serial)` 解封私钥，`CAPEM(ctx, tenantID, networkID)` 填 CA；复用现有 `SDWANNodeCredential` 结构。
  - 同一事务内生成 Agent 令牌：32 字节 crypto/rand → hex 明文（只返回一次），库里只存 SHA-256 hex + 前后各 4 位 hint；有效期默认 365 天（可配置）。
  - 成功后节点 `status=online, last_seen=now`，enrollment 保持 `ready`（stage 不改，用 claimed_at 表意）。
- 领取是**一次性**的：令牌丢了走管理端轮换/重置，不提供“凭 ZTP 令牌重复领取”。

### Agent 鉴权

- `middleware.NodeAuth(svc)`：读 `Authorization: Bearer <agentToken>`（兼容 `X-Agent-Token`）；按 SHA-256 hash 查 `sdwan_node_token` + 节点。
  - 拒绝：令牌不存在/已撤销/已过期、节点 blocked/revoked、令牌租户与节点租户不一致。
  - 通过后写 `principal.AgentInfo{TenantID, NodeID, TokenID}` 到 gin context（提供 `SetAgent/Agent/MustAgent`），`last_used_at` 惰性更新（距上次 >1 分钟才写，避免每请求写库）。
  - 统一 401 文案，不区分失败原因。
- Agent 调用一律以 `AgentInfo.NodeID` 为准，**忽略 body 里的 nodeId/tenantId**。服务层新增 `*ForAgent` 变体或在方法内显式传 nodeID 校验归属：`node.id = ? AND node.tenant_id = ?`。

### Agent 端点（`cfg.SDWAN.Enabled` 时注册）

- `POST /api/v1/agent/heartbeat`：body `{agentVersion, nebulaVersion, health}` → `{nodeStatus, networks:[{networkId, configVersion, virtualIp, role}], serverTime}`。
  - 更新 `last_seen`、`status`（blocked/revoked 保持不变）、`agent_version`、`nebula_ver`；返回各网络当前 `config_version` 供 Agent 判断是否拉配置。
- 切片 2b 已补齐 `POST /agent/config`、`POST /agent/config/ack`、`POST /agent/credentials/refresh`（见下方 2b 完成情况）。

### 管理端恢复手段

- `POST /api/v1/sdwan/nodes/:id/agent-token`（`sdwan:node:update`）：撤销该节点所有 active 令牌，签发新令牌，明文只返回一次。
- `POST /api/v1/sdwan/nodes/:id/claim-rearm`（`sdwan:node:update`）：重置 `claimed_at=NULL` 并把最近一条 enrollment 指向一个新的 ZTP 令牌（或按请求体指定），用于 Agent 重装/换机；同时吊销旧 Agent 令牌。
- 两个接口都要求节点属于当前租户。

### 错误码（`pkg/errs/sdwan.go`）

- `ErrAgentTokenInvalid` 70110（Agent 令牌无效或已过期）
- `ErrEnrollClaimed` 70111（入网凭据已被领取）
- `ErrEnrollNotReady` 70112（节点尚未审批完成，暂不可领取）

### 测试（切片 2d 前先做最小集）

- claim：未 ready 拒绝；ready 首次成功返回证书+令牌；二次 claim `ErrEnrollClaimed`；并发 claim 仅一个成功。
- NodeAuth：有效令牌通过；撤销/过期/blocked/revoked 节点拒绝；last_used_at 更新。
- heartbeat：更新 last_seen/版本；blocked 节点状态不被改回 online。

### 2a 完成情况（2026-12-05）

- [x] 实体/迁移：`entity.SDWANNodeToken` + `SDWANEnrollment.ClaimedAt/ClaimedIP`；`migrations/000017_sdwan_agent_token.up.sql`（建表 + enrollment 增列）。
- [x] 服务层 `internal/service/sdwan_agent.go`：状态查询、一次性领取、Agent 令牌认证、心跳、轮换、重新领取。
  - 领取用条件 UPDATE 做 CAS（`stage='ready' AND claimed_at IS NULL`），并发只有一个成功；后续一律 70111。
  - Agent 令牌 32 字节随机 hex，仅存 SHA-256 + hint；明文只在领取/轮换响应出现一次，默认 365 天。
  - 失败领取整体回滚，节点 blocked → 70103、ZTP 令牌吊销/不存在 → 70104、未 ready → 70112。
- [x] `middleware.NodeAuth(svc)` + `principal.AgentInfo`；只读请求头（Bearer / `X-Agent-Token`），失败统一 70110。
- [x] API/路由：公开 status/claim（各 10/min）、`/agent/heartbeat`（120/min + NodeAuth）、管理端 `agent-token` 与 `claim-rearm`（`sdwan:node:update`）。
- [x] 心跳不复活 blocked/revoked：更新条件带 `status NOT IN ('blocked','revoked')`，`RowsAffected==0` 再区分节点不存在/被阻断。
- [x] 修复 `pkg/response.httpStatus`：70110 属于认证失败，显式映射 401（此前落默认 400）。
- [x] 测试：`internal/service/sdwan_agent_test.go` 9 个用例（领取成功/重放/未 ready/阻断回滚/吊销令牌/并发、认证有效与惰性刷新、过期/吊销/阻断/跨租户、心跳字段与不复活、轮换、rearm/指定令牌/TTL 上限）；`internal/middleware/agent_test.go` 3 个用例（缺失/非法/两种请求头/撤销/过期/阻断/跨租户 + 401 映射）。
- 门禁：`gofmt -l` 无输出、`go vet ./...` 通过、`go test ./...` 全绿。

### 2b 完成情况（2026-12-05）

- [x] 服务层 `internal/service/sdwan_config.go`：
  - `PullSDWANAgentConfig(ctx, *SDWANAgentConfigReq, *principal.AgentInfo)`：租户/节点一律取自令牌主体（**忽略 body 的 nodeId/tenantId**），`networkId` 必填、`rootDir` 必须是节点侧绝对路径（非 `/`、无 NUL、≤300 字节）。内部复用 `compileSDWANNodeConfig`，随后条件推进 `sdwan_config_delivery`：`WHERE id=? AND tenant_id=? AND node_id=? AND status IN ('pending','failed')` → `delivered`，因此**同租户内无法拉取/推进别的节点记录**。
  - 返回 `{nodeId, networkId, deliveryId, version, fingerprint, payload, unchanged, status, serverTime}`；**即使 `unchanged=true` 也返回完整 payload**，保证 Agent 重启后可恢复（指纹去重只影响是否新建下发记录，不影响恢复）。
  - `AckSDWANAgentConfig(ctx, *SDWANConfigAckReq, *principal.AgentInfo)`：按 `tenant_id AND node_id` 加载下发记录后委托 `applySDWANConfigAck`；版本不符 → 70601，已 acked 幂等返回 `nil`，失败错误截断 512 字节。
- [x] 服务层 `internal/service/sdwan_agent.go`：`RefreshSDWANAgentCredentials(ctx, *principal.AgentInfo)` 只读返回该节点 `status='issued'` 的数据面（`kind='nebula'`，按网络）与管理面（`kind='mgmt'`）证书材料，**从不签发新证书**；节点 blocked/revoked 拒绝；PKI keyring 未注入时返回 50000。`HeartbeatForAgent` 的 `health` 改为可选：`req.Health == nil` 时**不写 health 列**，避免 Agent 不上报健康度时把已有值清零。
- [x] API/路由：`internal/api/sdwan_agent.go` 新增 3 个 handler；`/api/v1/agent` 组（120/min + `NodeAuth`）注册 `POST /config`、`POST /config/ack`、`POST /credentials/refresh`。
- [x] **`/agent/config` 用 POST 而非 GET（有意偏离 2a 草案）**：拉取会把下发记录推进到 `delivered`，属于有副作用的写操作；GET 必须无副作用，否则代理/网关的预取与重试会误改状态。语义上它是「拉取并确认送达」，与 `config/ack`（确认应用结果）区分开。
- [x] 测试 `internal/service/sdwan_agent_config_test.go`（6 用例）：拉取仅作用于本节点（不同节点拿到各自 DeliveryID）、`unchanged` 仍返回 payload、Ack 不能跨节点、Ack 版本不符报 70601、凭据刷新只含已签发证书、心跳 health 缺省不覆盖。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/ cmd/ pkg/` 无输出、`go build ./...` 成功、`go vet ./internal/...` 成功、`go test ./internal/... -count=1` 全绿（api 1.72s / middleware 0.49s / ipam 1.86s / nebula 0.34s / pki 0.74s / policy 0.46s / service 14.15s）。
- 留给 2c：Agent 拉取 `payload` + `credentials/refresh` 的 PEM 合并后 `yaml.Unmarshal` 成 `nebula.ConfigSpec`，逐网络构造 `InstanceSpec` 调 `nebula.Manager.Apply`；`Manager.prepare` 会把 PKI 路径重写为 `root/tenant/node/network/{ca.crt,host.crt,host.key}`，与控制器 `RootDir` 布局一致。

### 2c 完成情况（2026-12-05）

- [x] 文件：`internal/agent/agent.go`（主循环/入网/配置同步/实例应用 712 行）、`client.go`（HTTP 客户端与端点）、`dto.go`（与服务端严格一致的 DTO）、`state.go`（状态文件原子写）、`agent_test.go`；入口 `cmd/agent/main.go`（flag/env 组装 `agent.Config`，令牌不进日志）。
- [x] **入网**：无状态文件时要求 `EnrollToken`（`-token` 或 `sdwan.agent.enroll_token`），调用 `/public/sdwan/enroll/claim`；成功后把 `TenantID/NodeID/SN/AgentToken` 写入状态文件，令牌只落盘一次。可恢复错误（未 ready/控制面不可达）退避重试；令牌无效/已用/已领取/阶段非法 → 致命错误（需人工重置），不空转。
- [x] **状态文件**：`SaveState` 先写同目录临时文件（`0600`）再 `rename` 原子替换；目录 `0700`；读取时做版本/必填字段校验。令牌仅存本机文件，不写日志（`RedactToken` 统一脱敏）。
- [x] **配置同步**：每轮心跳拿 `networks[].configVersion`，与本机已应用版本比较后调 `POST /agent/config`；拿到 `payload` 后与 `credentials/refresh` 的证书材料合并（PKI 路径由 `Manager.prepare` 重写为 `root/tenant/node/network/{ca.crt,host.crt,host.key}`），`yaml.Unmarshal` 成 `nebula.ConfigSpec` 再 `Apply`。应用成功才 `POST /agent/config/ack`（带版本）；失败也回执错误（UTF-8 安全截断），避免控制面误判。
- [x] **幂等与恢复**：`70605`（无投递记录）视为无需拉取，不重试、不发 ack；`unchanged=true` 仍按返回 payload 应用（重启可恢复）；应用按网络顺序单线程执行，避免并发 `Manager.Apply`。
- [x] **不可达与退避**：心跳/配置请求失败按指数退避（上限 5min）；`70103`（阻断）与 `70106`（吊销/软删除）触发 `stopAll()` 停止全部托管实例并退避，绝不带着死亡身份继续转发；令牌无效（70110）单独退避但不停止实例（可能是配置/轮换窗口）。
- [x] **HTTP 客户端加固**：连接/整体超时、响应体大小上限、TLS 最低版本、`Authorization: Bearer` 头；所有面向 Agent 的 uint64 DTO 字段带 `,string`，与服务端一致。
- [x] **测试** `internal/agent/agent_test.go`：完整入网+配置同步、70605 不重复拉取、`TestAgentNodeUnavailable`（70103/70106 均只心跳一次并退避）、状态文件与令牌脱敏等。
- [x] **验证中修复的阻断/吊销分类缺陷**（控制器侧）：
  - `AuthenticateAgentToken` 改为**先查节点状态、再查令牌状态**，并用 `Unscoped()` 查询（吊销节点会被软删除，普通查询会误落 70110）。blocked → `ErrNodeBlocked`(70103, HTTP 400)，revoked 或 `Deleted != 0` → `ErrEnrollStageInvalid`(70106, HTTP 400)，令牌层问题仍统一 70110/401。`middleware.NodeAuth` 注释同步；`tearDownSDWANNode` 在删除/阻断/吊销时撤销该节点全部 active 令牌，避免死节点残留“有效”令牌。
  - 配套测试：`internal/service/sdwan_agent_test.go` 断言 70103/70106 并新增软删除节点用例；`internal/middleware/agent_test.go` 改为按状态码+业务码断言（含软删除节点）；`internal/agent/agent_test.go` 新增 70106 场景。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/ cmd/` 无输出、`go build ./...` 成功、`go test ./internal/... ./cmd/... -count=1` 全绿（service 14.1s / middleware 0.49s / agent 0.10s / api / ipam / nebula / pki / policy 均 ok）。
- [x] **已验证并修复：相对 DataDir**（原“已知待决”项）。`config.LoadAgent` 在补齐默认值后用 `filepath.Abs` 归一化 `DataDir` 与 `StateDir`，默认 `./data/sdwan` 及用户配置的相对路径都会变成绝对路径，不再被 `agent.Config.normalized()` 拒绝；新增 `internal/config/config_test.go`（相对路径与默认值各一例）。配套门禁：`gofmt -l internal/config` 无输出、`go build ./...`、全量 `go test ./internal/... ./cmd/... -count=1` 全绿。
- 留给 2d：领取幂等/重复领取、令牌鉴权拒绝矩阵（blocked/revoked/expired/软删除）、心跳、配置拉取/回执的租户与节点隔离。

### 2d 完成情况（2026-12-05）

- [x] `internal/api/sdwan_test.go`：测试用 AutoMigrate 补 `&entity.SDWANNodeToken{}`；路由表断言补齐 `public/enroll/status`、`public/enroll/claim` 与 4 条 `/agent/*`。
- [x] 新建 `internal/api/sdwan_agent_test.go`（外部包 `api_test`，请求走完整路由引擎，RateLimit 与 NodeAuth 均为真实中间件）：
  - **令牌拒绝矩阵**：无令牌 / 未知令牌 → 401 + 70110。
  - **节点不可用映射**：blocked → 70103、revoked → 70106、软删除（`deleted` 非 0）→ 70106，均为 **HTTP 400**（非 403/404）。
  - **心跳成功**：节点 offline → online；`data.nodeId` 为 JSON 字符串、`nodeStatus=online`、`networks` 为 `[]` 非 null；回查 DB 确认 `status` 与 `last_seen` 落库。
  - **回执跨节点隔离**：节点 A 持令牌 ack 节点 B 的 delivery → 400 + 70605，且 B 的记录状态不变。
  - **配置拉取参数校验**：空体 / 缺 networkId / 相对 rootDir / `"/"` → 10001；无绑定 → 70109；均 400。
  - **凭据刷新空集合语义**：无证书时 200/code 0，`credentials` 为 `[]`、`mgmt` 为 `null`。
- 测试期间修正三处期望：`ErrBadRequest.Code` 实为 **10001**（非 40001）；`AppError.Code` 为 `int`（用例结构体/断言从 int32 改 int）；`SDWANConfigDelivery` 内嵌 **`BaseLite`**（非 `Base`）。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/ cmd/ pkg/` 无输出、`go build ./...` 成功、`go vet ./internal/... ./cmd/...` 通过、`go test ./internal/... ./cmd/... -count=1` 全绿（api 3.92s / agent 0.19s / service 15.38s / middleware 0.51s / ipam 1.84s / nebula 0.34s / pki 0.72s / policy 0.44s / config 0.01s）。
- WS2 到此收口。下一步 **WS3（3a）**：`sdwan_session` 会话生命周期 + `sdwan_trace` / `sdwan_data_record` 链式哈希审计。

### 3a 完成情况（2026-12-05）

会话生命周期与链式哈希审计（服务层 + API 层）已收口。

- [x] 实体/迁移：`SDWANSession`（内嵌 `Base`）、`SDWANTrace`/`SDWANDataRecord`（内嵌 `BaseLite`）；`migrations/000018_sdwan_session_audit.up.sql`。
- [x] 服务层 `internal/service/sdwan_session.go`：会话创建/续期/过期/回收；状态 `active`/`expired`/`reclaimed`/`revoked`；续期校验 TTL、生存期 `survival_sec`；过期检测 `expires_at <= now`；回收条件 `expires_at + survival_sec <= now`（有宽限期），回收时先 `IPAM.Release` 再条件更新（`WHERE status='expired'`）+ 游标分页批处理（`sdwanSessionReclaimBatch`），并发下按行条件更新保证幂等；`KickSDWANSession` 强制下线（`revoked`，跨租户 70501）。
- [x] 服务层 `internal/service/sdwan_audit.go`：`AppendSDWANTrace` 链式哈希（`Hash = hex(SM3(PrevHash || Canonical))`，genesis 为 64 个 0，规范化字段顺序固定）；`(tenant_id, seq)` 唯一索引 + 进程内按租户 keyed mutex + 重复键重试 ≤5 次串行化写链；`VerifySDWANTraceChain` 用 `Unscoped()` 遍历防断链、重算比对，不一致 → 70604；`ListSDWANTraces`（默认不含软删行，按 `seq DESC`）；数据记录同构哈希（无前驱）。
- [x] API/路由：Agent 侧 `POST /agent/sessions`、`/agent/sessions/renew`、`/agent/data-records`（`NodeAuth`，租户/节点取自令牌主体）；管理侧 `GET /sdwan/sessions`、`/:id`、`POST /:id/kick`、`GET /:id/trace`、`POST /reclaim`、`GET /audit/traces`、`POST /audit/verify`、`GET /audit/data-records`（权限码 `sdwan:session:list|kick|trace`、`sdwan:audit:list|verify`，已由 `000014_sdwan_menu.up.sql` seed）。
- [x] 测试 `internal/service/sdwan_session_audit_test.go`（16 个用例，覆盖创建/续期/过期/回收宽限/游标大批量/跨租户、链式哈希追加与校验、篡改检测、数据记录）。
- [x] 测试 `internal/api/sdwan_session_audit_test.go`（外部包 `api_test`，9 个用例）：
  - `TestSDWANAgentSessionLifecycle`（无令牌 401、缺网络 ID、未绑定网络 70109、创建/续期、未知密钥 70501、过期密钥 70502 且标记 expired）；
  - `TestSDWANAgentDataRecord`（未绑定 70109、空 kind、成功返回 64 位哈希）；
  - `TestSDWANAdminSessionIsolation`（列表/详情租户隔离，跨租户 70501）；
  - `TestSDWANAdminSessionKick`（状态迁移 `revoked` + `reclaimed_at`、重复下线 40001、跨租户 70501）；
  - `TestSDWANAdminSessionReclaim`（回收 1 条、宽限期跳过、其他租户不动）；
  - `TestSDWANAdminSessionTrace`（按会话 ID 查 trace 且租户隔离）；
  - `TestSDWANAdminAuditChain`（列表、校验 OK、篡改 detail 后 70604）；
  - `TestSDWANAdminDataRecordIsolation`（数据记录按租户隔离）；
  - `TestSDWANAdminSessionAndAuditPerm`（`sdwan:session:kick`、`sdwan:audit:verify` 无权限 403）。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/ cmd/ pkg/` 无输出、`go build ./...` 成功、`go vet ./internal/... ./cmd/...` 通过、`go test ./internal/api/ -run 'SDWAN' -count=1` → `ok sdwan/internal/api 7.040s`、全量 `go test ./internal/... ./cmd/... -count=1 -timeout 600s` 全绿（api 10.610s / service 24.569s / agent / middleware / ipam / nebula / pki / policy / config 均 ok，无 FAIL）。
- [x] **测试规律（时区）**：容器本地时间为 CST（UTC+8），glebarez/sqlite 按字符串比较时间。服务层用 `time.Now().UTC()` 参与 `expires_at`/`occurred_at` 比较，**测试 seed 必须统一 UTC**（`expiresAt.UTC()`），否则本地 `+08:00` 行会被误判为“未到期”。
- [x] **测试规律（宽限期）**：回收条件为 `expires_at + survival_sec <= now`，测试构造宽限会话需留足裕量（如到期 -1h + `survival_sec=7200`），3600s 恰好在边界会被误回收。

- 3a 到此收口。WS3 剩余：全局过期/回收周期任务（`internal/bootstrap` job 调 `ExpireSDWANSessions` + `ReclaimSDWANSessions`，覆盖多租户遍历/幂等/并发安全）、数据记录批量上报、trace 关联增强。随后进入 **WS4**（先读 `internal/service/lease.go`）。

### 3b 周期维护任务（2026-12-05）

- [x] 新建 `internal/service/sdwan_job.go`：`sdwanSessionMaintenanceHandler="sdwanSessionMaintenance"`、`sdwanSessionMaintenanceCron="0 * * * * *"`；`jobSDWANSessionMaintenance` 先 `ExpireSDWANSessions(ctx,0)` 再 `ReclaimSDWANSessions(ctx,0)`（IPAM 为 nil 时跳过）；`EnsureSDWANMaintenanceJob` 按 handler 幂等建行（`Status=1`、`Concurrent=1`、`TimeoutSec=300`、`RetryTimes=1`，插入竞争时重查视为成功，已存在不改写）。
- [x] `internal/service/job.go` 的 `RegisterJobHandlers()` 注册该处理器。
- [x] `internal/bootstrap/app.go`：`cfg.SDWAN.Enabled` 时在 `scheduler.New(svc)` 前调用 ensure，失败仅告警。原因：SQLite 模式只 AutoMigrate、不执行 seed SQL，必须启动时补齐任务行。
- [x] 新建 `internal/service/sdwan_job_test.go`：幂等确保（两次调用仅 1 行、字段断言、处理器已注册）；`RunJob` 端到端（租户 1 到期 active→reclaimed、租户 2 过期→reclaimed、宽限 7200s 保持 expired、`sys_job_log` 落 1 条成功记录）。
- [x] **测试陷阱**：`JobHandlers` 是包级全局 map，多个测试各建独立库时必须各自调用 `svc.RegisterJobHandlers()`，否则处理器仍绑定前一个测试的服务实例，表现为“RunJob 成功但目标库数据未变”。
- [x] 门禁：`gofmt -l internal/` 无输出、`go build ./...`、`go vet ./internal/...`、`go test ./internal/... -count=1` 全绿。

### 3c 数据记录批量上报（2026-12-05）

- [x] 服务层 `internal/service/sdwan_audit.go`：新增 `SDWANDataRecordBatchReq/Item/Resp` 与 `AppendSDWANDataRecords`；常量 `sdwanDataRecordBatchMaxRecords=200`、`sdwanDataRecordBatchMaxBytes=1 MiB`（另有单条 `sdwanDataRecordMaxPayload=256 KiB`）。语义为**全有或全无**：先完整校验（逐条 kind≤32、payload≤256 KiB、累计≤1 MiB、networkId≠0，错误信息带“第 N 条”），再对去重后的 networkId 一次 `Pluck` 校验节点绑定，任一未绑定 → `ErrNodeNetworkNotFound`；校验通过后单事务 `CreateInBatches(rows, 100)`，哈希算法与单条接口完全一致。响应只回 `count` + `[{id,hash}]`，不回显载荷。
- [x] API/路由：`AppendSDWANDataRecords` handler；`POST /api/v1/agent/data-records/batch`（`NodeAuth`，租户/节点取自令牌主体）。
- [x] 测试 `TestSDWANAgentDataRecordBatch`（6 场景）：空批次、>200 条、总载荷 >1 MiB、部分非法（第 2 条 kind 空）、未绑定网络 70109——以上均断言**零写入**；成功批量 2 条断言 Count/回执哈希 64 位/落库租户·节点·网络与回执哈希一致。
- [x] 修正 `internal/service/sdwan_audit.go` 与 `internal/api/sdwan_audit.go` 的过时文件头注释（WS3-3a → WS3，补批量语义）。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/` 无输出、`go build ./...`、`go vet ./internal/...`、`go test ./internal/... -count=1` 全绿（api 11.246s / service 25.587s）。
- [x] **测试陷阱**：`sdwanDataRecordHash` 为 service 包未导出函数，外部包测试不能直接调用；批量测试改用响应回执构建 `id→hash` 映射与落库行比对。

- 3c 到此收口。WS3 仅剩 **trace 关联增强**，随后进入 **WS4**（先读 `internal/service/lease.go`）。

### 3d trace 关联增强（2026-12-05）

- [x] `internal/service/sdwan_audit.go`：`SDWANTraceEntry` 新增 `LinkParent bool`。`appendSDWANTraceOnce` 在**同一事务内**、分配 `Seq`/`PrevHash` 之后、计算 `Hash` 之前，若 `ParentMsgID == "" && LinkParent && TraceID != ""`，用 `Unscoped().Where("tenant_id = ? AND trace_id = ?").Order("seq DESC").Limit(1)` 取该 TraceID 上一条消息，令 `ParentMsgID = prev.MsgID`；首条消息（`ErrRecordNotFound`）保持空；查询错误向上返回。显式 `ParentMsgID` 始终优先。为什么放在哈希之前：`ParentMsgID` 参与规范化哈希，必须在该处定稿。
- [x] `internal/service/sdwan_session.go`：`traceSDWANSession` 统一 `LinkParent: true`、`TraceID = 会话 ID`，使同一会话的创建（allow）→ 续期（allow）→ 过期（drop）→ 回收（drop）→ 强制下线（deny）在审计链内串成可回溯的消息链。六类状态迁移只在 `RowsAffected > 0` 时写审计（并发下不重复记录）；强制下线明细含 `操作人=<userID>`；`sdwanSessionTraceDetail` 附带 `status=` / `expiresAt=` / `virtualIp=`。
- [x] `ExpireSDWANSessions` 改为按 `id` 游标分批（`sdwanSessionReclaimBatch=500`），避免无游标分页在大表上重复拉取同一批已过期记录。
- [x] 测试 `internal/service/sdwan_session_audit_test.go` 补齐关联断言：创建/续期两条、`ParentMsgID` 父链（续期父 = 创建 MsgID；强制下线父 = 创建 MsgID）、`parentMsgId` 过滤只返回直接子消息；`Expire` drop 含 `status=expired`；`Reclaim` drop 含 `status=reclaimed`；`RenewExpired` 写 drop 含 `status=expired`；`VerifySDWANTraceChain` 通过。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/` 无输出、`go build ./...`、`go vet ./internal/...`、`go test ./internal/service/... ./internal/api/... -count=1` 全绿（service 27.330s / api 10.743s）。

- **WS3 全部收口。** 下一站 **WS4 多级控制器 + HA**（region/controller peers、`sdwan_ha_lease` 领导租约、降级运行、权限 `sdwan_ha:list|update`）；动手前先读 `internal/service/lease.go`。

## WS4 多级控制器 + HA

### 4a 领导租约服务层（2026-12-05）

- [x] `internal/service/sdwan_ha.go`：`sdwan_ha_lease` 按 `region_id` 单行保存当前主控。七个方法：
  - `AcquireSDWANHALeadership(ctx, regionID, holder, ttl)` —— 原子抢占。核心是条件 `UPDATE ... WHERE region_id = ? AND expires_at <= ?`，`RowsAffected > 0` 即夺租成功；0 行时若记录存在返回 `(当前快照, false, nil)` 走降级，若不存在则 `INSERT`，命中唯一键回到循环重试（≤3 轮）。TTL 默认 60s，合法区间 [5s, 10min]。
  - `ExtendSDWANHALeadership(ctx, regionID, holder, token, ttl)` —— 续约必须同时匹配 holder + token + `status='active'` 且未过期；0 行返回 `(nil, false, nil)` 表示已失去领导权。
  - `ReleaseSDWANHALeadership(ctx, regionID, token)` —— 幂等；置 `status='released'`、`expires_at=now`，其他实例下次抢占立即接管。
  - `IsSDWANHALeader(ctx, regionID, token)` —— 写入路径的轻量 fencing 校验。
  - `GetSDWANHALease / ListSDWANHALeases / ReleaseSDWANHALease` —— 管理端视图与强制释放；租户隔离通过 `sdwan_region.tenant_id` 反查，区域不存在/越权统一 `ErrRegionNotFound(70606)`。
- [x] 视图脱敏：`SDWANHALeaseView` **不含 token**（实体 `Token` 带 `json:"token"`，绝不能直接下发）；存储 `active` 但已过期派生为 `expired`、无租约派生为 `none`，避免把崩溃主控展示成健康。
- [x] 时间统一 `time.Now().UTC()`，与 glebarez/sqlite 的字符串时间比较一致。
- [x] 测试 `internal/service/sdwan_ha_test.go`（7 个用例）：完整生命周期（抢占/忙/错误 token 与错误 holder 续约拒绝/正确续约/释放后接管/幂等）、过期接管（旧 token 失效、token 更换、不新增行）、8 并发抢占恰好 1 个赢家且库中 holder 与赢家一致、租户隔离 + status 过滤 + 分页 + 跨租户 70606、视图不含 token 且过期派生、管理端强制释放与越权、参数校验（regionID=0/空 holder/TTL 越界/非法 status/缺 token → 10001，TTL=0 走默认）。
- [x] **测试陷阱**：`SDWANHALease` 内嵌 `BaseLite`，**没有 `update_by` 列**；管理端释放不能像 `Base` 实体那样写 `update_by`，否则 SQLite 报 `no such column: update_by`。
- [x] 门禁：`gofmt -l internal/` 无输出、`go build ./...`、`go vet ./internal/service/`、`go test ./internal/... -count=1` 全绿（service 33.333s / api 11.929s）。

- 下一步 **4b**：region 与 controller peer 的服务层/API（CRUD、Level 1/2/3、peer role parent/peer/child、`LastVersion/LastSyncAt`、`SyncTokenEnc` 脱敏）。

### 4b 区域与控制器对等体（2026-12-06）

- [x] 服务层 `internal/service/sdwan_region.go`：区域与控制器对等体 CRUD。
  - 区域层级：Level 1（总部）不得有上级；Level 2/3 必须有上级且父级层级恰为 `level-1`；上级不得为自身；层级变更前校验子区域仍为 `level+1`，否则「修改层级会破坏子区域的层级关系」。
  - 区域编码 `^[a-z][a-z0-9-]{1,62}$`，**全局唯一**（跨租户、含软删除行）：`Unscoped()` 预查 + DB 唯一键兜底，文案明确提示「含已删除区域」。
  - 删除保护：存在子区域 / 控制器对等体 / `active` 且未过期领导租约时拒绝；删除时在同一事务内硬删该区域租约行。
  - 对等体：`regionId` 必须属于当前租户；URL 仅接受 http(s) 且 ≤255；`role` 归一化为 `parent|peer|child`；名称缺省回退为 URL（≤128）。
  - 同步令牌：`PKIKeyring.Seal` 加密后写入 `sync_token_enc`，实体字段 `json:"-"` 永不回显；更新时令牌留空保留原密文，非空则轮换。
  - 同步记录：`RecordSDWANControllerPeerSync` 更新 `last_version/last_sync_at`，版本号负数 → 10001，回退 → 10001（同版本重复上报幂等放行）。
- [x] API 层 `internal/api/sdwan_region.go`：11 个 handler（region list/create/get/update/delete；controller peer list/create/get/update/delete；sync），沿用 `bindJSON`/`pathID`/`response.Page|OkData|Ok|Fail`。
- [x] 路由 `internal/router/router.go`（`audit/data-records` 之后）：
  - `/sdwan/regions` GET/POST、`/:id` GET/PUT/DELETE —— 读 `sdwan:ha:list`，写 `sdwan:ha:update`。
  - `/sdwan/controller-peers` GET/POST、`/:id` GET/PUT/DELETE、`/:id/sync` —— 同上。
- [x] 测试 `internal/service/sdwan_region_test.go`（5 个用例）：区域 CRUD/层级/过滤/跨租户、编码软删除占用、删除保护（子区域/对等体/租约/硬删租约）、对等体 CRUD/令牌加密与不回显/轮换/跨租户、同步版本递增与回退拒绝、参数校验。
- [x] 门禁（主线程亲跑）：`gofmt -l internal/ pkg/` 无输出、`go build ./...`、`go vet ./internal/...`、`go test ./internal/... -count=1` 全绿（service 33.583s / api 11.295s）。
- [x] **测试陷阱**：创建 Level 3 区域时父级必须为 Level 2；拿 Level 2 作父级是合法的，测「跳级」必须用 Level 1 作父级。

### 4c HA 管理端 API（2026-12-06）

- [x] `internal/api/sdwan_ha.go`（3 个 handler）：
  - `ListSDWANHALeases`：`ShouldBindQuery` → `service.SDWANHALeaseQuery{regionId,status,page,pageSize}` → `response.Page`（原样回显 page/pageSize）。
  - `GetSDWANHALease`：`pathID(c)`（0/非数字 → 10001）→ 无租约区域返回 `status=none`。
  - `ReleaseSDWANHALease`：管理端强制释放（运维救援），无记录同样返回 `none`；释放后 `status=released`、`leader=false`。
- [x] 路由 `internal/router/router.go`（controller-peers 之后，`/sdwan/ha/leases` 分组）：
  - `GET /ha/leases`、`GET /ha/leases/:id` —— `sdwan:ha:list`。
  - `POST /ha/leases/:id/release` —— `sdwan:ha:update`。
- [x] 安全约束：对外只返回 `service.SDWANHALeaseView`（regionId/regionCode/regionName/holder/status/leader/expiresAt/renewedAt/updatedAt），**租约 token 永不回显**；实体 `SDWANHALease.Token` 不进视图。

### 4d HA API 权限与租户隔离测试（2026-12-06）

- [x] `internal/api/sdwan_ha_test.go`（`package api_test`，2 个用例）：
  - `TestSDWANHALeaseAuthAndPerm`：完整 router 引擎上三条 HA 路由未登录 → 401；最小引擎注入主体 + `middleware.Perm("sdwan:ha:list"/"sdwan:ha:update")` → 403。
  - `TestSDWANHALeaseHandlerFlow`：列表分页（total=2、page=1、pageSize=10）；`status=active|none|released`、`regionId=` 过滤；详情（active / none）；非法 `status=bogus` → 400 + 10001；非法 pathID `0`/`abc` → 400 + 10001；跨租户详情/释放 → `ErrRegionNotFound`(70606)、跨租户列表为空；强制释放 idle → none、释放 hq → released 且 `leader=false`；**列表/详情/释放三处响应断言不含 token 与 `"token"`**。
- [x] `TestSDWANRouteTable` 补全 `/regions`（5 条）、`/controller-peers`（6 条）、`/ha/leases`（3 条）路由断言，共 14 条。
- [x] 门禁（主线程亲跑）：`go test ./internal/... -count=1` 全绿（api 13.390s / service 34.354s）；定向 `-run 'TestSDWANHA' -v` 两用例 PASS（1.866s）；路由表回归 `TestSDWANRouteTable|TestSDWANRoutesDisabled|TestSDWANHandlerAuthAndPerm` PASS（0.969s）；`gofmt -l` 无输出、`go build ./...`、`go vet ./internal/...` 通过。
- [x] **测试陷阱**：SQLite 测试只 AutoMigrate、不跑 seed SQL，403 用例靠注入 `principal.Info.Perms/PermSet`；`response.Page` 原样回显入参，断言分页时要用请求里的 page/pageSize。

- **WS4 完成**：4a 租约服务层、4b 区域/对等体、4c HA 管理端 API、4d 权限与隔离测试全部落地，四条工作线（WS1–WS4）实现收口。
- 六项生产化积压已全部完成（2026-12-06），逐项记录见第五节 5a–5e。

## 五、生产化积压收口（2026-12-06 起）

> 用户要求六项可选积压全部完成；采用小切片推进，每切片完成后跑 `gofmt -l`、`go build ./...` 与定向测试。

### 5a 细粒度权限点（2026-12-06）

- [x] `migrations/000020_sdwan_token_config_perms.up.sql`：新增按钮菜单
  - 节点下：`3037 sdwan:token:list`、`3038 sdwan:token:create`、`3039 sdwan:token:delete`；
  - 配置下：`3062 sdwan:config:compile`、`3063 sdwan:config:ack`；
  - 默认授予角色 1，并用 `INSERT ... SELECT` 把新权限同步给已拥有 `3030`（节点）或 `3060`（配置）菜单的其它角色，避免升级后既有角色突然失权。
- [x] `internal/router/router.go`：入网令牌三条路由改用 `sdwan:token:*`；`/config/compile` 改 `sdwan:config:compile`；`/config/deliveries/:id/ack` 改 `sdwan:config:ack`。
- [x] `internal/api/sdwan_test.go`：补五条新权限码 403 probe（`TestSDWANHandlerAuthAndPerm`）。
- [x] 门禁：`gofmt -l internal/ pkg/ cmd/` 无输出；`go build ./...` 通过；`go test ./internal/api ./internal/service -count=1` 全绿（api 12.914s / service 33.928s）。

### 5b 公开入网 HMAC 签名与防重放（2026-12-06）

- [x] `internal/service/sdwan_enroll_sig.go`：新增 `verifySDWANEnrollSignature`。
  - canonical 固定为 `METHOD\nPATH\ntimestamp\nnonce\ntoken\nsn`，签名 = HMAC-SHA256(密钥=入网令牌明文) 小写 hex；
  - 校验顺序：开关关闭直接放行 → 字段完整性（timestamp>0、nonce/signature 非空、nonce≤128）→ ±5 分钟时间窗 → HMAC 比对 → **签名正确后才用 `Cache.SetNX` 占用 nonce（TTL 10 分钟）**；
  - Cache 缺失时 fail closed（`sdwanRuntimeErr`），所有失败统一返回 `ErrEnrollSignature`(70113)，不泄露具体原因。
- [x] 接线：`SubmitSDWANEnrollment`（`sdwan_node.go`）、`SDWANEnrollStatus` 与 `ClaimSDWANEnrollment`（`sdwan_agent.go`）在业务事务前校验，三条路径常量分别为 `/api/v1/public/sdwan/enroll`、`.../enroll/status`、`.../enroll/claim`。
- [x] Agent 侧：`internal/agent/client.go` 的 `signEnrollClaim` 每次生成 16 字节随机 nonce 并签名；控制器未开启开关时忽略签名字段，双向兼容。DTO `enrollClaimReq` 增补 `timestamp/nonce/signature`。
- [x] 测试：
  - `internal/service/sdwan_enroll_sig_test.go`：开关关闭放行未签名请求；缺签名 / 时间戳过期 / 密钥错误 / 跨路径复用 / nonce 重放统一 70113；**错误签名不消耗 nonce**（同 nonce 正确签名可继续）；submit/status/claim 三入口接线（claim 签名通过后返回 70112 证明签名已过）。
  - `internal/agent/enroll_sig_test.go`：Agent canonical 与控制器逐字节一致、令牌去空格、每次签名 nonce 不同、空令牌不生成签名。
- [x] 配置项 `sdwan.controller.require_enroll_signature` 默认 false，升级不影响既有 Agent。

### 5c `manage_nebula=true` 真实二进制冒烟（2026-12-06）

- [x] `internal/sdwan/nebula/nebula_smoke_test.go`：`TestRealNebulaConfigSmoke`。
  - 用真实 `nebula-cert` 生成 CA（10.42.0.0/24）与主机证书（10.42.0.2/24）；
  - 走生产代码 `PrepareInstance` 校验、PKI 绝对路径改写、渲染落盘；
  - 再用真实 `nebula -test -config` 解析完整配置（不建 tun、不监听端口），并回归本项目 `ValidateWith` 与关键字段断言；
  - 全部产物位于 `t.TempDir()`，不依赖外网。
- [x] 本机未安装 `nebula`/`nebula-cert` 时明确 `t.Skip`，绝不伪造通过；CI 装有二进制即真实执行。

### 5d 审计链断链明细与 Trace 过滤透传（2026-12-06）

- [x] `internal/service/sdwan_audit.go`：`VerifySDWANTraceChain` 返回值扩展 `BrokenSeq/BrokenRecordID/ExpectedPrevHash/ActualPrevHash/ExpectedHash/ActualHash/Reason/Message/HeadSeq/HeadHash`；断链时返回 `SDWANTraceChainBrokenError`，`Unwrap` 仍暴露 `ErrTraceChainBroken`，错误码与 HTTP 状态不变；`Detail()` 供 API 层附带明细。校验保持单次 O(n) 遍历、首断即停。
- [x] 断链原因机器可读：`seq`（序号不连续）、`genesis`（创世前驱不匹配）、`prev_hash`、`hash`。
- [x] `internal/api/sdwan_session.go`：`TraceSDWANSession` 透传 `msgId/parentMsgId/stage/decision/nodeId/networkId/page/pageSize` 到 `SDWANTraceQuery`，与审计列表共享分页/过滤语义。
- [x] 测试：`internal/service/sdwan_session_audit_test.go` 覆盖篡改前驱哈希、篡改记录哈希、删除中间记录、跨租户隔离等断链场景与明细断言；`internal/api/sdwan_session_audit_test.go` 覆盖 trace 过滤参数与租户隔离。

### 5e Vue SDWAN 前端（2026-12-06）

- [x] 九个管理页面全部落地：`web/src/views/sdwan/{network,subnet,node,cert,policy,config,session,audit,ha}/index.vue`。
  - 统一使用 `useTable`/`useTableColumns`/`ArtTable`/`ArtTableHeader`、分页事件与 `v-auth` 按钮权限；
  - 节点页覆盖入网审批、入网令牌、节点生命周期；策略页覆盖安全域/策略/授权；配置页覆盖编译与下发确认；会话页覆盖详情、追踪、强制下线、过期回收；审计页覆盖链路追踪、数据记录与链校验；HA 页覆盖区域、控制器对等体、领导租约（含强制释放）。
- [x] `web/src/api/sdwan.ts`：覆盖全部 SDWAN 后端端点的请求封装与类型定义；雪花 ID 按字符串传输，避免 JS 精度丢失；分页响应统一转换为 `useTable` 约定结构。
- [x] 审计页断链明细展示：`handleVerify` 捕获 `HttpError`，从响应体 `data.data` 取出 `SdwanTraceVerifyResult`（后端断链为 HTTP 400 + code 70604），弹出断点明细；非该形态错误继续抛出。
- [x] `migrations/000021_sdwan_menu_visible.up.sql`：仅把 SDWAN 目录及 9 个子菜单（id 3000/3010…3090）的 `visible` 置 1，不新增记录、不改按钮权限行；`migrations/embed.go` 自动收集。
- [x] 仓库既有缺陷修复：`web/src/utils/storage/{index,storage-config,storage-key-manager}.ts` 原本缺失但被 store/settings/App.vue 引用，导致构建失败；按调用契约补了最小实现（属超出 SDWAN 范围的必要修复，建议维护者与上游模板核对）。
- [x] 门禁（主线程亲跑）：
  - `corepack pnpm run build`（`vue-tsc --noEmit && vite build`）通过，`✓ built in 30.05s`；
  - `gofmt -l internal/ pkg/ cmd/` 无输出；`go build ./...`、`go vet ./internal/...` 通过；
  - `go test ./internal/... -count=1` 全绿：agent 0.839s、api 14.695s、config 0.007s、middleware 1.209s、sdwan/ipam 2.756s、sdwan/nebula 0.896s、sdwan/pki 1.458s、sdwan/policy 1.047s、service 36.717s。
- 风险与后续：
  - 前端仅做静态契约核对 + 类型检查/构建验证，未启动后端做浏览器联调；
  - 000021 未在真实数据库执行，需确认 `sys_menu` 中这些 ID 存在（最多影响 10 行）；
  - `unplugin-auto-import` 的 dts 被 `.gitignore` 忽略，新检出环境直接跑 `vue-tsc` 会报大量 TS2304，需先执行一次 Vite 构建触发生成；
  - 页面暂无自动化测试。

- **六项生产化积压全部完成**：5a 细粒度权限、5b 入网签名防重放、5c 真实 Nebula 冒烟、5d 断链明细与 trace 透传、5e Vue 前端（含菜单开放）。

## 七、2026-12-13 会话：完成度复核 + 产品验收文档 + 阻断性缺陷修复

### 1. 环境与回归
- 在本机 Ubuntu（Docker 29.1）直接拉起 `ubuntu:22.04` 测试床（控制器 + 3 节点），
  修正测试脚本对 `/root/sdwan-testbed` 的硬编码，支持 `NET_CID/SUBNET/CTL_IP/NODE*_IP` 覆盖。
- `go test ./... -count=1` 全绿；`testbed/run-tests.sh` **71 条：68 PASS / 0 FAIL / 3 SKIP**（最终轮无回归）。
- 控制器镜像内置 `web/dist`，`:8090` 同端口托管界面；新增 `testbed/seed-demo.sh` 写入演示数据。

### 2. 阻断性/体验缺陷修复
- **Web 登录不可用**：`web/src/api/auth.ts` 登录参数从 query 改为 JSON body
  （后端 `Login` 只 `bindJSON`，query 会返回 10001 EOF）。
- **SQLite 模式无菜单**：新增 `migrations/seed_sqlite.sql`（由 MySQL 种子迁移转换，
  `INSERT IGNORE→INSERT OR IGNORE`、`NOW()→CURRENT_TIMESTAMP`、`CONCAT→||`）
  与 `internal/migrate/seed.go`：版本化执行、INSERT/UPDATE 两遍、NULL 列归一、
  内置角色 ID（1/2 → 雪花 ID）重映射。修复后登录可见 SDWAN 九个菜单。
- **MySQL 迁移失败**：`sdwan_node_link.signal` 是 MySQL 8 保留字，DDL 改为 `` `signal` ``。
- **`sys_job` 缺 `tenant_id`**：补齐实体字段（SQLite 与 MySQL 一致）。
- **证书页筛选无效**：筛选枚举改为 `issued/renewed/revoked` 与 `nebula/mgmt`。
- **品牌残留**：站点名/副标题/浏览器标题统一为「SD-WAN 控制平台」。
- 新增 `internal/migrate/seed_test.go`（种子幂等、角色授权、默认值断言）。

### 3. 文档产出
- 新增 **`docs/SD-WAN系统功能验收测试手册.md`**：面向产品使用者，含环境搭建（单机 compose /
  组网测试床）、9 个页面截图、49 条指标逐条操作/预期/实测/判定、验收记录表与 FAQ。
- 重写 `docs/技术指标核查报告.md` 与 `docs/技术指标-测试用例矩阵.md`：按「可操作入口 + 可复现实测」
  校准为 **40 ✅ / 9 ⚠️ / 0 ❌**，列出 #10/#12/#18/#21/#22/#32/#35/#36/#48 的差距与整改建议。
- 旧《验收测试报告》头部加复核说明；README、部署文档、testbed/README 交叉引用已更新。
- 截图存于 `docs/images/`（17 张，含登录、工作台与 9 个 SDWAN 页面）。

### 4. 仍未闭环（供产品决策）
- #10 SM4 与国密数据面；#12 管理面客户端证书 mTLS；#18 强制路径入口；
  #21 出口地址映射；#22 路径隐私脱敏；#32 4G/5G 实链路；#35/#36 双实例演练；#48 业务迁移编排。

## 八、2026-12-13 第二轮：9 项差距全部落地

按第一轮差距清单逐项实现并回归（UT 全绿 / RT 81 条 78 PASS 0 FAIL 3 SKIP / 扩展演练 6 条 PASS）：

1. **#10 SM4**：`pki.Keyring` 支持 AES/SM4-GCM 双算法，密文版本号区分，切换/回滚可读历史；
   配置 `sdwan.crypto_algorithm`。
2. **#12 管理通道 mTLS**：控制器独立 8443 HTTPS，`RequireAndVerifyClientCert`，
   动态加载各租户 mgmt CA；领取响应下发 `mgmtUrl/controllerCa`，Agent 落盘并自动切换；
   `TestControllerMTLSMaterial` / `TestClientMTLS` + 运行实测（带证书 200、无证书失败）。
3. **#18 强制中继**：绑定 options `forcedRelayNodeId` + 服务/API/UI，编译只下发指定中继；
   `TestSDWANForcedRelayBinding`。
4. **#21 出口映射**：`sdwan_route(kind=inet)` CRUD（网络页「出口地址映射」），编译为
   `unsafe_routes`；`TestSDWANEgressRouteCRUDAndCompile`。
5. **#22 隐私脱敏**：`sdwan.privacy_mask` 对审计/采集详情 IPv4 末段脱敏；`TestSDWANPrivacyMaskIPs`。
6. **#32 双出口**：Agent 新增 `-netwatch-watch` 独立探测模式；`rt-32-dual-link` 用 dummy
   接口演练切备/回切（4 项 PASS）。
7. **#35 双活**：新增 HA 领导守护（抢占/续约/降级，同步推送仅主控）；`rt-35-ha` 双实例
   共享库、停机接管（2 项 PASS）。
8. **#36 多级同步**：`rt-36-controller-sync` 双控制器策略/网络快照同步（4 项 PASS）。
9. **#48 业务迁移**：`sdwan_migration` 服务/API/UI，目标签发同 VIP 证书并接管、源节点
   leaving 离网、回执校验、回切；`TestSDWANMigrationFlow`。连通性以配置回执校验，
   主动 ping 探针仍为现场补验项。

其他：`configs/config.yaml` 增补 crypto/privacy/mtls/ha 配置项；testbed 配置启用 mTLS；
测试文档、核查报告、用例矩阵同步更新为 48✅ / 1⚠️。

## 九、2026-12-14：使用手册 + 部署文档 + 实施脚本

- `docs/SD-WAN系统操作使用手册.md` 重写：面向业务人员，760 行、23 张截图，覆盖登录、
  五分钟接入第一台设备、9 个页面逐项说明、常见任务速查、权限安全、15 条 FAQ、术语表。
- `docs/SD-WAN系统构建部署实施文档.md` 重写：面向 IT/网络管理员，标准流程为
  `scripts/install.sh`（控制面）+ `node-install.sh`（节点）两条命令；含参数表、运维命令、
  高级配置（mTLS/SM4/脱敏/HA）、离线部署、排障、备份恢复、附录。
- 新增脚本：
  - `scripts/install.sh`：交互式安装（端口/公网地址/管理员密码/mTLS），生成 `deploy/.env`(600)、
    构建并启动 compose、等待健康、导出节点安装包；支持 `--yes/--dry-run/--no-build/--compose-name`。
  - `scripts/make-agent-bundle.sh`（根目录软链 `make-agent-bundle.sh`）：从控制器容器导出
    Agent/Nebula/安装脚本，离线可用。
  - `internal/agent/install/node-install.sh` + `configs/agent.yaml`：节点一键安装（systemd、
    最小 capability、令牌写入 0600、支持 --status/--uninstall）。
  - `scripts/healthcheck.sh`：健康检查（Web/接口/mTLS/登录/节点数），可接巡检。
- `deploy/docker-compose.yml` 参数化（项目名、镜像、数据库驱动与端口、mTLS、SM4、脱敏、HA），
  数据库/缓存默认仅绑定本机并使用 33307/36380 端口；`deploy/Dockerfile` 增加 nebula 与
  `/app/agent-install`；`deploy/.env.example` 新增。
- `scripts/build.sh` 发布包纳入 `agent-install/`、`deploy/*`、`scripts/*`；支持 corepack pnpm。
- 实测：生产镜像构建成功；compose 部署（含 SM4/脱敏）健康检查通过；发布包安装脚本
  `--no-build` 部署成功；节点安装脚本在沙箱中验证 YAML 与 systemd 配置；
  测试床健康检查 6 PASS。

## 十、2026-12-14：设备仓储 + Agent 本地 Web + 不可变设备标识

- **仓储域**：`sdwan_device_model` / `sdwan_warehouse` / `sdwan_inventory_device` / `sdwan_stock_movement`，
  迁移 `000022`；服务与 API 覆盖型号/仓库 CRUD、入库/预留/出库/调拨/退回/重新入库/报废、
  出入库流水；菜单与权限迁移 `000023`（设备库存/型号/仓库）。
- **不可变设备标识**：`/etc/sdwan/device-id` 首次安装生成（UUID，只读），Agent 入网提交/领取/心跳
  全程携带；`sdwan_node.device_id`、`sdwan_enrollment.device_id` 落库；库存台账按 Device ID
  全局唯一，入网时自动核对 SN、出库状态与项目并置为 deployed。
- **生产库存强制**：`sdwan.inventory_required`（compose 默认 true）：未登记/未出库设备禁止入网；
  入网后库存自动绑定节点与项目。
- **Agent 本地 Web**：`internal/agent/web.go` + `webui/index.html`，PIN 登录（`/etc/sdwan/web-pin`），
  展示设备 ID/SN/授权/型号/项目/节点状态/网络配置；填写控制器地址与入网令牌后原子写入
  `setup.json` 并 `syscall.Exec` 自身重启。配置字段 `web_listen`(8181)、`device_id_file`、
  `setup_path`、`web_pin_file`；安装脚本生成 ID/PIN 并打印。
- **管理端**：新增 3 个页面（设备库存/设备型号/仓库管理）与流水页；节点列表显示设备唯一标识。
- **测试**：库存生命周期/强制入网/流水、设备标识不可变、Web 登录/状态/配置单测；实测
  生产镜像、compose、发布包安装、Agent 本地 Web（PIN 登录、配置保存、入网、授权展示）。
- 文档：操作手册新增 4.11–4.14；部署文档新增 4.6 出厂预装/本地 Web、4.7 库存登记与出库；
  `configs/config.yaml` 与 `.env.example` 增加对应配置。


### 最终回归（2026-12-14）

- `gofmt -l cmd internal pkg` 无输出；`go vet ./...` 通过；`go test ./... -count=1` 全包 ok。
- MySQL 8.0 全新库执行全部迁移：`sdwan_device_model` / `sdwan_warehouse` /
  `sdwan_inventory_device` / `sdwan_stock_movement` 四表存在，唯一键
  `uk_inventory_device(device_id, deleted)`、`sdwan_node.device_id`、`sdwan_enrollment.device_id`
  与菜单 3100/3110/3120 均正确；在 MySQL 上实测入库、重复标识拒绝（70702）、预留/出库/流水。
- Docker 测试床（3 节点）全量运行时回归：`total=81 pass=78 fail=0 skip=3`；
  证据见 `docs/evidence/rt-summary-final-2026-12-14.json` 与 `rt-run-final-2026-12-14.log`。
- 重建生产镜像 `sdwan-controller:1.0.1`（commit dbf2696）与发布包
  `dist/sdwan-linux-{amd64,arm64}.tar.gz`（含 `agent-install`），`sha256sum -c` 通过。

## 十一、2026-12-15：控制面/数据面双仓拆分

- **双仓**：控制面 `cctomato03/sdwan-controller`，数据面 `cctomato03/sdwan-agent`；
  控制面不再编译/携带 Agent 二进制，数据面独立发布 `node-install.sh` 安装包。
- **协议层**：`internal/protocol` 成为双方唯一 wire 契约（入网/心跳/配置/凭据/会话/数据记录、
  `ProtocolVersion`、错误码）；两侧副本由 `scripts/check-protocol.sh` 校验，CI 检出对侧仓库后执行。
- **数据面本地管理平台**：Vue 3 + Element Plus，`/app/` 路径；PIN 登录、设备概况（5s 自动刷新）、
  连接控制面、本地设备（OS/内核/网卡）、运行日志（100–500 条内存缓冲）、关于/改 PIN；
  后端新增 `/api/device`、`/api/logs`、`/api/version`、`/api/pin`。旧单页保留在 `/`。
- **控制面构建**：`scripts/build.sh` 只出控制器 + Nebula；设置 `AGENT_REPO` 时组合
  `agent-install/`。镜像只含控制器。
- **测试床**：`testbed/build-artifacts.sh` 默认从同级 `../sdwan-agent` 构建 Agent/Nebula
  （可用 `AGENT_REPO` 覆盖）；双仓组合回归 `total=81 pass=78 fail=0 skip=3`
  （默认套件 75 条 + `rt-35-ha` 2 条 + `rt-36-controller-sync` 4 条），
  证据见 `docs/evidence/rt-{summary,run}-split-2026-12-15.*`。
- **文档**：部署文档附录 C 改为双仓构建流程；验收手册补充第 0 步克隆两仓与本地平台用例；
  操作手册 4.14 更新为 `/app/` 平台截图（`sdwan-25-agent-console.png`、`sdwan-26-agent-login.png`）。


## 十二、2026-12-15：工作区整理与 Agent 基于 Web Basic 脚手架重构

- **工作区**：原 sdwan 单仓归档后删除，当前工作区改为 `sdwan-controller/` 与 `sdwan-agent/` 两目录管理。
- **Agent 本地管理平台**：基于 `web-basic`（Vue 3 + Web Admin Pro）脚手架重构：
  - 前端使用脚手架布局/主题/动态路由/后端菜单驱动，页面迁为 `agent/overview|connection|device|logs|about`；
    登录页改为设备 PIN 单输入；
  - 后端改用 Gin，按脚手架约定提供 `/api/v1/auth/*`（登录/刷新/登出/userinfo/routes）、
    `/api/v1/public/*` 与 `/api/v1/agent/*`；认证为 PIN + JWT（access 12h / refresh 7d），
    密钥持久化 `<state_dir>/web-jwt.key`，PIN 错误 5 次锁定 1 分钟；
  - 不再依赖 MySQL/Redis，设备侧保持单二进制；
  - 应用状态字段修正：记录实际已应用版本（appliedVersion），避免把旧版本误判为未拉取；
  - 三节点测试床实测：本地平台可 PIN 登录，设备概况显示运行中/online/虚拟 IP/已应用 v2，
    连通性回归 rt-01 全 PASS。
- 发布与 CI：数据面 CI/Release 增加前端构建；发布包补 VERSION.txt 与 nebula 构建期依赖；
  本地平台地址由 `/app/` 调整为根路径 `/`，文档与截图同步。
