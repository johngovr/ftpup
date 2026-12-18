# Spec: 桌面面板（Web UI）与守护进程控制

- 状态: implemented（M1–M6 全部交付于分支 `ui`；真机/桌面手工冒烟待人工）
- 日期: 2026-12-18
- 关联: `.scratch/notify-and-history/spec.md`、`docs/adr/0004-desktop-notifications-and-history-queries.md`、`docs/adr/0005-desktop-panel-and-control-channel.md`
- 分支: `ui`

## Problem Statement

通知与历史查询已经落地，但能力只停留在命令行（`ftpup history` / `ftpup stats`）和一次性
toast 上：

- 没有统一的**桌面入口**：无法在一个界面上浏览上传历史、查看每日传输量趋势、回顾近期
  已发出的通知；toast 一闪而过，没有可回查的面板。
- 没有**界面化控制**：运维人员无法在图形界面上暂停 / 恢复守护进程、立即重试失败文件、
  立即上报当前批次；只能命令行或改配置重启。
- 没有**实时状态**：`upload_record` 只记录已落库的最终结果，"当前正在上传哪些文件、
  队列多深"无任何查询入口（README 已知限制："无 HTTP 状态端点"）。

约束（沿用 ADR-0004 并扩展）：

- `CGO_ENABLED=0` 三平台交叉编译（windows/amd64、linux/amd64、linux/arm64）必须保持
  成立——**不得引入任何 cgo 依赖**。这是本 spec 的第一红线。
- Windows 服务位于 session 0、Linux 服务无会话总线，daemon 自身不能显示任何 UI；
  桌面 UI 只能运行在交互用户会话。
- 目标平台：Windows 桌面 + Linux 桌面（**Ubuntu 24.04 / GNOME 为基准**，其他发行版/桌面
  环境 best-effort）；无桌面会话的 Linux 服务器不在窗口范围内。

## Solution

1. **新增桌面代理进程**：把用户会话进程统一为 `ftpup agent`（**删除 `notify` 子命令，
   不做兼容别名**）。代理在原有通知轮询之上：
   - 内嵌一个仅监听 `127.0.0.1` 的 HTTP 服务，用 `go:embed` 打包静态页面，提供
     **历史 / 统计 / 最近通知**的只读面板；
   - 以零 cgo 托盘库提供**系统托盘图标与菜单**（打开面板 / 暂停 / 恢复 / 打开日志目录 /
     退出）；
   - 作为**控制客户端**，通过本地控制通道向 daemon 发送功能级控制指令。
2. **只读面板复用现有数据层**：直接读 state database
   （`OpenReadOnly` + `QueryHistory` + `AggregateStats` + `notification` 表），
   daemon 与 schema **零改动**。
3. **daemon 新增本地控制通道**：Linux unix socket / Windows 命名管道，换行分隔 JSON
   协议，支持功能级控制 `pause` / `resume` / `retry-now` / `flush-now` / `status`；
   进程级启停（启动 / 停止服务）各平台用原生机制实现（Windows SCM / Linux systemctl）。
4. **安全**：HTTP 仅绑定 `127.0.0.1`、每次启动生成随机 token、校验 `Origin` / `Host`、
   控制端点要求 `POST` + token；本地 IPC 由操作系统权限隔离（同用户）。

## User Stories

1. As an operator, I want a single desktop panel to browse upload history, so that I no
   longer need `ftpup history` in a terminal.
2. As an operator, I want the panel to show per-day transferred bytes with totals and
   average, so that I can see throughput trends at a glance.
3. As an operator, I want to search history by file name and filter by status/time, so
   that I can find one transfer quickly.
4. As an operator, I want each history row to show completion time, file name, size,
   status, duration and remote path, so that one line answers "what happened".
5. As an operator, I want to review recently shown notifications in the panel, so that
   a toast I missed is not lost.
6. As an operator, I want the panel to open in my default browser, so that I get a real
   window without installing a native GUI toolkit.
7. As an operator, I want the panel to bind only to localhost and require a token, so
   that another machine on the network cannot read my upload history or control the
   daemon.
8. As an operator, I want a tray icon with a menu, so that I can reopen the panel or
   pause transfers without a terminal.
