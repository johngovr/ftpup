# 素材：面板内配置查看 / 修改 / 保存 / 生效

- 状态: grilling（未定型，无 spec、无 ADR；仅本素材 + 访谈）
- 日期: 2026-12-19
- 关联: `.scratch/desktop-ui/spec.md`、`docs/adr/0005-desktop-panel-and-control-channel.md`、`README.md`「已知限制」
- 分支: （待定）

## Problem Statement

桌面面板（`internal/web`）目前是**只读**的：展示上传历史 / 每日统计 / 近期通知 /
运行状态，控制仅限功能级（pause/resume/retry-now/flush-now）与进程级启停。
用户希望在这个窗口界面里**查看、修改、保存配置项**，并让改动**立即生效**
（对无法热生效的项，退而求其次为**重启生效**）。

这是一次对既有决策的**推翻**：ADR-0005 与 README「已知限制」都明确写了
*面板为只读：不能编辑配置或口令* 且 *无配置热加载，当前仅一个生效远程目标*。
因此它理应新开一份 ADR（修订 0005），而不是给现有 API 悄悄加一个写端点。

## 约束（红线，不可破）

1. **三平台纯 Go 交叉编译**（windows/amd64、linux/amd64、linux/arm64，`CGO_ENABLED=0`）
   必须保持成立（ADR-0004/0005）。不得引入任何 cgo GUI 依赖。
2. **口令永不落配置文件 / 日志 / 邮件 / 进程参数**：口令只从环境变量读，封装为
   `config.Secret`，全格式化动词脱敏。→ 面板能**看**到「已设置 / 未设置」，
   但**不能编辑、不能回写**口令。
3. **面板只监听回环 + 随机 token + `Host`/`Origin` 校验**；写端点（保存配置）
   必须沿用 `POST + 同源 + token`，且比只读端点更谨慎（攻击面升级）。
4. **daemon 位于 session 0 / 无会话总线，自身不能显示 UI**；UI 只在交互用户会话。

## 事实（来自代码，供访谈使用，不问用户）

- **两个进程都读配置**：
  - daemon 消费 `watch.*` / `remote.*` / `delete.*` / `report.*` / `notify.*` /
    `history.*` / `smtp.*` / `general.*`；
  - agent（`cmd/ftpup/agent.go:69-127`）消费 `general.state_db`、`general.location`、
    `general.log_file`、`notify.min_interval`、`control.enabled`、`ui.enabled`、
    `ui.listen`、`ui.tray`、`ui.open_browser`。
- **daemon 对配置的消费是混的**（`internal/app/app.go`）：
  - **构造时快照**：scanner 配置（`scanner.New`，app.go:131）、worker 数量
    （`cfg.Remote.Concurrency`，app.go:326）——改了这两个字段，即使重启逻辑
    也需重建，简单换 `a.cfg` 不生效；
  - **运行时活读**：`Report.BatchSize`、`Report.IdleFlush`、`Delete.*`、
    `Notify.*`、`Remote.ExistPolicy`、`Remote.MTIME*`、`Remote.AtomicUpload`、
    `History.RetentionDays`、`RemoteURL()`——这些字段若把 `a.cfg` 整体替换，
    下一轮即生效。
  - → **"立即生效"不是一个二值属性**：同一份配置里，不同字段的生效成本不同。
- **控制通道是现成的 seam**：`internal/control` 是 daemon↔agent 的本机 IPC
  （Linux unix socket `0600` / Windows 命名管道限当前用户），换行分隔 JSON，
  现有动词 `pause/resume/retry-now/flush-now/status`，响应固定
  `{"ok","message","data"}`。新增一个「配置级」动词是自然的扩展点。
- **无配置热加载机制**：daemon 启动时 `config.Load` 一次，运行时无文件监听、
  无 reload。要热生效必须先做**机制**，不是 UI 问题。
- **配置文件查找与路径语义**：未指定 `-config` 时按 cwd → exe 目录查找；
  相对路径（`log_file`/`state_db`/`failed_dir`/`key_path`）相对**配置文件所在目录**，
  `watch.dir`/`watch.dirs` 相对**进程工作目录**。回写必须保持这些语义不变。
- **校验分两段**：`config.Load` 只做语法 + 未知字段校验；watch 根目录在
  **启动时 / validate 时**才做文件系统校验。→「保存」前应复用 `Load` 逻辑
  拒绝非法值（退出码 2 那套），但根目录有效性只有目标机器知道。
- **权限**：`/etc/ftpup/ftpup.toml` 常为服务账户 / root 所有，而面板以桌面用户
  运行 → 保存可能因权限失败。这与「进程级启停无权限时置灰并说明原因」同类。
- **配置文件带注释**：`ftpup.toml.example` 有大量行内注释；`BurntSushi/toml`
  从 struct 整体重新 marshal 会**丢注释**。

## Design tree

**Round 1 frontier（无前置依赖，现在即可问）**

