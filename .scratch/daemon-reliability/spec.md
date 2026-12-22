# Spec: daemon 日志落盘、跳过文件删除与 FTP 连接可靠性

- 状态: implemented（T01–T05 交付于分支 daemon；Windows 真机 wsasend/磁盘休眠唤醒冒烟待人工，其余以本地 gofmt/vet/测试 + 零 cgo 三平台交叉编译验证）
- 日期: 2026-12-21
- 关联: `.scratch/ftpup-daemon/spec.md`、`.scratch/ftpup-features/spec.md`、`.scratch/notify-and-history/spec.md`、ADR-0004

## Problem Statement

`ftpup` 常驻后台运行时暴露出以下可运维性与可靠性问题（均已在代码中验证）：

1. **日志没有“最长落盘时间”保证**：日志写入只进入操作系统缓存，没有显式 `Sync`，也没有刷盘间隔配置；断电、蓝屏或磁盘休眠时可能丢失近期日志。
2. **`ftpup-failed` 目录中的失败文件缺少后续补传机制**：失败归档被扫描器排除，归档路径未入库，也无补传命令或自动重试；当前只能按 README 手工移回监控目录，但平铺布局与同名时间戳后缀会导致路径信息丢失。（本项作为未来功能记录，本次不规划、不实现，见“Out of Scope / Future Work”。）
3. **开始上传日志级别过低**：上传完成日志已是 INFO，但同一流程的“开始上传”仍为 DEBUG；默认 `log_level = "info"` 时日志中只有结束没有开始，难以对应单次传输。
4. **跳过相同文件缺少独立删除开关与醒目日志**：远端与本地一致（`skipped_same`）的 DEBUG 信息已有；但其本地删除仅随 `delete.enabled` 自动发生，没有独立配置；删除日志统一为 INFO 的 “deleted ... after upload”，未区分“实际上传”与“因远端已相同而删除”。
5. **FTP 服务器磁盘休眠后出现 `wsasend ... aborted` 并耗尽重试**：服务器空闲 20 分钟后磁盘休眠，新文件到来时首次上传使用已失效的缓存连接；Windows 的 `wsasend: An established connection was aborted by the software in your host machine.` 不被连接失效判定识别，损坏连接在重试间继续复用；控制/握手阶段也没有响应超时。默认 4 次尝试（`retries = 3`，退避 `5s/30s/2m`）全部失败后，并发额度内最先处理的 2 个文件被移入 `ftpup-failed`。

## Solution

1. 新增 `general.log_flush_interval`：默认 `10s` 定时把日志刷盘；`0` 表示禁止周期刷盘。日志轮转与关闭仍保证不丢已写入数据。
2. （未来，不在本次范围）为 `ftpup-failed` 引入归档登记、可查询与可补传机制。
3. 将规范“开始上传”日志提升到 INFO，与 INFO 级“上传完成”日志配对；跳过类结果不产生开始上传日志。
4. 新增 `delete.skipped_same`（默认 `true`）控制是否删除 `skipped_same` 本地源文件；删除来源随待删除记录持久化，`skipped_same` 删除日志使用 WARN 并包含本地路径；`skipped_same` 判定仍输出 DEBUG 调试信息。
5. 修复 FTP/SFTP 连接生命周期：
   - 识别 Windows `wsasend`/`wsarecv`/连接被中止类错误，出错连接立即失效；
   - 正确关闭控制连接与数据连接，避免泄漏半开控制连接；
   - 同一文件的失败尝试之间强制重建连接/Target，不再复用坏连接；
   - 新增 `remote.response_timeout_seconds`（默认 `60`）约束握手、登录、`Stat`、`MkdirAll`、`Rename` 等控制阶段，支持 context 取消及时断连；
   - 默认 `retries` 与 `retry_backoff` 保持不变。

## User Stories

