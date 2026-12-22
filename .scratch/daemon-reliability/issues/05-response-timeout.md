# 05: remote.response_timeout_seconds 控制/握手阶段超时

**What to build:** 新增 `remote.response_timeout_seconds`（默认 `60`，必须大于 0），约束 FTP/FTPS/SFTP 连接建立后的握手、欢迎语、登录、特性协商、`Stat`、`MkdirAll`、`Rename` 及数据连接建立等待等控制响应阶段；超时返回可分类超时错误并触发连接失效，context 取消时立即结束阻塞操作。数据阶段继续由 `stall_timeout_seconds` 负责。

**Blocked by:** 04（失效连接识别、关闭与重试重建连接）

**Status:** implemented（Windows 真机磁盘休眠唤醒/控制超时冒烟待人工；其余以本地测试 + 零 cgo 三平台交叉编译验证）

- [x] 新增配置 `remote.response_timeout_seconds`（int，默认 `60`），`<= 0` 或非法值在配置校验时报错；旧配置无需改动即可加载
- [x] FTP/FTPS 的欢迎语、登录与特性协商、`Stat`、`MkdirAll`、`Rename`、数据连接建立等待受该响应超时约束，不因服务器磁盘休眠/不响应而无限挂起
- [x] SFTP 的连接握手与控制操作同样受该响应超时约束（与 FTP 保持一致的配置语义）
- [x] 超时错误可被识别为超时并触发缓存连接失效；下一次重试按现有重试/退避流程重建连接
- [x] context 取消/优雅关闭能立即中断处于控制响应等待中的操作并关闭连接
- [x] 数据传续阶段仍由 `stall_timeout_seconds` 看门狗控制，不因新配置改变现有停滞判定语义
- [x] 默认 `remote.retries` 与 `remote.retry_backoff` 不变
- [x] 测试覆盖：接受连接但不响应欢迎语/`Stat` 的伪服务端在配置超时内返回错误而非挂死；context 取消可中断等待；配置默认值与非法值校验
- [x] `ftpup.toml.example`、`README.md` 配置表与排障说明更新

## Comments

- 2026-12-23 核对并标记实现（分支 daemon）。
  - `internal/config/config.go`：`Remote.ResponseTimeoutSeconds`（int，默认 `60`），校验 `> 0`。
  - `internal/uploader/ftp.go`：`responseTimeoutConn` 对控制连接每次读/写施加响应超时并支持 context 取消；覆盖欢迎语/登录/特性协商/`Stat`/`MkdirAll`/`Rename`/数据连接建立等待。
  - `internal/uploader/sftp.go`：`withOp` 用 `SetDeadline` + `context.AfterFunc` 约束控制操作，超时/取消触发 `closeConn`。
  - 数据阶段仍由 `stall_timeout_seconds` 看门狗控制，不受新配置影响。
  - 测试：`TestFTPGreetingTimeout`、`TestFTPSImplicitHandshakeTimeout`、`TestFTPControlTimeoutInvalidatesAndReconnects`、`TestFTPControlContextCancel`、`TestSFTPHandshakeTimeout`、`TestSFTPControlTimeoutInvalidatesAndReconnects`、`TestSFTPControlContextCancel`、`TestFTPDataPhaseNotBoundedByResponseTimeout`、`TestFTPDataPhaseStallTimeout`。
