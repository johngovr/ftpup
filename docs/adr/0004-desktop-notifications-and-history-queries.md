# 桌面通知与上传历史查询

## Status

accepted（其中 Considered Options 的「常驻托盘 GUI 或第三方 toast 库」一项已被
[ADR-0005](./0005-desktop-panel-and-control-channel.md) 取代；其余决策仍然有效。
本文中的 `ftpup notify` 子命令与 `ftpup-notify.service` 单元也已随 ADR-0005 更名为
`ftpup agent` 与 `ftpup-agent.service`，下文保留原名以记录当时决策。）

## Context

需要在上传完成与批次发送时给出 Windows 右下角 toast（文件信息 / 批次汇总），并提供
命令行查询上传历史与统计。约束：

- Windows 服务运行在 session 0，daemon 自身不能向交互桌面显示 UI。
- 构建要求 `CGO_ENABLED=0` 三平台交叉编译，不能引入 cgo。
- toast 的屏幕位置由 Windows 决定（右下角），应用不可指定。
- 上传历史已在 SQLite 的 `upload_record` 中，缺少查询入口。

## Decision

1. **事件持久化**：在 state database 新增 `notification` 表（`kind`、`severity`、
   `title`、`body`、`bytes`、`created_at`、`displayed_at`、`attempts`），
   `schemaVersion` 升到 2，迁移为 `CREATE ... IF NOT EXISTS` 纯增量。
2. **事件产生**：daemon 在单文件结果落库成功后、批次报告发送成功并完成批次标记后写入
   事件；`notify.enabled` / `events` / `include_skipped` 控制产生。写事件失败只记 WARN，
   不影响上传、删除与批次发送。
3. **显示进程**：新增 `ftpup notify` 代理，运行在交互用户会话，轮询未显示事件并调用
   `powershell.exe` 的 Windows.UI.Notifications 发 toast（复用已注册的 PowerShell
   AppUserModelID），显示后写 `displayed_at`。单实例用每用户锁文件（`LockFileEx`），
   自启动写 `HKCU\...\Run`，日志写独立的 `notify.log` 避免与 daemon 的 lumberjack 冲突。
4. **节流**：`notify.min_interval` 内的 info 单文件事件合并为一条“已上传 N 个文件，
   共 X”；失败事件与批次事件不合并。显示失败最多重试 3 次后放弃。
5. **清理**：显示超过 1 天或创建超过 7 天的事件删除；代理启动与每小时清理一次。
6. **历史查询**：`ftpup history` / `ftpup stats` 只读打开数据库（`mode=ro`；WAL 缺
   `-shm` 时回退普通连接但绝不执行 schema 初始化），不建表不改库。传输量只累计
   `ok` + `overwritten` 的 `size`；`stats` 按配置时区自然日聚合。

## Linux 补充决策（Ubuntu 24.04，已实现）

1. **显示后端**：调用外部命令 `notify-send --app-name=ftpup --urgency=normal|critical
   --icon=... -- <title> <body>` 经会话 D-Bus 调用 `org.freedesktop.Notifications`；
   子进程固定 `LC_ALL=C` 以便稳定识别错误。启动时预检 `notify-send` 与会话总线
   （`DBUS_SESSION_BUS_ADDRESS` 或 `$XDG_RUNTIME_DIR/bus`），缺失则退出码 4。
   GNOME 横幅显示在顶部居中，位置由桌面环境决定。
2. **未就绪退避**：`notify-send` 返回 D-Bus 服务未注册/无法连接等瞬时错误时归类为
   `ErrUnavailable`，代理按 2s → 4s → … → 最长 60s 指数退避重试且不消耗 3 次显示失败
   额度，避免登录初期 GNOME Shell 尚未注册通知服务时丢弃事件；真实错误仍重试 3 次后放弃。
3. **自启动**：`ftpup notify install` 写入 `~/.config/systemd/user/ftpup-notify.service`
   （`PartOf=` / `After=graphical-session.target`、`Restart=on-failure`），执行
   `systemctl --user daemon-reload` 与 `enable --now`；`uninstall` 执行
   `disable --now`、删除单元并 `daemon-reload`。
4. **单实例**：`flock(LOCK_EX|LOCK_NB)` 锁 `$XDG_RUNTIME_DIR/ftpup-notify.lock`
   （回退 `/tmp/ftpup-notify-<uid>.lock`），进程退出由内核释放。
5. **部署权限**：daemon 与代理共享 `state_db`（含 WAL/SHM）与配置，推荐让 systemd
   系统服务以桌面用户运行；保留 `ftpup` 系统用户的部署需自行配置共享组权限，
   已在 README 与 `deploy/ftpup.service` 注释说明。
6. **其他平台**：macOS 等平台仍不支持，`notify` 退出码 2；三平台 `CGO_ENABLED=0`
   交叉编译保持成立，未引入新依赖（`golang.org/x/sys/unix` 已在依赖中）。

### Linux 方案取舍

- **引入纯 Go D-Bus 客户端（如 godbus）**：可省去 `notify-send` 包依赖并直接等待服务
  就绪，但增加第三方依赖；当前与 Windows PowerShell 方案保持一致，选择外部命令 +
  错误分类退避。
- **XDG autostart `.desktop`**：只需写文件，启动时序在 GNOME Shell 之后，但没有失败
  自动重启；选择 systemd user unit 并由应用层退避覆盖登录竞态。
- **共享组 / ACL 让 `ftpup` 系统用户与桌面用户共写 SQLite WAL**：可行但运维脆弱，
  单用户 Ubuntu 场景推荐同用户运行服务。

## Considered Options

- **daemon 直接弹 toast**：实现最简单，但服务模式（session 0）对用户不可见，且前台与
  服务行为不一致；放弃。
- **常驻托盘 GUI 或第三方 toast 库**：需要托盘图标/新依赖或 cgo 风险，超出当前需求；
  放弃。**（已被 ADR-0005 取代：在零 cgo 约束下采用 Web 面板 + `gogpu/systray` 重开此决策。）**
- **独立 spool 文件代替 notification 表**：隔离性好，但需自建轮转、并发与清理，且
  无法复用已有 SQLite 路径解析；放弃。
- **历史查询复用 `state.Load`**：会执行建表/迁移，违反只读与缺库明确报错的要求；放弃。
- **PowerShell AppID 注册自有应用**：需安装快捷方式或注册表登记，部署更重；改为复用
  Windows 自带的 PowerShell AppID（toast 显示为 Windows PowerShell）。

## Consequences

- 服务模式下必须有用户会话中的 `ftpup notify` 才能看到通知；未运行时事件保留最多
  7 天，代理启动后补显。
- Windows toast 应用名显示为 Windows PowerShell；Linux 通知应用名为 `ftpup`，GNOME
  横幅顶部居中。两者外观均受系统通知设置影响；macOS 等其他平台 `notify` 命令退出码 2。
- Linux 上 daemon 与代理需为同一用户（或配置共享组）才能读写同一 `state_db`；通知
  服务在登录初期短暂不可用时会按指数退避等待而不丢弃事件。
- `notify.include_skipped = false` 时跳过结果不产生事件，但 `upload_record` 仍按原逻辑
  记录全部结果。
- 查询命令与 daemon 并发依赖 SQLite WAL；`history.retention_days` 会缩小可查询范围。
- 新增 `notify` / `history` / `stats` 子命令与 `[notify]` 配置段，需要更新 README、
  `ftpup.toml.example` 与 `GLOSSARY.md`（已同步）。
