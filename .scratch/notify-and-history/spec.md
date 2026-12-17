# Spec: 上传通知与传输历史查询

- 状态: implemented
- 日期: 2026-12-17
- 关联: `.scratch/ftpup-daemon/spec.md`、`.scratch/ftpup-features/spec.md`

## Problem Statement

ftpup 常驻后台运行，上传结果只能事后翻日志或等批次邮件：文件上传完成时没有任何即时
反馈，批量任务进行中无法判断进度；失败也要等到下一批报告才看到。

同时，上传历史虽然完整保存在 state database 的 `upload_record` 里，却没有任何查询
入口（README 的已知限制写明“无历史查询子命令，需用 SQLite 工具查看”），排查“某个
文件传没传、传了多大、什么时候传的”以及“最近一周传了多少数据”都要手工开库。

Windows 服务运行在 session 0，daemon 自身无法向交互桌面弹出通知，这是通知必须解决
的部署约束。

## Solution

1. daemon 在上传完成与批次发送时产生 **notification event**，写入 state database；
   用户会话中的 **notify agent**（`ftpup notify`）轮询事件并弹出 Windows 右下角 toast。
   前台运行与服务运行走同一条路径，服务模式下通知同样可见。
2. 新增只读查询子命令：`ftpup history` 按文件名/时间/状态检索上传历史，`ftpup stats`
   按自然日统计传输量；两者复用配置发现，支持 `-json` / `-csv` 输出。

## User Stories

1. As an operator, I want a toast on the Windows desktop when a file finishes uploading, so that I know immediately without opening logs.
2. As an operator, I want the file toast to show the file name, size, duration and final status, so that I can judge at a glance whether it went through.
3. As an operator, I want a failed upload to raise an error-styled toast with a short error reason, so that I can react before the next batch report.
4. As an operator, I want a toast when a batch is sent, showing batch number, file count, total size, duration and success/failure counts, so that I can confirm the periodic report went out.
5. As an operator running ftpup as a Windows service, I want the same notifications as in foreground mode, so that service deployment does not lose visibility.
6. As an operator uploading hundreds of small files, I want file notifications collapsed within a short window, so that toasts do not flood the screen.
7. As an operator, I want failures to bypass collapsing, so that an error is never hidden inside a summary.
8. As an operator, I want to enable/disable notifications and choose file/batch events in the config, so that each deployment can match its noise budget.
9. As an operator, I want skipped files to be silent by default but optionally notified, so that routine `skipped_same` runs stay quiet.
10. As an operator, I want the notify agent to start automatically at login and refuse a second instance, so that it is fire-and-forget and does not duplicate toasts.
11. As an operator, I want notifications to keep working when the agent was temporarily not running, so that recent events are still shown when it starts.
12. As a maintainer, I want notification failures (DB write, toast display) to never affect uploads or batch delivery, so that a cosmetic feature cannot break transfers.
13. As an operator, I want `ftpup history -file report` to fuzzy-search upload records by file name, so that I can find a specific transfer quickly.
14. As an operator, I want to filter history by status and time range, and cap the row count, so that large histories stay readable.
15. As an operator, I want each history row to show completion time, file name, size, status, duration, remote path and error, so that one line answers “what happened”.
16. As a scripter, I want `-json` and `-csv` output from `history` and `stats`, so that I can feed results into other tools.
17. As an operator, I want `ftpup stats -days 7` to show transferred bytes per day plus totals, daily average and the peak day, so that I can see throughput trends.
18. As an operator, I want stats to count only really transferred bytes (`ok` + `overwritten`), with skipped and failed listed separately, so that the number is not inflated.
19. As an operator, I want a clear error with the resolved database path when the database does not exist, so that I can fix `-config` / `-db` immediately.
20. As an operator, I want the query commands to work read-only while the daemon is running, so that querying never risks the state database.

## Implementation Decisions

### Notification events

- 在 state database 新增 `notification` 表：`id`（自增）、`kind`（`file` | `batch`）、
  `severity`（`info` | `error`）、`title`、`body`、`created_at`、`displayed_at`、
  `attempts`；索引覆盖 `displayed_at` 与 `created_at`。`schemaVersion` 升到 2，
  迁移为纯增量（`CREATE TABLE IF NOT EXISTS`），旧库直接可用。
