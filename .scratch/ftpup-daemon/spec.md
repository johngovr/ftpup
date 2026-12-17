# Spec: ftpup 目录监控上传守护进程

- 状态: draft
- 日期: 2026-11-10
- 语言/工具链: Go 1.27.2（go.mod 固定）
- 目标平台: Windows 10/11 (amd64)、Ubuntu 24.04 (amd64/arm64)

## 1. 背景与目标

在指定本地目录持续监控文件落盘，文件“完整写入”后经 FTP/FTPS/SFTP 上传到远程
指定路径；按配置处理远程已存在文件；上传成功后延时删除本地文件；按批次通过
SMTP 汇总上报结果。以常驻后台服务运行，内存占用尽可能低，能处理连接无响应与
超时。

## 2. 范围

### In scope

- 目录（可递归）监控与“写入完成”判定
- FTP / FTPS(explicit|implicit) / SFTP(password|key) 上传
- 远程存在性比对，skip / overwrite
- 失败重试、超时、无进展检测，重试耗尽移入 failed 目录
- 上传成功后延时删除本地文件
- 批次邮件汇总（文本正文 + CSV 附件）
- 状态持久化与重启恢复
- Windows 服务与 systemd 部署形态
- 口令仅来自环境变量

### Out of scope

- 远程文件删除/清理
- 双向同步、断点续传
- Web 管理界面 / HTTP 状态端点
- 配置热加载
- 多远程目标并行路由（配置结构预留）
- 文件内容转换、压缩、加密

## 3. 术语（同步写入 GLOSSARY.md）

| 术语 | 含义 |
|---|---|
| watch dir | 被监控的本地根目录 |
| eligibility / 完整写入 | size 与 mtime 连续 `stability_seconds` 未变化 |
| eligible file | 已满足完整性判定、等待上传的文件 |
| target | 远程上传目标（协议+主机+账号+基路径） |
| exist policy | 远程已存在时的处理策略：skip / overwrite |
| batch | 累积待上报结果，达到 batch_size 或空闲超时后发送一封邮件 |
| failed dir | 重试耗尽后文件的归档目录（watch dir 的兄弟目录） |
| state database | 持久化运行状态与上传历史的 SQLite 数据库（待删除、待上报、批次号、历史） |
| upload history | 每个文件最终上传结果的永久记录（文件名、大小、状态、远程路径、目标、耗时、错误、批次号） |

## 4. 决策记录

| ID | 决策 |
|---|---|
| D1 | 采用轮询扫描为真相源，fsnotify 仅做加速；兼顾启动前存量文件与漏事件 |
| D2 | 完整性判定 = size+mtime 连续 15s 不变；窗口内变化重新计时 |
| D3 | 同时支持 FTP、FTPS、SFTP；三者通过统一 `Target` 接口隔离 |
| D4 | SFTP 支持 password 与 key 两种认证；按已确认策略**跳过 host key 校验** |
| D5 | FTPS 跳过证书校验 |
| D6 | 远程比对 size 必须相等，mtime 容差 ±2s；一致则跳过（不依赖 exist_policy） |
| D7 | overwrite 采用临时名上传成功后 rename；不支持 rename 时退化为直接覆盖 |
| D8 | 连接超时 15s；连续 60s 无进度判停滞并断连；重试 3 次，退避 5s/30s/2m |
| D9 | 重试耗尽后将文件移入 failed 目录（兄弟目录），子目录层级与上传一致（由 `preserve_relative_path` 决定），同名加时间戳 |
| D10 | 上传成功起算 5m 后删除本地文件；删除仅针对本地源文件 |
| D11 | 批次 = 成功+失败条数达到 N（默认 50），或空闲 30m 兜底；关闭时 flush |
| D12 | 状态与上传历史存入 SQLite；重启恢复待删除/待上报/批次号，历史永久保留（默认） |
| D13 | 口令仅通过环境变量提供，缺失则启动失败（fail fast） |
| D14 | 并发上传默认 2，流式传输，不整文件入内存；常驻内存目标 <30MB |
| D15 | 日志文件轮转 10MB × 5；不做 HTTP 端点；不做热加载 |
| D16 | `protocol=ftp` 可选 `tls=explicit-if-available`：优先显式 TLS，仅当服务器以 5xx 拒绝 `AUTH TLS` 时回退明文；TLS 握手/证书/网络错误不回退。`ftps` 仍强制加密 |
| D17 | FTPS 强制 TLS 1.2（Min=Max=TLS1.2）：crypto/tls 的 TLS 1.3 大上传在特定服务器/路径上会 426 中断；上传传输随 ctx 取消立即断连；二次 Ctrl+C 强制退出 |
| D19 | 连接级错误（broken pipe/reset/EOF）使缓存连接失效并自动重连；原子上传临时名固定为 `<远端名>.ftpup-tmp`，上传前先尽力删除残留 temp；批次报告按 path 去重保留最新记录；长传输每 30s 输出 debug 进度日志 |
| D16 | 时间使用本地时区 RFC3339，可用 timezone 覆盖 |
| D17 | 单二进制；子命令 run / install / uninstall / version |
| D18 | 核心逻辑只依赖 uploader.Target 接口（便于 fake 测试） |

