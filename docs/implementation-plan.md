# 红果短剧网页版（云端自托管）架构与实施方案 V4

> **定位**：参考 `beilunyang/openhongguo`、`hongguo-data`、`kid941005/hongguo-web`，在美国 2 核、4 GiB 内存、1 Gbps CN2、约 50 GB 系统盘的 VPS 上自托管授权短剧。首版保持单实例、单视频源、免账号，覆盖通过实测的手机、桌面、平板及电视浏览器。

本文说明产品目标、架构与部署策略。[开发提案](../openspec/changes/implement-hgweb/proposal.md)界定范围，[设计](../openspec/changes/implement-hgweb/design.md)解释技术决策，[任务清单](../openspec/changes/implement-hgweb/tasks.md)追踪开发进度。行为、限额与验收以已确认的 [OpenSpec 能力规范](../openspec/changes/implement-hgweb/specs/) 为准，变更同步更新相关示例。

---

## 一、核心决策总览

| 维度 | 最终决策 | 核心理由 |
| :--- | :--- | :--- |
| **视频源范围** | 现阶段仅做**红果短剧** | 聚焦稳定体验，不引入第三方 JS Spider 沙箱 |
| **用户识别** | **零账号系统**，由服务器签发同源设备 Cookie | 每个浏览器独立保存历史与收藏，首次打开自动初始化 |
| **前端交互** | **影院点播风 + 手机全屏自动连播**（无弹幕） | 兼顾 PC/平板/TV/手机全端体验，画面纯净不遮挡字幕 |
| **画质与转码** | **智能直通优先 + 按需转码兜底** | 按视频、音轨、容器和播放器能力选档，优先直通，必要时使用 H.264 HLS |
| **公网部署** | **直接部署在美国 2C4G 1G CN2 VPS**（Docker 或单二进制），**反代由你自行配置** | 不与现有反代冲突，仅监听本机端口（如 `127.0.0.1:8080`），灵活对接你自己的 Nginx/Caddy/面板 |
| **本地剧库** | **在线浏览自动沉淀 + FTS5 中文检索** | 无需提前准备离线文件，越用本地缓存越全（未来如需离线导入可按需扩展） |

---

## 二、总体系统架构

采用 **Go 单二进制（`hgweb serve` / `hgweb check`）+ SQLite (WAL)**，直接部署在 VPS 上并接入自配反向代理。发布构建先生成 React PWA 的 `web/dist`，再由 `web/` 下的 Go 包嵌入。入口 `cmd/hgweb` 导入该包提供静态资源。

```mermaid
flowchart TD
    subgraph Devices["任意设备浏览器 (HTTPS / PWA)"]
        IOS["iOS / iPadOS Safari<br/>单 video 复用 + 原生 MP4/HLS + HEVC 硬解 + AirPlay"]
        Web["Android / PC / TV 浏览器<br/>MP4 + hls.js + 黑屏自动降级"]
    end

    Proxy["自配反向代理 (Nginx / Caddy 等)<br/>HTTPS / 流式路由关闭缓冲"]

    subgraph App["hgweb 服务 (单二进制 + FFmpeg，宿主机仅暴露 127.0.0.1:8080)"]
        API["REST API 网关<br/>目录 / 混合搜索 / 历史收藏 / 封面反代 / 健康检查"]
        HG["红果服务层 (openhongguo Go SDK)<br/>复用 SDK 原生设备轮换 + singleflight + 内存缓存 + 代理分流"]
        Media["三级智能媒体网关<br/>L1 限流 Range 代理 / L2 原编码 MP4 / L3 H.264 HLS<br/>播放地址绑定媒体变体，按需准备"]
        Cache["统一磁盘缓存 (./hgweb-cache, 4 GiB 硬上限)<br/>下载前准入、临时文件预算、活跃文件保护"]
    end

    DB[("SQLite (WAL)<br/>./hgweb-data/hgweb.db<br/>3 张业务表 + 1 张元数据表 + FTS5")]
    Signer["openhongguo-signer (可选)<br/>Unidbg Docker 容器 (768m, Xmx512m)"]
    Upstream["红果上游 API & 视频/图片 CDN"]

    IOS & Web -->|HTTPS| Proxy
    Proxy -->|127.0.0.1:8080| API
    Proxy -->|视频流 / HLS| Media
    API --> DB
    API --> HG
    Media -->|解析直链 & ContentKey| HG
    Media --> Cache
    HG -.->|启动时选用| Signer
    HG & Media -->|可选代理分流| Upstream
```

---

## 三、精简核心模块设计

### 1. 上游协议与海外抗风控（薄封装 `openhongguo`）

- **直接复用 SDK 原生能力**：直接引入 `github.com/beilunyang/openhongguo/sdk`，**不再重复造匿名设备池与落库表**，直接复用 SDK 内置的匿名设备注册与 `ErrAnonymousLimited` / `ErrDeviceRejected` 自动换设备重试机制。
- **美国 VPS 代理独立分流**：
  - `OHG_API_PROXY`（支持 `http://` / `socks5://`，可选）：仅代理极小流量的 API 与设备注册请求；
  - `OHG_MEDIA_PROXY`（可选）：默认留空，优先让 1G CN2 带宽直拉视频 CDN，仅 CDN 限速时开启。
- **启动时选择签名方式**：SDK 在创建客户端时读取签名配置。默认使用 Go 内置签名。启用外置签名时，先启动 signer 并确认可用，再设置 `OHG_SIGNER_URL`（Compose 内网用 `http://signer:8080`，裸机用 `http://127.0.0.1:8081`）。Compose 更新环境变量后重建 `hgweb` 容器，systemd 更新环境文件后重启服务。回滚时清空变量并执行同样的步骤。外置 signer 不可用时记录故障并向调用方返回可重试的服务错误。
- **`singleflight` + 内存分级缓存**：
  - 所有剧集详情、`ResolvePlayback`、解密/转码任务均经 Go `singleflight` 合并，杜绝并发重复请求；
  - 内存短缓存：榜单/分类上游页 `15m`、搜索上游页 `10m`、详情及分集列表 `30m`、播放直链与 `contentKey` `2m`。上游页按查询和 SDK 游标缓存，客户端续页状态独立维护。

上游缓存默认合计 64 MiB、2,048 条，播放元数据在其中最多占 16 MiB。键、值及索引均计费，过期优先清理，再按 LRU 淘汰，过大项跳过缓存。游标和播放计划按各自预算管理。上游 API 同键合并后默认最多 8 路，满载返回 `429` 和 `Retry-After`，不推进游标。封面和媒体下载独立限流。

### 2. 轻量本地剧库、中文搜索与防裂图封面

