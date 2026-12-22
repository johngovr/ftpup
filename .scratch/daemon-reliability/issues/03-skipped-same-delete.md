# 03: skipped_same 独立删除开关与 WARN 日志

**What to build:** 远端与本地相同（`skipped_same`）时保留 DEBUG 调试信息；新增 `delete.skipped_same`（默认 `true`）控制是否删除被跳过的本地源文件；该类删除成功时输出 WARN 日志并包含本地路径，与实际上传文件的 INFO 删除日志区分。

**Blocked by:** None（can start immediately）

**Status:** implemented（以本地 gofmt/vet/测试 + 零 cgo 三平台交叉编译验证）

- [x] 新增配置 `delete.skipped_same`（bool，默认 `true`）；`delete.enabled = false` 时仍不删除任何文件；`delete.skipped_same = false` 时 `skipped_same` 不进入待删除队列
- [x] `skipped_exists` / `failed` 永不调度删除；`ok` / `overwritten` 删除行为不变
- [x] 待删除记录持久化删除来源（`skipped_same` / `ok` / `overwritten` 等），state database schema 做增量迁移，旧库升级后既有 `pending_delete` 记录保留并按已上传文件语义处理
- [x] `skipped_same` 本地文件删除成功后输出 WARN 日志，包含本地路径（可同时包含远端路径和原因）；`ok` / `overwritten` 删除成功仍为 INFO
- [x] 删除失败日志、重试与批次警告行为保持不变
- [x] `skipped_same` 判定过程的 DEBUG 调试信息可见且包含本地/远端 size 与 mtime 对比，补充断言测试
- [x] 测试覆盖：默认值/校验、`delete.skipped_same` 开/关与 `delete.enabled` 组合、旧库迁移、WARN/INFO 日志级别与本地路径
- [x] `ftpup.toml.example`、`README.md` 配置表与删除机制说明更新

## Comments

- 2026-12-23 核对并标记实现（分支 daemon）。
  - `internal/config/config.go`：`Delete.SkippedSame`（bool，默认 `true`）。
  - `internal/app/app.go`：`handleResult` 仅在 `delete.enabled` 且状态为 `ok`/`overwritten`，或 `skipped_same` 且开关开启时调度删除；删除成功后 `skipped_same` 来源记 WARN（含本地路径），`ok`/`overwritten` 记 INFO。
  - `internal/state/state.go`：`pending_delete` 增 `source` 列，schema v3 增量迁移（v2 旧库补列默认 `'ok'`），`AddPendingDelete`/`PendingDeletes` 读写来源。
  - 测试：`TestDeleteSkippedSameLogsWarnWithLocalPath`、`TestDeleteUploadedLogsInfo`、`TestDeleteSkippedSameDisabled`、`TestPendingDeleteSourcePersisted`、`TestSchemaUpgradeFromV2PreservesPendingDeletes`。
