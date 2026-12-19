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
| failed dir | 重试耗尽后文件的归档目录，默认是 watch dir 的兄弟目录 `ftpup-failed`；子目录层级与上传一致（受 `preserve_relative_path` 控制）。 |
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
| notification event / 通知事件 | daemon 产生的待显示通知记录，分单文件完成（file）与批次汇总（batch）两类；持久化后由桌面代理（`ftpup agent`）显示。 |
| desktop agent / 桌面代理 | 运行在交互用户会话中的常驻进程（`ftpup agent`），承载桌面通知显示、Web 面板、系统托盘与控制客户端；取代并扩展原 notify agent。服务模式位于 session 0 / 无会话总线，daemon 自身不能显示 UI。 |
| transferred bytes / 传输量 | 统计口径：状态为 `ok` 或 `overwritten` 的记录 `size` 之和；`skipped_*` 与 `failed` 不计入。 |
| stats window / 统计窗口 | `ftpup stats` 的统计范围；`-days N` 表示含今天在内的 N 个自然日，按配置时区切分。 |
| panel / 面板 | 桌面代理提供的本地 Web 界面：只读展示上传历史、每日统计与最近通知，并提供功能级与进程级控制入口。 |
| control channel / 控制通道 | daemon 与桌面代理之间的本机通信通道，用于功能级控制（暂停 / 恢复 / 立即重试 / 立即上报 / 状态查询）；由操作系统按用户隔离。 |
| functional control / 功能级控制 | 通过控制通道作用于运行中 daemon 行为的控制（暂停 / 恢复 / 重试 / 立即上报 / 状态），不改变进程本身。 |
| process control / 进程级控制 | 对守护进程服务生命周期的操作（启动 / 停止），经平台服务管理器（Windows SCM / systemd）执行。 |
| tray / 托盘 | 桌面代理提供的系统托盘图标及其菜单（打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出）。 |
| config edit / 面板配置编辑 | 在面板「配置」页查看 / 修改 / 保存 `ftpup.toml` 的能力；口令**值**只读。 |
| hot-effective field / 热生效项 | 运行中的 daemon 会活读、`reload` 后立即生效的配置字段。 |
| restart-required field / 重启生效项 | 在进程启动时被读入某个对象、改动需重启该进程（daemon 或 agent）才生效的字段。 |
| no-op field / 未生效字段 | 存在于配置与示例中、但当前无运行时效果的字段（`host_key_check` / `passive`）。 |
| reload / 配置重载 | 控制通道动词：daemon 重读配置文件、校验并替换内存配置，回报 applied / restart_required。 |
