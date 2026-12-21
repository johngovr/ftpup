# ftpup

目录监控上传守护进程：监控本地目录，等待文件“完整写入”后，通过 FTP / FTPS / SFTP
上传到远程路径，按策略处理已存在文件，上传成功延时删除本地文件，并按批次输出汇总
报告——默认直接写入日志（`report.delivery = "log"`），可选改为 SMTP 邮件
（`report.delivery = "email"`，正文 + CSV 附件）。常驻运行，支持 Windows 服务与
systemd。

对应文档：`.scratch/ftpup-daemon/spec.md`、`.scratch/ftpup-daemon/plan.md`、
`.scratch/ftpup-features/spec.md`（多目录 / 类型过滤 / 校验重试）、
`.scratch/notify-and-history/spec.md`（桌面通知 / 历史查询与统计）。

## 快速开始

```powershell
# 1. 准备配置与口令
Copy-Item ftpup.toml.example ftpup.toml
# 编辑 ftpup.toml 中的 watch.dir / remote（默认 report.delivery = "log"，无需 SMTP）
$env:FTPUP_FTP_PASSWORD = "..."

# 2. 构建
go build -o bin/ftpup.exe ./cmd/ftpup

# 3. 校验配置与监听目录（-env 可同时校验口令环境变量）
.\bin\ftpup.exe validate

# 4. 前台运行
.\bin\ftpup.exe run

# 5. 版本
.\bin\ftpup.exe version
```

Linux：

```bash
CGO_ENABLED=0 go build -o bin/ftpup ./cmd/ftpup
FTPUP_FTP_PASSWORD=... ./bin/ftpup validate -env
FTPUP_FTP_PASSWORD=... ./bin/ftpup run
```

## 子命令

| 命令 | 说明 |
|---|---|
| `ftpup run [-config path]` | 前台运行；Windows 服务也用它启动 |
| `ftpup install [-config path] [-account user]` | 注册 Windows 服务（自动启动，失败后 5s 重启 ×3，60s 重置计数） |
| `ftpup uninstall` | 停止并删除 Windows 服务 |
| `ftpup validate [-config path] [-env]` | 校验配置与监听目录；`-env` 额外校验口令环境变量 |
| `ftpup notify [-config path]` | 运行桌面通知代理（Windows / Linux；与 daemon 同一配置） |
| `ftpup notify install\|uninstall [-config path]` | 注册/移除当前用户登录自启动（Windows：HKCU Run；Linux：systemd user unit） |
| `ftpup history [-config path] [-db path] [-file text] [-days N] [-since t] [-until t] [-status s] [-limit N] [-json\|-csv]` | 只读查询上传历史 |
| `ftpup stats [-config path] [-db path] [-days N] [-since t] [-until t] [-json\|-csv]` | 按自然日统计传输量（默认 7 天） |
| `ftpup version` | 打印 version / commit / buildtime |

退出码：`0` 正常，`1` 运行失败，`2` 配置错误，`3` 必需环境变量缺失，`4` 初始化失败。
`history` / `stats` 库文件不存在或参数非法时退出码 2，无匹配记录时退出码 0。

历史查询与统计示例：

```bash
ftpup history -file report -days 7          # 文件名模糊搜索（大小写不敏感子串）
ftpup history -status failed -limit 10      # 按状态过滤，默认按完成时间倒序
ftpup history -since 2026-12-01 -until 2026-12-17 -json
ftpup stats -days 7                         # 每日传输量 + 合计 + 日均 + 峰值日
ftpup stats -since 2026-12-01 -until 2026-12-17 -csv
```

`history` / `stats` 只读打开数据库（不建表、不迁移），daemon 运行时也可查询；`-db`
覆盖 `general.state_db`（相对路径相对进程工作目录）。`stats` 的传输量只累计
`ok` 与 `overwritten` 的大小，`skipped_*` 与 `failed` 单独计数。

桌面通知代理（Windows / Linux）：

```powershell
# 注册当前用户登录自启动（无需管理员）
.\bin\ftpup.exe notify install -config C:\ftpup\ftpup.toml
# 立即启动代理（install 只写 Run 键，不启动当前进程）
Start-Process .\bin\ftpup.exe -ArgumentList "notify", "-config", "C:\ftpup\ftpup.toml"
# 取消自启动
.\bin\ftpup.exe notify uninstall
```

桌面通知代理（Linux / Ubuntu 24.04）：