## 5. 功能需求

### FR-1 配置加载

1. `run/install` 接受 `-config <path>`，默认当前目录 `ftpup.toml`。
2. 相对路径（日志、状态数据库、failed_dir）相对**配置文件所在目录**解析。
3. 所有配置项校验；未知字段报错；非法值（负数超时、空 dir 等）报错退出码 2。
4. 必需环境变量缺失时报错并明确指出变量名，退出码 3。

### FR-2 目录监控与完整性判定

1. 每 `scan_interval_seconds`（默认 5s）扫描一次 watch dir，`recursive=true` 时递归，
   `depth>0` 时限制深度。
2. 跳过：目录、failed dir 子树、匹配 `ignore_patterns` 的文件、隐藏文件
   （Unix 下以 `.` 开头）、`ignore_zero_byte=true` 时的 0 字节文件。
3. 维护内存表 `path -> {size, mtime, stableSince}`；size 或 mtime 变化则 stableSince=now。
4. 满足 `now-stableSince >= stability_seconds` 且本次与上次 size/mtime 一致 → eligible。
5. eligible 且不在在途队列 → 入上传队列（按发现顺序，FIFO）。
6. `include_existing=true` 时启动前存量文件同样参与判定。
7. fsnotify 事件仅用于触发提前扫描，不改变判定规则；监听失败时降级为纯轮询并告警。

### FR-3 上传

1. 并发上限 `concurrency`（默认 2）；每个 worker 独立连接，失败后重建连接。
2. 目标远程路径 = `base_path` + （`preserve_relative_path=true` 时的本地相对子路径）+ 文件名。
3. 远程目录不存在时递归创建。
4. 上传前 `Stat` 远程路径：
   - 不存在 → 上传
   - 存在且 size 相同且 |mtime 差| ≤ `mtime_tolerance_seconds` → 记为 skipped（成功类）
   - 存在且策略 skip → 记为 skipped_exists
   - 存在且策略 overwrite → 按 D7 覆盖
5. 上传使用固定大小缓冲（32–64KB）流式读取，报告进度以支持停滞检测。
6. 每次尝试有独立 context；连接超时、停滞超时、用户取消均可中断并释放连接。

### FR-4 失败处理

1. 单次失败按 `retry_backoff` 退避重试，最多 `retries` 次。
2. 重试耗尽：把本地文件移动到 `failed_dir`（默认 `<watch>/../ftpup-failed`），
   子目录层级与上传一致（`preserve_relative_path` 决定，关闭时按文件名平铺）；
   目标已存在同名文件则追加 `.YYYYMMDD-HHMMSS` 后缀。
3. 移动成功 → 记录失败结果进入待上报队列；移动失败 → 日志 ERROR，
   文件留在原地下次重新走完整流程（防止丢文件）。
4. 移入 failed dir 的文件不再被扫描。

### FR-5 延时删除

1. `delete.enabled = true`（默认）时，上传成功后写入状态 `pending_delete[path] = uploaded_at`。
2. 后台定时（≤30s）检查 `now >= uploaded_at + delete.after_upload` 的条目并删除本地文件。
3. 删除失败：按 `delete.retry_interval` 重试；失败信息以警告形式并入下一封邮件；
   最终成功则移除状态条目，不额外发信。
4. `delete.enabled = false` 时永不删除本地文件；启动时清空存量 `pending_delete`，
   防止旧调度在开关重新打开后立即触发。

### FR-6 批次与邮件

1. 待上报队列持久化；`len(queue) >= report.batch_size`（默认 50）立即组批发送。
2. 距最后一次上传活动超过 `report.idle_flush`（默认 30m）且队列非空 → 发送。
3. `flush_on_shutdown=true` 时优雅关闭阶段若有队列则发送最后一封。
4. 邮件发送失败：保留队列，按 1m/5m/15m 退避重试，最多 5 次，之后日志 ERROR 并
   在后续批次中合并上报（不丢数据）。
5. 邮件内容：主题 `[ftpup] 批次 #<seq> 成功 <ok> / 失败 <fail>`；
   正文纯文本汇总 + 明细表；`csv_attachment=true` 时附 CSV（UTF-8 BOM，Excel 友好）。
6. 发送成功后 `batch_seq++`，给待上报历史行写入 `batch_seq` / `reported_at`，历史不删除。

