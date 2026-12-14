## Purpose

为同一浏览器保留独立的观看进度和收藏，通过服务端签发的设备 Cookie 隔离数据，并支持在重新打开浏览器或恢复部署后继续使用。

## ADDED Requirements

### Requirement: 持久化数据初始化

服务 MUST 能从空数据目录初始化版本 1 的剧库、观看历史、收藏及中文索引，使用 SQLite WAL。发布 MUST 锁定驱动及实际内核版本，每个连接设置 `trusted_schema=OFF`、`busy_timeout=5000` 和 `synchronous=NORMAL`。每次启动都须在事务内向真实剧库写入唯一探针、验证触发器生成的 trigram 命中，再回滚并确认无残留。探针或回滚失败拒绝就绪。初始化成功后才能就绪，重启 MUST 保留记录并跳过已应用迁移。更新和删除剧目后，中文索引 MUST 与新状态一致。

#### Scenario: 新库迁移与重新启动

- **WHEN** 从空库启动、保存数据后重新启动
- **THEN** 当前模式为 WAL，已经应用的迁移被跳过，原始记录可读

#### Scenario: 建表成功但触发器无法写入

- **WHEN** 发布驱动可创建 FTS5 表，但在规定的连接设置下插入剧目失败或索引未命中
- **THEN** 服务回滚、报告内核版本和失败步骤并拒绝就绪，不自动放宽连接设置

#### Scenario: 剧名更新和删除

- **WHEN** 更新已索引剧目的标题，随后删除剧目
- **THEN** 旧标题在更新后不再命中，删除后新标题也不再命中

### Requirement: 同源设备初始化与 Cookie 模式

`POST /api/device` MUST 复用有效身份或签发新身份，分别返回 `created: false` 或 `created: true`。生产 Cookie 为 host-only 的 `__Host-hgweb_device`，具备 `Secure; HttpOnly; SameSite=Lax; Path=/`。`DEV_INSECURE_COOKIE` 默认关闭，显式开启时仅接受 localhost、环回或私网 IP 的 HTTP 来源并使用独立的 `hgweb_device`。签发前 MUST 通过[数据库和密钥匹配检查](../deployment-recovery/spec.md)。设备响应 MUST 使用 `Cache-Control: no-store`。

#### Scenario: 同一设备在 HTTPS 下再次打开

- **WHEN** 浏览器发回有效的生产 Cookie
- **THEN** 初始化返回 `created: false`，仍可访问该设备的历史和收藏

#### Scenario: 局域网 HTTP 联调

- **WHEN** 显式打开开发开关并配置匹配的局域网 HTTP 来源
- **THEN** 服务使用开发 Cookie，设备初始化和读写可用

### Requirement: 设备写入的来源校验

设备初始化、历史会话激活和状态写入 MUST 将浏览器 `Origin` 与 `PUBLIC_ORIGIN` 按协议、主机、有效端口校验。缺失、`null`、格式错误或不匹配时返回 `403`。判定基准仅由启动配置提供。

#### Scenario: HTTPS 反代转发到内部 HTTP

- **WHEN** 浏览器从配置的 HTTPS 来源写入，反代使用内部 HTTP 转发
- **THEN** 同源请求成功，来源不符的请求返回 `403`，修改转发头不会改变判定

### Requirement: 历史、续播与收藏隔离

历史和收藏端点 MUST 使用经过验证的设备 Cookie，支持读取、创建或更新和删除本设备条目。历史按最近更新时间排序，收藏按添加时间排序。历史记录 MUST 保存分集与播放位置供续播。缺失、无效或过期 Cookie 时返回 `401`，并允许客户端重新初始化一份独立的设备状态。

#### Scenario: 两个浏览器收藏同一剧集

- **WHEN** 两个设备分别收藏同一剧目，其中一个取消收藏
- **THEN** 另一个设备的收藏保持可读，播放进度也按设备分开

#### Scenario: 清理浏览器存储

- **WHEN** 脚本存储被清除而设备 Cookie 仍有效，或设备 Cookie 被一并删除
- **THEN** 前一种情况可继续读取原记录，后一种情况重新初始化后显示新设备空状态

### Requirement: 历史写入按会话和序号排序

`POST /api/history/session` MUST 按设备及剧目原子比对客户端提交的 `previousSessionId`。匹配时签发新 `sessionId` 并绑定分集。不匹配时返回含 `currentSessionId` 的 `409`。激活保留此前已保存的位置，新建占位项在首次上报前对历史列表隐藏。多标签页以最后一次成功激活为准。进度写入 MUST 携带 `sessionId` 和从 1 递增的 `sequence`，仅在该会话及分集仍活跃且序号更大时写入并返回 `applied: true`。重复或乱序序号返回 `200` 和 `applied: false`，旧会话或已删除记录返回 `409`。删除后迟到上报不得重建条目。

#### Scenario: 切集后旧请求迟到

- **WHEN** 第 2 集激活并记录进度后，第 1 集的旧上报或旧激活请求才到达
- **THEN** 旧写入被拒绝，续播保持在第 2 集

#### Scenario: 同一会话重放或主动向后拖拽

- **WHEN** 重复上报旧序号，随后用户向后拖拽并提交更大序号
- **THEN** 重复上报不修改记录，较新的上报保存拖拽后的较早秒数

#### Scenario: 删除后旧上报到达

- **WHEN** 用户删除历史，再收到删除前已发送的进度上报
- **THEN** 服务返回 `409`，历史列表仍为空
