## Why

Phase 1 已通过目标机验收。进入前端开发前，需要让独立的 Codex Cloud 工作区从仓库恢复约定和开发环境，并保证生产凭据与开发任务隔离。

## What Changes

- 将交接信息、工具版本、安装、启动、测试和排障命令纳入版本管理。
- 在 GitHub 执行无生产凭据的 PR 检查和 Compose 合成测试。
- 增加仅限受保护 main 版本的手动部署和上一版回退，保留目标机上的数据库、密钥、卷和单路转码限制。
- 将仓库交付、账号配置、实际发布和手机端验收分别记录。

## Capabilities

### New Capabilities

- `cloud-development` — 云端工作区初始化、独立测试、持续集成、发布门槛和恢复。

### Modified Capabilities

## Impact

影响开发工具、GitHub Actions、仓库设置和交接流程。保持既有 API、数据库格式和产品提案 35 项任务不变。生产启用需要独立授权的部署通道。