- 事件写入点：单文件结果在 `upload_record` 落库成功后写入；批次在报告发送成功
  （`delivery = "log"` 为写日志成功，`email` 为 SMTP 成功）并完成批次标记后写入。
  两者都不回滚上传结果，写事件失败只记 WARN。
- 单文件事件正文：文件名、大小、耗时、状态；失败时附错误摘要。不包含完整远程路径。
- 批次事件正文：批次号、文件数、总大小、耗时、成功/失败/跳过数、待删除数。耗时口径
  为批次内最早 `started_at` 到最晚 `finished_at`，与报告正文“时间范围”一致。

### Notify agent

- 形态为同一二进制的 `ftpup notify` 子命令（Windows 构建标签）；非 Windows 平台
  打印“仅 Windows 支持”并以退出码 2 结束。
- 代理只做 `config.Load`，不解析口令环境变量；数据库路径与 daemon 使用同一解析结果。
- 轮询间隔 1 秒，按 `id` 升序取 `displayed_at IS NULL` 的事件；每条显示成功后写
  `displayed_at` 并把 `attempts` 加一；显示失败记 WARN 并留待下轮重试，`attempts`
  达到 3 后标记为已处理，避免死循环。
- 显示实现为调用 `powershell -NoProfile -NonInteractive` 的 Windows.UI.Notifications
  toast，无 cgo、无新增第三方依赖；toast 屏幕位置由系统决定（右下角），应用不可指定。
- 代理写独立日志文件（与 `general.log_file` 同目录的 `notify.log`），避免与 daemon 的
  lumberjack 轮转互相干扰。
- 单实例由命名互斥量保证；`ftpup notify install` / `uninstall` 写入/删除
  `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`，无需管理员权限。
- 清理：`displayed_at` 超过 1 天或 `created_at` 超过 7 天的事件被删除；代理在无用户
  登录时不显示，事件自然过期。

### Throttling and filtering

- `notify.min_interval`（默认 `5s`）内的单文件事件合并为一条“已上传 N 个文件，共 X”；
  合并后的 toast 不逐条展示文件名。
- 失败事件不参与合并，立即显示；批次事件不参与合并。
- `notify.include_skipped`（默认 `false`）控制 `skipped_same` / `skipped_exists` 是否
  产生单文件事件；`notify.events`（默认 `["file", "batch"]`）控制事件类型。
- `notify.enabled`（默认 `true`）关闭后 daemon 不写事件；非 Windows 平台即使开启也
  静默无操作。

```toml
[notify]
enabled         = true              # 仅 Windows 生效
events          = ["file", "batch"] # file|batch
include_skipped = false
min_interval    = "5s"              # 单文件通知合并窗口
```

### History command

- `ftpup history` 只读查询 `upload_record`，参数：
  `-config`、`-db`（覆盖 `general.state_db`）、`-file`（`file_name` 子串、大小写不敏感）、
  `-days N`（含今天共 N 个自然日）、`-since` / `-until`（`2006-01-02` 或 RFC3339）、
  `-status`（可重复，`ok|skipped_same|skipped_exists|overwritten|failed`）、
  `-limit`（默认 20，0 = 不限）、`-json`、`-csv`。
- 默认按 `finished_at` 倒序；表格列：完成时间、文件名、大小、状态、耗时、远程路径、
  错误（空显示 `-`）。
- `-since` / `-until` 与 `-days` 同时给出时以显式区间为准。

### Stats command

- `ftpup stats` 按配置时区的自然日聚合，默认 `-days 7`；同样支持 `-db`、`-since` /
  `-until`、`-json`、`-csv`。
- 传输量只累计 `status ∈ {ok, overwritten}` 的 `size`；`skipped_*` 与 `failed` 单列
  计数。每日行：日期、文件数、传输量、成功、失败、跳过。
- 汇总行：合计（文件数/传输量/成功/失败/跳过）、日均传输量、峰值日（日期、文件数、
  传输量）。时间统一按 `general.timezone` 显示为 `2006-01-02 15:04:05`。