### FR-7 状态与恢复

1. 运行状态与上传历史存入 SQLite（`general.state_db`，默认 `ftpup.state.db`）。
2. `upload_record` 同时承担待上报队列与永久历史：`reported_at IS NULL` 为待上报。
3. 启动加载数据库；损坏时备份为 `.corrupt-<ts>` 并以空库启动并告警。
4. 启动时对 `pending_delete` 校验文件是否仍存在；待上报记录直接沿用。
5. `history.retention_days > 0` 时定期清理已上报的旧历史；未上报记录永不清理。

### FR-8 生命周期

1. 优雅关闭：停止扫描与接受新任务 → 等待在途上传最多 30s →（可选）flush 邮件 → 写状态 → 退出。
2. Linux 响应 SIGINT/SIGTERM；Windows 响应服务 STOP 控制码与控制台 Ctrl+C。
3. 退出码：0 正常，2 配置错误，3 环境变量缺失，4 初始化失败。

### FR-9 部署子命令

1. `ftpup run [-config path]`：前台/服务内运行（Windows 服务即以此启动）。
2. `ftpup install [-config path] [-account <user>]`：注册 Windows 服务
   （名称 ftpup，显示名 "FTP Uploader"，自动启动，recovery：失败后 5s 重启×3，60s 重置计数）。
   非 Windows 平台返回“不支持”错误。
3. `ftpup uninstall`：停止并删除服务。
4. `ftpup version`：打印 version/commit/buildtime（ldflags 注入）。

## 6. 配置规格

### 6.1 ftpup.toml（含默认值）

```toml
[general]
timezone        = ""                  # 空=系统本地；例 "Asia/Shanghai"
log_file        = "logs/ftpup.log"    # 相对配置文件目录
log_level       = "info"              # debug|info|warn|error
log_max_size_mb = 10
log_max_backups = 5
state_db        = "ftpup.state.db"    # SQLite state/history database

[watch]
dir                     = ""          # 必填
recursive               = true
depth                   = 0           # 0=无限
ignore_patterns         = [".tmp", ".part", ".crdownload", "~$*", ".*"]
stability_seconds       = 15
scan_interval_seconds   = 5
include_existing        = true
ignore_zero_byte        = true

[remote]
protocol                  = "ftp"     # ftp|ftps|sftp
host                      = ""        # 必填
port                      = 0         # 0=按协议默认(21/21/990/22)
user                      = ""        # 必填
auth                      = "password"# password|key (仅 sftp)
password_env              = "FTPUP_FTP_PASSWORD"  # 变量名(不存值)
key_path                  = ""
key_passphrase_env        = "FTPUP_SFTP_KEY_PASSPHRASE"
host_key_check            = "skip"    # skip (已决策)
base_path                 = "/"       # 必填
passive                   = true      # 仅 ftp/ftps
tls                       = "explicit"# explicit|implicit (ftps); explicit-if-available (ftp，尽力 TLS)
insecure_skip_verify      = true      # 已决策
exist_policy              = "skip"    # skip|overwrite
preserve_relative_path    = false
atomic_upload             = true
mtime_tolerance_seconds   = 2
connect_timeout_seconds   = 15
stall_timeout_seconds     = 60
retries                   = 3
retry_backoff             = ["5s", "30s", "2m"]
concurrency               = 2
failed_dir                = ""        # 空=<watch>/../ftpup-failed

[delete]
enabled         = true   # false = 上传成功后保留本地文件
after_upload    = "5m"
retry_interval  = "1m"

[report]
batch_size        = 50
idle_flush        = "30m"
flush_on_shutdown = true
csv_attachment    = true

[history]
retention_days = 0                     # 0=永久；只清理已上报记录

[smtp]
host          = ""                    # 必填
port          = 587
mode          = "starttls"            # starttls|tls|plain
user          = ""
password_env  = "FTPUP_SMTP_PASSWORD"
from          = ""
to            = []
subject_prefix = "[ftpup]"
```

### 6.2 环境变量

| 变量 | 何时必需 |
|---|---|
| `FTPUP_FTP_PASSWORD` | protocol=ftp/ftps 且需要口令 |
| `FTPUP_SFTP_PASSWORD` | protocol=sftp 且 auth=password |
| `FTPUP_SFTP_KEY_PASSPHRASE` | protocol=sftp、auth=key 且私钥加密 |
| `FTPUP_SMTP_PASSWORD` | smtp.user 非空 |

## 7. 状态数据库规格

SQLite 数据库（`general.state_db`，默认 `ftpup.state.db`），`PRAGMA user_version = 1`。