```bash
# 依赖：notify-send（libnotify-bin，Ubuntu Desktop 默认已装）与可用的会话 D-Bus
# 写入 ~/.config/systemd/user/ftpup-notify.service 并 enable --now（无需 sudo）
ftpup notify install -config /etc/ftpup/ftpup.toml
systemctl --user status ftpup-notify.service
# 取消自启动并停止代理
ftpup notify uninstall
```

Linux 上代理通过 `notify-send --app-name=ftpup` 调用 freedesktop 通知服务，横幅由
GNOME 显示在顶部居中（位置由桌面环境决定，应用不可指定），并受系统“请勿打扰”与
通知设置影响。`notify install` 写入的 systemd 用户单元在 `graphical-session.target`
之后启动、失败自动重启；单实例锁位于 `$XDG_RUNTIME_DIR/ftpup-notify.lock`。
代理启动时会检查 `notify-send` 与会话总线，缺失时退出码 4 并在 `notify.log` 记录
原因；若登录初期通知服务尚未就绪，代理按指数退避（2s → 最长 60s）重试，不消耗
3 次显示失败额度。

**权限要求**：daemon 写通知事件，代理还要写 `displayed_at` / `attempts`，两者必须
能写同一个 `state_db`（含 `-wal` / `-shm`）与所在目录，且代理要能读取配置文件。
Ubuntu 上推荐让 `ftpup.service` 以**同一桌面用户**运行（见下文部署章节）；若服务
以系统用户 `ftpup` 运行，需自行配置共享组权限，否则代理会因数据库不可写而失败。

Windows 服务运行在 session 0，无法直接向用户桌面弹通知，因此由用户会话中的
`ftpup notify` 代理轮询事件并显示 toast；前台 `ftpup run` 与服务工作方式相同。
Linux 服务同样没有会话总线，必须依赖桌面用户会话中的 `ftpup notify` 代理显示通知。

### 配置文件查找

未指定 `-config` 时，按以下顺序查找 `ftpup.toml`，第一个存在者生效：

1. 当前工作目录 `./ftpup.toml`
2. 可执行文件所在目录 `<exe-dir>/ftpup.toml`

`validate`、`run`、`install` 使用同一套查找逻辑。显式 `-config` 指向不存在的文件会直接报错（退出码 2），不会回退到默认路径。

## 配置

完整示例见 `ftpup.toml.example`。关键项：

