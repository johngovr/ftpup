# GLOSSARY

ftpup 领域术语（与 spec 第 3 节同步）。

| 术语 | 含义 |
|---|---|
| watch dir | 被监控的本地根目录（`watch.dir`）。 |
| watch roots / watch dirs | 运行时生效的监控根目录；`watch.dirs` 优先，无效项跳过，全部无效时回退 `watch.dir`。 |
| effective watch roots | `ResolveWatchRoots` 在启动/validate 时检查文件系统后得到的有效根目录集合。 |
| invalid root | 路径不存在或不是目录的 watch 根；被跳过并记录 warning，不阻塞其余有效根（空项与重复项在加载归一化时已丢弃）。 |
| config resolution | 未指定 `-config` 时按 cwd → 可执行文件目录查找 `ftpup.toml` 的过程。 |
| include_extensions | 扩展名白名单；非空时只有扩展名匹配的普通文件才进入上传队列，空表示不过滤。 |
| min_age | 文件 mtime 必须早于当前时间至少 `min_age_seconds` 才可上传，作为稳定性窗口之外的下限。 |
| verify_retries | 上传后远程 size 校验失败时的额外重试次数，用于容忍远程元数据延迟。 |
| eligibility / 完整写入 | 文件的 size 与 mtime 连续 `stability_seconds` 未发生变化。 |
| eligible file | 已满足完整性判定、等待上传的文件。 |
| target | 远程上传目标：协议 + 主机 + 账号 + 基路径（`[remote]`）。 |
| exist policy | 远程已存在时的处理策略：`skip` / `overwrite`。 |
| batch | 累积待上报结果；达到 `batch_size`、空闲 `idle_flush` 或关闭时输出一份批次报告（默认写日志，`report.delivery = "email"` 时发邮件）。 |
| failed dir | 重试耗尽后文件的归档目录，默认是 watch dir 的兄弟目录 `ftpup-failed`。 |
| state database | 持久化运行状态与上传历史的 SQLite 数据库（`general.state_db`）。 |
| upload history | 每个文件最终上传结果的永久记录（文件名、大小、状态、远程路径、目标、耗时、错误、批次号）。 |
| skipped_same | 远程已有同 size 且 mtime 在容差内的文件，未重复传输。 |
| skipped_exists | 远程已有同名文件且策略为 skip，未传输。 |
| overwritten | 远程已有同名文件且策略为 overwrite，已覆盖上传。 |
| pending_delete | 已上传成功、等待 `after_upload` 后删除的本地文件记录。 |
| delete enabled / 删除开关 | `delete.enabled`（默认 true）：关闭后上传成功不删除本地文件，
  启动时清空存量 `pending_delete`，watch dir 只增不减。 |
| pending_report | 已产生结果、`reported_at` 为空、等待组成下一批报告上报的上传历史记录。 |
| stall timeout | 单次尝试连续 `stall_timeout_seconds` 无进度即判定停滞并断连。 |
| opportunistic TLS / explicit-if-available | `protocol=ftp` 时的尽力加密模式：优先显式 `AUTH TLS`，仅当服务器以 5xx 拒绝时回退明文；`ftps` 不属于此模式，仍强制加密。 |
| 缓存连接失效 | FTP 操作遇到连接级错误（broken pipe/reset/EOF）时丢弃缓存的控制连接，下一次操作自动重连，避免在死连接上反复失败。 |
