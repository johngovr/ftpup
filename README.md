# ftpup

目录监控上传守护进程：监控本地目录，等待文件“完整写入”后，通过 FTP / FTPS / SFTP
上传到远程路径，按策略处理已存在文件，上传成功延时删除本地文件，并按批次输出汇总
报告——默认直接写入日志（`report.delivery = "log"`），可选改为 SMTP 邮件
（`report.delivery = "email"`，正文 + CSV 附件）。常驻运行，支持 Windows 服务与
systemd。

对应文档：`.scratch/ftpup-daemon/spec.md`、`.scratch/ftpup-daemon/plan.md`、
`.scratch/ftpup-features/spec.md`（多目录 / 类型过滤 / 校验重试）。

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
| `ftpup version` | 打印 version / commit / buildtime |

退出码：`0` 正常，`1` 运行失败，`2` 配置错误，`3` 必需环境变量缺失，`4` 初始化失败。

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
| `remote.protocol` | `ftp` | `ftp` / `ftps` / `sftp` |
| `remote.port` | `0` | `0` = 21 / 21 / 990 / 22；非默认端口直接填写 |
| `remote.auth` | `password` | SFTP 可用 `password` 或 `key` |
| `remote.tls` | `explicit` | `ftps`：`explicit` / `implicit`（必须加密）；`ftp` 设为 `explicit-if-available` 时优先显式 TLS，仅当服务器以 5xx 拒绝 `AUTH TLS` 时回退明文 |
| `remote.insecure_skip_verify` | `true` | TLS 证书校验策略；默认跳过（仅用于受控网络） |
| `remote.base_path` | 必填 | 远程基路径 |
| `remote.exist_policy` | `skip` | 远程同名不同内容时 `skip` / `overwrite` |
| `remote.preserve_relative_path` | `false` | 保留本地相对子路径（相对命中的 watch 根） |
| `remote.atomic_upload` | `true` | 临时名上传后 rename；失败退化为直接覆盖 |
| `remote.retries` / `retry_backoff` | `3` / `["5s","30s","2m"]` | 失败重试 |
| `remote.concurrency` | `2` | 并发上传数，每个 worker 独立连接 |
| `remote.verify_retries` | `0` | 上传后 size 校验失败时额外重试次数（容忍元数据延迟） |
| `remote.failed_dir` | 空 | 空 = `<watch>/../ftpup-failed` |
| `delete.enabled` | `true` | 上传成功后是否删除本地文件；`false` 保留全部本地文件 |
| `delete.after_upload` | `5m` | 上传成功后延时删除（`delete.enabled = true` 时生效） |
| `report.batch_size` / `idle_flush` | `50` / `30m` | 批次阈值与空闲兜底 |
| `report.delivery` | `log` | 批次汇总的输出去向：`log` 写日志；`email` 走 SMTP |
| `report.csv_attachment` | `true` | 邮件附件 CSV（仅 `delivery = "email"` 生效） |
| `history.retention_days` | `0` | 已上报历史的保留天数；`0` = 永久，未上报记录永不清理 |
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
```

注意：注册表/服务环境变量需要在**系统环境变量**中设置（服务控制管理器不会继承当前
PowerShell 会话的临时变量）。可用 `setx /M FTPUP_FTP_PASSWORD "..."` 或“系统属性 →
环境变量”。`-account DOMAIN\user` 可指定运行账户。

### systemd (Ubuntu)

```bash
sudo useradd --system --no-create-home ftpup
sudo install -d -o ftpup -g ftpup /etc/ftpup /var/lib/ftpup
sudo install -m 0755 bin/ftpup /usr/local/bin/ftpup
sudo install -m 0644 deploy/ftpup.service /etc/systemd/system/ftpup.service
sudo install -m 0600 ftpup.toml /etc/ftpup/ftpup.toml
sudo install -m 0600 ftpup.env.example /etc/ftpup/ftpup.env   # 填入真实口令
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
   失败会按 0.5s 线性退避重试若干次。操作遇到连接级错误（broken pipe/reset/EOF）时
   丢弃缓存连接、下次操作自动重连；原子上传的临时名固定为 `<远端名>.ftpup-tmp`，
   上传前先尽力删除同名残留，避免中断运行留下孤儿临时文件。