| 配置 | 默认 | 说明 |
|---|---|---|
| `watch.dir` | – | 单根监控目录；`watch.dirs` 无有效项时回退到它 |
| `watch.dirs` | 空 | 多根监控目录，优先于 `watch.dir`；无效项会被跳过 |
| `watch.recursive` / `depth` | `true` / `0` | 递归；`depth=0` 不限深度（对所有根生效） |
| `watch.ignore_patterns` | `[".tmp", ".part", ".crdownload", "~$*", ".*"]` | glob；以 `.` 开头且无通配符的按后缀匹配 |
| `watch.include_extensions` | `[]` | 只上传匹配的扩展名（如 `[".csv", ".xml"]`）；空 = 不过滤 |
| `watch.stability_seconds` | `15` | size+mtime 连续不变时长，满足即视为完整 |
| `watch.min_age_seconds` | `0` | 文件 mtime 至少经过该时长才可上传；`0` = 仅用稳定性窗口 |
| `watch.scan_interval_seconds` | `5` | 轮询间隔（fsnotify 仅加速） |
| `watch.include_existing` | `true` | 启动前存量文件是否参与上传 |
| `watch.ignore_zero_byte` | `true` | 忽略 0 字节文件 |
| `general.log_flush_interval` | `10s` | 日志周期刷盘间隔；`0` 关闭周期刷盘（轮转与退出仍会刷盘），负数非法 |
| `remote.protocol` | `ftp` | `ftp` / `ftps` / `sftp` |
| `remote.port` | `0` | `0` = 21 / 21 / 990 / 22；非默认端口直接填写 |
| `remote.auth` | `password` | SFTP 可用 `password` 或 `key` |
| `remote.tls` | `explicit` | `ftps`：`explicit` / `implicit`（必须加密）；`ftp` 设为 `explicit-if-available` 时优先显式 TLS，仅当服务器以 5xx 拒绝 `AUTH TLS` 时回退明文 |
| `remote.insecure_skip_verify` | `true` | TLS 证书校验策略；默认跳过（仅用于受控网络） |
| `remote.base_path` | 必填 | 远程基路径 |
| `remote.exist_policy` | `skip` | 远程同名不同内容时 `skip` / `overwrite` |
| `remote.preserve_relative_path` | `false` | 保留本地相对子路径（相对命中的 watch 根）；上传与 `ftpup-failed` 归档一致，关闭时两者都按文件名平铺 |
| `remote.atomic_upload` | `true` | 临时名上传后 rename；失败退化为直接覆盖 |
| `remote.response_timeout_seconds` | `60` | 握手/欢迎语、登录与特性协商、`Stat`/`MkdirAll`/`Rename`、数据连接建立等待的控制阶段超时；必须 `> 0`，超时按超时错误处理并重建连接；数据阶段仍由 `stall_timeout_seconds` 负责 |
| `remote.retries` / `retry_backoff` | `3` / `["5s","30s","2m"]` | 失败重试 |
| `remote.concurrency` | `2` | 并发上传数，每个 worker 独立连接 |
| `remote.verify_retries` | `0` | 上传后 size 校验失败时额外重试次数（容忍元数据延迟） |
| `remote.failed_dir` | 空 | 空 = `<watch>/../ftpup-failed` |
| `delete.enabled` | `true` | 上传成功后是否删除本地文件；`false` 保留全部本地文件 |
| `delete.after_upload` | `5m` | 上传成功后延时删除（`delete.enabled = true` 时生效） |
| `delete.skipped_same` | `true` | 远端已相同（`skipped_same`）时是否也删除本地文件；来源为 `skipped_same` 的删除以 WARN 记录并含本地路径 |
| `report.batch_size` / `idle_flush` | `50` / `30m` | 批次阈值与空闲兜底 |
| `report.delivery` | `log` | 批次汇总的输出去向：`log` 写日志；`email` 走 SMTP |
| `report.csv_attachment` | `true` | 邮件附件 CSV（仅 `delivery = "email"` 生效） |
| `history.retention_days` | `0` | 已上报历史的保留天数；`0` = 永久，未上报记录永不清理 |
| `notify.enabled` | `true` | 是否产生通知事件（Windows / Linux 有显示效果，其他平台静默） |
| `notify.events` | `["file", "batch"]` | 通知事件类型：单文件完成 / 批次发送成功 |
| `notify.include_skipped` | `false` | `skipped_same` / `skipped_exists` 是否也通知 |
| `notify.min_interval` | `5s` | 窗口内的单文件通知合并为一条汇总；失败与批次不合并 |
| `smtp.*` | – | 邮件服务器与收件人（仅 `report.delivery = "email"` 时必填） |

相对路径（`log_file`、`state_db`、`failed_dir`、`key_path`）相对**配置文件所在目录**解析；
`watch.dir` / `watch.dirs` 相对**进程工作目录**解析。未知字段、非法值会直接报错退出（退出码 2）。

监听根目录在**启动时**（以及 `ftpup validate` 时）做文件系统校验，`config.Load` 本身只做
语法检查：

- `watch.dirs` 优先；空项与重复项在加载归一化时丢弃，不存在或非目录的条目会告警并跳过。
- 若 `watch.dirs` 还有有效项，就使用这些项，`watch.dir` 被忽略。
- 若 `watch.dirs` 为空或全部无效，则回退到 `watch.dir`。
- 两者都没有有效项时退出码 2。
- `install` 只校验语法，不要求目录已存在，便于先装服务、后挂载数据目录。

### 环境变量

口令只从环境变量读取，缺失时启动失败（退出码 3）。变量名由配置决定：

| 变量 | 何时必需 |
|---|---|
| `FTPUP_FTP_PASSWORD` | `protocol=ftp/ftps` |
| `FTPUP_SFTP_PASSWORD` | `protocol=sftp` 且 `auth=password` |
| `FTPUP_SFTP_KEY_PASSPHRASE` | `protocol=sftp`、`auth=key` 且私钥加密 |
| `FTPUP_SMTP_PASSWORD` | `report.delivery = "email"` 且 `smtp.user` 非空 |

## 部署

### Windows 服务

