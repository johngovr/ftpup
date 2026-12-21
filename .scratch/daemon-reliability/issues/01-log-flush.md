# 01: 日志定时落盘（general.log_flush_interval）

**What to build:** 通过配置 `general.log_flush_interval`（默认 `10s`，`0` 表示禁止周期刷盘）让 daemon 日志在不超过指定间隔内持久化到磁盘；轮转与关闭阶段不丢失已写入日志。配置非法值在加载/校验时直接报错。

**Blocked by:** None（can start immediately）

**Status:** ready-for-agent

- [ ] `general.log_flush_interval` 支持 duration 字符串，默认值 `10s`；负数/非法格式被配置校验拒绝，`0` 合法且表示禁用周期刷盘
- [ ] 间隔大于 0 时，日志文件按该间隔执行 `Sync`（默认 10s 内落盘）；间隔为 0 时不启动周期 `Sync`
- [ ] 轮转前与 `Close` 时刷新文件，`Close` 停止定时 goroutine，不泄漏资源
- [ ] 保留既有日志轮转行为（10MB × 5、时间戳备份、`LocalTime`）、级别过滤与日志正文格式，日志内容不含口令
- [ ] 日志同步失败不影响进程主流程，且有可观测记录（如 stderr/ERROR，避免递归写日志）
- [ ] 单元测试覆盖：默认配置、`0`/负数/非法值校验、正间隔触发同步、`0` 不触发同步、轮转与关闭刷新
- [ ] `ftpup.toml.example` 与 `README.md` 配置表/日志说明更新
