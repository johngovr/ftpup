# 02: 系统托盘入口（gogpu/systray）

**What to build:** 桌面代理在通知轮询与 Web 面板之上提供一个系统托盘图标与右键菜单：打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出代理。使用零 cgo 的 `github.com/gogpu/systray`（实测三平台 `CGO_ENABLED=0` 全通过；Windows=Shell_NotifyIconW，Linux=godbus SNI），按现有 `display_*` 风格做平台分文件；**Windows 必交，Linux best-effort**（Ubuntu/GNOME 默认启用 AppIndicator、SNI over D-Bus，Wayland 也可用；无托盘宿主时优雅降级）。

**Blocked by:** 01（只读 Web 面板）

**Status:** ready-for-agent

- [ ] 新增 `internal/tray` 包，以 `github.com/gogpu/systray` 实现，平台分文件
- [ ] 菜单项：打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出代理
- [ ] "打开面板"复用 01 的运行时地址与默认浏览器逻辑
- [ ] 菜单的暂停 / 恢复在 03 未交付前为占位（禁用或提示），交付后接入控制通道
- [ ] Windows：托盘图标与菜单可见、菜单项生效（手工冒烟）
- [ ] Linux：Ubuntu/GNOME 默认可用；无宿主时降级为无托盘且不报错、不崩溃
- [ ] `[ui].tray = false` 可完全关闭托盘
- [ ] 若某平台托盘库不稳定，允许该平台退化为无托盘；记录二进制体积增量
- [ ] 单实例与退出清理正确（退出代理时移除托盘图标、释放单实例锁）
- [ ] 三平台 `CGO_ENABLED=0` 构建通过（CI 增加三平台零 cgo 断言；红线：无 cgo 依赖）