```powershell
# 以管理员身份运行
$env:FTPUP_FTP_PASSWORD = "..."
.\bin\ftpup.exe install -config C:\ftpup\ftpup.toml
Start-Service ftpup
Get-Service ftpup
.\bin\ftpup.exe uninstall

# 桌面通知代理（当前用户会话，登录自启动）
.\bin\ftpup.exe notify install -config C:\ftpup\ftpup.toml
Start-Process .\bin\ftpup.exe -ArgumentList "notify", "-config", "C:\ftpup\ftpup.toml"
```

注意：注册表/服务环境变量需要在**系统环境变量**中设置（服务控制管理器不会继承当前
PowerShell 会话的临时变量）。可用 `setx /M FTPUP_FTP_PASSWORD "..."` 或“系统属性 →
环境变量”。`-account DOMAIN\user` 可指定运行账户。

### systemd (Ubuntu)

推荐（需要桌面通知时）：让服务和通知代理以同一个桌面用户运行，二者可直接共享
`state_db` 与配置权限，无需额外授权。

```bash
sudo install -d -o "$USER" -g "$USER" /etc/ftpup /var/lib/ftpup
sudo install -m 0755 bin/ftpup /usr/local/bin/ftpup
sudo install -m 0644 deploy/ftpup.service /etc/systemd/system/ftpup.service
sudo install -o "$USER" -g "$USER" -m 0600 ftpup.toml /etc/ftpup/ftpup.toml
sudo install -o "$USER" -g "$USER" -m 0600 ftpup.env.example /etc/ftpup/ftpup.env   # 填入真实口令
# 覆盖 deploy/ftpup.service 中的 User=ftpup / Group=ftpup
sudo systemctl edit ftpup   # 写入：[Service]\nUser=<你的桌面用户>\nGroup=<你的桌面用户>
sudo systemctl daemon-reload
sudo systemctl enable --now ftpup
sudo systemctl status ftpup
ftpup notify install -config /etc/ftpup/ftpup.toml
```

不需要桌面通知时也可继续使用独立的系统用户：

```bash
sudo useradd --system --no-create-home ftpup
sudo install -d -o ftpup -g ftpup /etc/ftpup /var/lib/ftpup
sudo install -m 0755 bin/ftpup /usr/local/bin/ftpup
sudo install -m 0644 deploy/ftpup.service /etc/systemd/system/ftpup.service
sudo install -o ftpup -g ftpup -m 0600 ftpup.toml /etc/ftpup/ftpup.toml
sudo install -o ftpup -g ftpup -m 0600 ftpup.env.example /etc/ftpup/ftpup.env   # 填入真实口令
sudo systemctl daemon-reload
sudo systemctl enable --now ftpup
sudo systemctl status ftpup
```

`SIGTERM`/`SIGINT` 触发优雅关闭：停止接受新任务，等待在途上传最多 30s，按配置 flush
最后一期报告，写状态后退出。

## 运行机制

1. **扫描**：启动时先解析生效根目录（`watch.dirs` 优先，无效回退 `watch.dir`）。之后每
   `scan_interval_seconds` 轮询一次（fsnotify 事件仅触发提前扫描），遍历这些根目录。文件
   size 与 mtime 连续 `stability_seconds` 不变、且 mtime 已满 `min_age_seconds` 才进入上传
   队列。存量文件以 mtime 作为稳定起点，因此老的存量文件可立即上传。`include_extensions`
   非空时只接收扩展名匹配的文件。
2. **上传**：`base_path` +（可选相对子路径）+ 文件名，相对路径按命中的 watch 根计算。
   `protocol = "ftp"` 且 `tls = "explicit-if-available"` 时先尝试 `AUTH TLS`；仅在服务器
   以 5xx 明确拒绝时回退明文并记录 WARN，TLS 握手/证书/网络错误不回退。`ftps` 始终
   强制加密。上传前 `Stat` 远程：size 相同且 mtime 差 ≤ 容差 → `skipped_same`；否则按
   `exist_policy` 记 `skipped_exists` 或覆盖。`atomic_upload` 先传临时名再 rename，
   rename 不支持时退化为直接覆盖并再次校验 size；`verify_retries > 0` 时 size 校验
   失败会按 0.5s 线性退避重试若干次。每次实际传输前写一条 INFO
   `upload begin local=... remote=... size=...`，与 `upload complete` 配对；跳过类结果
   不产生该 INFO。握手、欢迎语、登录与特性协商、`Stat`/`MkdirAll`/`Rename` 等控制阶段
   受 `response_timeout_seconds` 约束，超时按超时错误处理；数据阶段仍由
   `stall_timeout_seconds` 看门狗负责。操作遇到连接级错误（broken pipe/reset/EOF，以及
   Windows `wsasend`/`wsarecv`/`aborted by the software`）时丢弃缓存连接、下次操作自动
   重连；原子上传的临时名固定为 `<远端名>.ftpup-tmp`，上传前先尽力删除同名残留，避免
   中断运行留下孤儿临时文件。