```sql
meta(name TEXT PRIMARY KEY, value TEXT NOT NULL)          -- batch_seq 等
pending_delete(path TEXT PRIMARY KEY, uploaded_at INTEGER, attempts INTEGER)
upload_record(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  local_path TEXT, file_name TEXT, size INTEGER, mtime_ms INTEGER,
  status TEXT, remote_path TEXT, target TEXT,
  started_at INTEGER, finished_at INTEGER, attempts INTEGER, error TEXT,
  batch_seq INTEGER, reported_at INTEGER, created_at INTEGER
)
```

时间列存 Unix 毫秒。`upload_record.reported_at IS NULL` 表示待上报；批次成功后写入
`batch_seq` / `reported_at`，历史保留。`status` 取值：
`ok` | `skipped_same` | `skipped_exists` | `overwritten` | `failed`。

## 8. 邮件规格

主题：`[ftpup] 批次 #12 成功 48 / 失败 2`

正文（纯文本）：

```text
批次 #12
时间范围: 2026-11-10T15:00:00+08:00 ~ 2026-11-10T15:30:00+08:00
远程目标: sftp://backup@10.0.0.8:22/upload/inbox
统计: 成功 48 (含跳过 5) / 失败 2 / 待删除 3

序号 文件名            大小      状态   耗时   远程路径                    备注
1    a.csv             1.2 MB    ok     1.3s   /upload/inbox/a.csv         -
2    b.bin             4.0 GB    fail   -      -                           stall timeout after 3 attempts
```

CSV 列：`path,size,status,remote_path,started_at,finished_at,duration_ms,attempts,error`

## 9. 非功能需求

| 项 | 指标 |
|---|---|
| 常驻内存 | 空闲 <30MB；concurrency=2 上传大文件时增量 <16MB |
| 启动时间 | <1s |
| 空闲 CPU | 扫描间隔 5s 下可忽略 |
| 可靠性 | 断网/服务端无响应 60s 内断开；重启不丢待办 |
| 安全 | 口令不出现在配置文件、日志、邮件、进程参数中 |
| 可运维性 | 文件日志 + 服务/系统日志；子命令可安装/卸载/版本 |
| 兼容 | Windows 10/11 x64；Ubuntu 24.04 x64/arm64；静态二进制 |

## 10. 验收标准

- AC1 给定 watch dir 内出现新文件并保持 15s 不变，则被上传到 `base_path`。
- AC2 文件在 15s 窗口内继续写入，则不早于最后一次写入后 15s 才上传。
- AC3 远程存在同 size 同 mtime 文件，则不重复传输，结果记为 `skipped_same`。
- AC4 `exist_policy=skip` 且远程同名不同 size，则跳过并计为 `skipped_exists`。
- AC5 `exist_policy=overwrite` 且远程同名不同 size，则覆盖；过程中远程不出现半截文件。
- AC6 服务端无响应，单次尝试在 60s 停滞阈值内被中止，随后按 5s/30s/2m 重试 3 次。
- AC7 重试耗尽后文件出现在 `<watch>/../ftpup-failed/` 下与上传相同的相对路径
  （`preserve_relative_path=true` 时为相对子路径，否则为文件名），同名冲突带时间戳后缀。
- AC8 上传成功后 5m（±30s）本地文件被删除；删除失败会重试并出现在下一封邮件警告中。
- AC9 成功+失败累计 50 条后发出汇总邮件，含 CSV 附件且列名正确。
- AC10 不足 50 条且 30m 无新上传，则发出兜底邮件。
- AC11 进程在有待删除/待上报状态时重启，重启后继续删除与上报。
- AC12 未设置必需环境变量时，进程以退出码 3 退出且错误信息含变量名。
- AC13 Windows：`ftpup install` 后服务自动启动、停止后按恢复策略重启；`uninstall` 可移除。
- AC14 Ubuntu：systemd 启停正常，SIGTERM 触发优雅关闭。
- AC15 日志超过 10MB 轮转，最多保留 5 份。
- AC16 全程无口令出现在日志与本机配置文件中。

## 11. 已知限制

1. Windows 下“隐藏属性”文件不被识别（仅按命名规则忽略）。
2. 按决策跳过 SSH host key 校验与 FTPS 证书校验，存在中间人风险；仅适用于受控网络。
   尽力 TLS（`explicit-if-available`）还可能被伪造的 `AUTH TLS` 5xx 响应诱导降级为明文。
3. FTPS 强制 TLS 1.2（Min=Max=TLS1.2）：crypto/tls 的 TLS 1.3 大数据上传在特定服务器/路径上会 426 中断，TLS 1.2 正常；代价是不使用 TLS 1.3。
3. 完整性判定基于 size+mtime 稳定性，极少数场景（写入方长时间暂停后继续写）可能误判。
4. 无 HTTP 状态端点与热加载，运维依赖日志与服务状态。
5. 单远程目标（结构预留多目标，但当前仅一个生效）。