1. As an operator, I want daemon log lines to reach disk within a bounded interval (default 10 seconds), so that a crash or power loss loses at most a short tail of logs.
2. As an operator, I want to disable periodic log flushing with `log_flush_interval = "0"` when the filesystem handles durability itself, so that I can control write latency.
3. As an operator, I want an invalid or negative `log_flush_interval` to fail config validation immediately, so that misconfiguration is obvious.
4. As an operator, I want each actual upload attempt to log a clear INFO `upload begin` line, so that I can pair it with the INFO `upload complete` line under the default log level.
5. As an operator, I want skipped files (`skipped_same` / `skipped_exists`) not to emit an `upload begin` INFO line, so that skip-heavy runs stay quiet.
6. As an operator, I want `delete.skipped_same` to control whether locally identical-to-remote files are deleted, independently of `delete.enabled`, so that I can keep files that were only verified as already uploaded.
7. As an operator, I want `delete.skipped_same` to default to `true`, so that existing deployments keep their current cleanup behavior.
8. As an operator, I want deletion of a `skipped_same` local file logged at WARN and to include the local path, so that cleanup of non-transferred files is auditable and noticeable.
9. As an operator, I want deletion of actually uploaded files to remain at INFO, so that WARN stays reserved for attention-worthy events.
10. As an operator, I want existing `pending_delete` rows to survive a schema upgrade and behave as uploaded-file deletions, so that upgrading does not lose scheduled cleanup.
11. As an operator, I want `skipped_same` detection to still emit DEBUG details (local/remote size and mtime), so that I can diagnose why a file was skipped.
12. As an operator, I want Windows `wsasend`/`wsarecv` aborted-connection errors to mark the cached FTP connection dead, so that the next attempt dials a fresh connection instead of retrying on a dead socket.
13. As an operator, I want every failed upload attempt to be followed by a newly created target connection on retry, so that a sleeping FTP server is reached through a clean connection with a full chance to wake up.
14. As an operator, I want control/data connections closed completely on invalidation, so that no half-open sockets leak and keep workers unhealthy.
15. As an operator, I want greeting, login, `Stat`, `MkdirAll` and `Rename` phases bounded by `remote.response_timeout_seconds` (default 60s), so that a sleeping server or stalled control channel cannot hang an upload worker indefinitely.
16. As an operator, I want context cancellation/shutdown to abort a stalled control phase promptly, so that the daemon can still stop within its shutdown grace period.
17. As an operator, I want default retry count/backoff unchanged, so that existing throughput and retry timing expectations remain stable while the extra response timeout and reconnect fix handle server wake-up.
18. As an operator, I want existing FTP/SFTP configs to remain valid, so that adding `response_timeout_seconds` is backward compatible.

## Implementation Decisions

### 日志周期落盘

- 新增 `[general] log_flush_interval`，类型为 duration，默认 `"10s"`。
- 语义：`> 0` 时以后台定时器按该间隔对当前日志文件执行 `Sync`；`0` 表示禁止周期刷盘（不启动定时 `Sync`）。
- 校验：负数非法（配置错误）；`0` 合法。
- 由于 `lumberjack.Logger` 不暴露 `Sync`，日志轮转与文件句柄管理收口到 `internal/logging` 的 writer：保留现有 `10MB × 5`、时间戳轮转备份、`LocalTime` 日志时间与级别过滤；`Write` 行为保持逐行写入，不改变日志正文。
- 轮转前与 `Close` 时仍刷新数据，避免轮转/退出丢失已写入内容；`Close` 停止定时 goroutine 并释放文件。
- 更新示例配置、README 配置表与日志说明；补充 rotator/sync 单元测试与配置校验测试。

### 开始上传 INFO 日志

- 将应用层 `upload begin` 日志提升为 INFO，字段至少包含 `local`、`remote`、`size`；保留原子上传/stall 等辅助字段可继续输出。
- 每次实际调用上传（非 `skipped_same` / `skipped_exists`）产生一条开始 INFO；协议层 `upload store begin`、`attempt begin` 保持 DEBUG，避免重复 INFO。
- 与 INFO `upload complete` 保持相同字段命名习惯（`local=`、`remote=`）。
- 补充日志级别断言测试：`info` 级别可见开始与完成，`debug` 级别仍可看到详细阶段日志。

### `skipped_same` 删除与日志

- 新增 `[delete] skipped_same`，bool，默认 `true`。
- 删除调度规则：
  - `delete.enabled = false`：任何结果都不调度删除；
  - `delete.enabled = true`：`ok` / `overwritten` 调度删除；`skipped_same` 仅在 `delete.skipped_same = true` 时调度删除；`skipped_exists` / `failed` 永不调度删除。
- `pending_delete` 增加删除来源字段（记录当初结果状态），schema 版本递增，迁移只做增量 `ALTER TABLE`；旧行为来源默认按已上传处理，旧库升级不丢待删除记录。
- 删除成功日志：
  - 来源 `skipped_same`：WARN，包含本地路径（建议同时带原因与远端路径），说明因远端已相同而删除；
  - 来源 `ok` / `overwritten`：保持 INFO。
- 删除失败日志与批次警告机制不变。
- `skipped_same` 的 DEBUG 调试信息保留并补充测试：判定前后输出的 DEBUG 行包含本地/远端路径与 size/mtime 对比，`log_level = "debug"` 可见。
- 更新示例配置、README 配置表与删除说明。

### FTP/SFTP 连接失效与重连

- 连接失效判定扩展：
  - 使用错误类型判断常见连接错误（closed / EOF / broken pipe / connection reset / connection aborted）；
  - Windows 平台覆盖 `WSAECONNABORTED` / `WSAECONNRESET`；
  - 文本兜底匹配 `wsasend`、`wsarecv`、`aborted by the software`、`established connection was aborted`、`forcibly closed`、`connection aborted`。
- 连接释放：
  - FTP target 区分控制连接与数据连接，`closeConn` 关闭两者并清空缓存客户端；
  - SFTP target 在 `Stat`/`Upload`/`Rename` 等操作失败时同样丢弃缓存连接；
  - 出错后下一次操作重新拨号，不向已失效 socket 继续写入。