3. **失败**：每次失败重建连接并按退避重试；耗尽后移动到 `failed_dir`，子目录层级与上传
   一致（`preserve_relative_path` 决定，关闭时按文件名平铺），同名冲突追加 `.YYYYMMDD-HHMMSS`。移动失败则留在原地，下一轮重新处理。
4. **删除**：`delete.enabled = true`（默认）时，上传成功类结果（ok/overwritten）写入
   `pending_delete`，到 `after_upload` 后删除本地文件；`skipped_same` 仅在
   `delete.skipped_same = true`（默认）时调度删除，其删除日志为 WARN 且包含本地路径，
   实际上传的删除日志保持 INFO。`skipped_exists` / `failed` 永不调度删除。删除失败按
   `retry_interval` 重试并将警告并入下一批报告。`delete.enabled = false` 时永不删除本地
   文件，启动时清空存量 `pending_delete` 行，防止旧调度残留。
5. **批次**：待上报队列持久化；达到 `batch_size` 或空闲 `idle_flush` 或关闭时 flush。
   空闲兜底每 120s 轮询一次，因此实际 flush 最多比 `idle_flush` 晚约 2 分钟。
   单个文件传输开始与完成各写一条 INFO 日志（`upload begin ...` / `upload complete local=... remote=...`）。
   报告正文两种模式完全一致；`delivery = "email"` 时邮件发送失败按 1m/5m/15m 退避，
   最多 5 次，之后合并进后续批次（不丢数据）；`delivery = "log"` 时 CSV 附件不适用，
   仅输出正文。
6. **状态与历史**：运行状态与上传历史存入 SQLite（默认 `ftpup.state.db`）。
   每个文件的最终结果写一行 `upload_record`；批次报告发出后才标记
   `reported_at`，历史不删除。`pending_delete` / `batch_seq` 同库持久化；数据库
   损坏时备份为 `*.corrupt-<ts>` 并以空库启动。
7. **桌面通知**：daemon 在单文件结果落库后、批次报告发送成功并完成批次标记后写入
   `notification` 事件（schema v2，纯增量迁移）。`ftpup notify` 在用户会话轮询事件：
   Windows 调用 PowerShell 的 Windows.UI.Notifications（右下角，由系统决定），
   Linux 调用 `notify-send`（GNOME 顶部居中，由系统决定）；`notify.min_interval` 内的
   单文件事件合并为汇总，失败与批次事件不合并；显示失败最多重试 3 次，通知服务尚未
   就绪时（如刚登录）按 2s → 最长 60s 指数退避且不计入重试额度。事件在显示 1 天后或
   创建 7 天后清理；通知是旁路能力，写入失败不影响上传与批次发送。
8. **历史查询**：`ftpup history` / `ftpup stats` 只读打开 state database，支持文件名
   模糊搜索、时间范围、状态过滤与 JSON/CSV 输出；`stats` 按配置时区的自然日聚合，
   传输量只累计 `ok` + `overwritten`。

## 日志与排障

- 文件日志默认 `logs/ftpup.log`，10MB × 5 轮转；级别 `debug|info|warn|error`。
- 日志按 `general.log_flush_interval`（默认 `10s`）周期刷盘，`0` 关闭周期刷盘；轮转与
  退出时会刷盘。刷盘失败不中断主流程，但会以 `[ERROR] log sync ...` 写到 stderr。
