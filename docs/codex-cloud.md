# 创建 hgweb-development

适用于 [Codex Cloud 可复用环境](https://learn.chatgpt.com/docs/environments/cloud-environments)。每个任务有自己的工作区。只把已审查的代码和锁文件留在发布快照里。

## 账号设置

1. 在网页或桌面端打开 **Work in → Cloud → Select environment → Create environment**。连接 GitHub，选择 `bitwaters/hongguoweb`。使用已合并迁移脚本的 main，权限设为 Only me。
2. 选择 Get started。将下方环境准备指令交给配置助手，按报告检查工具和网络。公共网络关闭全量访问，先允许 Package managers。若 Go 模块下载发生重定向，按实际失败记录仅放行必要的下载主机。不要给云端添加 VPS、真实媒体、签发密钥或生产代理。
3. 核对 Install script 和 Start skill，安装后先做一次测试。发布前停止服务，不把运行时生成的设备密钥留在快照里。选择 Publish，命名为 `hgweb-development`。更新工具或依赖后重新安装并 Republish，用新任务验证。

## 可复制的环境准备指令

> 准备 Linux 环境，安装 Bash、Git、make、支持 cgo 的 C 编译器、Go 1.25.8、Node.js 22.23.0（含 npm）和 Python 3.12。以仓库中的 .go-version、.node-version、.python-version 为准。在仓库根目录执行 bash scripts/codex/setup.sh 和 bash scripts/codex/test.sh。保留依赖缓存。仅用隔离数据测试，不启动长期进程，不接入生产服务器。Docker 缺失时由 GitHub 运行 Compose，报告中单列该项。

**Install script**

```bash
bash scripts/codex/setup.sh
```

脚本通过 npm 锁文件安装 OpenSpec 1.8.0 和 pnpm 10.33.1，校验 Go 依赖，检查工具并编译。脚本也支持现有开发机上的 Python 3.9+ 和 Node 22+。云端和 CI 按版本文件准备。通用命令行需要先执行 `export PATH="$PWD/scripts/codex/node_modules/.bin:$PATH"`，仓库脚本内部已处理。

**Start skill**

> 需要调试 API 时，从仓库根目录用独立终端执行 bash scripts/codex/start.sh，等待 curl -fsS http://127.0.0.1:8080/health 返回 status 为 ok。使用脚本设置的本地 HTTP Cookie 及隔离的 .cache/dev 目录。当前没有首页。不要接入生产地址。测试前只停止本任务启动的服务，禁止结束其他进程。

## 新任务验收提示词

> 阅读 AGENTS.md、docs/project-status.md、迁移提案和产品任务清单。报告当前分支和 SHA。运行 bash scripts/codex/doctor.sh 和 bash scripts/codex/test.sh，再启动开发服务并验证 /health，停止本任务服务。检查 git status --short，列出实际通过项和待验证项。不要部署，不要访问真实上游。确认通过后再接手 Phase 2 的 3.1。

手机端打开 Codex 并选择同一环境，下发只读任务，核对分支、检查结果和 PR 链接。把验收日期、SHA 和结果补入迁移任务记录，不记录凭据或原始日志。

## 排错

- 缺少 OpenSpec 或 pnpm 时重跑 setup，检查安装日志和锁文件。不要依赖个人安装的技能。
- 8080 被占用时先确认是否是本任务服务。脚本发现冲突会退出，避免误验其他实例。
- 模块或 npm 包不可用时检查环境网络和具体下载域名。复用快照后仓库更新不保证自动重跑安装。
- 前端加入后由脚本检测 web/package.json，要求一并提交 web/pnpm-lock.yaml 和四条前端检查命令。
