# 测试与验收

| 入口 | 覆盖范围 |
| --- | --- |
| `bash scripts/codex/setup.sh` | 安装锁定工具、校验依赖及编译 |
| `bash scripts/codex/test.sh` | OpenSpec、Go 竞态与 vet、Python、Linux 构建、临时 API、发布逻辑模拟 |
| `bash scripts/codex/start.sh` | 回环开发服务与隔离的持久测试数据 |
| `bash scripts/codex/integration.sh` | 独立 Compose 项目，健康检查、设备 API、断网 FFmpeg 合成片和缓存 |
| `python3 -m unittest discover -s scripts/deploy` | 模拟主分支、版本不一致、不兼容变更、回退确认和失败恢复 |
| `actionlint .github/workflows/*.yml` | 可选的工作流静态检查，本次使用 v1.7.9 |

云端与 CI 不需要生产凭据。Compose 使用支持 `!reset` 的新版插件，按随机名称生成项目、镜像和命名卷，不映射宿主端口。仅清理本次创建的资源。请使用本地或 CI 专用 Docker 上下文。生产环境禁止运行开发清理脚本。

## 迁移准备验证

在 macOS 临时检出中使用公开依赖和本机 Go 模块缓存执行 setup、test、start，健康检查通过且未产生未忽略修改。本机 Docker 通过隔离的 API 与媒体测试。模拟回退验证工作流控制逻辑。实际 SSH、VPS 发布和回退必须单独演练。

GitHub PR 必需检查名称为 `cloud-checks` 和 `compose-verify`。性能以 [Phase 0](phase0-results.md) 定义的目标机实测为准，CI 耗时不作为投产基线。

[PR #1 首轮 Linux CI](https://github.com/bitwaters/hongguoweb/actions/runs/49416795792) 的基础和容器检查均通过。后续增加构建期间 main 发生变化的拦截用例，部署逻辑共 7 个模拟场景。每次合并以 PR 最新提交的检查为准。
