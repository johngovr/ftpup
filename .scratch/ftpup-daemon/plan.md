# Plan: ftpup 实现计划

- 对应 spec: ./spec.md
- 工具链: Go 1.27.2（go.mod 固定 `go 1.27.2`）
- 原则: 不编码阶段只做文档；实现按里程碑推进，每个里程碑可独立验证

## 0. 仓库与骨架

任务：

1. `git init -b main`（在 D:\dev\prjs\ftpup）— 已完成
2. 在 `D:\dev\prjs\.gitignore` 追加 `/ftpup/` — 已完成
3. `go mod init github.com/johngovr/ftpup`，go.mod 写 `go 1.27.2` — 已完成
4. 建立目录：cmd/ftpup, internal/{config,scanner,uploader,state,mailer,logging,service,app},
   deploy/，以及 ftpup/.gitignore（bin/ dist/ logs/ *.state.json *.tmp）
5. 引入依赖并由 `go mod tidy` 固定版本（版本以 go.sum 为准，不预先写死）：
   fsnotify、jlaffaye/ftp、pkg/sftp、golang.org/x/crypto、BurntSushi/toml、
   natefinch/lumberjack.v2、goftp/server（仅测试）

验证：`go build ./...` 空骨架通过；`git log` 有一条初始提交（是否提交由你决定）。

## 1. M1 配置与日志

- internal/config：结构体映射、默认值、相对路径解析、未知字段检测、跨字段校验
  （协议/端口/auth/ENV 依赖）、fail fast 退出码 2/3。
- internal/logging：lumberjack + 级别包装（Debug/Info/Warn/Error），口令脱敏。
- 单元测试：合法/非法配置、ENV 缺失、相对路径、默认值。

验证：`go test ./internal/config ./internal/logging`

## 2. M2 状态层

- internal/state：Load/Save（tmp+rename+fsync）、互斥、损坏备份、增删查
  pending_delete / pending_report、batch_seq。
- 单元测试：原子性（模拟 rename 失败）、损坏恢复、并发读写、重启往返。

验证：`go test ./internal/state`

## 3. M3 扫描器

- internal/scanner：定时扫描（可注入时钟）、递归/深度、ignore 规则、
  failed 目录排除、稳定性状态机、fsnotify 加速（可关闭）、事件通道输出 eligible。
- 单元测试（临时目录 + fake clock）：15s 判定、窗口内改动重置、0 字节、隐藏文件、
  存量文件、递归与深度、failed 目录排除。

验证：`go test ./internal/scanner`

## 4. M4 上传层

- internal/uploader：`Target` 接口（Stat/MkdirAll/Upload/Rename/Close）、
  `NewTarget(cfg)` 工厂、错误归一化（ErrNotExist/ErrTimeout/ErrStalled）。
- ftp.go：被动/主动、FTPS explicit/implicit、跳过证书校验、SIZE/MDTM、
  rename、单连接每 worker、重连。
- sftp.go：ssh password/key、跳过 host key、stat/mkdirall/rename、每 worker 连接。
- 进度看门狗：读取包装器重置计时器；停滞触发 context cancel + 关闭连接。
- fake.go：内存 fake（记录调用，可注入失败/延迟）供 app 测试。
- 集成测试：进程内 fake FTP（goftp/server）与 fake SFTP。

验证：`go test ./internal/uploader`

## 5. M5 编排（app）

- 队列（FIFO + 在途去重 + 并发 worker）、批次计数、重试退避、
  failed 目录移动（含时间戳后缀）、延时删除定时器、批量/空闲 flush 触发、
  优雅关闭（30s 在途等待 + 可选 flush）。
- fake SMTP（进程内 listener）用于批次邮件测试。
- 集成测试：AC1/AC2/AC3/AC4/AC5/AC7/AC8/AC9/AC10/AC11 的进程内版本。

验证：`go test ./internal/app`

## 6. M6 邮件

- internal/mailer：starttls/tls/plain 三种连接、主题/正文/CSV 生成、
  CRLF 行尾、UTF-8 BOM（CSV）、发送失败退避。
- 单元测试：正文格式快照、CSV 列与转义、主题计数、失败重试。

验证：`go test ./internal/mailer`

## 7. M7 服务与子命令

- internal/service：windows svc handler（Start/Stop/Interrogate）、
  install（CreateService + ChangeServiceConfig2 recovery）、uninstall；
  非 Windows 返回不支持。
- cmd/ftpup/main.go：run/install/uninstall/version，flag 解析，退出码约定。
- Linux：信号处理、systemd 模板 `deploy/ftpup.service`。
- 手工验证：Windows 服务 install/start/stop/uninstall；Linux 以 `systemd-analyze verify` 校验模板。

验证：`go build ./...`；Windows 本机安装-启动-停止-卸载一次。

## 8. M8 打包、示例与文档

- Makefile（build/test/vet/dist）与 build.ps1（等价）：
  `CGO_ENABLED=0`，ldflags 注入 version/commit/buildtime，输出 dist/
  windows/amd64、linux/amd64、linux/arm64（命名带版本与后缀）。
- `ftpup.toml.example`、`ftpup.env.example`。
- README.md（中文）：快速开始、配置项表、环境变量、Windows/systemd 部署、
  排障（常见错误码、日志位置、failed 目录处理）。
- GLOSSARY.md（spec 第 3 节术语）。

验证：`make dist` 产物可执行；`make vet test` 全绿。

## 9. M9 收尾验证

- `go vet ./...`、`go test ./...`、`go build ./...`
- 逐条核对 spec 第 10 节 AC1–AC16（能自动化的自动化，手工项记录在 README 的验证章节）
- 内存抽查：Windows 任务管理器 / Linux `ps -o rss`，空载 <30MB

## 依赖与版本策略

- go.mod 固定 `go 1.27.2`；所有依赖取其当前稳定版，实际版本记录在 go.sum。
- 升级依赖时重跑 vet/test，并确认三平台交叉编译。

## 风险与缓解

| 风险 | 缓解 |
|---|---|
| FTP 实现差异（MDTM/SIZE/rename 不可用） | 能力探测 + 降级路径（D7/D6），日志说明降级原因 |
| SFTP 长连接被中间设备断开 | 每 worker 独立连接 + 失败重建 + 停滞检测 |
| 状态文件并发/损坏 | 单写者 + 互斥 + tmp/rename + 损坏备份 |
| 大量小文件导致扫描开销 | 只保留候选表项，处理完即移除；5s 扫描间隔可调 |
| 邮件服务不可用导致队列膨胀 | 队列持久化 + 退避重试 + 状态文件不丢 |
| 误删本地文件 | 仅删除“上传成功且已过 5m”记录在案的文件；删除前再次 Stat 校验 |

## 完成定义（DoD）

1. AC1–AC16 全部通过（含手工部署项记录）。
2. `go vet ./...`、`go test ./...`、`make dist` 在 Windows 本机通过。
3. 三平台产物可启动并打印 `ftpup version`。
4. README 能让新人在 Windows/Ubuntu 上从零完成部署。
5. 无任何口令出现在仓库文件、日志与样例配置中。
