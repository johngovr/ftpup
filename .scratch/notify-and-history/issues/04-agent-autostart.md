# 04: 通知代理自启动与单实例

**What to build:** 代理可一条命令注册为当前用户登录自启动，重复启动不会产生第二个实例，日志与 daemon 隔离，事件按保留规则清理，代理停机期间的事件在启动后补显。

**Blocked by:** 01（单文件完成通知（端到端））

**Status:** implemented

- [x] `ftpup notify install` 注册当前用户登录自启动（Windows：HKCU Run；Linux：systemd user unit），`ftpup notify uninstall` 移除
- [x] 已有一个代理实例运行时，第二个实例立即退出且不重复弹窗
- [x] 代理日志写入 `notify.log`（与 `general.log_file` 同目录），不与 daemon 的日志轮转互相干扰
- [x] `displayed_at` 超过 1 天或 `created_at` 超过 7 天的事件被清理
- [x] 代理未运行期间产生的事件，在代理启动后按顺序补显
- [x] 代理只做配置加载，不要求口令环境变量
- [x] 在不支持平台（macOS 等）install/uninstall 给出明确错误并退出码 2
