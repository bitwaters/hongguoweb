# hgweb

单实例自托管短剧项目。当前提供常驻 HTTP 后端、SQLite 剧库与设备状态、媒体网关及独立诊断工具。网页和播放器在 Phase 2 开发。

[架构](docs/implementation-plan.md) · [开发任务](openspec/changes/implement-hgweb/tasks.md) · [准入条件](openspec/changes/implement-hgweb/specs/upstream-readiness/spec.md)

## Codex Cloud 开发

先读 [开发规则](AGENTS.md)、[项目状态](docs/project-status.md) 与 [云端配置](docs/codex-cloud.md)。首次执行以下命令，最后一条在前台启动开发 API。

```sh
bash scripts/codex/setup.sh
bash scripts/codex/test.sh
bash scripts/codex/start.sh
```

[开发流程](docs/development-workflow.md) · [测试](docs/testing.md) · [发布和回退](docs/deployment.md) · [决策](docs/decisions.md) · [Phase 1.5](openspec/changes/migrate-codex-cloud/tasks.md)

## 后端启动和检查

```sh
docker compose build api verify
docker compose up -d --no-build --wait api
docker compose exec -T api python3 /tools/api-smoke.py
docker compose run --rm -T --no-deps verify
```

默认宿主机端口为 `127.0.0.1:8080`，用 `HGWEB_PORT` 调整。健康检查为 `GET /health`。目前没有首页。服务使用 UID 10001，分别把数据库及设备签发密钥、可回收媒体放在 `data` 和 `cache` 命名卷。只运行一个实例。重启会清理旧媒体任务目录，设备状态保留。缓存默认由应用限制至 4 GiB，保留 2 GiB 数据盘空间。生产环境的独立文件系统配额尚待验证。

`PUBLIC_ORIGIN` 默认为 `https://localhost`，接入反向代理时改成实际外部 HTTPS 来源，包含非默认端口，末尾不加斜杠。仅在本地验证 HTTP 时可用 `PUBLIC_ORIGIN=http://127.0.0.1:8080 DEV_INSECURE_COOKIE=true docker compose up -d api`。上线前恢复安全 Cookie 模式。

`api-smoke.py --online` 额外验证官网公开剧目详情、首集播放计划、榜单、搜索续页与封面。脚本不调用真实剧集的媒体准备接口。`verify` 容器断网，使用合成片验证 MP4 和 HLS 及缓存复用。目标机运行 `docker compose run --rm -T --no-deps -e HGWEB_MEDIA_TEST=0 --entrypoint sh verify /tools/portrait.sh --regression` 可按 Phase 0 的输入摘要和阈值单独回归单路转码，运行时不要与其他转码任务并发。

### 播放范围

SDK 没有给出可靠的音轨和容器信息。预解析不下载媒体，这些信息未知时仅向支持 HLS 的客户端提供转码计划。默认没有配置内容密钥，受保护分集在准备时返回 `422`。取得计划不代表能播放正片。

对自有或获准处理的素材，可在容器外准备只读目录，挂载到容器内并设置 `MEDIA_PROFILE_DIR` 指向它。分集文件 `<分集ID>.json` 的示例为 `{"audio":"aac","container":"mp4"}`，纯视频填 `none`。只有各档位的音轨和容器一致、经核实后才提供此文件。需要本地测试密钥时，使用同目录下的 `<分集ID>.hex`，格式及进程可见性限制见下文。不要把这些文件放入仓库。

## 构建与隔离测试

本机使用 Go 1.25.0 或更高版本、Python 3.9+。运行竞态测试需要支持 cgo 的编译环境。

```sh
make test
make build linux
docker compose build smoke
docker compose run --rm --no-deps smoke
```

Compose 固定镜像摘要和 FFmpeg 7.1.1。smoke 在断网、非 root、2 CPU、2 GiB 内存的临时容器里生成合成样本，验证明文、纯视频、10 位 HEVC、AC3 转 AAC、加密 HEVC、错误测试密钥和 VVC。单路和双路使用 92 秒低分辨率合成片，只检查工具流程。正常完成后容器自动退出。

用 `docker compose run --rm -T portrait` 在相同 CPU 和内存限制下另测 92 秒 1080×1920、24 fps HEVC 合成片。默认测双路投产；双路不达标时用 `docker compose run --rm -T portrait --lanes 1` 做单路复测。该样本循环使用自制的短测试图，不能代表真实剧集的全部复杂度。