- Q1 暴露范围：全部 `ftpup.toml` vs curated 子集
- Q2 热生效 seam：控制通道 `reload` vs 文件 watch vs 仅重启
- Q4 口令：确认只读掩码（不可编辑）
- Q5 回写保真：保注释 vs 整体规范重排（丢注释）
- Q6 保存失败（权限/校验）时的面板行为
- Q7 界面位置：新 tab「配置」

**Deferred（依赖 Round 1，下一轮）**

- 写入方与热生效分工（依赖 Q2 选定 seam）：谁写文件（agent/daemon）、
  daemon 字段谁 reload、`ui.*`（agent 字段）如何生效（需重启 agent？）
- 热生效/需重启的**字段清单**（依赖 Q2）：逐字段标注 `hot` / `rebuild` / `restart`，
  含 scanner、worker pool、`ui.listen`、`state_db`、`general.*`。
- 写回的实现方式（依赖 Q5）：整体 marshal vs 定点替换。
- 校验失败与并发保存（保存时 daemon 正在跑、文件被外部同时修改）。
- 是否需要新控制动词 `reload` 与 `reload-status`（依赖 Q2/Q3）。
- ADR：新开一份修订 0005（依赖全部定型）。

## Round 1 决策（2026-12-19）

- **Q1 暴露范围**：暴露**全部**配置项；界面须**明确区分「可引起重启项」与「普通项」**；
  口令类（脱敏）项只显示、不可改；按字段类型分配合适编辑控件（输入 / 下拉 / 可编辑下拉），
  带输入建议提示并**即时校验合法性**。
- **Q2 热生效 seam**：控制通道新增 `reload` 动词（面板先写文件，再令 daemon 重读）。
- **Q3 口令**：只读（已设置 / 未设置），不可编辑、绝不回写。
- **Q4 回写保真**：定点替换，保留注释与排版（`BurntSushi` 整体 marshal 会丢注释）。
- **Q5 保存失败**：原子写（临时文件 + rename），失败显式提示原因，原文件不变。
- **Q6 界面位置**：现有面板新增「配置」tab。

## Round 2 决策（2026-12-19）

- **Q7 写入方与分工**：面板（agent 进程）写 `ftpup.toml`；daemon 字段经控制通道 `reload`
  生效；agent 字段（`ui.*` 等）保存后提示「需重启代理」。
- **Q8 元数据/校验单一真源**：schema（类型 / 枚举 / 默认 / 脱敏 / 重启分类 / 校验）放
  Go config 层，经 `GET /api/config` 下发；合法性校验复用 `config.validate()`，
  前端只渲染 + 轻量提示。
- **Q9 `reload` 语义**：重读文件 → 校验 → 替换内存 `a.cfg`（不重建 scanner / 工厂 /
  logger / mailer）；响应 `{"ok","message","data":{"applied":[…],"restart_required":[…]}}`；
  失败不改动。
- **Q10 无运行时效果字段**（`host_key_check` / `passive`）：展示并标注「未生效」。
- **Q11 环境变量名字段**（`*_password_env`）：可编辑的普通项，归 daemon-restart。

## Round 3 frontier

- Q12 保存与生效解耦、失败时序、外部并发修改
- Q13 口令「已设置 / 未设置」的事实来源
- Q14 即时校验的边界（硬错误 vs 软警告）
- Q15 三态（普通 / 需重启 / 未生效）的界面呈现与保存后 banner

## Facts：逐字段生效分类（sub-agent 代码调查，2026-12-19）

代码事实：**daemon 从不自己重读 TOML**，全仓无 reload/SIGHUP。因此 "hot" 指
「若某段 reload 代码替换了内存中的 `a.cfg`，下一轮使用即生效」。分类依据 file:line 见
下表。`remote.host/user/...` 虽被 `cached 连接工厂` 构造时烘焙，但 `RemoteURL()`
在报告里被活读——连接本身仍不生效。

