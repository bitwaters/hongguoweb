# 项目交接

产品进度为 20/35。Phase 0 完成 6 项，Phase 1 完成 14 项。产品清单见 [implement-hgweb](../openspec/changes/implement-hgweb/tasks.md)。迁移准备与产品功能分开计数。

## 当前工作

- [Phase 1.5](../openspec/changes/migrate-codex-cloud/tasks.md) 迁移 Cloud 开发环境、CI 和发布流程。按 [云端指引](codex-cloud.md) 验收新任务，按 [发布手册](deployment.md) 验收生产通道。
- 最近核验的 VPS 检出为 `092e3da`，API 回环地址健康，Compose 单实例，尚无公开首页。生产状态以实际检查为准。
- 下一产品任务为 3.1，建立 React 19、TypeScript、Vite、Tailwind 和 PWA 构建，将资源嵌入 Go 发布程序。采用 web 目录内的 pnpm 锁文件，提供 lint、typecheck、test、build 四个脚本并同步更新 Docker 构建上下文。

## 保留限制

保持单路转码。冷缓存到第 90 秒约需 56 秒。官网剧目已验证公开资料与协商，合成样本已验证转码，未配置受保护正片密钥。生产 HTTPS、客户端实际播放、硬配额和备份恢复尚待后续阶段验收。详见 [Phase 0](phase0-results.md) 和 [Phase 1](phase1-results.md)。

## 迁移准备记录

[PR #1](https://github.com/bitwaters/hongguoweb/pull/1) 已验证 GitHub 的两类检查。main 启用 PR 和必需检查，production 只允许 main，由仓库所有者审批。当前仍需在账号中发布专用 Cloud 环境并验收新任务。生产专用身份和实际部署演练独立进行，不阻塞无凭据的 Cloud 开发。
