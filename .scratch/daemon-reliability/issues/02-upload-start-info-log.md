# 02: 开始上传日志提升到 INFO

**What to build:** 每次实际开始上传文件时输出一条 INFO 级别 `upload begin` 日志，字段包含本地路径、远端路径与文件大小，可与 INFO 级 `upload complete` 日志配对；被跳过的文件不产生开始上传 INFO 日志。

**Blocked by:** None（can start immediately）

**Status:** implemented（以本地 gofmt/vet/测试 + 零 cgo 三平台交叉编译验证）

- [x] 每次实际调用上传（新文件、覆盖、重试尝试）在开始传输时输出一条 INFO 级日志，包含 `local=`、`remote=`、`size=` 等关键字段
- [x] `skipped_same` / `skipped_exists` 不输出 `upload begin` INFO 日志
- [x] 底层 `upload store begin` / `attempt begin` 等细节日志仍保持 DEBUG，避免重复 INFO 日志
- [x] 上传完成日志保持 INFO，开始与完成字段命名一致，便于日志检索与配对
- [x] 测试验证：`log_level = "info"` 时开始与完成日志均可见；`log_level = "debug"` 时细节日志仍可见
- [x] `README.md` 运行机制/日志说明同步更新

## Comments

- 2026-12-23 核对并标记实现（分支 daemon）。
  - `internal/app/app.go`：`upload()` 首行 `Infof("upload begin local=%s remote=%s size=%d atomic=%t stall=%s")`，仅在真正上传（新文件 / 覆盖 / 重试）路径调用；`skipped_same` / `skipped_exists` 在 `attempt()` 中直接返回，不经过该函数。
  - 协议层 `upload store begin`（`internal/uploader/{ftp,sftp}.go`）保持 DEBUG。
  - 测试：`TestUploadBeginLoggedAtInfo`、`TestSkippedFilesDoNotLogUploadBegin`。
