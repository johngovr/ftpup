# 02: 系统托盘入口（gogpu/systray）

**What to build:** 桌面代理在通知轮询与 Web 面板之上提供一个系统托盘图标与右键菜单：打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出代理。使用零 cgo 的 `github.com/gogpu/systray`（实测三平台 `CGO_ENABLED=0` 全通过；Windows=Shell_NotifyIconW，Linux=godbus SNI），按现有 `display_*` 风格做平台分文件；**Windows 必交，Linux best-effort**（Ubuntu/GNOME 默认启用 AppIndicator、SNI over D-Bus，Wayland 也可用；无托盘宿主时优雅降级）。

**Blocked by:** 01（只读 Web 面板）

**Status:** implemented（Windows 真机托盘冒烟待人工；其余已达成）

- [x] 新增 `internal/tray` 包，以 `github.com/gogpu/systray` 实现，平台分文件
- [x] 菜单项：打开面板 / 暂停 / 恢复 / 打开日志目录 / 退出代理
- [x] "打开面板"复用 01 的运行时地址与默认浏览器逻辑
- [x] 菜单的暂停 / 恢复在 03 未交付前为占位（禁用或提示），交付后接入控制通道
- [ ] Windows：托盘图标与菜单可见、菜单项生效（手工冒烟）— 待人工验证
- [x] Linux：Ubuntu/GNOME 默认可用；无宿主时降级为无托盘且不报错、不崩溃
- [x] `[ui].tray = false` 可完全关闭托盘
- [x] 若某平台托盘库不稳定，允许该平台退化为无托盘；记录二进制体积增量
- [x] 单实例与退出清理正确（退出代理时移除托盘图标、释放单实例锁）
- [x] 三平台 `CGO_ENABLED=0` 构建通过（仓库无 CI；以 `make dist` 本地三平台验证）

## Comments

- 2026-12-19 实现提交 `916fde3`。新增依赖 `gogpu/systray v0.4.2`（+ 间接 `godbus/dbus/v5`、`go-webgpu/goffi` 仅 darwin）、`x/sys` → v0.51.0，全部纯 Go，无 cgo。
- 体积增量（`-s -w`，CGO_ENABLED=0，对比 `4b43f7f`）：linux/amd64 +2.41 MB，windows/amd64 +0.17 MB。
- 待人工冒烟：真实 Windows 托盘、真实 Linux/GNOME（AppIndicator/SNI、Wayland/X11）。本环境仅验证编译与降级路径。
- 平台分文件以 `tray_systray.go (windows||linux)` + `tray_other.go` 表达；`gogpu/systray` 已抽象平台差异。