3. **失败**：每次失败重建连接并按退避重试；耗尽后移动到 `failed_dir`，保留相对路径，
   同名冲突追加 `.YYYYMMDD-HHMMSS`。移动失败则留在原地，下一轮重新处理。
4. **删除**：`delete.enabled = true`（默认）时，上传成功类结果（ok/skipped/overwritten）
   写入 `pending_delete`，到 `after_upload` 后删除本地文件；失败按 `retry_interval`
   重试并将警告并入下一批报告。`delete.enabled = false` 时永不删除本地文件，启动时
   清空存量 `pending_delete` 行，防止旧调度残留。
5. **批次**：待上报队列持久化；达到 `batch_size` 或空闲 `idle_flush` 或关闭时 flush。
   报告正文两种模式完全一致；`delivery = "email"` 时邮件发送失败按 1m/5m/15m 退避，
   最多 5 次，之后合并进后续批次（不丢数据）；`delivery = "log"` 时 CSV 附件不适用，
   仅输出正文。
6. **状态与历史**：运行状态与上传历史存入 SQLite（默认 `ftpup.state.db`）。
   每个文件的最终结果写一行 `upload_record`；批次报告发出后才标记
   `reported_at`，历史不删除。`pending_delete` / `batch_seq` 同库持久化；数据库
   损坏时备份为 `*.corrupt-<ts>` 并以空库启动。

## 日志与排障

- 文件日志默认 `logs/ftpup.log`，10MB × 5 轮转；级别 `debug|info|warn|error`。
- Windows 服务日志还会出现在“事件查看器 → Windows 日志 → 应用程序”。
- 常见问题：
  - 退出码 2：配置语法/未知字段/非法值。检查报错中的字段名。
  - 退出码 3：缺少环境变量。报错会给出变量名。
  - 文件一直不上传：确认没有命中 ignore 规则、不是 0 字节、已稳定满
    `stability_seconds`；看日志中的 `scan` / `fsnotify` 输出。
  - 上传后本地未删除：文件在 `pending_delete` 中等待 `after_upload`；删除失败会在日志
    与下一批报告中提示。
  - 文件移到 `failed_dir`：查看批次报告或日志中的错误；修复后把文件移回 watch dir 即可。
- 密码不会写入配置文件、日志、邮件或进程参数；日志中出现的已注册口令会被替换为 `***`。

## 已知限制

- Windows 下仅按命名规则忽略隐藏文件（不读取隐藏属性）。
- `delete.enabled = false` 时 watch dir 只增不减，需自行管理本地磁盘空间；
  重启后所有存量文件会重新 Stat 远程（通常命中 `skipped_same`/`skipped_exists`，
  不重传但会写入历史行）。
- 按决策跳过 SFTP host key 与 FTPS 证书校验，仅适用于受控网络。
- `tls = "explicit-if-available"` 是尽力加密：主动攻击者伪造 `AUTH TLS` 的 5xx 响应可
  诱导回退明文；对安全要求高的场景请使用 `ftps` 强制加密。
- 连接级错误（broken pipe/reset/EOF）会触发缓存连接失效并重连；极端情况下（服务器
  静默半开连接）仍可能需要重启进程。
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
- 无历史查询子命令；上传历史需用 SQLite 工具查看。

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
| AC16 | 配置/日志/邮件不含口令；日志脱敏 |

手工项：

- AC13：Windows 上 `ftpup install` → `Start-Service ftpup` → 停止后确认按恢复策略重启 →
  `ftpup uninstall`。
- AC14：Ubuntu 上 `systemd-analyze verify deploy/ftpup.service`，`systemctl start/stop`，
  确认 `SIGTERM` 优雅关闭。
- 内存抽查：空载 `Get-Process ftpup` / `ps -o rss` 常驻 <30MB。
