# GLOSSARY

ftpup 领域术语（与 spec 第 3 节同步）。

| 术语 | 含义 |
|---|---|
| watch dir | 被监控的本地根目录（`watch.dir`）。 |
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
| pending_report | 已产生结果、`reported_at` 为空、等待组成下一批报告上报的上传历史记录。 |
| stall timeout | 单次尝试连续 `stall_timeout_seconds` 无进度即判定停滞并断连。 |
