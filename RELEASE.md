# 版本与发布说明

本仓库的版本号由 GitHub Actions 自动管理，无需手工维护。

## 版本规则

- 初始版本：`1.0.0`
- 每次 push 到 `master`/`main` 后，若构建与发布成功，**补丁号自动 +1**：
  `1.0.0 → 1.0.1 → 1.0.2 → …`
- 版本号来自仓库中已有的最大 `vX.Y.Z` tag，因此并发或重试不会产生重复版本。

## 手动指定递增类型

在 Actions 页面手动运行 `Release` 工作流（workflow_dispatch），可选：

| 输入 | 效果 |
|------|------|
| `patch`（默认） | `1.0.0 → 1.0.1` |
| `minor` | `1.0.1 → 1.1.0` |
| `major` | `1.1.0 → 2.0.0` |

## 发布产物

产品仅支持 **Ubuntu Linux（x86_64 / ARM64）**，每个 Release 包含 2 个架构包 + 校验和：

| 文件 | 架构 | 适用主机 |
|------|------|---------|
| `sdwan-linux-amd64.tar.gz` | x86_64 | Intel/AMD 服务器、云主机 |
| `sdwan-linux-arm64.tar.gz` | ARM64 | 鲲鹏/飞腾/Ampere、树莓派 4B+ |
| `SHA256SUMS.txt` | — | 全部产物校验和 |

每个包内含：`sdwan-controller`（内嵌前端）、`sdwan-agent`、`nebula`、`configs/config.yaml`、
`deploy/Dockerfile`、`README.md`、`RELEASE.md`、`docs/`（全部文档，含验收测试报告）、`VERSION.txt`。

## 校验完整性

```bash
sha256sum -c SHA256SUMS.txt
```

## 触发条件说明

`Release` 工作流监听 `master`/`main` 的 push，并忽略纯文档/CI 配置变更
（`docs/**`、`*.md`、`.github/**`、`.gitignore`）。因此：

- 修改业务代码、前端、构建脚本、测试床脚本 → 触发发布
- 仅修改文档或工作流 → 不触发发布（只跑 CI）

> 注意：空的提交（无文件变更）不会触发发布工作流。