## 真实上游诊断

只对允许测试的内容运行。在受限目录保存报告，禁止提交样本、密钥或配置。按需设置 OHG_API_PROXY、OHG_MEDIA_PROXY 和 OHG_SIGNER_URL。默认内置签名，独立 API 与媒体网络路径；诊断不在失败后自动更换设备。外置签名故障报告 signer，不回退。

```sh
umask 077
mkdir -p reports
docker compose run --rm -T check hgweb check -series "$SERIES_ID" > reports/upstream.json
# 或每行一个分集 ID，单集只做冒烟检查，20 个不同 ID 才进行分组验收
docker compose run --rm -T check < samples/episodes.txt > reports/upstream.json
```

剧目模式只选列表中标记可播放的前 20 个不同分集。第一端串行 10 集，另两端并发各 5 集。单次 15 秒包含解析与 CDN 读取。选择最高档非 DASH、非 HLS 文件，检查 HTTP 状态和 MP4 前缀，最多读取开头 4 KiB，并检查可见的原始编码标记，不保存原片、不提取密钥。报告保留序号、能力与分类，不包含原始地址。退出码 0 表示本轮通过，1 表示未达标，2 表示参数、输入或初始化错误。单集成功也不会令 upstream_passed 为真。

## 媒体与资源验收

使用本地有权处理的 MP4 文件，每个不超过 64 MiB。以下命令在宿主机运行，样本目录只读，另准备容器 UID 10001 可写的独立限额临时卷，避免使用系统盘存放转码中间文件。

```sh
media_check() {
  docker compose run --rm -T -v "$PWD/samples:/samples:ro" -v "$SCRATCH:/scratch" -e TMPDIR=/scratch media "$@"
}
media_check verify /samples/plain.mp4 > reports/media-plain.json
media_check verify /samples/main10-ac3.mp4 > reports/media-main10.json
media_check verify /samples/vvc.mp4 > reports/media-vvc.json
media_check verify /samples/protected.mp4 --encrypted --key /samples/authorized.hex --l2 --keep /scratch/review > reports/media-protected.json
media_check verify /samples/protected.mp4 --encrypted --key /samples/wrong.hex --expect-rejection > reports/media-negative.json
media_check baseline /samples/representative.mp4 --reserve-mib 512 --timeout 300 > reports/baseline.json
```

只使用获准的本地 CENC 测试密钥文件，32 个十六进制字符、无换行。FFmpeg 的解封装参数在进程运行期间对有进程查看权限的用户可见，使用独立可信测试环境，不在共享主机上传入生产密钥。错误密钥负例应与正例使用同一文件。用新目录参数 --keep 留下输出供人工检查画面与声音，检查完成后按授权要求清理。

基线文件应长于 90 秒，采用与投产相近的分辨率和码率。工具每 25 ms 检查 EVENT 清单及切片，累计 FFmpeg 进程 RSS 采样峰值，记录 CPU 时间和转码倍速。默认给 Go 及其他开销预留 512 MiB。首片和续播回归耗时上限取实测最慢值的 120%，速度下限取实测最慢值的 80% 且至少 1 倍。双路未通过时加 --lanes 1 重新测试，保留双路结果并追加单路复测。不得将合成片性能外推为生产基线。

核对目标机、授权范围、原始报告、画面音轨、资源预留和慢续播策略后，在同批 reports/review.json 按实际结果填写三项布尔值。默认不通过。

```json
{"authorized_target_run":false,"picture_and_audio_checked":false,"limits_and_resume_reviewed":false}
```

运行 `python3 scripts/gate.py reports` 汇总同一次验收。缺项、未达标或未人工核对时禁止进入 Phase 1。报告文件应每批使用新目录，避免混用过往结果。

## 部署流程

所有修改在本地或 Cloud 开发工作区完成。开发分支经 PR 和测试合入 main，生产发布单独手动触发。服务器仅对干净检出执行快进拉取，核对目标提交再构建镜像。若测试失败，回到本地修复并重新推送。不要在服务器上编辑受版本控制的文件。将样本、密钥与内部报告放在仓库和站点公开路径之外。

常驻 API 仅监听宿主机回环地址。诊断使用一次性 Compose 任务。原始报告不随源码公开。验收结果及限制见 [Phase 0 记录](docs/phase0-results.md) 和 [Phase 1 记录](docs/phase1-results.md)。
