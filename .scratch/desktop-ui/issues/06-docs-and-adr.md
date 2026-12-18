# 06: 文档、样例与 ADR（含 ADR-0004 更新）

**What to build:** 用户能从文档完整了解桌面面板与控制能力：如何运行代理、如何打开面板、托盘与自启动、功能级 / 进程级控制的区别与权限要求、配置项、平台差异与限制。同时新增 ADR-0005 记录关键取舍，并**显式标注 ADR-0004 中否决托盘 GUI 的选项已被取代**。

**Blocked by:** 01（只读 Web 面板）、02（系统托盘入口）、03（功能级控制通道）、04（进程级启停）、05（实时状态）

**Status:** ready-for-agent

- [ ] README 增加 `agent` / `panel` 子命令、`[ui]` 与 `[control]` 配置段、运行机制、排障与已知限制更新（含 `notify` → `agent` 的更名说明）
- [ ] `ftpup.toml.example` 增加 `[ui]` / `[control]` 段并注明平台与默认值
- [ ] GLOSSARY 更新术语：`desktop agent`（取代 notify agent）、`panel`、`control channel`、`functional control` / `process control`、`tray`，且与实现一致
- [ ] 新增 ADR-0005「桌面面板与本地控制通道」：记录进程模型、零 cgo 约束、Web UI 选型、控制通道选型（IPC vs 命令表）与安全边界
- [ ] **更新 ADR-0004**：其 Considered Options 中"常驻托盘 GUI 已被否决"显式标注已被 ADR-0005 取代（不得静默覆盖）
- [ ] 说明 Linux 单元更名为 `ftpup-agent.service`（未发布，无迁移）
- [ ] 手工冒烟步骤写入文档：面板可见历史/统计/通知；托盘打开面板；暂停/恢复/重试/flush 生效；有权限/无权限启停各一次
- [ ] `go test ./...`、`go vet ./...`、三平台 `CGO_ENABLED=0 make dist` 全部通过（含 CI 零 cgo 断言）