- Windows 服务日志还会出现在“事件查看器 → Windows 日志 → 应用程序”。
- 常见问题：
  - 退出码 2：配置语法/未知字段/非法值。检查报错中的字段名。
  - 退出码 3：缺少环境变量。报错会给出变量名。
  - 文件一直不上传：确认没有命中 ignore 规则、不是 0 字节、已稳定满
    `stability_seconds`；看日志中的 `scan` / `fsnotify` 输出。
  - 上传挂起或报超时：握手/登录/`Stat` 等控制阶段受 `remote.response_timeout_seconds`
    约束，超过即报可分类超时并重建连接；服务器磁盘休眠等场景下次重试会用新连接。
    数据阶段的停滞仍由 `remote.stall_timeout_seconds` 判定。
  - 日志出现 `wsasend`/`wsarecv`/`aborted by the software`/`forcibly closed` 等：判定为
    连接失效并丢弃缓存连接，下一次操作自动重连；每次失败重试前都会关闭并重建 Target。
  - 上传后本地未删除：文件在 `pending_delete` 中等待 `after_upload`；来源为
    `skipped_same` 的删除记录为 WARN（含本地路径），实际上传的为 INFO。删除失败会在日志
    与下一批报告中提示。
  - 日志反复出现 `report idle wait idle=... threshold=... pending=...`：待上报批次还没到
    `idle_flush` 兜底阈值，守护每 120s 轮询一次并记录；这是正常等待而非错误。想更早出
    批次就调小 `report.idle_flush`。
  - 日志出现 `preserve_relative_path=false: files under ... will be uploaded to ...`：
    监控根下存在子目录，而镜像子路径默认关闭，这些文件只会按文件名平铺到 `base_path`。
    需要保留本地层级时设 `remote.preserve_relative_path = true`（`validate` 也会给出
    同一提示，但退出码仍为 0）。
  - 文件移到 `failed_dir`：查看批次报告或日志中的错误；修复后把文件移回 watch dir 即可。
  - 桌面没有弹通知：确认 `notify.enabled = true`、用户会话里 `ftpup notify` 正在运行
    （Windows `notify install` 只写自启动键，不会立即启动；Linux 会 enable --now），
    并检查系统通知设置（Linux 还需检查 GNOME“请勿打扰”）。代理日志在 `logs/notify.log`。
    服务模式下 daemon 自身不能弹窗，必须由代理显示。
  - Linux 代理退出码 4 / 日志提示 `notify-send not found`：安装 `libnotify-bin`；
    提示 `no session bus`：在图形会话内启动代理（systemd user 服务会继承会话总线），
    不要在没有 `DBUS_SESSION_BUS_ADDRESS` / `XDG_RUNTIME_DIR` 的 SSH 会话中手动运行。
  - Linux 代理日志提示 database locked / permission denied：daemon 与代理不是同一用户
    且 `state_db` 权限不足，按“systemd (Ubuntu)”以同一桌面用户运行服务，或配置共享组。
  - `history` / `stats` 报数据库不存在：错误信息会打印解析到的路径，检查 `-config`
    是否指向右侧配置或显式传入 `-db`；历史查询只读，不会新建数据库。
  - `history` / `stats` 看不到旧记录：`history.retention_days > 0` 时已上报旧行会被清理，
    只保留保留期内的数据。
- 密码不会写入配置文件、日志、邮件或进程参数。口令从环境变量读出后封装为
  `config.Secret`，只有认证调用点的 `Reveal()` 能取到明文；任何日志/错误/报告
  格式化（含 `%s`、`%v`、`%q`、JSON）都只会渲染 `***`。日志器本身不再改写正文，
  因此路径、计数器等普通文本不会被误伤。

## 已知限制

- Windows 下仅按命名规则忽略隐藏文件（不读取隐藏属性）。
- `delete.enabled = false` 时 watch dir 只增不减，需自行管理本地磁盘空间；
  重启后所有存量文件会重新 Stat 远程（通常命中 `skipped_same`/`skipped_exists`，
  不重传但会写入历史行）。
- 按决策跳过 SFTP host key 与 FTPS 证书校验，仅适用于受控网络。
- `tls = "explicit-if-available"` 是尽力加密：主动攻击者伪造 `AUTH TLS` 的 5xx 响应可
  诱导回退明文；对安全要求高的场景请使用 `ftps` 强制加密。
- 连接级错误（broken pipe/reset/EOF/Windows `wsasend`/`wsarecv`）会触发缓存连接失效并
  重连，且每次失败重试前重建 Target/连接；极端情况下（服务器静默半开连接）仍可能需要
  重启进程。控制阶段另有 `remote.response_timeout_seconds` 兜底。
- FTPS 的 TLS 上限为 1.2：crypto/tls 的 TLS 1.3 大文件上传在某些服务器/网络路径上会
  得到服务端 426 中断，而 TLS 1.2 传输正常；因此主动将 MaxVersion 限定为 TLS 1.2。