- **在线增量自动沉淀**：每次浏览榜单、搜索、点开剧集时，后台异步将剧目基础信息 `UPSERT` 到 SQLite `series_cache`，减少重复拉取，并自动服务于本地历史/收藏与搜索补全。后台队列默认最多 256 条，按剧目 ID 合并，满载时跳过新 ID 并计数，后续浏览补写。历史、收藏独立事务写入。
- **中文子串检索**：
  - FTS5 虚拟表显式采用 SQLite 内置 **`tokenize='trigram'`**。去首尾空白后按 Unicode 码点计长，空查询返回 `400`。3 字及以上将内部双引号加倍，再给整词加双引号，参数绑定到 `series_fts MATCH ?`，例如 `花-开` 绑定为 `"花-开"`；
  - **1–2 字短词**使用 `LIKE ? ESCAPE '!'`，依次转义 `!`、`%`、`_` 后在两端补 `%`，绑定参数。长短词均检索标题、简介和标签。上游使用未做本地查询转义的规范化文本。
  - 榜单和搜索统一使用不透明续页游标，每页最多 20 条，首页省略 `cursor`。服务器续页状态绑定规范化后的 `tab` 或 `q`，保存 SDK 游标、上游本批未返回项和已返回的 `series_id`。榜单按上游顺序返回。搜索在首请求冻结本地候选 ID 顺序（`updated_at DESC, series_id ASC`），随后释放数据库连接。
  - 搜索每页先取最多 5 条尚未返回的本地项，再用上游结果填充。上游耗尽后允许本地项填满余位。每页合并时以 `series_id` 跨页去重，优先保留已选入本页的本地项。尚有候选时返回 `nextCursor`，所有来源和缓冲项都耗尽时返回 `null`。服务器保留已消费游标的响应供原样重试。会话自首次请求起有效 10 分钟，过期时回收状态（`410`），与当前查询不匹配则返回 `400`。上游临时失败或报告有下一页但游标不再前进时，返回可重试错误并保留当前游标。
  - 默认最多 128 个会话，每会话最多 128 KiB，预算包含本地快照、候选缓冲、去重集合、可重放页和构建中的数据。逐项保留前检查预算。会话容量用尽时拒绝新会话（`429` 和 `Retry-After`），已接纳会话继续使用。单会话超限返回 `422`，客户端提示缩小搜索范围或换分类，已返回的页仍可在原有效期内重放。
- **防裂图封面反代**：
  - `GET /api/img?u=<encoded_url>` 接收红果官方图片白名单内的 URL。重定向目标仍须匹配白名单。响应须为 `image/*` 且单图不超过 `2MB`，通过后写入 `./hgweb-cache/img` 并下发 7 天强缓存。
  - 优先查缓存。未命中时按校验后的完整 URL 做 `singleflight`，保留查询参数。封面使用独立的上游拉取队列，默认最多 6 路并发、24 个等待任务，拉取设超时。队列满时返回 `429` 和 `Retry-After`，前端保留占位图供稍后重试。封面与视频各自限制拉取并发，共用磁盘预算。

### 3. 三级智能媒体网关（稳定优先 + 2C 算力保护）

前端请求 `POST /api/episodes/{id}/resolve` 时上报下文的播放能力。按画质偏好检查容器、视频与音频组合，优先兼容明文 MP4，其次合法流复制到 MP4，再考虑 L3。纯视频无需音轨支持。缺失能力不视为可用，无法输出兼容格式时协商返回 `422`。服务端选定具体媒体变体并返回含不透明 `playback_id` 的同源 `playUrl`。每个标识绑定分集、源变体（编码、容器及上游流标识）、媒体处理级别及输出规格。播放标识与上游直链的缓存时限独立。预解析下一集只做协商。开始播放时，L1 直接加载 `playUrl`，L2/L3 先由客户端调用 `prepareUrl`，等 MP4 或首个 HLS 切片可用后再加载 `playUrl`。

服务默认保留最多 256 个播放计划，每个最多 8 KiB，只保留有界的选档元数据。满载时 `resolve` 返回 `429` 和 `Retry-After`，单个上游元数据超限返回 `502`。准备受理和媒体读取刷新空闲时限。排队或执行任务及媒体读取持有引用，最后一个引用释放后重新计算空闲时间。空闲满 10 分钟回收标识，过期访问返回 `410`。满载时保留已接纳的计划。

1. **Level 1：直通 Range 代理**
   - L1 独立限制正在代理的响应，包括首次播放和 Seek 的 Range 请求。默认同时最多 8 路，无空闲槽位时立即返回 `429` 和 `Retry-After`。上游响应等待、上游读空闲和下游写空闲默认各限 30 秒。有持续传输的流可正常播放整集。超时发生在响应头发送前时返回 `504`，传输中超时则结束该响应。在完成、超时或收到取消信号后释放槽位。
   - 对未加密且音视频组合可原生播放的 MP4 变体流式代理。透传实际的 `200`、`206` 或 `416` 以及对应的 `Content-Length`、`Content-Range` 等响应头，并按同一媒体表示处理 `If-Range`。
   - CDN 直链过期时，按标识绑定的变体重新解析。只有可通过可靠的强校验器或内容摘要确认字节表示一致时，才在新连接上沿用原字节范围。变体变化或一致性无法确认时，已发出响应头的连接结束，后续请求返回 `409` 并重新协商。播放器重新加载媒体后按播放时间 Seek。播放标识过期或服务重启导致标识丢失时，媒体接口返回 `410`，使用同一恢复流程。
2. **Level 2：原编码 MP4 缓存**
   - L2、L3 共用同一输入流程。通过 Go HTTP 客户端和媒体代理把已选变体下载到受限的本地临时文件，FFmpeg 只读取本地输入。根据媒体元数据区分明文与加密输入，并在启动 FFmpeg 前确认支持的输入格式和授权的解密能力。明文直接打开，有授权的 CENC 输入在读取阶段解密。解密不可用或格式不受支持时返回 `422` 和可展示的播放错误，并清理临时文件。
   - L2 仅在音视频流复制到 MP4 后可由浏览器原生播放时使用 `-c copy -movflags +faststart`。成功后原子发布 MP4 缓存，供后续完整请求和 Range 请求使用。
