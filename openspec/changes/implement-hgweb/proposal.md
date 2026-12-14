## Why

现有[实施方案](../../../docs/implementation-plan.md)已经明确首版的架构和故障处理。项目需要一套可直接实施和验收的规范，把上游可行性、跨端播放和 2 核 4 GiB VPS 的资源约束纳入同一交付计划。

## What Changes

- 交付可自托管的红果短剧网页端，首版支持浏览榜单、分类、搜索、查看剧集详情和分集，以及在浏览器观看授权媒体。
- 增加 `hgweb check`。目标 VPS 的上游实测、媒体兼容性与单路／双路资源基线三项全部通过后，再开始核心后端实施。应用缓存的性能基线在实现缓存后测量。
- 用固定版本的 SQLite 保存本地剧库、观看历史和收藏，启动时验证索引写入和设备密钥匹配。中文搜索按字面量匹配。榜单及混合搜索采用有内存上限的游标续页，设备状态由同源 Cookie 隔离，进度更新按播放会话和序号排序。
- 增加有界的媒体网关，按视频、音轨、容器及 HLS 能力选择 Range 直通、原编码 MP4 或 H.264 HLS。限制播放计划内存，区分准备失败与限流，支持取消等待。HLS 从片头或已保存位置起播，生成较慢时可继续等待同一次输出。
- 交付仅预缓存静态资源的响应式 React PWA、Go 发布二进制、Docker Compose 与 systemd 部署，以及反代、缓存配额和带保留策略的 WAL 在线备份恢复说明。
- 限制上游请求、缓存及剧库写入队列，以脱敏结构化日志记录运行负载、错误和备份结果。
- 首版范围限定为单一视频源、免账号的浏览器设备状态和流式点播。不增加 Redis、额外数据库、独立调度或监控服务。跨设备同步、第三方视频源、离线剧库导入与弹幕留待独立提案。

## Capabilities

### New Capabilities

- `upstream-readiness` — 上游客户端、部署前可行性门槛和媒体基线。
- `catalog-search` — 在线目录、剧集详情、中文混合搜索和封面代理。
- `media-playback` — 播放协商、准备、Range 代理、MP4/HLS 输出和资源配额。
- `device-library` — 同源设备身份、SQLite 迁移、观看历史和收藏。
- `web-pwa` — 响应式浏览与播放器、PWA 构建和浏览器行为。
- `deployment-recovery` — Compose、systemd、HTTPS 反代、在线备份与恢复。

### Modified Capabilities

## Impact

- 应用模块涉及 `cmd/hgweb`、`internal/config`、`internal/store`、`internal/hongguo`、`internal/media`、`internal/api` 与 `web`。
- 对外接口涉及目录、搜索、剧集、播放准备和媒体读取、设备状态、封面与健康检查。
- 发布依赖 Go、支持 FTS5 trigram 的 SQLite、FFmpeg、Node 工具链和上游 SDK。运行环境需要可用的授权上游、目标 VPS、HTTPS 入口和有限额的缓存卷。
- 从空库初始化版本 1 数据结构，新增设备签发密钥指纹校验，恢复必须匹配同代数据库与密钥。发布前完成目标 VPS、桌面与移动浏览器以及 Docker Compose 和 systemd 的验收。

## 文档分工

[实施方案](../../../docs/implementation-plan.md)说明产品目标、架构与部署策略。本提案约定范围与影响，[设计](design.md)记录实现决策，[任务清单](tasks.md)追踪顺序和验收进度。对外行为、默认限额和验收条件以本变更下已确认的 [六份能力规范](specs/) 为准。调整时先更新相关规范及场景，再同步设计、任务和实施方案中的配置示例。
