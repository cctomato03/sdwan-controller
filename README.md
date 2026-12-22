# SD-WAN 控制平台

[![CI](https://github.com/cctomato03/sdwan-controller/actions/workflows/ci.yml/badge.svg)](https://github.com/cctomato03/sdwan-controller/actions/workflows/ci.yml)
[![Release](https://github.com/cctomato03/sdwan-controller/actions/workflows/release.yml/badge.svg)](https://github.com/cctomato03/sdwan-controller/actions/workflows/release.yml)
[![Latest Release](https://img.shields.io/github/v/release/cctomato03/sdwan-controller)](https://github.com/cctomato03/sdwan-controller/releases/latest)

SD-WAN **控制面**工程（集中管控平台）：**Go + Gin + GORM** 后端，**Vue 3 + Web Admin Pro** 前端，
内置 PKI/CA、ZTP 零接触入网、策略引擎、会话与链式哈希审计、多级控制器与高可用、设备仓储。
前后端一体打包，单可执行文件或 Docker Compose 部署。

> 数据面（节点 Agent / lighthouse / relay）见姊妹仓库
> [cctomato03/sdwan-agent](https://github.com/cctomato03/sdwan-agent)。
> 两仓通过 `internal/protocol` 副本保持协议一致（CI 自动检出对侧仓库校验）。
> 若仓库改为私有，需在 Secrets 配置 `CROSS_REPO_TOKEN`（具备对侧仓库读权限的 PAT）。

> 📘 二次开发看 [docs/开发手册.md](../docs/开发手册.md) ｜ 🖱 功能使用看 [docs/SD-WAN系统操作使用手册.md](../docs/SD-WAN系统操作使用手册.md)（面向业务人员，含截图）
>
> 🐧 **运行平台：仅 Ubuntu Linux（x86_64 / ARM64）**。发布产物为 `sdwan-linux-amd64.tar.gz` 与 `sdwan-linux-arm64.tar.gz`。
>
> 📦 **预编译产物**：[Releases](https://github.com/cctomato03/sdwan-controller/releases) 每次 push 自动构建发布，版本号从 v1.0.0 递增。
>
> ✅ **验收（推荐）**：[docs/SD-WAN系统功能验收测试手册.md](../docs/SD-WAN系统功能验收测试手册.md) —— 面向产品使用者：环境搭建、14 个功能页面实拍截图（共 16 张）、49 条指标逐步操作与判定。
> 📊 技术复核： [docs/技术指标核查报告.md](../docs/技术指标核查报告.md) ｜ 用例矩阵： [docs/技术指标-测试用例矩阵.md](../docs/技术指标-测试用例矩阵.md)
>
> 🚀 部署看 [docs/SD-WAN系统构建部署实施文档.md](../docs/SD-WAN系统构建部署实施文档.md)（一键安装脚本 `scripts/install.sh`） ｜ 测试结论见 [docs/SD-WAN系统详细测试报告.md](../docs/SD-WAN系统详细测试报告.md)


## 特性

- **设备仓储**：设备型号、仓库、库存台账、入库/出库/调拨/退回/报废与流水；设备唯一标识贯穿库存与入网
- **SD-WAN 核心**：虚拟网络/子网与独立 CA、ZTP 零接触入网与证书准入、安全域/ACL/ABAC 策略、临时与逃生授权、强制中继与出口映射、会话生命周期、按网络维度流量采集（conntrack/netflow/pcap 任务与结果留存）、SM3 链式哈希审计、多级控制器与双活租约、业务迁移
- **国密与安全**：SM2 证书、SM3 摘要、SM4-GCM 密钥落库、管理通道 mTLS、隐私脱敏
- **权限体系**：用户 / 角色 / 菜单（目录·页面·按钮·接口）/ 部门 / 岗位 / 数据权限 / 多租户
- **工作台**：4 张统计卡片 + 「我的待办 / 我的消息 / 通知公告」页签，顶栏铃铛显示未读
- **系统设置**：站点个性化（名称/logo/登录页文案/注册开关/验证码/滑块）、字典、参数、租户、文件、定时任务、代码生成
- **通知与协作**：通知公告（发布扇出站内信）、站内信、待办；业务系统可通过开放接口推送（`X-API-KEY` + 幂等键）
- **安全**：双 token 静默刷新、图形验证码、滑块校验、登录失败锁定、强口令策略、字段级操作日志
- **运维**：健康检查、Prometheus 指标、结构化日志、内嵌数据库迁移、Docker Compose

## 快速开始

### 生产部署（推荐）

在 Ubuntu 22.04/24.04 服务器执行：

```bash
sudo bash scripts/install.sh
```

脚本会生成 `deploy/.env`、构建镜像、启动控制器 + MySQL + Redis，并导出节点安装包
`/opt/sdwan/agent-install`。按提示完成节点安装与网页审批即可。

详细步骤、参数、离线部署与排障见
[docs/SD-WAN系统构建部署实施文档.md](../docs/SD-WAN系统构建部署实施文档.md)。

### 本地开发

```bash
# 后端（SQLite 开箱即用，:8090）
APP__APP__ADMIN_PASSWORD=Admin@123456 go run ./cmd/controller -c configs/config.yaml

# 前端（:5173，代理到 8090）
cd web && pnpm install && pnpm dev
```

### 测试与验收

```bash
go test ./... -count=1                 # 单元/集成
bash testbed/run-tests.sh              # Docker 组网运行时测试（默认 75 项，扩展含 rt-35/rt-36）
```

完整验收步骤见 [docs/SD-WAN系统功能验收测试手册.md](../docs/SD-WAN系统功能验收测试手册.md)。

## 测试

```bash
node scripts/e2e-api.mjs   http://127.0.0.1:8090 admin  # 接口 76 条断言
node scripts/e2e-smoke.mjs http://127.0.0.1:8090 admin  # 浏览器 61 条断言
```

环境变量：`E2E_ADMIN_PASSWORD`（管理员密码）、`E2E_REDIS_CONTAINER`（读验证码用，默认自动探测）。

## 目录速览

```
cmd/controller  控制面入口（cmd/agent 节点 Agent） internal/{api,service,repository,model,router,middleware,migrate}
migrations      数据库迁移       pkg/{crypto,jwt,errs,response,captcha,id,storage}
scripts         构建 / 图标子集 / E2E          web/  前端（Vue3 + Web Admin Pro）
configs         默认配置（环境变量 APP__XXX__YYY 覆盖）      deploy/  Dockerfile + compose
```