3. **Level 3：按需转码 H.264 HLS**
   - 无兼容直通／流复制变体（含 VVC、不支持的 HEVC 或音轨）或强制降级，且客户端支持目标 HLS 时使用 L3。输入沿用 L2 的校验和授权解密流程，再由本地 FFmpeg 转码。
   - 使用 `libx264 -preset veryfast -crf 23 -pix_fmt yuv420p` 输出 8 位 4:2:0 H.264。用 `-flags +cgop` 设置闭合 GOP 并每约 2 秒强制关键帧（`-force_key_frames "expr:gte(t,n_forced*2)"`），配合 `-hls_time 2 -hls_playlist_type event -hls_flags independent_segments+temp_file`。兼容的 AAC-LC 单声道或立体声音轨可以直通。其他音轨统一转为 48 kHz AAC-LC 立体声（`-c:a aac -profile:a aac_low -ac 2 -ar 48000`），无音轨时保留纯视频。首个完整切片和清单发布后即可播放。成功完成时保留带 `EXT-X-ENDLIST` 的 EVENT 清单供后续点播。生成中的清单使用 `Cache-Control: no-store`。失败时废弃该次输出，清理临时文件并释放配额。已发布的 HLS 输出失效或被淘汰时，旧地址返回 `410` 并重新协商。
   - 冷启动包含排队、整集下载及首片生成，并受网络和 CPU 影响。首帧耗时以目标 VPS 的实测为准。
4. **媒体任务准入与磁盘预算**
   - L2/L3 的准备请求按源变体和输出规格合并，再进入有界队列。同一 `playback_id` 反复请求准备时只查询或加入当前任务，首次成功准入时绑定该次输出。默认最多 2 个执行中任务和 4 个排队任务。执行名额覆盖下载至发布或失败清理的全过程，其中转码最多 2 路且不超过 Phase 0 实测通过的并发度。满队列返回 `429` 和 `Retry-After`。下载和处理分别受超时限制，结束时统一释放配额与清理临时文件。封面写盘也占用共享缓存预算。
   - 下载前预留输入和输出空间。单集输入默认最多 64 MiB，声明长度超限时直接拒绝，下载中发现实际读取字节数超限则中止。临时输入文件共享 256 MiB 预算。处理中输出（含未发布文件）、已发布文件和临时输入均计入 4 GiB 总额，任务预留随发布转为已用空间。FFmpeg 写盘期间核算输出增长，超出任务预留额即终止并清理。以独立限额文件系统或项目配额提供缓存硬上限，并为 SQLite 所在文件系统保留可用空间。无法预留时先淘汰可删除项，仍不足则返回 `503`。
   - MP4、封面、HLS 切片及清单都在同一缓存卷内先写临时文件，再原子发布。读取中和生成中的文件或 HLS 目录受任务或读取引用保护。活跃 HLS 播放还通过近期请求更新目录闲置时间，保护相邻切片请求之间的间隔。按 `mtime` 淘汰闲置条目，读命中时主动更新访问标记，兼容 `noatime`。定期回收超时且没有任务引用的孤儿文件。

### 4. 零账号设备识别

- **同源初始化。** 客户端在首次读取历史或收藏前调用 `POST /api/device`，并在同一页面等待初始化完成后再发设备请求。服务端为新设备生成随机 `device_id`。初始化和设备状态写请求将浏览器的 `Origin` 与唯一比对基准 `PUBLIC_ORIGIN` 按协议、主机和有效端口比较。缺失、`null`、格式不合法或来源不符时返回 `403`。
- **生产 Cookie。** HTTPS 部署签发长效 `__Host-hgweb_device`，属性为 `Secure; HttpOnly; SameSite=Lax; Path=/`，省略 `Domain`。浏览器同源发送 Cookie，服务端验证签名与有效期后读取设备标识。
- **本地 HTTP 联调。** 手机通过局域网 IP 访问 HTTP 时使用显式开发开关 `DEV_INSECURE_COOKIE=true`，默认关闭。关闭时仅接受 HTTPS 来源。开启时仅接受 `localhost`、环回或私网 IP 的 HTTP 来源，签发 `hgweb_device`，使用 `HttpOnly; SameSite=Lax; Path=/` 且省略 `Domain`。两种模式各自只读取对应名称的 Cookie。若浏览器通过 Vite 开发服务器访问，令 Vite 同源代理 `/api`，并将 `PUBLIC_ORIGIN` 设成浏览器实际访问的 Vite 地址和端口。PWA 验收使用 HTTPS。
- **设备标识丢失。** 历史或收藏接口收到缺失、过期或无效的 Cookie 时返回 `401`。客户端重新初始化并读取新设备状态。服务端用 `created: true` 表示签发了新标识，前端据此清理旧的本地设备状态并显示“此浏览器暂无记录”。旧设备数据仍按原标识保存。签发密钥保存在持久化数据目录，服务重启或备份恢复后继续验证已有 Cookie。
- **历史写入顺序。** 实际选择分集并开始播放时，客户端调用 `POST /api/history/session`。服务端在同一事务中按设备和剧目比对 `previousSessionId`，匹配后签发新会话并绑定分集，序号从 0 开始。冲突返回 `409` 和 `currentSessionId`，只有当前选中的分集可以据此重试。激活保留原续播记录，新设备剧目的占位行在首次上报前对历史列表隐藏。预解析不激活会话，同一分集的地址恢复沿用原会话。
- **进度拒绝旧写入。** 上报携带 `sessionId` 和从 1 递增的正整数 `sequence`。多标签页以最后一次成功激活为准。服务端只更新会话、分集均匹配且序号大于已接收值的行，并返回 `applied: true`。相同或更小序号返回 `applied: false`，旧会话或已删除的记录返回 `409`，客户端停止该会话上报。删除历史后，迟到上报不得创建记录。序号表示上报顺序，用户主动后拖可以正常保存较早秒数。

### 5. SQLite (WAL) 数据模型（3 张业务表 + 单行元数据表 + FTS5）

以 SQLite 3.51.3 为候选基线，使用发布构建实测后锁定 Go 驱动、依赖及内核版本，记录 `sqlite_version()` 与 `sqlite_source_id()`。启用 WAL，每个连接初始化并验证 `PRAGMA trusted_schema=OFF`、`PRAGMA busy_timeout=5000` 和 `PRAGMA synchronous=NORMAL`。仅在首次初始化时执行版本 1 迁移，应用在同一连接上为下方 INSERT 绑定新密钥的 32 字节 SHA-256 摘要 `:device_key_sha256`。已有库必须先通过密钥配对检查，版本 1 跳过迁移。

每次启动在事务内向 `series_cache` 插入随机唯一 ID 和标题，通过 `series_fts MATCH ?` 核对同一 rowid，回滚后检查两表无残留。建表成功但写入、检索或回滚失败时拒绝就绪，并记录版本和错误步骤，禁止自动放宽连接设置。