- `-json` 输出 `{"days": [...], "totals": {...}, "average_bytes": N, "peak": {...}}`。

### Read-only access and errors

- 两个查询命令不建表、不迁移、不写库；以 `mode=ro` 打开并设置 `busy_timeout`。若因
  WAL 的 `-shm` 文件缺失而无法只读打开（daemon 未运行且无共享内存文件），回退为
  普通打开但仍不执行任何 schema 初始化。
- 数据库文件不存在：退出码 2，打印解析到的路径与来源（`-db` / 配置）。
- 数据库存在但无匹配记录：退出码 0，输出“无记录”。
- `-db` 为相对路径时相对进程工作目录解析；未给出时沿用 `general.state_db` 的
  相对配置文件目录解析规则。
- 保留期说明：`history.retention_days > 0` 时已上报的旧行会被清理，`stats` 与
  `history` 只能看到保留期内的数据；文档需明确这一点。

## Testing Decisions

- 好测试只验证外部行为：事件被写入/被标记、toast 内容、查询输出与退出码；不测试
  PowerShell 调用细节或 SQL 语句形状。
- 复用现有 seam，不新增跨层 seam：
  - `internal/app` 端到端（fake uploader + 临时 state database）：上传完成产生 file
    事件、批次发送成功产生 batch 事件、发送失败不产生 batch 事件。
  - `internal/state`：`notification` 表的写入、取未显示、标记、清理与 v1→v2 迁移幂等。
  - `cmd/ftpup` 的 `realMain`：`history` / `stats` 的参数、过滤、退出码与输出。
- 唯一新增 seam：notify agent 的显示函数以接口注入（`Display(event) error`），测试用
  假实现断言选择、合并与标记逻辑，不启动 PowerShell。
- prior art：`internal/app/app_test.go` 的端到端批次测试、`internal/state/state_test.go`
  的库行为测试、`cmd/ftpup/main_test.go` 的子命令退出码测试。

## Out of Scope

- macOS 桌面通知（Linux 桌面通知见下方补充决策）。
- 托盘图标、通知点击跳转、通知历史 UI。
- 通知的跨机器推送、Webhook、HTTP 状态端点。
- 修改 `history.retention_days` 的默认值或清理语义。
- 邮件正文格式调整；通知与批次报告内容相互独立。
- 配置热加载。

## Further Notes

- 服务模式约束：Windows 服务位于 session 0，不能直接显示 UI，因此采用“daemon 落事件 +
  用户会话代理显示”的单一路径；代理未运行时事件会保留最多 7 天。
- toast 位置由 Windows 决定（右下角），需求中的位置由系统行为天然满足。
- 通知是旁路能力：任何通知相关失败都不得影响上传、删除、批次发送与退出码。
- 查询命令与 daemon 并发访问依赖 SQLite WAL；daemon 的写连接与查询命令的读连接互不阻塞。

## Linux（Ubuntu 24.04）补充决策

已确认并实现：

- 显示后端：`notify-send`（`libnotify-bin`）调用 freedesktop 通知服务，失败模式沿用
  Windows 的 `Displayer` seam；GNOME 横幅显示在顶部居中（位置由系统决定）。
- 自启动：`ftpup notify install` 写入 `~/.config/systemd/user/ftpup-notify.service`
  （`PartOf/After=graphical-session.target`、`Restart=on-failure`）并
  `systemctl --user enable --now`；`uninstall` 反向执行。
- 单实例：`flock` 锁 `$XDG_RUNTIME_DIR/ftpup-notify.lock`。
- 登录竞态：通知服务未就绪（D-Bus 不可连接/名称未注册）归类 `ErrUnavailable`，按
  2s → 最长 60s 指数退避，不消耗 3 次显示失败额度。
- 部署权限：推荐 daemon 与代理同一桌面用户（systemd drop-in 覆盖 `User/Group`），
  共享 `state_db` 与配置；README 与 `deploy/ftpup.service` 注释已说明。
- 其他平台（macOS 等）仍退出码 2；三平台 `CGO_ENABLED=0` 交叉编译保持成立。