| 字段 | 消费进程 | 生效方式 | 依据 |
|---|---|---|---|
| general.timezone | both | daemon-restart / agent-restart | `config.go:477`; `app.go:126`; `agent.go:69,123` |
| general.log_file | both | daemon-restart / agent-restart | `main.go:122`; `agent.go:55`; `logging.go:50` |
| general.log_level | both | daemon-restart / agent-restart | `logging.go:73` |
| general.log_max_size_mb | both | daemon-restart / agent-restart | `logging.go:68` |
| general.log_max_backups | both | daemon-restart / agent-restart | `logging.go:69` |
| general.state_db | both | daemon-restart / agent-restart | `main.go:149`; `agent.go:69,79` |
| watch.*（dir/dirs/recursive/depth/ignore_patterns/include_extensions/stability_seconds/min_age_seconds/scan_interval_seconds/include_existing/ignore_zero_byte） | daemon | daemon-restart（scanner 构造快照） | `app.go:131-141`; `scanner.go` 各处 |
| remote.protocol | daemon | daemon-restart（烘焙进工厂） | `main.go:167`; `uploader.go:57` |
| remote.host / port / user / auth / key_path | daemon | daemon-restart | `ftp.go:48,59,127`; `sftp.go:50,67,99,100` |
| remote.tls / insecure_skip_verify | daemon | daemon-restart | `ftp.go:49,163` |
| remote.connect_timeout_seconds | daemon | daemon-restart | `ftp.go:91,96`; `sftp.go:70` |
| remote.verify_retries | daemon | daemon-restart | `ftp.go:431`; `sftp.go:254` |
| remote.concurrency | daemon | daemon-restart（Run 起 worker 时读） | `app.go:326` |
| remote.base_path | daemon | **hot** | `app.go:855,857` |
| remote.preserve_relative_path | daemon | **hot** | `app.go:854,865` |
| remote.exist_policy | daemon | **hot** | `app.go:759` |
| remote.atomic_upload | daemon | **hot** | `app.go:785` |
| remote.mtime_tolerance_seconds | daemon | **hot** | `app.go:751` |
| remote.stall_timeout_seconds | daemon | **hot** | `app.go:786` |
| remote.retries / retry_backoff | daemon | **hot** | `app.go:673,676` |
| remote.failed_dir | daemon | mixed：move 活读(hot) / scanner 排除快照(restart) | `app.go:142,893` |
| delete.enabled / after_upload / retry_interval | daemon | **hot** | `app.go:804,814,963` |
| report.batch_size / idle_flush / flush_on_shutdown / csv_attachment | daemon | **hot** | `app.go:407,449,542,389` |
| report.delivery | daemon | daemon-restart（mailer 构造） | `main.go:161` |
| history.retention_days | daemon | **hot** | `app.go:1060` |
| notify.enabled / events / include_skipped | daemon | **hot** | `app.go:830,833,844` |
| notify.min_interval | agent | agent-restart | `agent.go:119`; `poller.go:110` |
| ui.enabled / listen / open_browser / tray | agent | agent-restart | `agent.go:120-126`; `web.go:97` |
| control.enabled | both | daemon-restart（daemon）/ agent-restart（agent） | `main.go:169`; `agent.go:110` |
| smtp.*（host/port/mode/user/from/to/subject_prefix） | daemon | daemon-restart | `mailer.go:39-52` |
| remote.password_env / key_passphrase_env、smtp.password_env（**环境变量名**） | daemon | read-only-secret | `config.go:713-748`; `main.go:112,163` |
| remote.host_key_check | daemon | **无运行时效果**（`sftp.go:69` 硬编码 `InsecureIgnoreHostKey`） | `sftp.go:69` |
| remote.passive | daemon | **无运行时效果**（仅测试读取） | `ftp_test.go:50` |

汇总：**hot ≈ 20 项**（remote 路径/策略/超时/重试、delete.*、report 非 delivery、history、
notify 非 min_interval）；**daemon-restart**（watch 全部、remote 连接类、report.delivery、
smtp.*、general.*、control.enabled）；**agent-restart**（ui.*、notify.min_interval）。

## ADR

`docs/adr/0006-panel-config-editing.md`（accepted）。它取代 ADR-0005 的「面板只读」
「无配置热加载」两条；0005 已就地加注指向 0006。

## Round 3 决策（2026-12-19）

- **Q12 保存与生效解耦**：写盘永远落盘（原子写）；`reload` 尽力而为，daemon 未运行/通道
  不可用则提示「下次启动生效」，不回滚；写前比对文件指纹，外部改动则确认覆盖。
- **Q13 口令状态来源**：由 daemon 经控制通道回报（服务 env ≠ 用户会话 env）；
  daemon 未运行显示「未知」。
- **Q14 校验边界**：语法 + `validate()` 全规则为硬错误（阻塞保存）；文件系统事实为软警告。
- **Q15 三态呈现**：字段 badge（普通 / 需重启 daemon / 需重启 agent / 未生效 / 只读口令）
  + section 分组 + 「只看需重启项」筛选 + 保存后 banner 汇总 + 复用进程控制「重启服务」。

## 下一步：`/to-tickets`

Spec 已产出：`.scratch/panel-config/spec.md`（标签 `ready-for-agent`）。用 `/to-tickets`
按下方里程碑拆 tracer-bullet tickets（每个声明 blocking edges）。

建议里程碑（tracer bullets）：

- **M1** 配置 schema（Go 单一真源）+ `GET /api/config`（当前值 + schema + 生效分级，口令脱敏，
  daemon 回报口令状态）+ 面板「配置」tab 只读渲染 + badge + 软校验。
- **M2** `POST /api/config`：保注释定点替换 + 原子写 + 外部改动检测 + 服务端 `validate`。
- **M3** 控制通道 `reload` 动词 + daemon 重读替换 + `applied`/`restart_required` 回报 +
  保存后 banner + 复用进程控制「重启服务」。
- **M4** 收尾：权限失败置灰、agent 字段重启提示、README / 示例 / AC 更新。