```sql
BEGIN IMMEDIATE;

-- 单行元数据，仅保存密钥摘要，原始密钥保存在独立文件
CREATE TABLE app_meta (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  device_key_sha256 BLOB NOT NULL
    CHECK (typeof(device_key_sha256) = 'blob' AND length(device_key_sha256) = 32)
);
INSERT INTO app_meta(singleton, device_key_sha256) VALUES (1, :device_key_sha256);

-- 1. 本地沉淀剧库（供搜索补全、封面缓存与历史复用）
CREATE TABLE series_cache (
  id INTEGER PRIMARY KEY,
  series_id TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  cover_url TEXT,
  intro TEXT,
  tags TEXT,
  episode_count INTEGER,
  updated_at INTEGER
);

-- FTS5 中文三元组索引，使用稳定的剧库整数主键
CREATE VIRTUAL TABLE series_fts USING fts5(
  series_id UNINDEXED,
  title,
  intro,
  tags,
  tokenize='trigram'
);

CREATE TRIGGER series_cache_fts_insert AFTER INSERT ON series_cache BEGIN
  INSERT INTO series_fts(rowid, series_id, title, intro, tags)
    VALUES (new.id, new.series_id, new.title, new.intro, new.tags);
END;

CREATE TRIGGER series_cache_fts_update AFTER UPDATE ON series_cache BEGIN
  DELETE FROM series_fts WHERE rowid = old.id;
  INSERT INTO series_fts(rowid, series_id, title, intro, tags)
    VALUES (new.id, new.series_id, new.title, new.intro, new.tags);
END;

CREATE TRIGGER series_cache_fts_delete AFTER DELETE ON series_cache BEGIN
  DELETE FROM series_fts WHERE rowid = old.id;
END;

-- 2. 设备观看历史（每 5 秒节流上报，打开即续播）
CREATE TABLE watch_history (
  device_id TEXT NOT NULL,
  series_id TEXT NOT NULL,
  series_title TEXT,
  cover_url TEXT,
  episode_id TEXT,
  episode_no INTEGER,
  position_sec REAL,
  duration_sec REAL,
  updated_at INTEGER,
  active_session_id TEXT,
  active_episode_id TEXT,
  last_progress_seq INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (device_id, series_id)
);
CREATE INDEX idx_history_device_time ON watch_history(device_id, updated_at DESC);

-- 3. 设备收藏/追更
CREATE TABLE favorites (
  device_id TEXT NOT NULL,
  series_id TEXT NOT NULL,
  series_title TEXT,
  cover_url TEXT,
  latest_episode_no INTEGER,
  created_at INTEGER,
  PRIMARY KEY (device_id, series_id)
);
CREATE INDEX idx_fav_device_time ON favorites(device_id, created_at DESC);

PRAGMA user_version=1;
COMMIT;
```

剧库存储使用 `INSERT ... ON CONFLICT(series_id) DO UPDATE` 更新已有记录。全文查询使用 `series_fts`，1–2 字短词继续查 `series_cache`。

### 6. 统一 REST API 契约清单

业务 JSON 成功响应使用 `{ "data": ... }`，错误使用标准 HTTP 状态码和 `{ "error": "message" }`。历史和收藏接口使用服务器签发的同源设备 Cookie，设备相关响应添加 `Cache-Control: no-store`。

| 方法与路径 | 用途 | 核心入参 / 出参说明 |
| :--- | :--- | :--- |
| `GET /health` | 存活检查 | 返回 `200 {"status":"ok"}` |
| `GET /api/catalog` | 首页榜单与分类 | Query: `tab`, `cursor?`。返回 `{ items, nextCursor }`，封面使用 `/api/img?u=...` |
| `GET /api/search` | 混合中文搜剧 | Query: `q`, `cursor?`。返回 `{ items, nextCursor }`，按 `series_id` 跨页去重 |
| `GET /api/series/{id}` | 剧集详情与分集列表 | 返回剧集元数据、全部 `episodes[]`（含 `episode_id`, `episode_no`, `title`, `duration`） |
| `POST /api/episodes/{id}/resolve` | 播放能力协商与选档 | 请求 `{ supportHevc, preferredQuality, forceTranscode, capabilities }`，返回 `{ mode: "mp4"\|"hls", playUrl, prepareUrl, quality, qualities[], videoCodec, audioCodec, duration }`。L1 的 `prepareUrl` 为 `null` |
| `POST /api/playback/{playback_id}/prepare` | L2/L3 启动、加入或查询同一任务 | `202 { state: "pending" }` 表示等待下载或生成，响应含 `Retry-After`。`200 { state: "ready" }` 表示 MP4 或首个 HLS 切片和清单已可读取 |
| `GET /api/stream/{playback_id}` | L1 代理 / L2 MP4 流 | 返回 `video/mp4`，支持 Range 和 `If-Range`。变体失配或 L2 尚未就绪返回 `409`，播放标识或已发布产物失效返回 `410` |
| `GET /api/hls/{playback_id}/{file}` | L3 转码 HLS 清单与切片 | 从同一次输出返回 `index.m3u8` 或 `seg_*.ts`。首片尚未就绪返回 `409`，输出或播放标识失效返回 `410` |
| `GET /api/img` | 防裂图封面白名单反代 | Query: `u` → 仅允许红果官方图片域名，成功返回图片和 7 天强缓存，封面队列满返回 `429` 和 `Retry-After` |
| `POST /api/device` | 初始化当前设备 | 已有有效 Cookie 时返回 `{ created: false }`，否则签发 Cookie 并返回 `{ created: true }` |
| `GET /api/history` | 获取本设备观看历史 | 按 `updated_at DESC` 返回已上报的记录，支持 `limit` |
| `POST /api/history/session` | 为实际播放激活历史会话 | 请求 `{ seriesId, episodeId, previousSessionId }`，首次使用 `null`。成功返回 `{ sessionId }`，冲突返回 `409 { error, currentSessionId }` |
| `POST /api/history` | 上报播放进度（5s 节流） | 请求 `{ seriesId, seriesTitle, coverUrl, episodeId, episodeNo, positionSec, durationSec, sessionId, sequence }`。成功返回 `{ applied }`，旧会话返回 `409` |
| `DELETE /api/history/{series_id}` | 删除单条历史记录 | 按 `(device_id, series_id)` 删除 |
| `GET /api/favorites` | 获取本设备收藏列表 | 按 `created_at DESC` 返回收藏剧集 |
| `POST /api/favorites` | 添加/更新收藏 | Body: `{ seriesId, seriesTitle, coverUrl, latestEpisodeNo }` |
| `DELETE /api/favorites/{series_id}` | 取消收藏 | 按 `(device_id, series_id)` 删除 |

`capabilities` 包含按编码组合探测的 `mp4Types[]`（含 codecs 的 MIME 类型）及目标 H.264/AAC-LC 输出的 `nativeHls`、`hlsJs` 布尔标记。`supportHevc=false` 时排除 HEVC 直出。纯视频的 `audioCodec` 为 `null`。

