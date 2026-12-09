# 用 SQLite 保存运行状态与上传历史

## Status

accepted

## Context

原来的 `ftpup.state.json` 只保存 `pending_delete`、`pending_report` 和 `batch_seq`，批次邮件发送成功后 `pending_report` 就被清空，因此没有“历次上传了哪些文件”的永久记录。本次需要把运行状态改为数据库控制，并保留每次上传的最终结果。

## Decision

运行状态与上传历史统一存入一个 SQLite 数据库（默认 `ftpup.state.db`，配置键 `general.state_db`）。`upload_record` 同时承担待上报队列和永久历史：`reported_at IS NULL` 表示待上报，批次成功后只写入 `batch_seq` / `reported_at`，不删除行。`pending_delete`、`batch_seq` 也放在同一个库中，`batch_seq` 保存在 `meta` 表。历史默认永久保留，可通过 `history.retention_days` 清理已上报记录；未上报记录永不清理。

驱动使用纯 Go 的 `modernc.org/sqlite`，保持现有 `CGO_ENABLED=0` 静态交叉编译流程。数据库损坏时备份为 `*.corrupt-<ts>` 并以空库启动。

## Considered Options

- **保留 JSON 运行状态，另加 SQLite 历史库**：两套持久化会带来事务边界和恢复顺序问题，放弃。
- **使用 `mattn/go-sqlite3`**：依赖 CGO，会破坏当前 Windows/Linux 静态交叉编译流程，放弃。

## Consequences

- 二进制体积会因纯 Go SQLite 驱动增加。
- 数据库会产生 `-wal` / `-shm` 文件，需要与主库一起纳入备份和忽略规则。
- 暂无历史查询子命令，历史需通过 SQLite 工具或后续增量命令查看。
