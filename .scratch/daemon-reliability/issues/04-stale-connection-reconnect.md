# 04: 失效连接识别、彻底关闭与重试强制重建连接

**What to build:** FTP/SFTP 连接出现 Windows `wsasend` / `wsarecv` / “established connection was aborted by the software in your host machine” 等连接中止错误时，缓存连接立即失效并被正确关闭；同一文件的一次失败尝试之后，下一次退避重试必定使用新建的 Target/连接，而不是继续复用坏 socket。默认重试次数与退避保持不变。

**Blocked by:** None（can start immediately）

**Status:** implemented（Windows 真机 wsasend/连接中止冒烟待人工；其余以本地测试 + 零 cgo 三平台交叉编译验证）

- [x] 连接失效判定识别常见连接错误（closed、EOF、broken pipe、connection reset、connection aborted）以及 Windows `WSAECONNABORTED` / `WSAECONNRESET` 与 `wsasend`/`wsarecv`/`aborted by the software`/`forcibly closed`/`connection aborted` 文本
- [x] FTP target 出错后丢弃缓存连接；关闭时同时释放控制连接与数据连接，不遗留半开控制连接
- [x] SFTP target 在操作失败（Stat/Upload/Rename 等）后同样丢弃缓存连接，下次操作重新建立连接
- [x] 同一文件的上传失败后，在进入下一次退避重试前强制关闭并重建 Target/连接；不是等到重试耗尽移入 failed dir 后才重建
- [x] `remote.retries` 与 `remote.retry_backoff` 的默认值保持不变
- [x] 测试覆盖：`wsasend: An established connection was aborted by the software in your host machine.` 判定为失效；fake target 首次失败后重试创建了新 Target 并成功；连接关闭后无复用旧连接
- [x] `README.md` 中连接失效与重试机制描述与实际行为一致

## Comments

- 2026-12-23 核对并标记实现（分支 daemon）。
  - `internal/uploader/conndead_windows.go` / `conndead_unix.go`：按 `WSAECONNABORTED`/`WSAECONNRESET` 及 Unix errno 判定失效；文本兜底匹配 `wsasend`/`wsarecv`/`aborted by the software` 等（Windows 分支仅交叉编译，真机冒烟待人工）。
  - `internal/uploader/ftp.go`：分离控制连接与数据连接，`closeConn` 两者都关；`internal/uploader/sftp.go` 经 `withOp` 在操作失败时 `closeConn`。
  - `internal/app/app.go`：一次失败 attempt 后关闭并重建 Target（`t = nil`，下一轮 `factory()` 新建）。
  - 测试：`TestConnDeadMarkers`、`TestFTPCloseConnReleasesControlAndData`、`TestSFTPFailureDropsCachedConnection`、`TestFTPOperationFailureDropsConnection`、`TestFailedAttemptRetriesWithFreshTarget`。