协商与准备响应使用 `Cache-Control: no-store`。成功示例省略外层 `data`。客户端按 `Retry-After`（秒）轮询原 `prepareUrl`。准入满载返回可重试的 `429`，不绑定任务。命中可用产物时直接返回 `ready`，新任务从 `pending` 到 `ready` 或 `failed`。空间不足、处理失败或超时返回 `503`，输入不支持返回 `422`，均返回 `{ error, state: "failed", code }`。同一有效标识重复查询重放失败，不重新入队。手动重试重新协商。已就绪后生成失败、产物或计划失效返回 `410`。媒体 GET 只直通或读取已准备产物，L1 满载返回 `429` 和 `Retry-After`。

### 7. 跨端响应式 PWA 前端（影院点播风 + 手机全屏连播）

- **技术栈**：React 19 + TypeScript + Vite + Tailwind CSS + `vite-plugin-pwa`。
- **Service Worker** 仅预缓存构建清单内的同源静态资源，升级清理本应用旧版本预缓存。`/api/`、`/health`、非 GET 和 Range 请求绕过缓存及导航回退，封面 HTTP 缓存仍按服务端响应头处理。
- **播放器核心防坑机制**：
  1. **手动选集和自动连播共用换集流程。** 用户在播放或暂停时选集立即开始切换。当前分集自然结束时，`ended` 用同一流程自动切到下一集。手动切换开始后屏蔽原分集的 `ended`。全剧复用同一个 `<video>` 节点，只有最近一次选集请求可以更新播放源。浏览器拦截 `play()` 时显示继续播放按钮。
  2. **HEVC 假支持自动降级**：触发解码错误或播 5 秒仍 `videoWidth === 0`（有声黑屏），自动请求 `forceTranscode=true` 切至 H.264 并在本地记住该设备避开 HEVC；
  3. **准备、错误与续播。** 每轮协商和准备共用 120 秒自动等待期限，包含在途请求及 `202/429` 的 `Retry-After` 等待。到期或遇 `422/503` 停止并提供手动重试。切集、取消或离页时终止本页请求与定时器，忽略旧响应，共享任务继续。地址失效（含 `410`）或原生媒体错误共用一次自动重新协商机会。
     - 原生 HLS 与 hls.js 均按点播处理 EVENT，无历史从第 0 秒开始。续播等保存位置进入 `seekable` 再定位，确认 `seeked` 或已处于目标后才播放和上报。
     - 加载就绪清单后独立计时，每等 30 秒仍不可定位时提供继续等待和取消。继续等待复用同一计划、清单和任务，再等 30 秒。定位失败可手动重试，等待、取消及失败均保留原进度。
  4. **提前 15 秒预解析下一集。** 播到倒数 15 秒时先取得下一集的播放计划，实际切集时再调用准备接口或加载直通地址。
- **布局与系统能力**：
  - 首页：搜索栏 + “继续观看”横条 + 榜单/分类瀑布流；
  - 手机播放页：全屏竖播、双击暂停、长按 2x 倍速、底部抽屉选集；
  - PC / 平板播放页：居中竖屏影院 + 右侧常驻选集与简介 + 键盘快捷键；
  - 原生集成 **Media Session API**（锁屏/耳机切集）、**Screen Wake Lock**（防息屏）、**`x-webkit-airplay="allow"`**（AirPlay 一键投屏）与 **PWA 添加到主屏幕**，均以实测平台支持为准。

---

## 四、美国 2C4G 1G CN2 VPS 部署规范

### 1. 部署方式与内存/存储配额（严防 4G OOM）

支持 **Docker Compose（推荐，内置 FFmpeg + 安全隔离）** 或 **单二进制 + systemd（宿主机安装 `ffmpeg`）** 直接部署在 VPS 上。宿主机仅暴露 `127.0.0.1:8080` 供你自配的反代转发。

| 组件 / 挂载 | 限额 / 配置 | 说明 |
| :--- | :--- | :--- |
| **`hgweb` Docker 模式** | 容器内 `0.0.0.0:8080`，宿主机映射 `127.0.0.1:8080:8080`，`mem_limit: 2g` | 以 `10001:10001` 运行。设置 `read_only: true`，仅 `/app/data`、`/app/cache`、`/tmp` 可写 |
| **`hgweb` 裸机 systemd 模式** | `LISTEN_ADDR=127.0.0.1:8080` | 直接绑定宿主机回环地址，零容器开销 |
| **`/tmp` (`tmpfs`)** | `size=128m` | 严控上限防吃光内存；**视频与封面缓存全部走磁盘卷 `/app/cache`** |
| **`./hgweb-data` → `/app/data`** | 持久化目录 | 保存 `hgweb.db`、SQLite WAL 辅助文件和设备 Cookie 签发密钥 |
| **`./hgweb-cache` → `/app/cache`** | 限额缓存卷 | 为 `media/`、`img/`、`tmp/` 设置 **4 GiB** 硬上限，保护数据目录所在文件系统的剩余空间 |
| **`openhongguo-signer`** | `mem_limit: 768m` | 可选 profile，默认不启；启用时加 `JAVA_OPTS=-Xms128m -Xmx512m` |
| **宿主机 Swap** | 建议开 **2GB Swap** | 防止瞬时峰值触发 OOM Killer |

**数据目录准备与启动检查。** Docker 首次部署前执行 `sudo install -d -m 0750 -o 10001 -g 10001 ./hgweb-data`，使宿主机目录归容器的运行 UID/GID 所有。Compose 对数据目录使用长格式 bind mount 和 `bind.create_host_path: false`。已存在或恢复的库和密钥按实际运行身份校验文件权限。systemd 使用它的服务用户检查同样的权限。启动时检查数据库与密钥配对，再确认 `DATA_DIR` 可写、WAL 写入及索引回滚探针正常。检查失败时记录具体路径和错误并退出，在通过前服务不对外就绪。

| 数据目录状态 | 启动行为 |
| --- | --- |
| 全新空目录 | 安全生成 32 字节随机密钥，独占创建仅服务用户可读写的文件，迁移时保存摘要 |
| 库和密钥均存在 | 先只读检查密钥长度、权限及与 `app_meta` 的指纹匹配，再正常启动 |
| 有库但密钥丢失、损坏或错配 | 拒绝启动，保留原文件，提示恢复同代备份 |
| 仅剩密钥或存在初始化中断残留 | 拒绝自动初始化，保留现场，恢复匹配备份；确认需要新实例时另用空目录 |

**缓存卷准备。** 在启动 Compose 或 systemd 前挂载有 4 GiB 上限的缓存文件系统，或配置等效的文件系统项目配额。部署验收需验证限额实际生效。应用每次准入根据预留空间检查缓存卷，以及数据卷预计剩余空间。Docker 与裸机使用相同的预算规则。

