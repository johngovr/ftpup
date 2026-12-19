# 桌面面板、系统托盘与本地控制通道

## Status

accepted

## Context

通知与历史查询已落地，但能力只在命令行（`ftpup history` / `ftpup stats`）和一次性 toast
上：缺少统一桌面入口来浏览历史、统计与近期通知；缺少界面化控制（暂停 / 重试 / 立即上报）；
在途上传与队列只存在于 daemon 内存，无查询入口。约束沿用 ADR-0004：

- `CGO_ENABLED=0` 三平台交叉编译（windows/amd64、linux/amd64、linux/arm64）必须保持成立。
- Windows 服务位于 session 0、Linux 服务无会话总线，daemon 自身不能显示 UI。
- 目标平台：Windows 桌面 + Linux 桌面（Ubuntu 24.04 / GNOME 为基准）。

## Decision

1. **桌面代理**：用户会话进程统一为 `ftpup agent`（**删除 `notify`**），在通知轮询之上
   提供 Web 面板、托盘与控制客户端；`ftpup panel` 用默认浏览器打开面板。daemon 保持纯后台。
2. **Web 面板**：`internal/web` + `go:embed` 静态资源，仅监听 `127.0.0.1`，只读复用
   `OpenReadOnly` / `QueryHistory` / `AggregateStats` / `notification`，daemon 与 schema
   零改动。安全：随机 token + `Host`/`Origin` 校验；控制端点要求 `POST` + 同源 + token。
3. **本地控制通道**：daemon 侧本地 IPC（Linux unix socket `0600` / Windows 命名管道限当前
   用户，`go-winio` 设置 SDDL），换行分隔 JSON，支持功能级控制
   `pause` / `resume` / `retry-now` / `flush-now` / `status`；响应固定为
   `{"ok","message","data"}`，`data` 始终是对象（无载荷时为空对象）。`pause` = 仅停新
   任务、放行在途。IPC 由操作系统按用户隔离，不加应用层 token。daemon 仅在
   `[control].enabled = true` 时挂监听，随 `ctx` 优雅关闭。
4. **进程级启停**：Windows `windows/svc/mgr`、Linux `systemctl`；无权限时面板置灰并说明原因。
5. **托盘**：`github.com/gogpu/systray`（契约上零 cgo）；Windows 必交，Linux best-effort
   （无托盘宿主时优雅降级）。
6. **代码组织**：新增 `internal/agent`（编排）、`internal/web`、`internal/tray`、
   `internal/control`；`internal/notify` 退为「通知事件 + `Displayer`」。

## Considered Options

- **原生 GUI 框架（Fyne / Wails）**：会引入 cgo，破坏三平台纯 Go 交叉编译（Wails 的
  Linux/macOS 端需 cgo + webkit2gtk），与 ADR-0004 的构建约束冲突；放弃。
- **纯 Go 原生 GUI（Gio 等）**：真原生窗口，但依赖体积大、Linux 运行期仍需 X11/EGL/字体库，
  在目标场景收益不抵成本；放弃。
- **SQLite `command` 表轮询**：复用 notification 表的轮询模式、跨平台零 IPC，但控制指令有
  延迟且再次耦合 schema；改为本地 IPC。
- **`getlantern/systray`**：Linux 路径强制 GTK3 cgo；淘汰。`fyne.io/systray` / `energye` 实测
  可行但零 cgo 非契约，需 CI 兜底；选 `gogpu/systray`（唯一契约上零 cgo）。
- **IPC 再加应用层 token**：本地 IPC 已由 OS 按用户隔离，再加 token 是冗余；HTTP 才需要。

## Consequences

- ADR-0004 的 Considered Options 中"常驻托盘 GUI 或第三方 toast 库已被否决"被本 ADR 取代
  （该轮子正式重开）；ADR-0004 其余决策仍然有效。
- 新增 `[ui]` / `[control]` 配置段；`[notify]` 段保留。子命令 `notify` 删除、Linux 单元
  更名为 `ftpup-agent.service`（未发布，无迁移）。
- 新增纯 Go 依赖：`github.com/gogpu/systray`（+ 其 `godbus/dbus/v5`）、Windows 侧
  `github.com/Microsoft/go-winio`。实测体积增量 Linux 约 +4.9 MB、Windows 约 +2.1 MB。
- 面板只读展示，控制限于功能级与进程级动作；控制通道失败不影响上传 / 删除 / 批次。
  （「面板只读」与「无配置热加载」两条已由 **ADR-0006** 取代：面板改为可编辑配置并新增
  配置级 `reload`；本 ADR 其余决策仍有效。）
- 无桌面会话的 Linux 服务器只保留命令行能力；macOS 的 `agent` 退出码 2。