- 重试策略：
  - 同一文件的一次失败 attempt 之后，在进入下一次退避重试前关闭并重建 Target/连接（不再等到最终放弃时才重连）；
  - `remote.retries` 与 `remote.retry_backoff` 默认值保持不变。
- 文档更正现有“每次失败重建连接”的描述并补充 Windows 错误说明。

### `remote.response_timeout_seconds`

- 新增 `[remote] response_timeout_seconds`，int，默认 `60`，校验必须 `> 0`。
- 约束对象：连接建立后的握手/欢迎语、登录与特性协商、控制命令（`Stat`、`MkdirAll`、`Rename`、数据连接建立等待等）；同时适用于 FTP/FTPS/SFTP 的连接与控制响应阶段。
- 行为：超过响应超时返回可分类的超时错误并触发连接失效；context 取消/关闭时立即关闭对应连接使阻塞操作返回；下一次重试按正常重试流程重建连接。
- 数据阶段继续由现有 `stall_timeout_seconds` 停滞看门狗负责。
- 更新示例配置、README 配置表与运维排障说明；补充超时与取消测试（伪服务端接受连接但不响应）。

## Testing Decisions

- 测试只验证外部可观察行为与持久化契约：日志文件何时被 Sync、日志级别与内容、待删除调度与 WARN 日志、旧库迁移、失败后使用新连接、响应超时返回而不挂死。
- 复用现有 seams：
  - `internal/config`：默认值/校验/解析测试；
  - `internal/logging`：可注入同步器或短间隔验证周期 `Sync`、`0` 不启动定时器、轮转/关闭落盘；
  - `internal/state`：schema 升级、旧库迁移、删除来源持久化；
  - `internal/app`：fake uploader/clock 验证跳过删除开关组合、日志级别、失败后重试重建 Target；
  - `internal/uploader`：连接错误判定单元测试、伪 FTP/SFTP 服务器超时/不响应测试、连接失效后新连接成功测试。
- 优先扩展现有对应测试文件，避免为测试引入新钩子；唯一允许新增的可测试 seam 是日志同步行为的注入点（或短间隔真实文件测试）。

## Out of Scope / Future Work

### 未来功能记录：`ftpup-failed` 失败文件后续补传（本次不规划、不实现）

**现状与问题（已核实）**

- 重试耗尽后文件被移动到 `failed_dir`（默认 watch 根兄弟目录 `ftpup-failed`），归档层级由 `preserve_relative_path` 决定：`true` 时保留相对子路径，`false` 时按文件名平铺；同名冲突追加 `.YYYYMMDD-HHMMSS` 后缀。
- 扫描器排除 `failed_dir` 整棵子树，daemon 不会再次处理归档文件。
- 归档后的实际路径没有入库：上传历史只保留原始 watch 路径与失败原因，无法可靠定位归档文件，也无法还原多个 watch 根的归属。
- 当前只有 README 手工指引“修复后把文件移回 watch dir”；平铺布局与时间戳后缀会使相对路径/原路径丢失。
- 没有 `ftpup failed` / 重试类子命令，也没有后台自动重传。

**未来需求**

1. 持久化失败归档记录：归档实际路径、原始路径、所属 watch root、失败时远端路径、size/mtime、错误、尝试次数、重试次数、下次重试时间、解决时间。
2. 提供只读查询与显式补传入口（例如 `ftpup failed list` / `ftpup failed retry`），不要求用户手工移动文件；可考虑与运行中的 daemon 协作（写库/队列）而不是直接搬文件。
3. 可选 daemon 自动补传：按退避与最大重试次数重新上传归档文件；成功写新结果并纳入历史/批次/通知；失败更新重试状态；与普通上传共享并发限制。
4. 正确处理 `preserve_relative_path` 两种布局、多 watch 根、归档文件被手动删除、远端已存在相同文件等情况。

**未来规划方案（分步）**

- 第一步：归档成功时落库 `failed_upload` 类记录（含实际归档路径与原始根/远端路径），新增 `failed list` 与 `failed retry`（置待重试或队列请求，不直接移动文件）；更新手工兜底文档。
- 第二步：daemon 失败重传调度器，按记录的 `remote_path` 直接上传归档文件，成功后按删除策略清理归档并标记已解决，失败按指数退避更新 `next_retry_at` 并可配置上限。
- 待定决策（留待未来实现前确认）：自动重传默认开启还是关闭、重试上限与退避、显式命令是写队列还是允许直接移回 watch dir、是否需要额外通知。

## Further Notes

- 已确认决策：`log_flush_interval` 默认 `10s`，`0` 表示禁止；`delete.skipped_same` 默认 `true`，`skipped_same` 删除 WARN 日志包含本地路径；`remote.response_timeout_seconds` 默认 `60`，默认重试次数/退避不调整；问题 2 仅记录为未来功能。
- 对应实现 tickets 位于 `.scratch/daemon-reliability/issues/`。