**单分区 ext4 VPS 示例。** 支持 loop 设备且有挂载权限时，可用 4 GiB ext4 镜像单独承载缓存。镜像位于根盘目录，挂载点为空目录。使用 `fallocate` 预分配根盘空间，初始化时用 `nodiscard` 保留预分配。开始前确认根盘足以容纳镜像，并满足数据目录的剩余空间要求。

```sh
sudo sh -eu <<'SH'
image=/var/lib/hgweb/cache.ext4
cache_mount=/srv/hgweb-cache
mkdir -p /var/lib/hgweb "$cache_mount"
test -z "$(ls -A "$cache_mount")"
(umask 077; set -C; : > "$image")
fallocate -l 4G "$image"
mkfs.ext4 -F -m 0 -E nodiscard "$image"
mount -t ext4 -o loop,nodiscard "$image" "$cache_mount"
findmnt --mountpoint "$cache_mount"
df -h "$cache_mount"
SH
```

需要开机挂载时，将 `/var/lib/hgweb/cache.ext4 /srv/hgweb-cache ext4 loop,nodiscard 0 0` 加入 `/etc/fstab`。若宿主机定期运行 `fstrim`，排除此挂载点以保留镜像的预分配空间。将挂载后的根目录授权给运行 hgweb 的 UID/GID。Compose 将该挂载点映射到 `/app/cache`，systemd 将其用作 `CACHE_DIR`。两种方式均在启动前通过 `findmnt --mountpoint` 确认它是预期的独立挂载点，挂载缺失时停止启动。镜像包含 ext4 元数据，`df -h` 显示的可用空间会小于 4 GiB，准入须同时遵守配置预算和文件系统的实际剩余空间。

**WAL 在线备份与恢复。** 在备份运行环境安装 `sqlite3`，将备份放在缓存卷之外。开始前校验目标盘能容纳新一代完整备份，共用数据盘时同时保留 `DATA_DISK_MIN_FREE_MB` 余量。将 `.backup` 生成的一致快照和当批设备签发密钥写到受限的临时目录，执行 `PRAGMA integrity_check` 并核对快照中的密钥指纹后原子发布整代。默认保留 3 代完整备份，只在新一代成功发布后轮转。空间不足、写入失败、指纹不匹配或完整性检查失败时告警，清理本次临时目录并保留最近一代可恢复备份。恢复前停止服务，在干净的数据目录还原同一代快照和密钥，再校验历史、收藏及现有 Cookie。

### 2. 自配反向代理的 3 条关键配置

Nginx、Caddy、OpenResty 或面板反代均转发到 `http://127.0.0.1:8080`。

1. **流式路由。** 对 `/api/stream/` 和 `/api/hls/` 关闭代理缓冲。Nginx 配置 `proxy_buffering off; proxy_request_buffering off;`，Caddy 配置 `flush_interval -1`。读超时可设为 `300s`。
2. **生产 HTTPS。** 由反代终止 TLS，浏览器通过 HTTPS 访问站点并接收安全设备 Cookie。可按需开启 HTTP/3，或在反代层配置 Basic Auth 或 IP 白名单。
3. **对外来源与请求头。** `PUBLIC_ORIGIN` 填浏览器访问的 HTTPS 来源，使用非默认端口时一并填写。保留外部 `Host`（含端口）和浏览器的原始 `Origin`，由终止 TLS 的反代设置 `X-Forwarded-Proto` 并覆盖客户端传入值。Nginx/OpenResty 在对应转发块使用 `proxy_set_header Host $http_host;` 和 `proxy_set_header X-Forwarded-Proto $scheme;`。Caddy 代理至上述 HTTP 上游时默认保留 `Host` 并设置 `X-Forwarded-Proto`。应用的来源校验采用固定 `PUBLIC_ORIGIN` 模式。

### 3. 极简环境变量（`.env.example`）

```env
# 监听与数据路径
# Docker 模式：容器内固定 0.0.0.0:8080（由 compose 映射宿主机 127.0.0.1:8080:8080）
# 裸机模式使用 127.0.0.1:8080，目录按实际部署路径填写
LISTEN_ADDR=0.0.0.0:8080
DATA_DIR=/app/data
CACHE_DIR=/app/cache

# serve 必填，也是同源校验的唯一基准。填写协议、主机及非默认端口
PUBLIC_ORIGIN=https://hgweb.example.com
# 仅本地 HTTP 可显式启用，PUBLIC_ORIGIN 仍须匹配
DEV_INSECURE_COOKIE=false

# API 和媒体代理可选，支持 socks5:// 或 http://
OHG_API_PROXY=
OHG_MEDIA_PROXY=
# 启动时读取。Compose 更新后重建 hgweb，systemd 更新后重启
OHG_SIGNER_URL=

# 2C4G 算力与缓存限额（均有默认值）
# 缓存按 MiB 计，播放元数据包含在上游缓存总额中
UPSTREAM_CACHE_MAX_MB=64
UPSTREAM_CACHE_MAX_ENTRIES=2048
PLAYBACK_METADATA_MAX_MB=16
MAX_UPSTREAM_REQUESTS=8
SERIES_WRITE_QUEUE=256
MAX_DIRECT_STREAMS=8
DIRECT_STREAM_IDLE_TIMEOUT=30s
MAX_MEDIA_JOBS=2
MAX_MEDIA_QUEUE=4
# 本机型 1080p 双路低于实时速度，实测记录见 phase0-results.md
MAX_TRANSCODE_JOBS=1
MAX_IMAGE_FETCHES=6
MAX_IMAGE_QUEUE=24
# 游标和播放计划的状态上限
MAX_CATALOG_SESSIONS=128
CATALOG_SESSION_MAX_KIB=128
MAX_PLAYBACK_PLANS=256
PLAYBACK_PLAN_MAX_KIB=8
PLAYBACK_PLAN_IDLE_TIMEOUT=10m
# 以下空间数值使用 MiB。最后一项是数据文件系统最小预留空间
MEDIA_MAX_INPUT_MB=64
CACHE_TMP_INPUT_MAX_MB=256
CACHE_MAX_MB=4096
DATA_DISK_MIN_FREE_MB=2048
# 定时备份保留的完整代数
BACKUP_KEEP_GENERATIONS=3
```

### 4. 运行观测

Go 服务每分钟输出一条脱敏 JSON 汇总，包含直通并发、媒体执行与排队数、内存和磁盘缓存用量、剧库积压及跳过数、上游成功数与总数、成功率、耗时、SQLite 写入失败数。按转码任务记录速度、耗时与失败原因并统计失败数。备份脚本记录时间、结果及最近成功时间。禁止记录 Cookie、密钥、授权凭据和带签名 URL。首版不增加独立监控服务。

---

## 五、精简工程目录结构