9. As an operator, I want to pause and resume transfers from the panel, so that I can
   stop new uploads during maintenance without stopping the service.
10. As an operator uploading over a flaky link, I want a "retry now" action, so that I
    do not have to wait for the next scan interval.
11. As an operator, I want a "flush report now" action, so that I can send the current
    batch immediately instead of waiting for `idle_flush`.
12. As an operator, I want to start/stop the service from the panel when I have the
    privileges, and a clear disabled state with a reason when I do not, so that a failed
    click is never silent.
13. As an operator, I want to see the current in-flight uploads and queue depth, so
    that "is it working?" has an answer.
14. As a maintainer, I want the panel and control channel to never break uploads,
    deletes or batch delivery, so that a cosmetic feature cannot affect transfers.
15. As a maintainer, I want all of it to build with `CGO_ENABLED=0` on the three
    targets, so that the existing `make dist` matrix stays green.
16. As an operator, I want a single `ftpup agent` entrypoint that runs notifications,
    panel and tray together, so that I do not manage several processes.
17. As a scripter, I want the same JSON that powers the panel to be reachable over the
    local HTTP API, so that I can automate against it.
18. As an operator on Linux without a tray host, I want the app to degrade gracefully, so
    that the panel and notifications still work.

## Implementation Decisions

### 进程模型与子命令

- 桌面能力全部落在**用户会话代理**中，daemon 保持纯后台：Windows 服务仍在 session 0，
  Linux 服务仍无会话总线。
- 子命令（**删除 `notify`**）：
  - `ftpup agent [-config path]`：运行桌面代理（通知 + 面板 + 托盘）。
  - `ftpup agent install|uninstall [-config path]`：注册 / 移除登录自启动
    （Windows `HKCU\...\Run`；Linux systemd user unit，见下）。
  - `ftpup panel [-config path]`：在默认浏览器打开面板；若代理未运行则先拉起代理
    （复用单实例锁，避免重复进程）。
- 沿用现有单实例机制；代理与 daemon 共享 `state_db` 与配置，权限约定沿用 README
  （daemon 与代理同一用户或共享组）。
- 退出码沿用 `0/1/2/3/4`；macOS 等不支持平台 `agent` 退出码 2。
- Linux 自启动单元更名为 **`ftpup-agent.service`**（未发布，允许直接改单元名，不做兼容迁移）。

### Web 面板

- 形态：全新的 `internal/web` 包 + `go:embed` 的静态资源（HTML/CSS/少量 JS，
  不引入前端构建工具链）。
- 监听：默认 `127.0.0.1:0`（随机端口）。
- 只读 API（GET，JSON）：
  - `GET /api/history`：分页 / 过滤（复用 `state.HistoryFilter`）。
  - `GET /api/stats`：复用 `state.AggregateStats`，口径与 `ftpup stats` 完全一致
    （传输量只累计 `ok` + `overwritten`）。
  - `GET /api/notifications`：最近通知事件（复用 `notification` 表）。
  - `GET /api/status`：daemon 存活、代理自身信息、控制通道可用性；实时在途状态见 M5。
- 复用 `OpenReadOnly`：不建表、不迁移、不写库；WAL 缺 `-shm` 时沿用现有回退逻辑。
- **运行时地址文件**：代理把实际监听信息写入与单实例锁同目录的文件
  （Linux `$XDG_RUNTIME_DIR/ftpup-agent.json`，Windows 每用户目录），权限 `0600`，
  字段 `port` / `token` / `pid` / `version`；进程退出即失效。`ftpup panel` 与托盘据此定位面板。

### 安全

- HTTP 仅绑定 `127.0.0.1`（永不监听外部接口）。
- 每次代理启动生成随机 token；首开面板时通过 URL 一次性携带，后续 API 调用要求
  `X-FTPUP-Token` 请求头。
- 校验 `Host` 为 `127.0.0.1` / `localhost`，校验 `Origin` 与监听地址一致，防 DNS
  rebinding 与 CSRF。
- 控制类端点只接受 `POST` + token + 同源；口令沿用 `config.Secret` 脱敏，面板与 API
  **永不返回明文口令**。