- FTP 使用被动模式；`passive=false` 暂未实现（该字段保留）。
- 完整性判定基于 size+mtime，写入方长时间暂停后继续写可能被误判；可调大
  `stability_seconds` 或设置 `min_age_seconds` 降低风险。
- `include_extensions` 仅按文件扩展名过滤，不解析 MIME/内容类型；无扩展名文件需用
  `ignore_patterns` 或将其显式排除。
- 校验仅比较远程 size，不做内容哈希（FTP 无标准化校验命令）；`verify_retries` 只缓解
  元数据延迟，不保证内容一致。
- 无 HTTP 状态端点、无配置热加载、当前仅一个生效远程目标。
- 桌面通知支持 Windows 与 Linux；需要用户会话中运行 `ftpup notify`（未运行时事件保留
  最多 7 天，代理启动后补显）。Windows toast 以 Windows PowerShell 的 AppID 显示；
  Linux 依赖 `notify-send`（`libnotify-bin`）与 freedesktop 通知服务，GNOME 横幅显示在
  顶部居中（位置由桌面环境决定，非应用可控），并受系统通知/“请勿打扰”设置影响。
  macOS 等其他平台 `notify` 命令退出码 2。Linux 上 daemon 与代理需使用同一用户（或
  自行配置共享组权限）以共享 `state_db`。
- `history` / `stats` 只能查询 `history.retention_days` 保留期内的记录；文件名模糊
  匹配使用 SQLite `LIKE`，ASCII 大小写不敏感。

## 构建与测试

```bash
make build       # bin/ftpup
make test        # go test ./...
make vet         # go vet ./...
make dist        # dist/ 下 windows/amd64、linux/amd64、linux/arm64
```

Windows PowerShell 等价：`.\build.ps1 build|test|vet|dist`。Linux shell 等价：
`./build.sh build|test|vet|clean|dist`（版本号注入与交叉编译与 build.ps1 一致）。

## 验收对照（spec 第 10 节）

自动化覆盖：

| AC | 覆盖 |
|---|---|
| AC1/AC2 | `internal/scanner` 稳定性窗口测试；`internal/app` 端到端 |
| AC3/AC4/AC5 | `internal/app` skipped_same / skipped_exists / overwrite 测试 |
| AC6/AC7 | `internal/app` 重试耗尽与 failed 目录（含时间戳后缀）测试；上传层停滞看门狗 |
| AC8 | `internal/app` 延时删除测试 |
| AC9/AC10/AC11 | `internal/mailer` 批次格式；`internal/app` 批次/状态恢复逻辑 |
| AC12 | `internal/config` 缺失环境变量测试 |
| AC15 | lumberjack 配置（10MB × 5） |
| AC16 | 配置/日志/邮件不含口令；`config.Secret` 全格式化动词与 JSON 均脱敏，日志正文原样保留 |

手工项：

- AC13：Windows 上 `ftpup install` → `Start-Service ftpup` → 停止后确认按恢复策略重启 →
  `ftpup uninstall`。
- AC14：Ubuntu 上 `systemd-analyze verify deploy/ftpup.service`，`systemctl start/stop`，
  确认 `SIGTERM` 优雅关闭。
- 内存抽查：空载 `Get-Process ftpup` / `ps -o rss` 常驻 <30MB。

桌面通知与历史查询手工冒烟：

- 前台与服务两种模式下各触发一次单文件上传与一次批次发送，确认分别出现单文件通知
  （文件名/大小/耗时/状态）与批次通知（批次号/文件数/总大小/耗时/成功·失败·跳过/待删除）；
  Windows 在右下角 toast 区域，Linux/GNOME 在顶部居中通知横幅。
- 连续上传多个小文件，确认 `min_interval` 内合并为“已上传 N 个文件，共 X”；失败事件
  单独立即弹出。
- `ftpup notify install` 后重新登录确认代理自启（Linux 用
  `systemctl --user status ftpup-notify.service` 与 `~/.config/systemd/user/ftpup-notify.service`
  确认，Windows 确认 Run 键）；重复启动代理确认第二个实例直接退出。
- Linux：无 `notify-send` 或会话总线时启动代理退出码 4 并给出明确提示；在一次上传后
  重启代理确认未显示事件补显；注销登录初期事件不因通知服务未就绪而丢失。
- `ftpup history -file <name>`、`ftpup history -json`、`ftpup stats -days 7` 输出正常；
  删除库文件后执行 `ftpup history` 确认退出码 2。