```text
hgweb/
├── cmd/hgweb/main.go              # 唯一入口：hgweb serve / hgweb check，导入 web 资源包
├── internal/
│   ├── config/                    # 环境变量加载
│   ├── store/                     # SQLite (WAL)、3 张业务表、app_meta、FTS5 trigram 中文检索
│   ├── hongguo/                   # openhongguo SDK 薄封装、singleflight、内存缓存、代理分流
│   ├── media/
│   │   ├── router.go              # 能力协商、播放标识、三级策略路由
│   │   ├── proxy.go               # L1 HTTP Range 直通、并发限制与空闲超时
│   │   ├── input.go               # L2/L3 共用的限额下载、输入识别及授权校验
│   │   ├── decrypt.go             # L2 FFmpeg -c copy 零重编码解密 + faststart 缓存
│   │   ├── transcoder.go          # L3 H.264 EVENT HLS 转码与清单发布
│   │   ├── imgproxy.go            # 封面白名单、同 URL 去重、有限拉取并发
│   │   └── cache.go               # 磁盘预算、活跃引用与缓存回收
│   └── api/                       # HTTP 路由、准备接口与 /health
├── web/                           # React 19 + Vite + Tailwind + PWA 前端
│   ├── assets.go                  # Go 资源包，声明 //go:embed dist
│   ├── dist/                      # 前端构建产物，Go 发布构建前生成
│   └── src/
│       ├── api/                   # API 客户端与同源设备初始化
│       ├── components/Player/     # 单 video 复用、黑屏降级、过期续播、预热连播、Media Session / AirPlay
│       └── pages/                 # 首页 / 搜索 / 播放页 / 历史收藏
├── docs/
│   └── implementation-plan.md     # 本实施方案文档
├── Dockerfile                     # 多阶段构建（生成 dist → Go 编译 → Alpine + FFmpeg，UID/GID 10001）
├── docker-compose.yaml            # hgweb (绑定 127.0.0.1:8080) + 可选 signer profile
└── .env.example                   # 环境变量模板
```

本地、CI 和 Docker 使用同一发布顺序。先按锁文件安装前端依赖并运行 Vite 构建生成 `web/dist`，再编译 `./cmd/hgweb`。Docker 的 Go 构建阶段将 Node 阶段的产物复制到 Go 包下的 `web/dist`。发布二进制从其内嵌资源提供页面、静态文件和 PWA 资源。

---

## 六、分阶段实施路线

### Phase 0：可行性实测

初始化 Go 模块，固定 SDK 与 FFmpeg 版本，先实现可交叉编译到 `linux/amd64` 的 `hgweb check`。在目标 VPS 上分别检查 API 与 CDN 连通性、内置及外置签名可用性。用授权样本记录媒体容器、加密方式和 H.264、HEVC、VVC 分布。

**验收**

- 用准备投入使用的配置在目标 VPS 上验证 20 个不同的授权分集。单端连续解析 10 集，另外两端并发、各连续解析 5 集。每次最多用 15 秒取得有效播放模型并从选定 CDN 变体读到有效媒体数据。至少 19 次成功才通过上游检查。分别记录两组的成功率、耗时及空结果、超时和 CDN 错误数量。未达门槛时保留结果并暂缓 Phase 1。
- 在计划部署的 FFmpeg 环境中验证密文输入的 L2 原编码 MP4 与 L3 H.264 HLS，以及明文输入的 L3。至少覆盖加密 HEVC、明文和不可解密失败样本，并包含 10 位 HEVC、需转换的非兼容音轨和目标范围内的 VVC 样本。用 `ffprobe` 核对 L3 输出为 H.264 8 位 `yuv420p` 和预期的 AAC-LC 音轨，再验证实际有画面、有声音。不可解密的样本应在诊断报告中分类。
- 交付独立脚本，在目标 VPS 用固定版本 FFmpeg 和已授权本地样本测量单路、双路转码。计时从 FFmpeg 启动到首个完整 HLS 切片和引用它的清单均可读，记录样本、参数、耗时、CPU 和内存峰值。用 `ffprobe` 检查关键帧和约 2 秒切片，允许帧级偏差及较短末片。用超过 90 秒的样本另测首片至覆盖第 90 秒的完整切片及清单可读的时间差、整集耗时及倍速。时间差超过 30 秒时记录慢续播并评估按目标时间附近转码的成本。据此确定 Phase 1 的同口径转码回归阈值。应用冷启动和缓存命中由 Phase 1 单独测量。

**进入 Phase 1 的条件**：按[上游可行性规范](../openspec/changes/implement-hgweb/specs/upstream-readiness/spec.md)逐项提交上游、兼容性和资源基线的通过证据。拟投产并发下每路整集速度至少 1 倍，无超时或内存耗尽，在 2 GiB 应用预算内为 Go 及其他开销留出明确余量。双路不达标时降到单路复测或调整输出后复测。任一项缺失或未通过，暂停进入 Phase 1。

### Phase 1：核心后端与三级媒体网关

先实现 SQLite 迁移与 FTS 同步，再接入 SDK 薄封装、榜单和混合搜索续页、同源设备接口。实现播放标识及 L2/L3 共用的输入和任务准入，接着接入媒体准备接口、带并发保护的 Range 代理、MP4 缓存、HLS 输出和缓存回收。预解析路径只生成播放计划。

**验收**