- **本地 IPC 由操作系统隔离**（同用户），不再另加应用层 token。

### 控制通道

- 传输：
  - Linux：unix socket `$XDG_RUNTIME_DIR/ftpup-agent.sock`，权限 `0600`。
  - Windows：命名管道 `\\.\pipe\ftpup-control`，安全描述符限定当前用户
    （接受纯 Go 依赖 `github.com/Microsoft/go-winio` 设置 SDDL）。
- 协议：换行分隔 JSON。
  - 请求：`{"cmd":"pause|resume|retry-now|flush-now|status"}`
  - 响应：`{"ok":bool,"message":string,"data":{...}}`
- daemon 侧在 `[control].enabled = true` 时挂监听，随 `ctx` 优雅关闭；`internal/app`
  暴露 `Pause` / `Resume` / `RetryNow` / `FlushNow` 与状态快照。
- `pause` 语义：**仅停止接收新上传，放行在途任务**（graceful，与 `SIGTERM` 语义一致），
  不产生半截上传或孤儿临时文件。
- 控制失败 / 通道不可用只记日志并返回错误，不影响上传、删除与批次发送。
- 备选（未采用）：在 state_db 加 `command` 表由 daemon 轮询。

### 功能级控制 vs 进程级启停

| 类型 | 语义 | 实现 | 是否改 daemon | 权限 |
|---|---|---|---|---|
| **功能级** | `pause` / `resume` / `retry-now` / `flush-now` / `status` | 本地 IPC | 是（轻量） | 低（同用户） |
| **进程级** | 启动 / 停止 / 重启服务 | Windows `windows/svc/mgr`；Linux `systemctl start/stop ftpup` | 否 | **高**：Windows 需管理员、Linux 需 polkit/root |

- 面板对两类动作清晰区分（"停止服务" vs "暂停上传"）。
- 进程级控制**默认不静默执行**：无权限时面板按钮**置灰并显示明确原因**
  （"守护进程未运行 / 控制已关闭 / 需要管理员"），历史与统计照常可用。

### 托盘

- 库选型：**`github.com/gogpu/systray`**——唯一"契约上零 cgo"、实测三平台
  `CGO_ENABLED=0` 全通过（Windows=Shell_NotifyIconW，Linux=godbus SNI），与项目
  `go 1.27.2` 匹配。
- 平台分文件，行为 best-effort：**Windows 必交**；**Linux best-effort**——
  Ubuntu/GNOME 默认已启用 `ubuntu-appindicators` 扩展、SNI 走 D-Bus（Wayland 也可用），
  无托盘宿主时优雅降级（不影响面板与通知）。
- 菜单项：打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出代理。
- `[ui].tray = false` 可关闭。

### 实时状态（M5，后置）

- 在途上传、队列深度、连接状态现只在 daemon 内存，未落库。
- 载体复用控制通道 `status` 指令按需返回快照（不落库、不改 schema）；面板定期轮询刷新。
- M1 面板只展示已落库结果；实时状态由 M5 交付。

### 配置（新增）

```toml
[ui]
enabled      = true          # 桌面代理是否启用面板与托盘
listen       = "127.0.0.1:0" # 0 = 随机端口；非回环地址直接报错
open_browser = true          # 启动代理时自动打开面板
tray         = true          # Linux 无托盘宿主时自动降级

[control]
enabled = true               # daemon 是否开启本地控制通道
```

- `[notify]` 段**保留不变**（其字段确实只关乎通知：`enabled` / `events` /
  `include_skipped` / `min_interval`）；本次去兼容的是**子命令名与单元名**，不是该配置段名。
- 未知字段 / 非法值报错退出码 2（沿用现有校验风格）；`listen` 非回环地址报错。

### 代码组织（deep seam）

- 新增：
  - `internal/agent`：编排 `Displayer` / `Panel` / `ControlClient` / `Tray`。
  - `internal/web`：HTTP 服务、`go:embed` 资源、只读 API 与控制代理端点。
  - `internal/tray`：托盘（按平台分文件）。
  - `internal/control`：控制通道协议 + daemon 侧 server + 代理侧 client（按平台分文件）。
