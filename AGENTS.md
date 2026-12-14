# hgweb 开发约定

- 默认使用中文沟通和编写说明。先读 [项目状态](docs/project-status.md)、[实施方案](docs/implementation-plan.md)、相关 OpenSpec 变更的 proposal、design、specs 和 tasks。已有任务以 `openspec/changes/implement-hgweb/tasks.md` 为准，云迁移单独跟踪。
- 先检查分支与工作区。新任务基于最新 main 开 `codex/<主题>` 分支，保护已有修改。只在开发工作区改代码，禁止在 VPS 编辑源码或在线打补丁。
- 首次检出或锁文件变动时执行 `bash scripts/codex/setup.sh`。诊断用 `bash scripts/codex/doctor.sh`。开发服务用 `bash scripts/codex/start.sh`，健康地址为 http://127.0.0.1:8080/health。运行测试前停止本任务的开发服务。
- 提交前运行 `bash scripts/codex/test.sh` 和 `git diff --check`。有 Docker 时运行 `bash scripts/codex/integration.sh`，否则核对 GitHub 的 compose-verify 结果。修复失败并复测，未验证的项目保持未勾选。
- 数据库、真实媒体、凭据、设备密钥和原始报告不得提交、写入日志或复制进 Cloud。使用合成素材和临时数据库。官网协商结果不能作为正片播放验收。
- 每个任务更新相应 OpenSpec 和交接进度。提交独立 PR，说明影响、验证、风险与回退。禁止绕过 main 检查或直接推送生产主分支。
- 部署仅在明确授权后通过 Production 工作流手动执行。禁止将部署权限授予一般任务。服务器仅快进拉取，保留命名卷和签发密钥，单路转码。失败回到开发分支修复。禁止对生产项目执行带卷删除的清理命令。
- 修改部署入口、SQLite 格式或编排需复核兼容性和备份恢复方案。参阅 [发布手册](docs/deployment.md)。