- 用发布版本选定的 SQLite 驱动从空库执行版本 1 迁移，确认 WAL、`user_version`、三张业务表、`app_meta`、FTS5 和触发器可用。重启验证已完成的迁移会跳过。新增、UPSERT 改名和删除剧目后查询 FTS，确认旧标题和删除项不再命中，短词仍由 `LIKE` 返回。覆盖 `trusted_schema=OFF` 下探针成功、失败、回滚和重启，以及 `%`、`_`、`!`、`花-开`、引号和 FTS 保留词的字面量匹配。
- 高基数查询下核对 64 MiB、2,048 条和 16 MiB 子预算、LRU、同键合并及第 9 路 API 限流。阻塞后台写入验证 256 条上限、合并、跳过计数及补写，确保历史和收藏不丢失。
- 用测试上游和本地候选覆盖至少两页重叠结果。确认跨页无重复和遗漏，同一续页游标重试得到相同结果，首页结束后的本地新入库记录不改变本次查询的候选顺序。验证上游先耗尽时仍能读取剩余本地项，并覆盖最终 `nextCursor=null`、错误查询和过期游标。超过会话容量时，新会话收到 `429` 且旧页仍可重放；单会话超限时返回 `422`。
- 用同一设备同一剧目模拟快速切集和乱序上报。验证新会话激活时旧激活及上报被拒绝，重复序号不更新，主动向后拖拽仍可保存较早秒数，删除后的迟到上报不会重建历史。
- 验证音频不兼容、纯视频、容器重封装、无 HLS 能力及强制降级。同一分集和清晰度提供不同编码时，协商得到的播放地址分别返回选中的变体。以测试上游模拟直链过期，验证同一表示的 Range 可接续。变体变更或缺少可靠校验时要求重新协商，响应保留正确的 `200`、`206`、`416` 和范围头。HLS 清单和切片始终对应同一次输出。验证计划满载时新协商返回 `429`，已接纳的在播计划持续服务，未使用的计划按空闲时限回收。
- 同时发起 L1 播放和 Seek 请求，确认只有 8 路进入上游，第 9 路返回 `429` 和 `Retry-After`。模拟上游响应头超时、传输中断流和下游停止读取，确认槽位可恢复，持续传输的长流保持正常。
- 并发请求相同任务时只下载和处理一次。不同任务达到 2 个执行、4 个排队后，新任务返回 `429` 和 `Retry-After`。覆盖未知长度超限、下载超时、进程失败和空间不足（`503`），确认临时文件与预留得到回收，磁盘限额生效，活跃 HLS 切片仍可读取，SQLite 持续可写。
- 并发请求 30 张未缓存的不同封面并混入重复 URL。验证同 URL 在进行中只拉取一次，封面上游并发最多 6 路。继续增加负载直到封面队列满，核对 `429` 和 `Retry-After`，并确认封面请求和视频共用磁盘预算。
- 用 Phase 0 样本回归加密 HEVC 强制降级、8 位输出、音频回退、明文和错误处理。验证准备接口在产物发布前返回 `202`，发布后返回 `200`，重复请求复用任务。核对 `422/503` 失败重放不入队、`429` 可重试及就绪后中断返回 `410`。验证 HLS 清单只引用已发布的切片，完成后带 `EXT-X-ENDLIST`。按 Phase 0 相同输入和计时口径回归转码，另建立应用冷启动与缓存命中从 `prepare` 请求到就绪的基线。检查预解析下一集时没有产生媒体下载或 FFmpeg 任务。

### Phase 2：跨端 PWA 前端与全设备体验

构建 React、Vite、Tailwind 和 PWA 前端，由 `web/assets.go` 嵌入 `dist`。接入榜单和搜索续页、设备初始化、历史与收藏。播放器使用可读取错误的准备接口，接入选档、降级、重新协商、续播、手动选集、自动连播和下一集预解析。完成手机与桌面布局、Media Session、Wake Lock 和 AirPlay 的设备验证。

**验收**

- 在干净检出中按前端构建、Go 编译的顺序生成发布二进制。将二进制移到没有 `web/dist` 的目录启动，验证首页、静态资源、PWA manifest 和 Service Worker 均可访问。升级、断网、切换设备时检查 Cache Storage 只含当前静态资源，API、媒体和 Range 不命中预缓存或导航回退。
- 在 HTTPS 下使用 Safari 验证首次初始化的 Cookie 属性、同一浏览器重开页面后读取历史、清除脚本存储后仍能凭 Cookie 读取历史，以及删除 Cookie 后获得新标识并显示空状态。核对新标识不会读取旧设备的历史或收藏。
- 用桌面浏览器和手机局域网 HTTP 验证显式开启开发模式后可初始化设备并读写历史和收藏。确认两种 Cookie 名称及属性各自符合配置，关闭开发开关时拒绝 HTTP 来源配置，生产 HTTPS 使用安全 Cookie。
- 使用桌面 Chrome、Safari 和一台手机浏览器覆盖 MP4/HLS 播放与拖拽、HEVC 降级输出的画面和音频、失效后按秒数续播和预解析后切集。用准备接口的 `202`、`429`、`503`、`422` 验证等待与错误界面。用 Safari 原生媒体错误验证一次重新协商和失败后的手动重试入口。
- 清空该集 HLS 缓存后从已保存的第 90 秒续播。确认仅首片就绪时显示等待，目标进入 `seekable` 并完成定位后才播放和上报。模拟 30 秒内目标仍不可定位，继续等待原任务后成功定位，并覆盖取消及定位失败保留原进度。验证原生和 hls.js 加入生成中清单时无历史从头播放；模拟准备超过 120 秒、失败终态、切集和离页，确认旧轮询停止。
- 在播放中和暂停时手动选集，再验证 `ended` 自动连播和快速连续选集。确认三种操作复用原 `<video>` 节点，晚到的旧响应或原分集的结束事件都不会覆盖最近的选集。

### Phase 3：VPS 部署、反代与恢复

交付多阶段 Docker 构建、Compose、`linux/amd64` 单二进制和 systemd 部署说明。配置宿主机回环端口、数据目录初始化与启动检查、缓存卷硬限额、签名启动选项、WAL 在线备份任务及恢复步骤，并提供 Nginx / Caddy 流式反代示例。

**验收**

- 从没有数据目录的宿主机开始部署。确认按文档初始化后非 root 容器能创建 SQLite、WAL 和设备签发密钥。分别模拟目录缺失、目录或数据库权限错误，确认启动失败且错误明确。用 systemd 服务用户覆盖相同的读写检查。
- 分别验证 Compose 和 systemd 启动。在 Nginx 和 Caddy 的 HTTPS 入口验证设备初始化、历史和收藏写入，检查传入后端的 `Host` 和 `X-Forwarded-Proto`，并覆盖带非默认端口的对外来源。错误或缺失的 `Origin` 返回 `403`，变更转发头不影响校验结果。
- 在单分区 Linux 测试机用 `findmnt` 和 `df -h` 确认 loopback 缓存卷与根盘是不同文件系统，覆盖挂载缺失时拒绝启动及重启后的开机挂载。按 Phase 0 通过的并发度在目标 VPS 规格联合压测转码、直通、搜索、封面和剧库写入，确认总内存峰值符合 2 GiB 预算，达到缓存硬限额时按契约回退且数据库仍可写。核对日志脱敏、各项指标、SQLite 失败与最近备份结果。
- 在两种部署中验证已有库缺密钥、截断密钥、同长度错配密钥、仅剩密钥和初始化中断均拒绝就绪且保留原文件。备份配对失败不得发布。
- 让一笔已提交的历史或收藏更新保留在 WAL 中，运行在线备份，再向干净实例恢复快照和设备签发密钥。通过 `PRAGMA integrity_check`，确认该更新存在，且原 Cookie 仍能读取对应记录。
- 模拟备份空间预检失败和写入中断，验收告警、临时目录清理和上一代可恢复。让下一代备份成功发布，确认仅此时轮转并保留最近 3 代。
- 验证内置签名启动、配置外置 signer 后重建容器或重启服务、外置服务故障时的错误提示，以及清空配置后重启回滚。记录 Compose 与 systemd 各自的操作步骤。
