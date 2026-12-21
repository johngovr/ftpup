# 05: remote.response_timeout_seconds 控制/握手阶段超时

**What to build:** 新增 `remote.response_timeout_seconds`（默认 `60`，必须大于 0），约束 FTP/FTPS/SFTP 连接建立后的握手、欢迎语、登录、特性协商、`Stat`、`MkdirAll`、`Rename` 及数据连接建立等待等控制响应阶段；超时返回可分类超时错误并触发连接失效，context 取消时立即结束阻塞操作。数据阶段继续由 `stall_timeout_seconds` 负责。

**Blocked by:** 04（失效连接识别、关闭与重试重建连接）

**Status:** ready-for-agent

- [ ] 新增配置 `remote.response_timeout_seconds`（int，默认 `60`），`<= 0` 或非法值在配置校验时报错；旧配置无需改动即可加载
- [ ] FTP/FTPS 的欢迎语、登录与特性协商、`Stat`、`MkdirAll`、`Rename`、数据连接建立等待受该响应超时约束，不因服务器磁盘休眠/不响应而无限挂起
- [ ] SFTP 的连接握手与控制操作同样受该响应超时约束（与 FTP 保持一致的配置语义）
- [ ] 超时错误可被识别为超时并触发缓存连接失效；下一次重试按现有重试/退避流程重建连接
- [ ] context 取消/优雅关闭能立即中断处于控制响应等待中的操作并关闭连接
- [ ] 数据传续阶段仍由 `stall_timeout_seconds` 看门狗控制，不因新配置改变现有停滞判定语义
- [ ] 默认 `remote.retries` 与 `remote.retry_backoff` 不变
- [ ] 测试覆盖：接受连接但不响应欢迎语/`Stat` 的伪服务端在配置超时内返回错误而非挂死；context 取消可中断等待；配置默认值与非法值校验
- [ ] `ftpup.toml.example`、`README.md` 配置表与排障说明更新