- `internal/notify` 退为「通知事件 + `Displayer`」，不再承担进程编排。
- 命令层重构：`agent` 组合上述部分；删除 `notify` 命令入口。

## 里程碑（对应 issues）

| 里程碑 | 交付 | 对应 issue | 是否改 daemon |
|---|---|---|---|
| M1 | 只读 Web 面板（历史 / 统计 / 通知） + localhost + token + 运行时文件 | 01 | 否 |
| M2 | 系统托盘入口（gogpu/systray），点击打开面板 | 02 | 否 |
| M3 | 功能级控制通道（daemon IPC + 面板控制，含 pause/resume/retry/flush） | 03 | 是（轻量） |
| M4 | 进程级启停（Windows SCM / Linux systemctl，无权限置灰） | 04 | 否 |
| M5 | 实时状态（在途上传 / 队列 / 连接，经 `status`） | 05 | 是（轻量） |
| M6 | 文档、样例与 ADR（ADR-0005 + 标注 ADR-0004） | 06 | 否 |

## Testing Decisions

- 好测试只验证外部行为：HTTP 端点返回的 JSON、控制指令的效果（暂停后不上传、恢复后
  继续）、退出码；不测试 HTML 渲染细节或 SQL 语句形状。
- 复用现有 seam，不新增跨层 seam：
  - `internal/web`：handler 单测（构造 `*state.Store` + 临时库），断言过滤 / 分页 /
    token / Origin 校验 / 只读不写库。
  - `internal/state`：沿用现有 `QueryHistory` / `AggregateStats` / notification 测试，
    不重复实现聚合逻辑。
  - `internal/control`：同一协议在两端做往返测试（注入监听地址），断言 pause/resume/
    retry/flush 语义与 `status` 快照。
- 托盘与进程级启停走**手工冒烟**（与现有 AC13/AC14 同风格），因依赖真实桌面 / 会话。
- **红线测试**：`make dist`（windows/amd64、linux/amd64、linux/arm64）与
  `CGO_ENABLED=0` 持续通过；在 CI 增加一条三平台零 cgo 构建断言。任何新依赖引入 cgo
  即视为失败。

## Out of Scope

- macOS 桌面面板（`agent` 在 macOS 仍退出码 2）。
- 通过公共网络远程访问面板（仅 localhost）。
- 口令 / 配置的图形化编辑与写回（面板只读展示，控制仅限功能级与进程级动作）。
- 修改 daemon 的上传 / 删除 / 批次核心逻辑。
- 前端构建工具链（React/Vue 等）与多语言国际化。
- 无桌面会话的 Linux 服务器上的窗口（仅保留命令行能力）。
- 向后兼容（未发布，无已部署用户）：不保留 `notify` 子命令别名、旧单元名不迁移。

## 与 ADR 的关系

- 新增 **ADR-0005「桌面面板与本地控制通道」** 记录：进程模型、零 cgo 约束、Web UI
  选型、控制通道选型（IPC vs 命令表）与安全边界（localhost + token / OS 级 IPC 隔离）。
- **更新 ADR-0004**：其 Considered Options 中"常驻托盘 GUI 已被否决"需显式标注**已被
  ADR-0005 取代**，不得静默覆盖（见 `docs/agents/domain.md`）。

## Further Notes / 残余风险

1. **权限**：进程级启停在 Windows 需管理员、Linux 需 polkit——已定为置灰 + 明确原因，
   绝不静默失败。
2. **Linux 桌面差异**：Ubuntu/GNOME 托盘开箱可用；非 Ubuntu 的原生 GNOME 需手动装
   AppIndicator 扩展，属 best-effort。
3. **依赖与体积**：实测 `gogpu/systray` 使 Linux 端约 +4.9 MB、Windows 端约 +2.1 MB
   （未 `-s -w`），已接受；红线仍是零 cgo。
4. **托盘库较新**：以 CI 三平台零 cgo 构建断言兜底；若某平台不稳定，允许该平台退化为
   无托盘（仅面板 + 命令行打开）。
5. **运行时文件与并发**：地址文件落在 `$XDG_RUNTIME_DIR` / 每用户目录，`0600`；需处理
   代理崩溃后陈旧文件（用 pid 校验）。
