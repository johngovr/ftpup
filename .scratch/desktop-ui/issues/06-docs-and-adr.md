# 06: 文档、样例与 ADR（含 ADR-0004 更新）

**What to build:** 用户能从文档完整了解桌面面板与控制能力：如何运行代理、如何打开面板、托盘与自启动、功能级 / 进程级控制的区别与权限要求、配置项、平台差异与限制。同时新增 ADR-0005 记录关键取舍，并**显式标注 ADR-0004 中否决托盘 GUI 的选项已被取代**。

**Blocked by:** 01（只读 Web 面板）、02（系统托盘入口）、03（功能级控制通道）、04（进程级启停）、05（实时状态）

**Status:** implemented（真机/桌面手工冒烟待人工；仓库无 CI，以本地 `make dist` 三平台验证）

- [x] README 增加 `agent` / `panel` 子命令、`[ui]` 与 `[control]` 配置段、运行机制、排障与已知限制更新（含 `notify` → `agent` 的更名说明）
- [x] `ftpup.toml.example` 增加 `[ui]` / `[control]` 段并注明平台与默认值
- [x] GLOSSARY 更新术语：`desktop agent`（取代 notify agent）、`panel`、`control channel`、`functional control` / `process control`、`tray`，且与实现一致
- [x] 新增 ADR-0005「桌面面板与本地控制通道」：记录进程模型、零 cgo 约束、Web UI 选型、控制通道选型（IPC vs 命令表）与安全边界
- [x] **更新 ADR-0004**：其 Considered Options 中"常驻托盘 GUI 已被否决"显式标注已被 ADR-0005 取代（不得静默覆盖）
- [x] 说明 Linux 单元更名为 `ftpup-agent.service`（未发布，无迁移）
- [x] 手工冒烟步骤写入文档：面板可见历史/统计/通知；托盘打开面板；暂停/恢复/重试/flush 生效；有权限/无权限启停各一次
- [x] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0 make dist` 全部通过（含 CI 零 cgo 断言）

## Comments

- 2026-12-19 实现提交 `91a7cb3`（文档为主）。修正多处 `notify` 残留引用、`notify.log`/`ftpup-notify.lock` 旧名与过时的"无 HTTP 状态端点"。
- 仓库无 `.github/`/`.gitlab-ci.yml`，未新增 CI；以本地 `make dist` 三平台零 cgo 验证为准。
- 待人工冒烟：面板四页内容、托盘打开面板与菜单项、功能级 pause/resume/retry/flush 实际生效、进程级有/无权限、Windows 真机托盘、Linux/GNOME 托盘、安全抽查（局域网 IP / 伪造 Origin 被拒）。
